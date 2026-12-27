package addonzip

import (
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
)

// checkWAV accepts integer PCM, including the extensible header used by WildStar
// alerts. Stream the samples and read through EOF for the zip CRC check.
func checkWAV(r io.Reader, size uint64) error {
	bad := errors.New("expected a PCM WAV file with mono or stereo audio")
	var header [12]byte
	le := binary.LittleEndian
	if _, err := io.ReadFull(r, header[:]); err != nil || string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" || uint64(le.Uint32(header[4:]))+8 != size {
		return bad
	}
	var frame uint32
	var data bool
	var chunk [8]byte
	for left := size - 12; left > 0; {
		if left < 8 {
			return bad
		}
		if _, err := io.ReadFull(r, chunk[:]); err != nil {
			return bad
		}
		n := le.Uint32(chunk[4:])
		padded := uint64(n) + uint64(n%2)
		if padded > left-8 {
			return bad
		}
		left -= 8 + padded
		switch string(chunk[:4]) {
		case "fmt ":
			if frame != 0 || n != 16 && n != 18 && n != 40 {
				return bad
			}
			var f [40]byte
			if _, err := io.ReadFull(r, f[:n]); err != nil {
				return bad
			}
			channels, depth := le.Uint16(f[2:]), le.Uint16(f[14:])
			rate := le.Uint32(f[4:])
			if channels < 1 || channels > 2 || depth < 8 || depth > 32 || depth%8 != 0 || rate == 0 || rate > 192000 {
				return bad
			}
			frame = uint32(channels * depth / 8)
			if uint32(le.Uint16(f[12:])) != frame || le.Uint32(f[8:]) != rate*frame {
				return bad
			}
			if n == 40 {
				const pcm = "\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71"
				mask := le.Uint32(f[20:])
				if le.Uint16(f[:]) != 0xfffe || le.Uint16(f[16:]) != 22 || le.Uint16(f[18:]) > depth || string(f[24:]) != pcm || (mask != 0 && bits.OnesCount32(mask) != int(channels)) {
					return bad
				}
			} else if le.Uint16(f[:]) != 1 || le.Uint16(f[16:]) != 0 {
				return bad
			}
			continue
		case "data":
			if data || frame == 0 || n == 0 || n%frame != 0 {
				return bad
			}
			data = true
		case "LIST", "JUNK", "fact", "bext", "cue ", "smpl", "iXML":
			// Ancillary chunks are skipped, never interpreted as samples.
		default:
			return bad
		}
		if _, err := io.CopyN(io.Discard, r, int64(padded)); err != nil {
			return bad
		}
	}
	if !data {
		return bad
	}
	if n, err := r.Read(header[:1]); n != 0 || err != io.EOF {
		return bad
	}
	return nil
}
