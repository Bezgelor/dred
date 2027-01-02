package web

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dred/internal/config"
)

// "Get the app" is always in the header; its page lists the installers once there are any.
func TestGetApp(t *testing.T) {
	data := t.TempDir()
	a := newApp(t, func(c *config.Config) { c.DataDir = data })
	b := a.browser()
	const link = `href="/get"`
	if _, body := b.get("/"); !strings.Contains(body, link) {
		t.Error("the header does not name the app before there is one")
	}
	if resp, body := b.get("/get"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Not ready yet") || strings.Contains(body, `href="/app/`) {
		t.Errorf("/get with no app: %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Join(data, "app"), 0o750); err != nil {
		t.Fatal(err)
	}
	put := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, "app", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Before the first feed, the newest installers in the folder are offered.
	put("DRED_0.9.0_x64-setup.exe", "old")
	put("DRED_0.10.0_x64-setup.exe", "new")
	put("DRED_0.10.0_amd64.AppImage", "lin")
	put("DRED_0.11.0_notes.txt", "no")
	if err := os.Symlink(filepath.Join(data, "elsewhere"), filepath.Join(data, "app", "DRED_0.12.0_x64-setup.exe")); err != nil {
		t.Fatal(err)
	}
	_, body := b.get("/get")
	for _, want := range []string{`href="/app/DRED_0.10.0_x64-setup.exe"`, `href="/app/DRED_0.10.0_amd64.AppImage"`, "Version 0.10.0, an early version", fmt.Sprintf("%x", sha256.Sum256([]byte("new")))} {
		if !strings.Contains(body, want) {
			t.Errorf("/get without a feed lacks %s", want)
		}
	}
	for _, no := range []string{"DRED_0.9.0", "DRED_0.11.0", "DRED_0.12.0"} {
		if strings.Contains(body, no) {
			t.Errorf("/get without a feed offers %s", no)
		}
	}
	if resp, _ := b.get("/app/latest.json"); resp.StatusCode != http.StatusNoContent {
		t.Errorf("installers alone made a feed: %d", resp.StatusCode)
	}
	feed := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, "app", "latest.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{`not json`, `{}`, `{"version":"1.0.0","platforms":{"linux-x86_64":{"url":"https://elsewhere.example/x.AppImage"}}}`} {
		feed(bad)
		if _, body := b.get("/get"); strings.Contains(body, `href="/app/`) {
			t.Errorf("a download is offered with the feed %s", bad)
		}
	}
	put("DRED_1.2.0_amd64.AppImage", "lin")
	put("DRED_1.2.0_x64-setup.exe", "win")
	feed(`{"version":"1.2.0","platforms":{"linux-x86_64":{"url":"https://dred.example/app/DRED_1.2.0_amd64.AppImage"},"windows-x86_64":{"url":"https://dred.example/app/DRED_1.2.0_x64-setup.exe"}}}`)
	if _, body := b.get("/projects"); !strings.Contains(body, link) {
		t.Error("the header does not offer the app")
	}
	req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/get", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64)")
	resp, body := b.do(req)
	if strings.Contains(body, "early version") {
		t.Error("1.2.0 is called an early version")
	}
	lin, win := strings.Index(body, `href="/app/DRED_1.2.0_amd64.AppImage"`), strings.Index(body, `href="/app/DRED_1.2.0_x64-setup.exe"`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Version 1.2.0") || lin < 0 || win < lin {
		t.Errorf("/get on Linux: %d, Linux at %d, Windows at %d", resp.StatusCode, lin, win)
	}
	if !strings.Contains(body, "There is no macOS app yet") {
		t.Error("/get does not say there is no macOS app")
	}
	put("DRED_1.2.0_macos_aarch64.dmg", "mac")
	feed(`{"version":"1.2.0","platforms":{"darwin-aarch64":{"url":"https://dred.example/app/DRED_1.2.0_macos_aarch64.dmg"},"windows-x86_64":{"url":"https://dred.example/app/DRED_1.2.0_x64-setup.exe"}}}`)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15")
	_, body = b.do(req)
	mac, win := strings.Index(body, `href="/app/DRED_1.2.0_macos_aarch64.dmg"`), strings.Index(body, `href="/app/DRED_1.2.0_x64-setup.exe"`)
	if mac < 0 || win < mac || !strings.Contains(body, "drag DRED into <b>Applications</b>") || strings.Contains(body, "Open Anyway") || strings.Contains(body, "no macOS app") {
		t.Errorf("/get on a Mac: macOS at %d, Windows at %d", mac, win)
	}
}
