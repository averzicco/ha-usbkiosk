package main

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/averzicco/ha-usbkiosk/internal/browser"
	"github.com/averzicco/ha-usbkiosk/internal/config"
	"github.com/averzicco/ha-usbkiosk/internal/driver"
	"github.com/averzicco/ha-usbkiosk/internal/mqtt"
	"github.com/averzicco/ha-usbkiosk/internal/touch"
)

var (
	displayNum = ":99"
	fbDir      = "/tmp/xvfb_usbkiosk"
)

const appVersion = "0.4.2"

func isAllowedURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

type KioskApp struct {
	opts      config.Options
	drv       driver.DisplayDriver
	chrome    *browser.ChromiumController
	mqttBr    *mqtt.Bridge
	httpSrv   *http.Server
	xvfbCmd   *exec.Cmd
	unclutCmd *exec.Cmd

	mu                sync.Mutex
	startTime         time.Time
	lastActivity      time.Time
	desiredBrightness int
	idleDimBrightness int
	invertBrightness  bool
	dimmed            bool
}

func NewKioskApp(opts config.Options, drv driver.DisplayDriver) *KioskApp {
	now := time.Now()
	return &KioskApp{
		opts: opts,
		drv:  drv,
		chrome: browser.NewChromiumController(
			drv.Width(),
			drv.Height(),
			opts.Zoom,
			opts.URL,
			opts.HAToken,
			opts.DarkMode,
			displayNum,
			config.DataDir(),
		),
		startTime:         now,
		lastActivity:      now,
		desiredBrightness: opts.Brightness,
		idleDimBrightness: opts.IdleDimBrightness,
		invertBrightness:  opts.InvertBrightness,
	}
}

func (a *KioskApp) toHWBrightness(logical int) int {
	mx := a.drv.MaxBrightness()
	if logical < 0 {
		logical = 0
	} else if logical > mx {
		logical = mx
	}
	if a.invertBrightness {
		return mx - logical
	}
	return logical
}

func (a *KioskApp) fromHWBrightness(hw int) int {
	mx := a.drv.MaxBrightness()
	if hw < 0 {
		hw = 0
	} else if hw > mx {
		hw = mx
	}
	if a.invertBrightness {
		return mx - hw
	}
	return hw
}

func (a *KioskApp) publishState() {
	if a.mqttBr != nil {
		a.mqttBr.PublishState(
			a.drv.Connected(),
			a.drv.Blanked(),
			a.fromHWBrightness(a.drv.Brightness()),
			a.chrome.URL(),
		)
	}
}

func (a *KioskApp) RecordActivity() {
	a.mu.Lock()
	a.lastActivity = time.Now()
	wasDimmed := a.dimmed
	a.dimmed = false
	target := a.desiredBrightness
	a.mu.Unlock()

	if wasDimmed && a.drv.Connected() && !a.drv.Blanked() {
		a.drv.SetBrightness(a.toHWBrightness(target))
		a.chrome.SetDimOverlay(0)
		a.publishState()
	}
}

func (a *KioskApp) SetBlank(blank bool) bool {
	a.mu.Lock()
	if !blank {
		a.dimmed = false
		a.lastActivity = time.Now()
	}
	target := a.desiredBrightness
	a.mu.Unlock()

	if blank {
		a.chrome.SetDimOverlay(1.0)
	}
	ok := a.drv.SetBlank(blank)
	if ok && !blank {
		a.drv.SetBrightness(a.toHWBrightness(target))
		a.chrome.SetDimOverlay(0)
	}
	a.publishState()
	return ok
}

func (a *KioskApp) SetBrightness(level int) bool {
	mx := a.drv.MaxBrightness()
	if level < 0 {
		level = 0
	} else if level > mx {
		level = mx
	}
	a.mu.Lock()
	a.desiredBrightness = level
	a.dimmed = false
	a.lastActivity = time.Now()
	a.mu.Unlock()

	ok := a.drv.SetBrightness(a.toHWBrightness(level))
	a.chrome.SetDimOverlay(0)
	a.publishState()
	return ok
}

func (a *KioskApp) SetURL(u string) bool {
	u = strings.TrimSpace(u)
	if !isAllowedURL(u) {
		log.Printf("[WARN] usbkiosk: rejected disallowed URL scheme: %q", u)
		return false
	}
	a.RecordActivity()
	if a.drv.Blanked() {
		a.SetBlank(false)
	}
	ok := a.chrome.Navigate(u)
	a.publishState()
	return ok
}

func (a *KioskApp) ReloadPage() bool {
	a.RecordActivity()
	return a.chrome.Reload()
}

func (a *KioskApp) authorizeRequest(r *http.Request) bool {
	tok := strings.TrimSpace(a.opts.APIToken)
	if tok == "" {
		return true
	}
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if !strings.HasPrefix(hdr, prefix) {
		return false
	}
	got := hdr[len(prefix):]
	return subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1
}

func (a *KioskApp) buildHTTPMux() http.Handler {
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	withAuth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !a.authorizeRequest(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
				return
			}
			h(w, r)
		}
	}

	mux.HandleFunc("/api/status", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		a.mu.Lock()
		idleSec := int(time.Since(a.lastActivity).Seconds())
		dimmed := a.dimmed
		a.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"display":        a.drv.Name(),
			"connected":      a.drv.Connected(),
			"blanked":        a.drv.Blanked(),
			"dimmed":         dimmed,
			"brightness":     a.fromHWBrightness(a.drv.Brightness()),
			"max_brightness": a.drv.MaxBrightness(),
			"url":            a.chrome.URL(),
			"idle_seconds":   idleSec,
			"uptime_seconds": int(time.Since(a.startTime).Seconds()),
		})
	}))

	mux.HandleFunc("/api/brightness", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Level *int `json:"level"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		lvl := a.desiredBrightness
		if body.Level != nil {
			lvl = *body.Level
		}
		ok := a.SetBrightness(lvl)
		code := http.StatusOK
		if !ok {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, map[string]any{"ok": ok, "brightness": a.fromHWBrightness(a.drv.Brightness())})
	}))

	mux.HandleFunc("/api/blank", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Blank *bool `json:"blank"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		blank := true
		if body.Blank != nil {
			blank = *body.Blank
		}
		ok := a.SetBlank(blank)
		code := http.StatusOK
		if !ok {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, map[string]any{"ok": ok, "blanked": a.drv.Blanked()})
	}))

	mux.HandleFunc("/api/url", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		u := strings.TrimSpace(body.URL)
		if !isAllowedURL(u) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "only http:// and https:// URLs are allowed"})
			return
		}
		ok := a.SetURL(u)
		code := http.StatusOK
		if !ok {
			code = http.StatusInternalServerError
		}
		writeJSON(w, code, map[string]any{"ok": ok, "url": a.chrome.URL()})
	}))

	mux.HandleFunc("/api/reload", withAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ok := a.ReloadPage()
		code := http.StatusOK
		if !ok {
			code = http.StatusInternalServerError
		}
		writeJSON(w, code, map[string]any{"ok": ok})
	}))

	return mux
}

func (a *KioskApp) startHTTP() {
	addr := fmt.Sprintf("0.0.0.0:%d", a.opts.APIPort)
	a.httpSrv = &http.Server{Addr: addr, Handler: a.buildHTTPMux()}
	go func() {
		log.Printf("[INFO] usbkiosk: REST API listening on %s", addr)
		if err := a.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("[ERROR] usbkiosk: HTTP server error: %v", err)
		}
	}()
}

func (a *KioskApp) startXvfb() (*os.File, []byte, int, bool, error) {
	if err := os.MkdirAll(fbDir, 0o755); err != nil {
		return nil, nil, 0, false, err
	}
	fbFile := filepath.Join(fbDir, "Xvfb_screen0")
	_ = os.Remove(fbFile)

	cmd := exec.Command(
		"Xvfb", displayNum,
		"-screen", "0", fmt.Sprintf("%dx%dx16", a.drv.Width(), a.drv.Height()),
		"-fbdir", fbDir, "-ac", "-nolisten", "tcp",
	)
	if err := cmd.Start(); err != nil {
		return nil, nil, 0, false, err
	}
	a.xvfbCmd = cmd

	expectedFB := a.drv.Width() * a.drv.Height() * 2
	for i := 0; i < 50; i++ {
		if st, err := os.Stat(fbFile); err == nil && int(st.Size()) >= expectedFB {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	f, err := os.Open(fbFile)
	if err != nil {
		return nil, nil, 0, false, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, 0, false, err
	}
	fbSize := int(st.Size())
	if fbSize < expectedFB {
		f.Close()
		return nil, nil, 0, false, fmt.Errorf("xvfb framebuffer too small (%d < %d)", fbSize, expectedFB)
	}
	mm, err := syscall.Mmap(int(f.Fd()), 0, fbSize, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, nil, 0, false, err
	}
	hdrSize := int(binary.BigEndian.Uint32(mm[0:4]))
	byteOrder := binary.BigEndian.Uint32(mm[28:32])
	nColors := int(binary.BigEndian.Uint32(mm[76:80]))
	pixelOffset := hdrSize + nColors*12
	if fbSize-pixelOffset != expectedFB {
		pixelOffset = fbSize - expectedFB
	}
	swapBytes := byteOrder == 0
	log.Printf("[INFO] usbkiosk: Xvfb ready (%dx%dx16, swap_bytes=%v)", a.drv.Width(), a.drv.Height(), swapBytes)
	return f, mm, pixelOffset, swapBytes, nil
}

func (a *KioskApp) checkIdle(now time.Time) {
	idleDim := time.Duration(a.opts.IdleDimSeconds) * time.Second
	idleBlank := time.Duration(a.opts.IdleBlankSeconds) * time.Second

	a.mu.Lock()
	idleElapsed := now.Sub(a.lastActivity)
	isDimmed := a.dimmed
	dimLvl := a.idleDimBrightness
	a.mu.Unlock()

	if idleDim > 0 && !a.drv.Blanked() && !isDimmed &&
		idleElapsed >= idleDim && (idleBlank <= 0 || idleElapsed < idleBlank) {
		log.Printf("[INFO] usbkiosk: idle for %v -> dimming brightness to %d (overlay %.0f%%)", idleDim, dimLvl, a.opts.IdleDimOpacity*100)
		a.mu.Lock()
		a.dimmed = true
		a.mu.Unlock()
		a.drv.SetBrightness(a.toHWBrightness(dimLvl))
		a.chrome.SetDimOverlay(a.opts.IdleDimOpacity)
		a.publishState()
	}

	if idleBlank > 0 && !a.drv.Blanked() && idleElapsed >= idleBlank {
		log.Printf("[INFO] usbkiosk: idle for %v -> blanking display", idleBlank)
		a.SetBlank(true)
	}
}

func (a *KioskApp) Run(ctx context.Context) int {
	if a.opts.MQTTEnabled {
		a.mqttBr = mqtt.NewBridge(
			mqtt.Config{
				Host:            a.opts.MQTTHost,
				Port:            a.opts.MQTTPort,
				Username:        a.opts.MQTTUsername,
				Password:        a.opts.MQTTPassword,
				DiscoveryPrefix: a.opts.MQTTPrefix,
				DeviceName:      a.opts.DeviceName,
				ModelName:       a.drv.Name(),
				MaxBrightness:   a.drv.MaxBrightness(),
				Version:         appVersion,
			},
			mqtt.Callbacks{
				OnSetScreen:     func(on bool) { a.SetBlank(!on) },
				OnSetBrightness: func(lvl int) { a.SetBrightness(lvl) },
				OnSetURL:        func(u string) { a.SetURL(u) },
				OnReload:        func() { a.ReloadPage() },
			},
		)
		a.mqttBr.Start()
	}

	a.startHTTP()

	fbFile, fbMM, pixelOffset, swapBytes, err := a.startXvfb()
	if err != nil {
		log.Printf("[ERROR] usbkiosk: failed to start Xvfb: %v", err)
		return 1
	}
	defer func() {
		_ = syscall.Munmap(fbMM)
		_ = fbFile.Close()
		if a.xvfbCmd != nil && a.xvfbCmd.Process != nil {
			_ = a.xvfbCmd.Process.Kill()
		}
	}()

	if a.opts.HideCursor {
		if p, err := exec.LookPath("unclutter"); err == nil {
			cmd := exec.Command(p, "-display", displayNum, "-idle", "0", "-root")
			if cmd.Start() == nil {
				a.unclutCmd = cmd
				log.Printf("[INFO] usbkiosk: cursor hiding enabled (unclutter)")
			}
		}
	}

	touchFwd := touch.NewForwarder(
		displayNum,
		a.drv,
		a.RecordActivity,
		func() { a.SetBlank(false) },
	)
	go touchFwd.Run(ctx)

	if err := a.chrome.Start(); err != nil {
		log.Printf("[ERROR] usbkiosk: failed to start Chromium: %v", err)
		return 1
	}

	go func() {
		if strings.TrimSpace(a.opts.HAToken) != "" {
			a.chrome.InjectHAToken(15 * time.Second)
		}
		a.chrome.ApplyColorScheme(10 * time.Second)
	}()

	frameInterval := time.Second / time.Duration(a.opts.FPS)
	var lastReconnect time.Time
	var lastHealth time.Time

	currPixels := fbMM[pixelOffset:]

	for ctx.Err() == nil {
		t0 := time.Now()

		if !a.drv.Connected() {
			if time.Since(lastReconnect) >= 2*time.Second {
				lastReconnect = t0
				if a.drv.Open() {
					a.mu.Lock()
					a.dimmed = false
					a.lastActivity = time.Now()
					target := a.desiredBrightness
					a.mu.Unlock()
					a.drv.SetBrightness(a.toHWBrightness(target))
					a.publishState()
				}
			}
			time.Sleep(250 * time.Millisecond)
			continue
		}

		a.checkIdle(t0)

		if !a.drv.Blanked() {
			if !a.drv.PushFrame(currPixels, swapBytes) {
				a.publishState()
				continue
			}
		}

		if time.Since(lastHealth) >= 10*time.Second {
			lastHealth = t0
			a.chrome.EnsureAlive()
			a.chrome.CheckAuthRedirect()
			a.publishState()
		}

		if dt := time.Since(t0); dt < frameInterval {
			time.Sleep(frameInterval - dt)
		}
	}

	if a.httpSrv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.httpSrv.Shutdown(shutCtx)
		cancel()
	}
	if a.mqttBr != nil {
		a.mqttBr.Stop()
	}
	a.chrome.Stop()
	if a.unclutCmd != nil && a.unclutCmd.Process != nil {
		_ = a.unclutCmd.Process.Kill()
	}
	a.drv.Close()
	log.Printf("[INFO] usbkiosk: stopped cleanly")
	return 0
}

func main() {
	opts := config.Load(config.OptionsPath())
	vid := config.ParseHexUint16(opts.USBVID, 0x17E9)
	pid := config.ParseHexUint16(opts.USBPID, 0)

	drv, err := driver.Create(opts.DisplayDriver, vid, pid)
	if err != nil {
		log.Fatalf("[FATAL] %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	app := NewKioskApp(opts, drv)
	os.Exit(app.Run(ctx))
}
