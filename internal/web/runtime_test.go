package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dred/internal/config"
)

func TestRuntimeFeed(t *testing.T) {
	dir := t.TempDir()
	b := newApp(t, func(c *config.Config) { c.DataDir = dir }).browser()
	const base = "/runtimes/bezgelor/"
	const target = "linux-x86_64"
	digest := strings.Repeat("a", 64)
	root := filepath.Join(dir, "runtimes", "bezgelor", target)
	if err := os.MkdirAll(filepath.Join(root, "offers", "1.0.0"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("offers/1.0.0", filepath.Join(root, "active")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"active/manifest.json", "active/manifest.sig", digest, "key.pem"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("example"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "key.pem"), filepath.Join(root, strings.Repeat("b", 64))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path  string
		code  int
		cache string
	}{
		{target + "/manifest.json", 200, "no-store"}, {target + "/manifest.sig", 200, "no-store"},
		{target + "/" + digest, 200, "immutable"}, {target + "/key.pem", 404, ""}, {target + "/" + strings.Repeat("b", 64), 404, ""},
		{"windows-x86_64/manifest.json", 404, ""}, {"unknown/manifest.json", 404, ""},
	} {
		resp, body := b.get(base + tc.path)
		if resp.StatusCode != tc.code || !strings.Contains(resp.Header.Get("Cache-Control"), tc.cache) || (body == "example") != (tc.code == 200) {
			t.Errorf("GET %s: %d, cache %q", tc.path, resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}
}

func TestLauncherAssets(t *testing.T) {
	dir := t.TempDir()
	b := newApp(t, func(c *config.Config) { c.DataDir = dir }).browser()
	root := filepath.Join(dir, "runtimes", "launcher")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("1", 64)
	alias := strings.Repeat("2", 64)
	if err := os.WriteFile(filepath.Join(root, digest), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(digest, filepath.Join(root, alias)); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{digest: 200, alias: 404, "source.tgz": 404, "manifest.json": 404, strings.Repeat("a", 64): 404} {
		resp, body := b.get("/runtimes/launcher/" + name)
		if resp.StatusCode != want || (body == "fixture") != (want == 200) {
			t.Errorf("%q: %d", name, resp.StatusCode)
		}
	}
}
