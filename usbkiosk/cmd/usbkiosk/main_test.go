package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestURLSchemeValidation(t *testing.T) {
	for _, valid := range []string{"http://homeassistant.local:8123", "https://ha.example.com/lovelace/0"} {
		if !isAllowedURL(valid) {
			t.Fatalf("expected %q to be allowed", valid)
		}
	}
	for _, bad := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "chrome://settings", "http://"} {
		if isAllowedURL(bad) {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestRESTAPIBearerAuth(t *testing.T) {
	opts := config.Defaults()
	opts.APIToken = "super-secret-api-token"
	fd := &fakeDriver{connected: true, brightness: 1}
	app := NewKioskApp(opts, fd)
	h := app.buildHTTPMux()

	// Missing token -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Wrong token -> 401
	req2 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req2.Header.Set("Authorization", "Bearer wrong")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", rec2.Code)
	}

	// Valid token -> 200
	req3 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req3.Header.Set("Authorization", "Bearer super-secret-api-token")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d", rec3.Code)
	}

	// Valid token but disallowed URL scheme -> 400
	req4 := httptest.NewRequest(http.MethodPost, "/api/url", strings.NewReader(`{"url":"file:///etc/passwd"}`))
	req4.Header.Set("Authorization", "Bearer super-secret-api-token")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for file:// URL, got %d", rec4.Code)
	}

	// POST /api/brightness & /api/blank with valid token -> 200
	req5 := httptest.NewRequest(http.MethodPost, "/api/brightness", strings.NewReader(`{"level":3}`))
	req5.Header.Set("Authorization", "Bearer super-secret-api-token")
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK || fd.brightness != 3 {
		t.Fatalf("expected 200 & brightness=3, got %d & %d", rec5.Code, fd.brightness)
	}

	req6 := httptest.NewRequest(http.MethodPost, "/api/blank", strings.NewReader(`{"blank":true}`))
	req6.Header.Set("Authorization", "Bearer super-secret-api-token")
	rec6 := httptest.NewRecorder()
	h.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusOK || !fd.blanked {
		t.Fatalf("expected 200 & blanked=true, got %d & %v", rec6.Code, fd.blanked)
	}

	// Wrong HTTP method -> 405
	req7 := httptest.NewRequest(http.MethodGet, "/api/blank", nil)
	req7.Header.Set("Authorization", "Bearer super-secret-api-token")
	rec7 := httptest.NewRecorder()
	h.ServeHTTP(rec7, req7)
	if rec7.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec7.Code)
	}
}

func TestIdleLifecycleDeterministic(t *testing.T) {
	opts := config.Defaults()
	opts.Brightness = 1
	opts.IdleDimSeconds = 60
	opts.IdleDimBrightness = 4
	opts.IdleBlankSeconds = 300
	opts.InvertBrightness = false
	fd := &fakeDriver{connected: true, brightness: 1}
	app := NewKioskApp(opts, fd)

	t0 := app.lastActivity

	// Before idleDim -> unchanged
	app.checkIdle(t0.Add(30 * time.Second))
	if app.dimmed || fd.blanked || fd.brightness != 1 {
		t.Fatalf("unexpected state at 30s: dimmed=%v blanked=%v brightness=%d", app.dimmed, fd.blanked, fd.brightness)
	}

	// At idleDim (60s) -> dims to 4
	app.checkIdle(t0.Add(60 * time.Second))
	if !app.dimmed || fd.blanked || fd.brightness != 4 {
		t.Fatalf("expected dimmed=true brightness=4 at 60s, got dimmed=%v blanked=%v brightness=%d", app.dimmed, fd.blanked, fd.brightness)
	}

	// At idleBlank (300s) -> blanks display
	app.checkIdle(t0.Add(300 * time.Second))
	if !fd.blanked {
		t.Fatal("expected blanked=true at 300s")
	}

	// Wake from blank -> unblanks and restores desired brightness (1)
	app.SetBlank(false)
	if fd.blanked || app.dimmed || fd.brightness != 1 {
		t.Fatalf("expected awake with brightness=1, got blanked=%v dimmed=%v brightness=%d", fd.blanked, app.dimmed, fd.brightness)
	}
}
