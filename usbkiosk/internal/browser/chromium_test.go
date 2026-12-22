package browser

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestInjectHATokenFreshBoot(t *testing.T) {
	ctrl := NewChromiumController(1280, 800, 1.0, "http://homeassistant.local:8123", "secret-jwt-123", true, ":99", t.TempDir())
	ctrl.GetActivePageFn = func() (*PageTarget, error) {
		return &PageTarget{
			Type: "page",
			URL:  "http://homeassistant.local:8123/auth/authorize?client_id=test",
		}, nil
	}

	var methods []string
	var lastExpr string
	ctrl.CDPSendFn = func(method string, params map[string]any) (map[string]any, error) {
		methods = append(methods, method)
		if expr, ok := params["expression"].(string); ok {
			lastExpr = expr
			if strings.Contains(expr, "getItem") {
				return map[string]any{"result": map[string]any{"result": map[string]any{"value": ""}}}, nil
			}
		}
		return map[string]any{"result": map[string]any{}}, nil
	}

	if !ctrl.InjectHAToken(time.Second) {
		t.Fatal("expected InjectHAToken to succeed")
	}
	want := []string{"Runtime.evaluate", "Runtime.evaluate", "Page.navigate"}
	if strings.Join(methods, ",") != strings.Join(want, ",") {
		t.Fatalf("methods = %v, want %v", methods, want)
	}
	wantTokenB64 := base64.StdEncoding.EncodeToString([]byte(`"secret-jwt-123"`))
	_ = wantTokenB64
	if !strings.Contains(lastExpr, `atob("`) {
		t.Fatalf("expected base64 atob expression: %s", lastExpr)
	}
	start := strings.Index(lastExpr, `atob("`) + len(`atob("`)
	end := strings.Index(lastExpr[start:], `"`)
	decoded, err := base64.StdEncoding.DecodeString(lastExpr[start : start+end])
	if err != nil || !strings.Contains(string(decoded), "secret-jwt-123") {
		t.Fatalf("expected decoded token in setItem expression: %q (err=%v)", string(decoded), err)
	}
}

func TestInjectHATokenSkipsReloadWhenAlreadyAuthenticated(t *testing.T) {
	ctrl := NewChromiumController(1280, 800, 1.0, "http://homeassistant.local:8123", "secret-jwt-123", true, ":99", t.TempDir())
	ctrl.GetActivePageFn = func() (*PageTarget, error) {
		return &PageTarget{
			Type: "page",
			URL:  "http://homeassistant.local:8123/home",
		}, nil
	}

	existing, _ := json.Marshal(map[string]string{"access_token": "secret-jwt-123"})
	var methods []string
	ctrl.CDPSendFn = func(method string, params map[string]any) (map[string]any, error) {
		methods = append(methods, method)
		return map[string]any{"result": map[string]any{"result": map[string]any{"value": string(existing)}}}, nil
	}

	if !ctrl.InjectHAToken(time.Second) {
		t.Fatal("expected InjectHAToken to return true")
	}
	if len(methods) != 1 || methods[0] != "Runtime.evaluate" {
		t.Fatalf("expected only 1 localStorage check, got %v", methods)
	}
}

func TestApplyColorScheme(t *testing.T) {
	for _, tc := range []struct {
		dark bool
		want string
	}{
		{true, "dark"},
		{false, "light"},
	} {
		ctrl := NewChromiumController(1280, 800, 1.0, "http://ha:8123", "", tc.dark, ":99", t.TempDir())
		ctrl.GetActivePageFn = func() (*PageTarget, error) {
			return &PageTarget{Type: "page", URL: "http://ha:8123/home"}, nil
		}
		var gotScheme string
		ctrl.CDPSendFn = func(method string, params map[string]any) (map[string]any, error) {
			if method == "Emulation.setEmulatedMedia" {
				feats := params["features"].([]map[string]string)
				gotScheme = feats[0]["value"]
			}
			return map[string]any{}, nil
		}
		if !ctrl.ApplyColorScheme(time.Second) {
			t.Fatalf("ApplyColorScheme(%v) failed", tc.dark)
		}
		if gotScheme != tc.want {
			t.Fatalf("got scheme %q, want %q", gotScheme, tc.want)
		}
	}
}

func TestSetDimOverlay(t *testing.T) {
	ctrl := NewChromiumController(1280, 800, 1.0, "http://ha:8123", "", true, ":99", t.TempDir())
	var gotExpr string
	ctrl.CDPSendFn = func(method string, params map[string]any) (map[string]any, error) {
		if method != "Runtime.evaluate" {
			t.Fatalf("unexpected method %q", method)
		}
		gotExpr = params["expression"].(string)
		return map[string]any{}, nil
	}
	if !ctrl.SetDimOverlay(1.5) {
		t.Fatal("SetDimOverlay(1.5) failed")
	}
	if !strings.Contains(gotExpr, "__usbkiosk_dim_overlay") || !strings.Contains(gotExpr, "opacity = '1.00'") || !strings.Contains(gotExpr, "pointer-events:none") {
		t.Fatalf("unexpected overlay script: %s", gotExpr)
	}
	if !ctrl.SetDimOverlay(-0.5) || !strings.Contains(gotExpr, "opacity = '0.00'") {
		t.Fatalf("expected clamped opacity 0.00, got: %s", gotExpr)
	}
}

func TestE2EChromiumAuth(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	chromeBin := ""
	if p, err := exec.LookPath("google-chrome"); err == nil {
		chromeBin = p
	} else if p, err := exec.LookPath("chromium-browser"); err == nil {
		chromeBin = p
	} else if p, err := exec.LookPath("chromium"); err == nil {
		chromeBin = p
	} else {
		t.Skip("Chromium/Chrome not installed")
	}

	origFind := FindChromiumBinary
	FindChromiumBinary = func() (string, error) { return chromeBin, nil }
	defer func() { FindChromiumBinary = origFind }()

	xvfb := exec.Command("Xvfb", ":96", "-screen", "0", "1280x800x16", "-ac", "-nolisten", "tcp")
	if err := xvfb.Start(); err != nil {
		t.Fatalf("failed to start Xvfb: %v", err)
	}
	defer func() { _ = xvfb.Process.Kill() }()

	// Wait deterministically for Xvfb Unix socket instead of a fixed sleep
	sockDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, err := os.Stat("/tmp/.X11-unix/X96"); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><html><body><script>
				const t = localStorage.getItem('hassTokens');
				if (t && t.includes('test-llat-token')) { location.replace('/home'); }
				else { location.replace('/auth/authorize?client_id=test'); }
			</script></body></html>`)
		case strings.HasPrefix(r.URL.Path, "/auth/authorize"):
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><html><body><h1>Login Required</h1></body></html>`)
		case r.URL.Path == "/home":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><html><body><div id="state">loading</div>
				<script type="module">
				try { const m = await import('/home-chunk.js'); document.getElementById('state').textContent = m.status; }
				catch (e) { document.getElementById('state').textContent = 'Error while loading the page home'; }
				</script></body></html>`)
		case r.URL.Path == "/home-chunk.js":
			time.Sleep(350 * time.Millisecond)
			w.Header().Set("Content-Type", "application/javascript")
			fmt.Fprint(w, `export const status = 'HOME_OK';`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	waitState := func(c *ChromiumController) string {
		deadline := time.Now().Add(15 * time.Second)
		last := ""
		for time.Now().Before(deadline) {
			res, err := c.CDPSendFn("Runtime.evaluate", map[string]any{
				"expression":    "location.pathname + '|' + (document.getElementById('state')?.textContent || '')",
				"returnByValue": true,
			})
			if err != nil {
				last = "cdp_err:" + err.Error()
			} else {
				v := extractCDPStringValue(res)
				last = v
				if strings.HasSuffix(v, "|HOME_OK") {
					return "HOME_OK"
				}
				if strings.HasPrefix(v, "/auth/authorize") {
					c.CheckAuthRedirect()
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
		return last
	}

	// 1. Fresh boot
	c1 := NewChromiumController(1280, 800, 1.0, srv.URL+"/", "test-llat-token", true, ":96", dataDir)
	if err := c1.Start(); err != nil {
		t.Fatalf("c1.Start: %v", err)
	}
	if !c1.InjectHAToken(25 * time.Second) {
		c1.Stop()
		t.Fatal("c1.InjectHAToken failed")
	}
	if got := waitState(c1); got != "HOME_OK" {
		c1.Stop()
		t.Fatalf("fresh boot state = %q, want HOME_OK", got)
	}
	c1.Stop()

	// 2. Restart with persisted profile
	c2 := NewChromiumController(1280, 800, 1.0, srv.URL+"/", "test-llat-token", true, ":96", dataDir)
	if err := c2.Start(); err != nil {
		t.Fatalf("c2.Start: %v", err)
	}
	defer c2.Stop()
	if !c2.InjectHAToken(25 * time.Second) {
		t.Fatal("c2.InjectHAToken failed")
	}
	if got := waitState(c2); got != "HOME_OK" {
		t.Fatalf("restart state = %q, want HOME_OK", got)
	}
}
