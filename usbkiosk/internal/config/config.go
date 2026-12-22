package config

import (
	"encoding/json"
	"log"
	"os"
	"strconv"
	"strings"
)

// Options holds all add-on configuration loaded from /data/options.json.
type Options struct {
	URL               string  `json:"url"`
	HAToken           string  `json:"ha_token"`
	DisplayDriver     string  `json:"display_driver"`
	USBVID            string  `json:"usb_vid"`
	USBPID            string  `json:"usb_pid"`
	Brightness        int     `json:"brightness"`
	InvertBrightness  bool    `json:"invert_brightness"`
	IdleDimSeconds    int     `json:"idle_dim_seconds"`
	IdleDimBrightness int     `json:"idle_dim_brightness"`
	IdleDimOpacity    float64 `json:"idle_dim_opacity"`
	IdleBlankSeconds  int     `json:"idle_blank_seconds"`
	DarkMode          bool    `json:"dark_mode"`
	HideCursor        bool    `json:"hide_cursor"`
	FPS               int     `json:"fps"`
	Zoom              float64 `json:"zoom"`
	APIPort           int     `json:"api_port"`
	APIToken          string  `json:"api_token"`
	MQTTEnabled       bool    `json:"mqtt_enabled"`
	MQTTHost          string  `json:"mqtt_host"`
	MQTTPort          int     `json:"mqtt_port"`
	MQTTUsername      string  `json:"mqtt_username"`
	MQTTPassword      string  `json:"mqtt_password"`
	MQTTPrefix        string  `json:"mqtt_prefix"`
	DeviceName        string  `json:"device_name"`
}

func Defaults() Options {
	return Options{
		URL:               "http://homeassistant.local:8123",
		HAToken:           "",
		DisplayDriver:     "auto",
		USBVID:            "17e9",
		USBPID:            "",
		Brightness:        1,
		InvertBrightness:  false,
		IdleDimSeconds:    60,
		IdleDimBrightness: 4,
		IdleDimOpacity:    0.7,
		IdleBlankSeconds:  300,
		DarkMode:          true,
		HideCursor:        true,
		FPS:               20,
		Zoom:              1.0,
		APIPort:           8765,
		APIToken:          "",
		MQTTEnabled:       true,
		MQTTHost:          "",
		MQTTPort:          1883,
		MQTTUsername:      "",
		MQTTPassword:      "",
		MQTTPrefix:        "homeassistant",
		DeviceName:        "USB Kiosk Display",
	}
}

func DataDir() string {
	if v := os.Getenv("KIOSK_DATA_DIR"); v != "" {
		return v
	}
	return "/data"
}

func OptionsPath() string {
	if v := os.Getenv("KIOSK_OPTIONS_PATH"); v != "" {
		return v
	}
	return "/data/options.json"
}

func Load(path string) Options {
	opts := Defaults()
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[WARN] failed to read %s: %v (using defaults)", path, err)
		}
		return opts
	}
	if err := json.Unmarshal(raw, &opts); err != nil {
		log.Printf("[WARN] failed to parse %s: %v (using defaults)", path, err)
	}
	if opts.FPS < 1 {
		opts.FPS = 1
	} else if opts.FPS > 30 {
		opts.FPS = 30
	}
	if opts.Zoom <= 0 {
		opts.Zoom = 1.0
	}
	if opts.IdleDimOpacity < 0 {
		opts.IdleDimOpacity = 0
	} else if opts.IdleDimOpacity > 1 {
		opts.IdleDimOpacity = 1
	}
	if opts.APIPort <= 0 {
		opts.APIPort = 8765
	}
	if opts.MQTTPort <= 0 {
		opts.MQTTPort = 1883
	}
	if strings.TrimSpace(opts.DeviceName) == "" {
		opts.DeviceName = "USB Kiosk Display"
	}
	return opts
}

func ParseHexUint16(s string, fallback uint16) uint16 {
	s = strings.TrimPrefix(strings.TrimSpace(s), "0x")
	s = strings.TrimPrefix(s, "0X")
	v, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return fallback
	}
	return uint16(v)
}
