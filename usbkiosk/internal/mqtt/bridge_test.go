package mqtt

import (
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
}
