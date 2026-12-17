package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPutIsContentAddressed(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		data string
	}{
		{"small", "hello"},
		{"empty", ""},
		{"again", "hello"}, // same content, same file, no error
	}
	for _, tt := range tests {
		sum := sha256.Sum256([]byte(tt.data))
		want := hex.EncodeToString(sum[:])
		got, size, err := s.Put(strings.NewReader(tt.data), ".zip")
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got != want || size != int64(len(tt.data)) {
			t.Fatalf("%s: got %s/%d, want %s/%d", tt.name, got, size, want, len(tt.data))
		}
		f, err := s.Open(got, ".zip")
		if err != nil {
			t.Fatalf("%s: open: %v", tt.name, err)
		}
		b, _ := io.ReadAll(f)
		f.Close()
		if string(b) != tt.data {
			t.Fatalf("%s: read back %q", tt.name, b)
		}
		if _, err := os.Stat(filepath.Join(dir, want[:2], want+".zip")); err != nil {
			t.Fatalf("%s: not at content path: %v", tt.name, err)
		}
	}
	// No temporary files are left behind.
	left, _ := filepath.Glob(filepath.Join(dir, "tmp", "*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestOpenRefusesBadNames(t *testing.T) {
	s, _ := New(t.TempDir())
	tests := []struct{ sum, ext string }{
		{"../../etc/passwd", ".zip"},
		{strings.Repeat("a", 63), ".zip"},
		{strings.Repeat("A", 64), ".zip"},
		{strings.Repeat("a", 64), "/../x"},
		{strings.Repeat("a", 64), "zip"},
	}
	for _, tt := range tests {
		if _, err := s.Open(tt.sum, tt.ext); !errors.Is(err, ErrBadName) {
			t.Errorf("Open(%q, %q) err = %v, want ErrBadName", tt.sum, tt.ext, err)
		}
	}
	if _, err := s.Open(strings.Repeat("a", 64), ".zip"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing blob: err = %v, want not exist", err)
	}
}
