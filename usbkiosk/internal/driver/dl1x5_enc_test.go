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
