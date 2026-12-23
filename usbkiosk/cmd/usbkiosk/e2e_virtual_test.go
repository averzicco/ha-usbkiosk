package main

import (
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/averzicco/ha-usbkiosk/internal/browser"
	"github.com/averzicco/ha-usbkiosk/internal/config"
	"github.com/averzicco/ha-usbkiosk/internal/driver"
	"github.com/averzicco/ha-usbkiosk/internal/touch"
)

// virtualDL1x5Display emulates a DisplayLink DL-1x5 display in memory.
// On every PushFrame it runs the real driver.DiffEncode() chunker and decodes
// every RAW16 (0xAF 0x68) and RL16 (0xAF 0x69) command back into an RGB565
// framebuffer so E2E tests can inspect the exact pixels that would hit USB.
type virtualDL1x5Display struct {
	mu         sync.Mutex
	width      int
	height     int
	connected  bool
	blanked    bool
	brightness int
	prev       []byte
	decoded    []byte // big-endian RGB565 reconstructed from wire stream
	wireBuf    []byte
	frames     int
	wireBytes  int
}

func newVirtualDL1x5Display(w, h int) *virtualDL1x5Display {
	sz := w * h * 2
	return &virtualDL1x5Display{
		width:      w,
		height:     h,
		connected:  true,
		brightness: 1,
		prev:       make([]byte, sz),
		decoded:    make([]byte, sz),
		wireBuf:    make([]byte, 64*1024),
	}
}

func (v *virtualDL1x5Display) Name() string       { return "Virtual DL-1x5" }
func (v *virtualDL1x5Display) Width() int         { return v.width }
func (v *virtualDL1x5Display) Height() int        { return v.height }
func (v *virtualDL1x5Display) MaxBrightness() int { return 4 }
func (v *virtualDL1x5Display) Open() bool {
	v.mu.Lock()
	v.connected = true
	v.mu.Unlock()
	return true
}
func (v *virtualDL1x5Display) Close()           { v.mu.Lock(); v.connected = false; v.mu.Unlock() }
func (v *virtualDL1x5Display) ForceFullRedraw() { v.mu.Lock(); clear(v.prev); v.mu.Unlock() }
func (v *virtualDL1x5Display) Connected() bool  { v.mu.Lock(); defer v.mu.Unlock(); return v.connected }
func (v *virtualDL1x5Display) Blanked() bool    { v.mu.Lock(); defer v.mu.Unlock(); return v.blanked }
func (v *virtualDL1x5Display) Brightness() int  { v.mu.Lock(); defer v.mu.Unlock(); return v.brightness }
func (v *virtualDL1x5Display) SetBlank(b bool) bool {
	v.mu.Lock()
	v.blanked = b
	v.mu.Unlock()
	return true
}
func (v *virtualDL1x5Display) SetBrightness(l int) bool {
	v.mu.Lock()
	v.brightness = l
	v.mu.Unlock()
	return true
}

func (v *virtualDL1x5Display) decodeDL1x5Stream(pkt []byte) error {
	pos := 0
	for pos+2 <= len(pkt) {
		if pkt[pos] != 0xAF {
			return fmt.Errorf("unexpected opcode prefix 0x%02x at %d", pkt[pos], pos)
		}
		cmd := pkt[pos+1]
		if cmd == 0xA0 {
			if pos+2 != len(pkt) {
				return fmt.Errorf("terminator 0xAFA0 before end of chunk (%d != %d)", pos+2, len(pkt))
			}
			return nil
		}
		if pos+6 > len(pkt) {
			return fmt.Errorf("truncated header at %d", pos)
		}
		addr := int(pkt[pos+2])<<16 | int(pkt[pos+3])<<8 | int(pkt[pos+4])
		count := int(pkt[pos+5])
		pos += 6
		switch cmd {
		case 0x68: // RAW16
			nBytes := count * 2
			if pos+nBytes > len(pkt) || addr+nBytes > len(v.decoded) {
				return fmt.Errorf("RAW16 out of bounds addr=%d count=%d", addr, count)
			}
			copy(v.decoded[addr:addr+nBytes], pkt[pos:pos+nBytes])
			pos += nBytes
		case 0x69: // RL16
			written := 0
			for written < count {
				if pos+3 > len(pkt) {
					return fmt.Errorf("RL16 truncated at %d", pos)
				}
				runLen := int(pkt[pos])
				hi, lo := pkt[pos+1], pkt[pos+2]
				pos += 3
				for i := 0; i < runLen; i++ {
					off := addr + (written+i)*2
					if off+2 > len(v.decoded) {
						return fmt.Errorf("RL16 out of bounds off=%d", off)
					}
					v.decoded[off] = hi
					v.decoded[off+1] = lo
				}
				written += runLen
			}
			if written != count {
				return fmt.Errorf("RL16 count mismatch: wrote %d, want %d", written, count)
			}
		default:
			return fmt.Errorf("unknown DL-1x5 cmd 0x%02x", cmd)
		}
	}
	return fmt.Errorf("missing DL-1x5 terminator 0xAFA0")
}

func (v *virtualDL1x5Display) PushFrame(curr []byte, swapBytes bool) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for {
		n := driver.DiffEncode(v.prev, curr, v.width, v.height, swapBytes, v.wireBuf)
		if n == 0 {
			break
		}
		if err := v.decodeDL1x5Stream(v.wireBuf[:n]); err != nil {
			panic(fmt.Sprintf("virtualDL1x5Display decode failed: %v", err))
		}
		v.wireBytes += n
	}
	v.frames++
	return true
}

func (v *virtualDL1x5Display) pixelRGB(x, y int) (r, g, b uint8) {
	v.mu.Lock()
	defer v.mu.Unlock()
	off := (y*v.width + x) * 2
	px := binary.BigEndian.Uint16(v.decoded[off : off+2])
	r5 := uint8((px >> 11) & 0x1F)
	g6 := uint8((px >> 5) & 0x3F)
	b5 := uint8(px & 0x1F)
	return (r5 << 3) | (r5 >> 2), (g6 << 2) | (g6 >> 4), (b5 << 3) | (b5 >> 2)
}

var e2eTouchDesc = []byte{
	0x05, 0x0D, // Usage Page (Digitizer)
	0x09, 0x04, // Usage (Touch Screen)
	0xA1, 0x01, // Collection (Application)
	0x85, 0x01, //   Report ID (1)
	0x09, 0x22, //   Usage (Finger)
	0xA1, 0x02, //   Collection (Logical)
	0x09, 0x42, //     Usage (Tip Switch)
	0x15, 0x00, //     Logical Min (0)
	0x25, 0x01, //     Logical Max (1)
	0x75, 0x01, //     Report Size (1)
	0x95, 0x01, //     Report Count (1)
	0x81, 0x02, //     Input (Data,Var,Abs)
	0x95, 0x07, //     Report Count (7)
	0x81, 0x03, //     Input (Const,Var,Abs)
	0x05, 0x01, //     Usage Page (Generic Desktop)
	0x26, 0xFF, 0x0F, // Logical Max (4095)
	0x75, 0x10, //     Report Size (16)
	0x09, 0x30, //     Usage (X)
	0x81, 0x02, //     Input (Data,Var,Abs)
	0x09, 0x31, //     Usage (Y)
	0x81, 0x02, //     Input (Data,Var,Abs)
	0xC0,
	0xC0,
}

func makeTouchPacket(tip bool, x, y uint16) []byte {
	pkt := make([]byte, 6)
	pkt[0] = 1 // Report ID 1
	if tip {
		pkt[1] = 1
	}
	binary.LittleEndian.PutUint16(pkt[2:4], x)
	binary.LittleEndian.PutUint16(pkt[4:6], y)
	return pkt
}

func TestE2EVirtualDisplayAndTouch(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	var chromeBin string
	if p, err := exec.LookPath("google-chrome"); err == nil {
		chromeBin = p
	} else if p, err := exec.LookPath("chromium"); err == nil {
		chromeBin = p
	} else {
		t.Skip("Chromium/Chrome not installed")
	}

	origFind := browser.FindChromiumBinary
	browser.FindChromiumBinary = func() (string, error) { return chromeBin, nil }
	defer func() { browser.FindChromiumBinary = origFind }()

	origDisplay := displayNum
	origFBDir := fbDir
	displayNum = ":95"
	fbDir = t.TempDir()
	defer func() {
		displayNum = origDisplay
		fbDir = origFBDir
	}()

	var clicks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/click":
			clicks.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><html><body style="margin:0;overflow:hidden;background:#ff0000">
				<button id="btn" style="appearance:none;-webkit-appearance:none;display:block;width:100vw;height:100vh;padding:0;margin:0;border:0;background:#ff0000;cursor:pointer"
					onclick="this.style.background='#00ff00';document.body.style.background='#00ff00';fetch('/click',{method:'POST'})"></button>
			</body></html>`)
		}
	}))
	defer srv.Close()

	t.Setenv("KIOSK_DATA_DIR", t.TempDir())
	opts := config.Defaults()
	opts.URL = srv.URL + "/"
	opts.DarkMode = false
	opts.MQTTEnabled = false

	vdrv := newVirtualDL1x5Display(1280, 800)
	app := NewKioskApp(opts, vdrv)
	app.chrome.SetCDPPort(9225)

	fbFile, fbMM, pixelOffset, swapBytes, err := app.startXvfb()
	if err != nil {
		t.Fatalf("startXvfb: %v", err)
	}
	defer func() {
		_ = syscall.Munmap(fbMM)
		_ = fbFile.Close()
		if app.xvfbCmd != nil && app.xvfbCmd.Process != nil {
			_ = app.xvfbCmd.Process.Kill()
		}
	}()
	currPixels := fbMM[pixelOffset:]

	if err := app.chrome.Start(); err != nil {
		t.Fatalf("chrome.Start: %v", err)
	}
	defer app.chrome.Stop()

	// 1. Wait until Xvfb -> DiffEncode -> virtualDL1x5Display decodes a red center pixel
	waitColor := func(wantRed bool) (uint8, uint8, uint8, bool) {
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			vdrv.PushFrame(currPixels, swapBytes)
			r, g, b := vdrv.pixelRGB(640, 400)
			if wantRed && r > 200 && g < 100 && b < 100 {
				return r, g, b, true
			}
			if !wantRed && g > 200 && r < 100 && b < 100 {
				return r, g, b, true
			}
			time.Sleep(150 * time.Millisecond)
		}
		r, g, b := vdrv.pixelRGB(640, 400)
		return r, g, b, false
	}

	if r, g, b, ok := waitColor(true); !ok {
		t.Fatalf("expected red decoded DL-1x5 frame, got rgb(%d,%d,%d)", r, g, b)
	}

	// 2. Open real XTest client & parse HID touch descriptor
	xtest := touch.OpenXTest(displayNum)
	if xtest == nil {
		t.Fatal("failed to open XTest client on virtual Xvfb")
	}
	defer xtest.Close()

	layout := touch.ParseHIDTouchDescriptor(e2eTouchDesc)
	if layout == nil {
		t.Fatal("failed to parse synthetic HID touch descriptor")
	}
	var state touch.TouchState
	injectTap := func(x, y uint16) {
		for _, tip := range []bool{true, false} {
			gotTip, rawX, rawY, ok := touch.DecodeTouchPacket(layout, makeTouchPacket(tip, x, y))
			if !ok {
				t.Fatalf("DecodeTouchPacket failed for tip=%v", tip)
			}
			sx := touch.ScaleCoord(rawX, layout.X.LogicalMin, layout.X.LogicalMax, vdrv.Width())
			sy := touch.ScaleCoord(rawY, layout.Y.LogicalMin, layout.Y.LogicalMax, vdrv.Height())
			state.Apply(vdrv.Blanked(), func() { app.SetBlank(false) }, xtest, sx, sy, true, true, gotTip)
			time.Sleep(50 * time.Millisecond)
		}
	}

	// 3. Tap while blanked: wakes display, swallows click (clicks stays 0)
	app.SetBlank(true)
	injectTap(2048, 2048)
	if vdrv.Blanked() {
		t.Fatal("expected first tap to wake blanked display")
	}
	time.Sleep(300 * time.Millisecond)
	if got := clicks.Load(); got != 0 {
		t.Fatalf("wake tap leaked click to page: clicks=%d, want 0", got)
	}

	// 4. Tap while awake: clicks button (clicks == 1) and turns decoded DL-1x5 frame green
	injectTap(2048, 2048)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && clicks.Load() < 1 {
		time.Sleep(50 * time.Millisecond)
	}
	if got := clicks.Load(); got != 1 {
		t.Fatalf("expected awake tap to click button once, got clicks=%d", got)
	}
	if r, g, b, ok := waitColor(false); !ok {
		t.Fatalf("expected green decoded DL-1x5 frame after click, got rgb(%d,%d,%d)", r, g, b)
	}
}
