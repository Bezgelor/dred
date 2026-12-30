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

func TestRuntimeServiceIsolation(t *testing.T) {
	dir := t.TempDir()
	b := newApp(t, func(c *config.Config) { c.DataDir = dir }).browser()
	for _, service := range []string{"nexus-forever", "bezgelor", "staging"} {
		root := filepath.Join(dir, "runtimes", service, "windows-x86_64", "active")
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "manifest.json"), []byte(service), 0600); err != nil {
			t.Fatal(err)
		}
		resp, body := b.get("/runtimes/" + service + "/windows-x86_64/manifest.json")
		if service == "staging" {
			if resp.StatusCode != 404 {
				t.Error("unexpected staging access")
			}
		} else if resp.StatusCode != 200 || body != service {
			t.Errorf("incorrect feed for %s", service)
		}
	}
}

func TestPublishedPluginRuntime(t *testing.T) {
	dir := t.TempDir()
	b := newApp(t, func(c *config.Config) { c.DataDir = dir }).browser()
	const target = "macos-aarch64"
	root := filepath.Join(dir, "runtimes", "published")
	for _, id := range []string{"third-world", ".private", "NotValid"} {
		active := filepath.Join(root, id, target, "active")
		if err := os.MkdirAll(active, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(active, "manifest.json"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("third-world", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"third-world": 200, ".private": 404, "NotValid": 404, "alias": 404} {
		resp, body := b.get("/runtimes/" + id + "/" + target + "/manifest.json")
		if resp.StatusCode != want || want == 200 && body != id {
			t.Errorf("%s returned %d", id, resp.StatusCode)
		}
	}
}
