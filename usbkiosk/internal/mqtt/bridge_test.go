package mqtt

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	paho "github.com/eclipse/paho.mqtt.golang"
)

type fakePub struct {
	published map[string]string
	subs      []string
}

func (f *fakePub) Publish(topic string, _ byte, _ bool, payload any) paho.Token {
	switch v := payload.(type) {
	case string:
		f.published[topic] = v
	case []byte:
		f.published[topic] = string(v)
	}
	return nil
}

func (f *fakePub) Subscribe(topic string, _ byte, _ paho.MessageHandler) paho.Token {
	f.subs = append(f.subs, topic)
	return nil
}

func TestMQTTDiscoveryAndCommands(t *testing.T) {
	var screenOn bool
	var bright int
	var navURL string
	var reloaded bool

	b := NewBridge(
		Config{
			Host:            "core-mosquitto",
			Port:            1883,
			DiscoveryPrefix: "homeassistant",
			DeviceName:      "Hallway Kiosk",
			ModelName:       "MIMO VUE HD",
			MaxBrightness:   4,
		},
		Callbacks{
			OnSetScreen:     func(on bool) { screenOn = on },
			OnSetBrightness: func(lvl int) { bright = lvl },
			OnSetURL:        func(u string) { navURL = u },
			OnReload:        func() { reloaded = true },
		},
	)

	fp := &fakePub{published: map[string]string{}}
	b.subscribeAndDiscover(fp)

	for _, topic := range []string{
		"homeassistant/switch/hallway_kiosk/screen/config",
		"homeassistant/number/hallway_kiosk/brightness/config",
		"homeassistant/button/hallway_kiosk/reload/config",
		"homeassistant/text/hallway_kiosk/url/config",
		"homeassistant/binary_sensor/hallway_kiosk/usb_connected/config",
		"usbkiosk/hallway_kiosk/availability",
	} {
		if _, ok := fp.published[topic]; !ok {
			t.Errorf("missing expected MQTT topic %s", topic)
		}
	}

	// Screen and Brightness require both app online and USB display connected
	for _, topic := range []string{
		"homeassistant/switch/hallway_kiosk/screen/config",
		"homeassistant/number/hallway_kiosk/brightness/config",
	} {
		cfg := fp.published[topic]
		if !strings.Contains(cfg, `"availability_mode":"all"`) || !strings.Contains(cfg, "usb_connected/state") {
			t.Errorf("expected combined availability on %s, got %s", topic, cfg)
		}
		if strings.Contains(cfg, `"availability_topic"`) {
			t.Errorf("unexpected singular availability_topic on %s: %s", topic, cfg)
		}
	}

	b.HandleMessage("usbkiosk/hallway_kiosk/screen/set", "ON")
	if !screenOn {
		t.Fatal("expected screenOn=true")
	}
	b.HandleMessage("usbkiosk/hallway_kiosk/brightness/set", "3")
	if bright != 3 {
		t.Fatalf("expected bright=3, got %d", bright)
	}
	b.HandleMessage("usbkiosk/hallway_kiosk/url/set", "http://ha:8123/cam")
	if navURL != "http://ha:8123/cam" {
		t.Fatalf("unexpected url: %s", navURL)
	}
	b.HandleMessage("usbkiosk/hallway_kiosk/reload/set", "PRESS")
	if !reloaded {
		t.Fatal("expected reloaded=true")
	}

	// Verify PublishState publishes all 4 state topics when connected
	b.connected = true
	b.pub = fp
	b.PublishState(true, true, 2, "http://ha:8123/home")
	if fp.published["usbkiosk/hallway_kiosk/usb_connected/state"] != "ON" ||
		fp.published["usbkiosk/hallway_kiosk/screen/state"] != "OFF" ||
		fp.published["usbkiosk/hallway_kiosk/brightness/state"] != "2" ||
		fp.published["usbkiosk/hallway_kiosk/url/state"] != "http://ha:8123/home" {
		t.Fatalf("unexpected published state: %+v", fp.published)
	}
}

func TestFetchSupervisorMQTT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-sup-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"ok","data":{"host":"core-mosquitto","port":1883,"username":"addons","password":"secret"}}`))
	}))
	defer srv.Close()

	origURL := supervisorMQTTURL
	supervisorMQTTURL = srv.URL
	defer func() { supervisorMQTTURL = origURL }()
	t.Setenv("SUPERVISOR_TOKEN", "test-sup-token")

	got := FetchSupervisorMQTT()
	if got == nil || got.Host != "core-mosquitto" || got.Port != 1883 || got.Username != "addons" {
		t.Fatalf("unexpected SupervisorMQTT: %+v", got)
	}
}
