package main

import (
	"testing"

	"github.com/averzicco/ha-usbkiosk/internal/config"
)

type fakeDriver struct {
	connected  bool
	blanked    bool
	brightness int
}

func (f *fakeDriver) Name() string                      { return "Fake Display" }
func (f *fakeDriver) Width() int                        { return 1280 }
func (f *fakeDriver) Height() int                       { return 800 }
func (f *fakeDriver) Connected() bool                   { return f.connected }
func (f *fakeDriver) Blanked() bool                     { return f.blanked }
func (f *fakeDriver) Brightness() int                   { return f.brightness }
func (f *fakeDriver) MaxBrightness() int                { return 4 }
func (f *fakeDriver) Open() bool                        { f.connected = true; return true }
func (f *fakeDriver) Close()                            { f.connected = false }
func (f *fakeDriver) SetBlank(b bool) bool              { f.blanked = b; return true }
func (f *fakeDriver) SetBrightness(l int) bool          { f.brightness = l; return true }
func (f *fakeDriver) ForceFullRedraw()                  {}
func (f *fakeDriver) PushFrame([]byte, bool) bool       { return true }

func TestBrightnessInversion(t *testing.T) {
	opts := config.Defaults()
	opts.Brightness = 4
	opts.InvertBrightness = true
	fd := &fakeDriver{connected: true, brightness: 0}
	app := NewKioskApp(opts, fd)

	app.SetBrightness(4)
	if fd.brightness != 0 || app.fromHWBrightness(fd.brightness) != 4 {
		t.Fatalf("expected HW 0 for logical 4, got HW %d", fd.brightness)
	}
	app.SetBrightness(0)
	if fd.brightness != 4 || app.fromHWBrightness(fd.brightness) != 0 {
		t.Fatalf("expected HW 4 for logical 0, got HW %d", fd.brightness)
	}
}

func TestIdleDimAndUnblankRestore(t *testing.T) {
	opts := config.Defaults()
	opts.Brightness = 1
	opts.IdleDimBrightness = 4
	opts.InvertBrightness = false
	fd := &fakeDriver{connected: true, brightness: 4}
	app := NewKioskApp(opts, fd)
	app.dimmed = true

	app.RecordActivity()
	if app.dimmed || fd.brightness != 1 {
		t.Fatalf("expected dimmed=false brightness=1, got dimmed=%v brightness=%d", app.dimmed, fd.brightness)
	}

	app.dimmed = true
	fd.brightness = 4
	app.SetBlank(true)
	if !fd.blanked {
		t.Fatal("expected blanked=true")
	}
	app.SetBlank(false)
	if fd.blanked || app.dimmed || fd.brightness != 1 {
		t.Fatalf("expected awake with brightness=1, got blanked=%v dimmed=%v brightness=%d", fd.blanked, app.dimmed, fd.brightness)
	}
}
