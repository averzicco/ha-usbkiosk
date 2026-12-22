package driver

import (
	"bytes"
	"testing"
)

func TestDiffEncodeIdenticalFrames(t *testing.T) {
	w, h := 16, 4
	prev := make([]byte, w*h*2)
	curr := make([]byte, w*h*2)
	out := make([]byte, 4096)
	if n := DiffEncode(prev, curr, w, h, true, out); n != 0 {
		t.Fatalf("expected 0 bytes, got %d", n)
	}
}

func TestDiffEncodeSolidSpanUsesRLE(t *testing.T) {
	w, h := 16, 4
	prev := make([]byte, w*h*2)
	curr := make([]byte, w*h*2)
	out := make([]byte, 4096)

	for x := 0; x < w; x++ {
		curr[(w+x)*2] = 0x34
		curr[(w+x)*2+1] = 0x12
	}

	n := DiffEncode(prev, curr, w, h, true, out)
	pkt := out[:n]
	if !bytes.Equal(pkt[:2], []byte{0xAF, 0x69}) {
		t.Fatalf("expected RL16 0xAF 0x69, got %x", pkt[:2])
	}
	if int(pkt[5]) != w || int(pkt[6]) != w || !bytes.Equal(pkt[7:9], []byte{0x12, 0x34}) {
		t.Fatalf("unexpected RLE payload: %x", pkt)
	}
	if !bytes.Equal(pkt[n-2:], []byte{0xAF, 0xA0}) {
		t.Fatalf("missing terminator: %x", pkt[n-2:])
	}
	if n2 := DiffEncode(prev, curr, w, h, true, out); n2 != 0 {
		t.Fatalf("expected 0 after sync, got %d", n2)
	}
}

func TestDiffEncodeUniquePixelsUseRawWithSwap(t *testing.T) {
	w, h := 16, 4
	prev := make([]byte, w*h*2)
	curr := make([]byte, w*h*2)
	out := make([]byte, 4096)

	for x := 0; x < w; x++ {
		curr[(2*w+x)*2] = byte(x)
		curr[(2*w+x)*2+1] = byte(0xA0 + x)
	}

	n := DiffEncode(prev, curr, w, h, true, out)
	pkt := out[:n]
	if !bytes.Equal(pkt[:2], []byte{0xAF, 0x68}) {
		t.Fatalf("expected RAW16 0xAF 0x68, got %x", pkt[:2])
	}
	if int(pkt[5]) != w || !bytes.Equal(pkt[6:8], []byte{0xA0, 0x00}) {
		t.Fatalf("unexpected RAW payload: %x", pkt[:10])
	}
	if !bytes.Equal(pkt[n-2:], []byte{0xAF, 0xA0}) {
		t.Fatalf("missing terminator: %x", pkt[n-2:])
	}
}

func TestDiffEncodeChunkedFlush(t *testing.T) {
	w, h := 32, 4
	prev := make([]byte, w*h*2)
	curr := make([]byte, w*h*2)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			curr[(y*w+x)*2] = byte(x + y)
			curr[(y*w+x)*2+1] = 0x55
		}
	}
	out := make([]byte, 100)
	calls := 0
	for {
		n := DiffEncode(prev, curr, w, h, true, out)
		if n == 0 {
			break
		}
		if !bytes.Equal(out[n-2:n], []byte{0xAF, 0xA0}) {
			t.Fatalf("chunk missing terminator")
		}
		calls++
		if calls >= 10 {
			t.Fatalf("too many chunks")
		}
	}
	if calls < 2 {
		t.Fatalf("expected >= 2 chunks, got %d", calls)
	}
}

func TestDL1x5ProtocolHelpers(t *testing.T) {
	// Verify LFSR16 deterministic output (0 steps = 0xFFFF, 1 step = 0xFFFE)
	if got := lfsr16(0); got != 0xFFFF {
		t.Fatalf("lfsr16(0) = 0x%04x, want 0xFFFF", got)
	}
	if got := lfsr16(1); got != 0xFFFE {
		t.Fatalf("lfsr16(1) = 0x%04x, want 0xFFFE", got)
	}

	// Modeset packet starts with unlock (0xFF=0x00) and ends with commit + terminator
	ms := buildModesetPacket(mimoVueHDTimings)
	if !bytes.HasPrefix(ms, []byte{0xAF, 0x20, 0xFF, 0x00}) {
		t.Fatalf("modeset missing unlock prefix: %x", ms[:8])
	}
	if !bytes.HasSuffix(ms, []byte{0xAF, 0x20, 0xFF, 0xFF, 0xAF, 0xA0}) {
		t.Fatalf("modeset missing commit/terminator suffix: %x", ms[len(ms)-8:])
	}

	// Blank/unblank packets write reg 0x1F = 0x04 / 0x00
	if !bytes.Contains(buildBlankPacket(true), []byte{0xAF, 0x20, 0x1F, 0x04}) {
		t.Fatal("blank(true) missing 0x1F=0x04")
	}
	if !bytes.Contains(buildBlankPacket(false), []byte{0xAF, 0x20, 0x1F, 0x00}) {
		t.Fatal("blank(false) missing 0x1F=0x00")
	}

	// Parse a valid 128-byte EDID for 1280x800 @ 71090 kHz
	edid := make([]byte, 128)
	copy(edid[0:8], []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00})
	// pclk = 7109 (71090 kHz) LE at 54..55
	edid[54] = byte(7109 & 0xFF)
	edid[55] = byte(7109 >> 8)
	// hact=1280 (0x500), hblank=160 (0x0A0)
	edid[56] = 0x00
	edid[57] = 0xA0
	edid[58] = 0x50
	// vact=800 (0x320), vblank=23 (0x017)
	edid[59] = 0x20
	edid[60] = 0x17
	edid[61] = 0x30
	// hso=20, hsw=30, vso=3, vsw=5
	edid[62] = 20
	edid[63] = 30
	edid[64] = (3 << 4) | 5
	edid[65] = 0

	parsed := parseEDIDDTD(edid)
	if parsed == nil || *parsed != mimoVueHDTimings {
		t.Fatalf("parsed EDID = %+v, want %+v", parsed, mimoVueHDTimings)
	}
	if parseEDIDDTD([]byte("invalid")) != nil {
		t.Fatal("expected nil for invalid EDID")
	}
}

func TestBuildSolidBlackPacket(t *testing.T) {
	pkt := buildSolidBlackPacket(16, 4) // 64 pixels -> single RL16 run
	if len(pkt) != 11 {
		t.Fatalf("expected 11 bytes for 64px black RLE, got %d (%x)", len(pkt), pkt)
	}
	if !bytes.Equal(pkt, []byte{0xAF, 0x69, 0x00, 0x00, 0x00, 64, 64, 0x00, 0x00, 0xAF, 0xA0}) {
		t.Fatalf("unexpected black packet: %x", pkt)
	}

	// Larger frame splits cleanly into 255-pixel runs + terminator
	big := buildSolidBlackPacket(1280, 800)
	if !bytes.HasSuffix(big, []byte{0xAF, 0xA0}) {
		t.Fatal("solid black packet missing terminator")
	}
	if buildSolidBlackPacket(0, 800) != nil {
		t.Fatal("expected nil for zero width")
	}
}

func FuzzParseEDIDDTD(f *testing.F) {
	edid := make([]byte, 128)
	copy(edid[0:8], []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00})
	edid[54] = byte(7109 & 0xFF)
	edid[55] = byte(7109 >> 8)
	edid[56] = 0x00
	edid[57] = 0xA0
	edid[58] = 0x50
	edid[59] = 0x20
	edid[60] = 0x17
	edid[61] = 0x30
	f.Add(edid)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		parseEDIDDTD(data)
	})
}
