package browser

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const DefaultCDPPort = 9222

// PageTarget represents a Chrome DevTools Protocol page target.
type PageTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// FindChromiumBinary locates the system Chromium/Chrome binary.
var FindChromiumBinary = func() (string, error) {
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no Chromium binary found in PATH")
}

// ChromiumController manages Chromium kiosk mode and Chrome DevTools Protocol commands.
type ChromiumController struct {
	mu       sync.Mutex
	width    int
	height   int
	zoom     float64
	url      string
	haToken  string
	darkMode bool
	display  string
	dataDir  string
	cdpPort  int
	cmd      *exec.Cmd

	// Hooks for unit testing
	GetActivePageFn func() (*PageTarget, error)
	CDPSendFn       func(method string, params map[string]any) (map[string]any, error)
}

func NewChromiumController(width, height int, zoom float64, initialURL, haToken string, darkMode bool, display, dataDir string) *ChromiumController {
	c := &ChromiumController{
		width:    width,
		height:   height,
		zoom:     zoom,
		url:      initialURL,
		haToken:  strings.TrimSpace(haToken),
		darkMode: darkMode,
		display:  display,
		dataDir:  dataDir,
		cdpPort:  DefaultCDPPort,
	}
	c.GetActivePageFn = c.defaultGetActivePage
	c.CDPSendFn = c.defaultCDPSend
	return c
}

func (c *ChromiumController) SetCDPPort(port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if port > 0 {
		c.cdpPort = port
	}
}

func (c *ChromiumController) URL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.url
}

func (c *ChromiumController) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.startLocked()
}

func sanitizeLog(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	return strings.ReplaceAll(s, "\n", "")
}

func (c *ChromiumController) startLocked() error {
	profileDir := filepath.Join(c.dataDir, "chrome-profile")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return err
	}
	for _, lockName := range []string{"SingletonLock", "SingletonCookie", "SingletonSocket"} {
		_ = os.Remove(filepath.Join(profileDir, lockName))
	}

	chromeBin, err := FindChromiumBinary()
	if err != nil {
		return err
	}
	args := []string{
		fmt.Sprintf("--user-data-dir=%s", profileDir),
		"--kiosk",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--disable-gpu",
		"--noerrdialogs",
		"--disable-infobars",
		"--disable-session-crashed-bubble",
		"--no-first-run",
		"--autoplay-policy=no-user-gesture-required",
		fmt.Sprintf("--force-device-scale-factor=%.2f", c.zoom),
		fmt.Sprintf("--window-size=%d,%d", c.width, c.height),
		"--window-position=0,0",
		fmt.Sprintf("--remote-debugging-port=%d", c.cdpPort),
	}
	if c.darkMode {
		args = append(args, "--force-dark-mode", "--enable-features=WebUIDarkMode")
	}
	args = append(args, c.url)

	cmd := exec.Command(chromeBin, args...)
	cmd.Env = append(os.Environ(), "DISPLAY="+c.display)
	if err := cmd.Start(); err != nil {
		return err
	}
	c.cmd = cmd
	go func(p *exec.Cmd) { _ = p.Wait() }(cmd)
	log.Printf("[INFO] browser: started Chromium (%s) -> %s", chromeBin, sanitizeLog(c.url))
	return nil
}

func (c *ChromiumController) EnsureAlive() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil && c.cmd.ProcessState != nil {
		log.Printf("[WARN] browser: Chromium exited (%v); restarting", c.cmd.ProcessState)
		if err := c.startLocked(); err != nil {
			log.Printf("[ERROR] browser: restart failed: %v", err)
		}
	}
}

func (c *ChromiumController) defaultGetActivePage() (*PageTarget, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json", c.cdpPort))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var targets []PageTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}
	for i := range targets {
		if targets[i].Type == "page" && targets[i].WebSocketDebuggerURL != "" {
			return &targets[i], nil
		}
	}
	return nil, fmt.Errorf("no active page target")
}

func (c *ChromiumController) defaultCDPSend(method string, params map[string]any) (map[string]any, error) {
	target, err := c.GetActivePageFn()
	if err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, _, err := dialer.Dial(target.WebSocketDebuggerURL, nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	_ = conn.SetWriteDeadline(deadline)
	_ = conn.SetReadDeadline(deadline)

	if params == nil {
		params = map[string]any{}
	}
	req := map[string]any{"id": 1, "method": method, "params": params}
	if err := conn.WriteJSON(req); err != nil {
		return nil, err
	}
	var resp map[string]any
	if err := conn.ReadJSON(&resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func extractCDPStringValue(res map[string]any) string {
	r1, _ := res["result"].(map[string]any)
	r2, _ := r1["result"].(map[string]any)
	s, _ := r2["value"].(string)
	return s
}

// ApplyColorScheme sets Chromium's prefers-color-scheme media emulation via CDP.
func (c *ChromiumController) ApplyColorScheme(wait time.Duration) bool {
	scheme := "light"
	if c.darkMode {
		scheme = "dark"
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if _, err := c.GetActivePageFn(); err == nil {
			if _, err := c.CDPSendFn("Emulation.setEmulatedMedia", map[string]any{
				"features": []map[string]string{
					{"name": "prefers-color-scheme", "value": scheme},
				},
			}); err == nil {
				log.Printf("[INFO] browser: applied prefers-color-scheme: %s", scheme)
				return true
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// InjectHAToken injects a Home Assistant Long-Lived Access Token into localStorage.hassTokens.
func (c *ChromiumController) InjectHAToken(wait time.Duration) bool {
	if c.haToken == "" {
		return false
	}
	parsed, err := url.Parse(c.URL())
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	origin := fmt.Sprintf("%s://%s", parsed.Scheme, parsed.Host)

	deadline := time.Now().Add(wait)
	var target *PageTarget
	for time.Now().Before(deadline) {
		if t, err := c.GetActivePageFn(); err == nil && strings.HasPrefix(t.URL, origin) {
			target = t
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if target == nil {
		log.Printf("[WARN] browser: timed out waiting for page on %s to inject ha_token", origin)
		return false
	}

	existingRes, err := c.CDPSendFn("Runtime.evaluate", map[string]any{
		"expression":    "localStorage.getItem('hassTokens') || ''",
		"returnByValue": true,
	})
	if err == nil {
		existingVal := extractCDPStringValue(existingRes)
		if strings.Contains(existingVal, c.haToken) && !strings.Contains(target.URL, "/auth/") {
			log.Printf("[INFO] browser: ha_token already present in localStorage; skipping reload")
			return true
		}
	}

	tokenObj := map[string]any{
		"hassUrl":       origin,
		"clientId":      origin + "/",
		"expires":       int64(18000000000000),
		"refresh_token": "",
		"access_token":  c.haToken,
		"token_type":    "Bearer",
		"expires_in":    int64(1800000000),
	}
	tokenJSON, _ := json.Marshal(tokenObj)
	encoded := base64.StdEncoding.EncodeToString(tokenJSON)
	js := fmt.Sprintf(`localStorage.setItem("hassTokens", atob("%s")); "ok";`, encoded)

	if _, err := c.CDPSendFn("Runtime.evaluate", map[string]any{
		"expression":    js,
		"returnByValue": true,
	}); err != nil {
		log.Printf("[WARN] browser: failed to inject ha_token: %v", err)
		return false
	}

	log.Printf("[INFO] browser: injected ha_token into localStorage for %s", origin)
	_, _ = c.CDPSendFn("Page.navigate", map[string]any{"url": c.URL()})
	return true
}

// CheckAuthRedirect re-injects ha_token if Home Assistant redirected to /auth/authorize.
func (c *ChromiumController) CheckAuthRedirect() {
	if c.haToken == "" {
		return
	}
	target, err := c.GetActivePageFn()
	if err == nil && strings.Contains(target.URL, "/auth/authorize") {
		log.Printf("[INFO] browser: detected /auth/authorize redirect; re-injecting ha_token")
		c.InjectHAToken(3 * time.Second)
	}
}

func (c *ChromiumController) Navigate(newURL string) bool {
	c.mu.Lock()
	c.url = newURL
	c.mu.Unlock()

	if _, err := c.CDPSendFn("Page.navigate", map[string]any{"url": newURL}); err == nil {
		log.Printf("[INFO] browser: navigated to %s", sanitizeLog(newURL))
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	return c.startLocked() == nil
}

func (c *ChromiumController) Reload() bool {
	if _, err := c.CDPSendFn("Page.reload", map[string]any{"ignoreCache": true}); err == nil {
		log.Printf("[INFO] browser: reloaded page")
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	return c.startLocked() == nil
}

// SetDimOverlay applies a pointer-events:none black CSS overlay inside Chromium
// (opacity 0.0 = fully visible, 1.0 = completely black). This provides smooth,
// deep dimming even on USB panels whose hardware backlight only has coarse steps.
func (c *ChromiumController) SetDimOverlay(opacity float64) bool {
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}
	js := fmt.Sprintf(`(() => {
		let el = document.getElementById('__usbkiosk_dim_overlay');
		if (!el) {
			el = document.createElement('div');
			el.id = '__usbkiosk_dim_overlay';
			el.style.cssText = 'position:fixed;inset:0;background:#000;pointer-events:none;z-index:2147483647;transition:opacity 0.3s ease;';
			(document.documentElement || document.body).appendChild(el);
		}
		el.style.opacity = '%.2f';
		return 'ok';
	})()`, opacity)
	_, err := c.CDPSendFn("Runtime.evaluate", map[string]any{
		"expression":    js,
		"returnByValue": true,
	})
	return err == nil
}

func (c *ChromiumController) stopLocked() {
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func(p *os.Process) {
			_, _ = p.Wait()
			close(done)
		}(c.cmd.Process)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = c.cmd.Process.Kill()
		}
		c.cmd = nil
	}
}

func (c *ChromiumController) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
}
