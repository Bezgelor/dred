package web

import (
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
	if resp, body := b.get("/get"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Not ready yet") || strings.Contains(body, "Download</a>") {
		t.Errorf("/get with no app: %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Join(data, "app"), 0o750); err != nil {
		t.Fatal(err)
	}
	feed := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, "app", "latest.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{`not json`, `{}`, `{"version":"1.0.0","platforms":{"linux-x86_64":{"url":"https://elsewhere.example/x.AppImage"}}}`} {
		feed(bad)
		if _, body := b.get("/get"); strings.Contains(body, "Download</a>") {
			t.Errorf("a download is offered with the feed %s", bad)
		}
	}
	feed(`{"version":"1.2.0","platforms":{"linux-x86_64":{"url":"https://dred.example/app/DRED_1.2.0_amd64.AppImage"},"windows-x86_64":{"url":"https://dred.example/app/DRED_1.2.0_x64-setup.exe"}}}`)
	if _, body := b.get("/projects"); !strings.Contains(body, link) {
		t.Error("the header does not offer the app")
	}
	req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/get", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64)")
	resp, body := b.do(req)
	lin, win := strings.Index(body, `href="/app/DRED_1.2.0_amd64.AppImage"`), strings.Index(body, `href="/app/DRED_1.2.0_x64-setup.exe"`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Version 1.2.0") || lin < 0 || win < lin {
		t.Errorf("/get on Linux: %d, Linux at %d, Windows at %d", resp.StatusCode, lin, win)
	}
}
