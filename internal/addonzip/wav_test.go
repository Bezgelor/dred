package addonzip

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestWAV(t *testing.T) {
	sample := func(ext bool) []byte {
		fmtSize := 16
		if ext {
			fmtSize = 40
		}
		b := make([]byte, 20+fmtSize+8+8)
		put := binary.LittleEndian.PutUint32
		copy(b, "RIFF")
		put(b[4:], uint32(len(b)-8))
		copy(b[8:], "WAVEfmt ")
		put(b[16:], uint32(fmtSize))
		b[20], b[22], b[32], b[34] = 1, 2, 4, 16
		put(b[24:], 44100)
		put(b[28:], 176400)
		if ext {
			b[20], b[21], b[36], b[40] = 254, 255, 22, 3
			copy(b[44:], "\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71")
		}
		copy(b[20+fmtSize:], "data")
		put(b[24+fmtSize:], 8)
		return b
	}
	for _, tc := range []struct {
		name   string
		ext    bool
		change func([]byte)
	}{
		{"pcm", false, nil}, {"extensible pcm", true, nil},
		{"riff", false, func(b []byte) { b[0] = 'X' }},
		{"form", false, func(b []byte) { b[8] = 'X' }},
		{"compressed", false, func(b []byte) { b[20] = 85 }},
		{"wrong subtype", true, func(b []byte) { b[44] = 3 }},
		{"oversized chunk", true, func(b []byte) { b[19] = 255 }},
		{"length", false, func(b []byte) { b[4] = 12 }},
		{"empty", false, func(b []byte) { b[40] = 0 }},
		{"misaligned", false, func(b []byte) { b[40] = 7 }},
		{"truncated", false, func(b []byte) { b[40] = 12 }},
		{"missing data", false, func(b []byte) { b[36] = 'x' }},
		{"rate", true, func(b []byte) { b[28] = 1 }},
		{"block size", true, func(b []byte) { b[32] = 2 }},
		{"channels", true, func(b []byte) { b[22] = 0 }},
		{"valid bits", true, func(b []byte) { b[38] = 17 }},
		{"sample size", false, func(b []byte) { b[34] = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := sample(tc.ext)
			if tc.change != nil {
				tc.change(b)
			}
			_, err := Inspect(makeZip(t, entry{name: "BezgelorFieldKit/toc.xml", body: toc}, entry{name: "BezgelorFieldKit/alerts/Cue.WaV", body: string(b)}))
			if (err == nil) != (tc.change == nil) {
				t.Fatalf("Inspect returned %v", err)
			}
		})
	}
}

func TestWAVPaddingAndMetadata(t *testing.T) {
	// A single 8-bit mono sample and an odd-sized metadata chunk, both padded.
	const riff = "RIFF\x32\x00\x00\x00WAVE"
	const format = "fmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x40\x1f\x00\x00\x01\x00\x08\x00"
	const info = "JUNK\x03\x00\x00\x00abc\x00"
	const data = "data\x01\x00\x00\x00\x80\x00"
	const valid = riff + format + info + data
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"padded", valid, true},
		{"truncated", valid[:len(valid)-1], false},
		{"trailing", valid + "x", false},
		{"data before format", riff + data + format + info, false},
		{"duplicate data", "RIFF\x30\x00\x00\x00WAVE" + format + data + data, false},
		{"not audio", "hello", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkWAV(strings.NewReader(tc.body), uint64(len(tc.body))); (err == nil) != tc.ok {
				t.Fatalf("checkWAV returned %v", err)
			}
		})
	}
}
