package mqtt

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

type SupervisorMQTT struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func readSupervisorToken() string {
	if t := os.Getenv("SUPERVISOR_TOKEN"); t != "" {
		return t
	}
	if t := os.Getenv("HASSIO_TOKEN"); t != "" {
		return t
	}
	for _, p := range []string{
		"/run/s6/container_environment/SUPERVISOR_TOKEN",
		"/run/s6/container_environment/HASSIO_TOKEN",
	} {
		if raw, err := os.ReadFile(p); err == nil {
			if t := strings.TrimSpace(string(raw)); t != "" {
				return t
			}
		}
	}
	return ""
}

var supervisorMQTTURL = "http://supervisor/services/mqtt"

func FetchSupervisorMQTT() *SupervisorMQTT {
	token := readSupervisorToken()
	if token == "" {
		log.Printf("[INFO] mqtt: SUPERVISOR_TOKEN not found; skipping Supervisor MQTT auto-discovery")
		return nil
	}
	req, err := http.NewRequest("GET", supervisorMQTTURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[WARN] mqtt: could not query Supervisor MQTT service: %v", err)
		return nil
	}
	defer resp.Body.Close()

	var payload struct {
		Result string          `json:"result"`
		Data   *SupervisorMQTT `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		log.Printf("[WARN] mqtt: failed to decode Supervisor MQTT response: %v", err)
		return nil
	}
	if payload.Result == "ok" && payload.Data != nil && payload.Data.Host != "" {
		return payload.Data
	}
	return nil
}

type Callbacks struct {
	OnSetScreen     func(on bool)
	OnSetBrightness func(level int)
	OnSetURL        func(url string)
	OnReload        func()
}

type Config struct {
	Host            string
	Port            int
	Username        string
	Password        string
	DiscoveryPrefix string
	DeviceName      string
	ModelName       string
	MaxBrightness   int
	Version         string
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// Publisher abstracts the subset of paho.Client used by Bridge (for unit tests).
type Publisher interface {
	Publish(topic string, qos byte, retained bool, payload any) paho.Token
	Subscribe(topic string, qos byte, callback paho.MessageHandler) paho.Token
}

type Bridge struct {
	cfg        Config
	cb         Callbacks
	nodeID     string
	base       string
	availTopic string

	mu        sync.Mutex
	client    paho.Client
	pub       Publisher
	connected bool
}

func NewBridge(cfg Config, cb Callbacks) *Bridge {
	prefix := strings.Trim(cfg.DiscoveryPrefix, "/")
	if prefix == "" {
		prefix = "homeassistant"
	}
	cfg.DiscoveryPrefix = prefix
	slug := strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(cfg.DeviceName), "_"), "_")
	if slug == "" {
		slug = "usbkiosk"
	}
	base := "usbkiosk/" + slug
	return &Bridge{
		cfg:        cfg,
		cb:         cb,
		nodeID:     slug,
		base:       base,
		availTopic: base + "/availability",
	}
}

func (b *Bridge) Start() bool {
	if b.cfg.Host == "" {
		if sup := FetchSupervisorMQTT(); sup != nil {
			b.cfg.Host = sup.Host
			if sup.Port > 0 {
				b.cfg.Port = sup.Port
			}
			b.cfg.Username = sup.Username
			b.cfg.Password = sup.Password
			log.Printf("[INFO] mqtt: auto-discovered broker from Supervisor: %s:%d", b.cfg.Host, b.cfg.Port)
		}
	}
	if b.cfg.Host == "" {
		log.Printf("[INFO] mqtt: no MQTT host configured or discovered; MQTT disabled")
		return false
	}

	opts := paho.NewClientOptions().
		AddBroker(fmt.Sprintf("tcp://%s:%d", b.cfg.Host, b.cfg.Port)).
		SetClientID("ha_" + b.nodeID).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetWill(b.availTopic, "offline", 0, true).
		SetOnConnectHandler(func(c paho.Client) {
			b.mu.Lock()
			b.connected = true
			b.pub = c
			b.mu.Unlock()
			log.Printf("[INFO] mqtt: connected to broker %s:%d", b.cfg.Host, b.cfg.Port)
			b.subscribeAndDiscover(c)
		}).
		SetConnectionLostHandler(func(_ paho.Client, err error) {
			b.mu.Lock()
			b.connected = false
			b.mu.Unlock()
			log.Printf("[WARN] mqtt: disconnected from broker: %v", err)
		})

	if b.cfg.Username != "" {
		opts.SetUsername(b.cfg.Username)
		opts.SetPassword(b.cfg.Password)
	}

	client := paho.NewClient(opts)
	b.mu.Lock()
	b.client = client
	b.pub = client
	b.mu.Unlock()

	client.Connect()
	return true
}

func (b *Bridge) Stop() {
	b.mu.Lock()
	c := b.client
	b.connected = false
	b.client = nil
	b.mu.Unlock()
	if c != nil && c.IsConnected() {
		c.Publish(b.availTopic, 0, true, "offline").WaitTimeout(time.Second)
		c.Disconnect(500)
	}
}

func (b *Bridge) deviceInfo() map[string]any {
	info := map[string]any{
		"identifiers":  []string{"ha_usbkiosk_" + b.nodeID},
		"name":         b.cfg.DeviceName,
		"manufacturer": "USB Kiosk",
		"model":        b.cfg.ModelName,
	}
	if b.cfg.Version != "" {
		info["sw_version"] = b.cfg.Version
	}
	return info
}

func (b *Bridge) subscribeAndDiscover(pub Publisher) {
	handler := func(_ paho.Client, msg paho.Message) {
		b.HandleMessage(msg.Topic(), string(msg.Payload()))
	}
	pub.Subscribe(b.base+"/screen/set", 0, handler)
	pub.Subscribe(b.base+"/brightness/set", 0, handler)
	pub.Subscribe(b.base+"/url/set", 0, handler)
	pub.Subscribe(b.base+"/reload/set", 0, handler)

	displayAvail := []map[string]string{
		{
			"topic":                 b.availTopic,
			"payload_available":     "online",
			"payload_not_available": "offline",
		},
		{
			"topic":                 b.base + "/usb_connected/state",
			"payload_available":     "ON",
			"payload_not_available": "OFF",
		},
	}

	dev := b.deviceInfo()
	type entity struct {
		component string
		objID     string
		cfg       map[string]any
	}
	entities := []entity{
		{
			"switch", "screen",
			map[string]any{
				"name":              "Screen",
				"unique_id":         b.nodeID + "_screen",
				"state_topic":       b.base + "/screen/state",
				"command_topic":     b.base + "/screen/set",
				"payload_on":        "ON",
				"payload_off":       "OFF",
				"icon":              "mdi:monitor",
				"availability":      displayAvail,
				"availability_mode": "all",
				"device":            dev,
			},
		},
		{
			"number", "brightness",
			map[string]any{
				"name":              "Brightness",
				"unique_id":         b.nodeID + "_brightness",
				"state_topic":       b.base + "/brightness/state",
				"command_topic":     b.base + "/brightness/set",
				"min":               0,
				"max":               b.cfg.MaxBrightness,
				"step":              1,
				"mode":              "slider",
				"icon":              "mdi:brightness-6",
				"availability":      displayAvail,
				"availability_mode": "all",
				"device":            dev,
			},
		},
		{
			"button", "reload",
			map[string]any{
				"name":               "Reload Dashboard",
				"unique_id":          b.nodeID + "_reload",
				"command_topic":      b.base + "/reload/set",
				"icon":               "mdi:refresh",
				"entity_category":    "config",
				"availability_topic": b.availTopic,
				"device":             dev,
			},
		},
		{
			"text", "url",
			map[string]any{
				"name":               "Dashboard URL",
				"unique_id":          b.nodeID + "_url",
				"state_topic":        b.base + "/url/state",
				"command_topic":      b.base + "/url/set",
				"icon":               "mdi:web",
				"entity_category":    "config",
				"availability_topic": b.availTopic,
				"device":             dev,
			},
		},
		{
			"binary_sensor", "usb_connected",
			map[string]any{
				"name":               "USB Display Connected",
				"unique_id":          b.nodeID + "_usb_connected",
				"state_topic":        b.base + "/usb_connected/state",
				"payload_on":         "ON",
				"payload_off":        "OFF",
				"device_class":       "connectivity",
				"entity_category":    "diagnostic",
				"availability_topic": b.availTopic,
				"device":             dev,
			},
		},
	}

	for _, e := range entities {
		raw, _ := json.Marshal(e.cfg)
		topic := fmt.Sprintf("%s/%s/%s/%s/config", b.cfg.DiscoveryPrefix, e.component, b.nodeID, e.objID)
		pub.Publish(topic, 0, true, raw)
	}
	pub.Publish(b.availTopic, 0, true, "online")
	log.Printf("[INFO] mqtt: published MQTT Discovery configs under %s/*/%s/*", b.cfg.DiscoveryPrefix, b.nodeID)
}

func (b *Bridge) HandleMessage(topic, payload string) {
	payload = strings.TrimSpace(payload)
	switch topic {
	case b.base + "/screen/set":
		if b.cb.OnSetScreen != nil {
			up := strings.ToUpper(payload)
			b.cb.OnSetScreen(up == "ON" || up == "1" || up == "TRUE")
		}
	case b.base + "/brightness/set":
		if b.cb.OnSetBrightness != nil {
			if f, err := strconv.ParseFloat(payload, 64); err == nil {
				b.cb.OnSetBrightness(int(f))
			}
		}
	case b.base + "/url/set":
		if b.cb.OnSetURL != nil && payload != "" {
			b.cb.OnSetURL(payload)
		}
	case b.base + "/reload/set":
		if b.cb.OnReload != nil {
			b.cb.OnReload()
		}
	}
}

func (b *Bridge) PublishState(connected, blanked bool, brightness int, curURL string) {
	b.mu.Lock()
	pub := b.pub
	ok := b.connected
	b.mu.Unlock()
	if !ok || pub == nil {
		return
	}
	connVal := "OFF"
	if connected {
		connVal = "ON"
	}
	screenVal := "ON"
	if blanked {
		screenVal = "OFF"
	}
	pub.Publish(b.base+"/usb_connected/state", 0, true, connVal)
	pub.Publish(b.base+"/screen/state", 0, true, screenVal)
	pub.Publish(b.base+"/brightness/state", 0, true, strconv.Itoa(brightness))
	pub.Publish(b.base+"/url/state", 0, true, curURL)
}
