package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestPrivacyNotice(t *testing.T) {
	b := newApp(t, nil).browser()
	for _, page := range []string{"/", "/signin", "/get", "/terms"} {
		resp, body := b.get(page)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `href="/privacy"`) {
			t.Errorf("%s has no public privacy link (HTTP %d)", page, resp.StatusCode)
		}
	}
	resp, body := b.get("/privacy")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("privacy notice returned HTTP %d", resp.StatusCode)
	}
	for _, want := range []string{"Kaihanga", "mailto:help@bezgelor.com", "90 days", "fingerprint", "24 hours", "backups", "numeric GitHub account ID"} {
		if !strings.Contains(body, want) {
			t.Errorf("notice missing %q", want)
		}
	}
}
