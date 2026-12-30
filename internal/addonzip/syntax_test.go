package addonzip

import (
	"errors"
	"strings"
	"testing"
)

func TestCompilerInput(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, source := range []string{"\x1bLua", "#\n\x1bLua", "abc\x00", "\xef\xbb\xbf\x1bLua", strings.Repeat("x", maxScanFile+1)} {
		if _, err := CheckLua(t.Context(), makeZip(t, entry{name: "A/bad.lua", body: source})); err == nil || errors.Is(err, ErrChecker) {
			t.Errorf("expected source rejection before invoking compiler, got %v", err)
		}
	}
	if err := parseLua(t.Context(), []byte("return true")); !errors.Is(err, ErrChecker) {
		t.Errorf("missing compiler should fail closed, got %v", err)
	}
}
