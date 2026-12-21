package touch

import (
	"encoding/binary"
	"testing"
)

var sampleTouchDesc = []byte{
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
	0x09, 0x51, //     Usage (Contact ID)
	0x75, 0x08, //     Report Size (8)
	0x95, 0x01, //     Report Count (1)
	0x81, 0x02, //     Input (Data,Var,Abs)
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

func TestParseHIDTouchDescriptorAndDecode(t *testing.T) {
	layout := ParseHIDTouchDescriptor(sampleTouchDesc)
	if layout == nil {
		t.Fatal("expected non-nil layout")
	}
	if layout.ReportID != 1 || layout.Tip.BitOffset != 0 || layout.X.BitOffset != 16 || layout.Y.BitOffset != 32 {
		t.Fatalf("unexpected layout: %+v", layout)
	}
	if layout.X.LogicalMax != 4095 || layout.Y.LogicalMax != 4095 {
		t.Fatalf("unexpected logical max: %+v", layout)
	}

	pkt := make([]byte, 7)
	pkt[0] = 1
	pkt[1] = 0x01
	binary.LittleEndian.PutUint16(pkt[3:5], 2048)
	binary.LittleEndian.PutUint16(pkt[5:7], 1024)

	tip, x, y, ok := DecodeTouchPacket(layout, pkt)
	if !ok || !tip || x != 2048 || y != 1024 {
		t.Fatalf("unexpected decoded down packet: tip=%v x=%d y=%d ok=%v", tip, x, y, ok)
	}

	pkt[1] = 0x00
	tip, x, y, ok = DecodeTouchPacket(layout, pkt)
	if !ok || tip || x != 2048 || y != 1024 {
		t.Fatalf("unexpected decoded up packet: tip=%v x=%d y=%d ok=%v", tip, x, y, ok)
	}

	pkt[0] = 2
	if _, _, _, ok := DecodeTouchPacket(layout, pkt); ok {
		t.Fatal("expected wrong report ID to be ignored")
	}
}

func TestParseHIDConfigDescriptor(t *testing.T) {
	cfg := []byte{
		9, 0x02, 34, 0, 1, 1, 0, 0x80, 50,
		9, 0x04, 0, 0, 1, 0x03, 0, 0, 0,
		9, 0x21, 0x11, 0x01, 0, 1, 0x22, 0x95, 0x01,
		7, 0x05, 0x83, 0x03, 64, 0, 4,
	}
	rLen, epIn, maxPkt := ParseHIDConfigDescriptor(cfg)
	if rLen != 405 || epIn != 0x83 || maxPkt != 64 {
		t.Fatalf("got (%d, 0x%02x, %d), want (405, 0x83, 64)", rLen, epIn, maxPkt)
	}
}

func TestParseInputDevices(t *testing.T) {
	sample := `I: Bus=0019 Vendor=0001 Product=0001 Version=0100
N: Name="vc4-hdmi-0"
H: Handlers=kbd event0
B: PROP=2

I: Bus=0003 Vendor=266e Product=0110 Version=0111
N: Name="MultimediaLink Inc. SiS HID Touch Controller"
H: Handlers=mouse0 event1
B: PROP=2
`
	cand := ParseInputDevices(sample)
	if cand == nil || cand.Path != "/dev/input/event1" || cand.VID != 0x266E || cand.PID != 0x0110 {
		t.Fatalf("unexpected candidate: %+v", cand)
	}
}

func TestScaleCoord(t *testing.T) {
	if v := scaleCoord(0, 0, 3839, 1280); v != 0 {
		t.Fatalf("got %d, want 0", v)
	}
	if v := scaleCoord(3839, 0, 3839, 1280); v != 1279 {
		t.Fatalf("got %d, want 1279", v)
	}
	if v := scaleCoord(9999, 0, 3839, 1280); v != 1279 {
		t.Fatalf("expected clamped 1279, got %d", v)
	}
	if v := scaleCoord(-10, 0, 3839, 1280); v != 0 {
		t.Fatalf("expected clamped 0, got %d", v)
	}
}

type fakePointerSink struct {
	moves   [][2]int
	buttons []bool
	flushes int
}

func (s *fakePointerSink) Move(x, y int)            { s.moves = append(s.moves, [2]int{x, y}) }
func (s *fakePointerSink) Button(_ int, down bool)  { s.buttons = append(s.buttons, down) }
func (s *fakePointerSink) Flush()                   { s.flushes++ }

func TestTouchStateMachine(t *testing.T) {
	var state touchState
	sink := &fakePointerSink{}
	blanked := true
	wakes := 0
	onWake := func() {
		wakes++
		blanked = false
	}

	// Tap while blanked: wakes display, swallows press and drag until finger lift
	state.apply(blanked, onWake, sink, 100, 200, true, true, true)
	if wakes != 1 || blanked {
		t.Fatalf("expected wake on blanked tap, wakes=%d blanked=%v", wakes, blanked)
	}
	if len(sink.moves) != 0 || len(sink.buttons) != 0 {
		t.Fatalf("expected wake tap to be swallowed, got moves=%v buttons=%v", sink.moves, sink.buttons)
	}

	// Finger still held after wake: still swallowed
	state.apply(blanked, onWake, sink, 110, 210, true, true, true)
	if len(sink.moves) != 0 || len(sink.buttons) != 0 {
		t.Fatalf("expected held finger to remain swallowed, got moves=%v buttons=%v", sink.moves, sink.buttons)
	}

	// Finger lifted: clears swallow state without injecting click
	state.apply(blanked, onWake, sink, 110, 210, true, true, false)
	if len(sink.buttons) != 0 {
		t.Fatalf("expected lift after wake to stay swallowed, got buttons=%v", sink.buttons)
	}

	// Next tap while awake: injects move + press + drag + release
	state.apply(blanked, onWake, sink, 300, 400, true, true, true)
	state.apply(blanked, onWake, sink, 320, 410, true, true, true)
	state.apply(blanked, onWake, sink, 320, 410, true, true, false)
	if len(sink.moves) != 3 || len(sink.buttons) != 2 || !sink.buttons[0] || sink.buttons[1] {
		t.Fatalf("unexpected normal tap sequence: moves=%v buttons=%v", sink.moves, sink.buttons)
	}
}

func FuzzParseHIDTouchDescriptor(f *testing.F) {
	f.Add(sampleTouchDesc)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if layout := ParseHIDTouchDescriptor(data); layout != nil {
			DecodeTouchPacket(layout, data)
		}
	})
}

func FuzzParseHIDConfigDescriptor(f *testing.F) {
	f.Add([]byte{
		9, 0x02, 34, 0, 1, 1, 0, 0x80, 50,
		9, 0x04, 0, 0, 1, 0x03, 0, 0, 0,
		9, 0x21, 0x11, 0x01, 0, 1, 0x22, 0x95, 0x01,
		7, 0x05, 0x83, 0x03, 64, 0, 4,
	})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		ParseHIDConfigDescriptor(data)
	})
}
