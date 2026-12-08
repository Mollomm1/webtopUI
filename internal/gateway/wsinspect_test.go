package gateway

import (
	"encoding/binary"
	"testing"
)

// frame builds a masked client frame.
func frame(fin bool, opcode byte, payload []byte) []byte {
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	out := []byte{b0}
	switch n := len(payload); {
	case n < 126:
		out = append(out, 0x80|byte(n))
	case n < 1<<16:
		out = append(out, 0x80|126, byte(n>>8), byte(n))
	default:
		out = append(out, 0x80|127)
		out = binary.BigEndian.AppendUint64(out, uint64(n))
	}
	mask := []byte{0x12, 0x34, 0x56, 0x78}
	out = append(out, mask...)
	for i, c := range payload {
		out = append(out, c^mask[i%4])
	}
	return out
}

func TestIsInputMessage(t *testing.T) {
	for msg, want := range map[string]bool{
		"m,1,2,0,0": true, "m2,1,2": true, "kd,65": true, "ku,65": true, "kr": true, "js,c,0": true,
		"_stats_video,{}": false, "pong": false, "SETTINGS,{}": false, "cr": false, "mx,1": false, "": false,
	} {
		if got := IsInputMessage([]byte(msg)); got != want {
			t.Errorf("IsInputMessage(%q) = %v", msg, got)
		}
	}
}

func TestFrameParser(t *testing.T) {
	var n int
	p := &frameParser{onInput: func() { n++ }}
	var stream []byte
	stream = append(stream, frame(true, 1, []byte("_stats_video,{\"x\":1}"))...)
	stream = append(stream, frame(true, 1, []byte("m,10,20,0,0"))...)
	stream = append(stream, frame(true, 9, []byte("ping"))...) // control frame
	stream = append(stream, frame(true, 2, []byte("m,binary"))...)
	stream = append(stream, frame(true, 1, []byte("kr"))...) // no comma
	stream = append(stream, frame(false, 1, []byte("k"))...) // fragmented "kd,65"
	stream = append(stream, frame(true, 0, []byte("d,65"))...)
	long := append([]byte("_long,"), make([]byte, 70000)...)
	stream = append(stream, frame(true, 1, long)...)
	stream = append(stream, frame(true, 1, []byte("ku,65"))...)
	// Byte by byte, then all at once: same result.
	for _, b := range stream {
		p.feed([]byte{b})
	}
	if n != 3 {
		t.Fatalf("byte-wise: %d input messages, want 3 (m, kr, ku; the fragmented prefix is split)", n)
	}
	n = 0
	p = &frameParser{onInput: func() { n++ }}
	p.feed(stream)
	if n != 3 {
		t.Fatalf("whole: %d input messages, want 3", n)
	}
	// Unmasked frames mean this is not a client stream: stop looking.
	n = 0
	p = &frameParser{onInput: func() { n++ }}
	p.feed([]byte{0x81, 0x01, 'm'})
	p.feed(frame(true, 1, []byte("m,1")))
	if n != 0 || !p.disabled {
		t.Fatal("unmasked stream not disabled")
	}
}
