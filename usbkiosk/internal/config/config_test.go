package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndClamping(t *testing.T) {
	// Missing file returns sensible defaults
	d := Load(filepath.Join(t.TempDir(), "missing.json"))
	if d.FPS != 20 || d.APIPort != 8765 || !d.DarkMode || !d.HideCursor || d.IdleDimOpacity != 0.7 {
		t.Fatalf("unexpected defaults: %+v", d)
	}

	// Out-of-range values get clamped
	p := filepath.Join(t.TempDir(), "options.json")
	raw := `{"url":"http://ha:8123","fps":999,"zoom":-1,"idle_dim_opacity":1.5,"api_port":0,"mqtt_port":-5,"device_name":"  "}`
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Load(p)
	if got.FPS != 30 {
		t.Fatalf("expected FPS clamped to 30, got %d", got.FPS)
	}
	if got.Zoom != 1.0 || got.IdleDimOpacity != 1.0 || got.APIPort != 8765 || got.MQTTPort != 1883 || got.DeviceName != "USB Kiosk Display" {
		t.Fatalf("unexpected clamped values: %+v", got)
	}
}

func TestParseHexUint16(t *testing.T) {
	if v := ParseHexUint16("17e9", 0); v != 0x17E9 {
		t.Fatalf("got 0x%04x, want 0x17e9", v)
	}
	if v := ParseHexUint16("0x416D", 0); v != 0x416D {
		t.Fatalf("got 0x%04x, want 0x416d", v)
	}
	if v := ParseHexUint16("", 0); v != 0 {
		t.Fatalf("expected fallback 0, got 0x%04x", v)
	}
	if v := ParseHexUint16("not-hex", 0x1234); v != 0x1234 {
		t.Fatalf("expected fallback 0x1234, got 0x%04x", v)
	}
}
