package web

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dred/internal/catalog"
	"dred/internal/config"
)

func TestReleaseNotes(t *testing.T) {
	data := t.TempDir()
	a := newApp(t, func(c *config.Config) { c.DataDir = data })
	b := a.browser()
	for _, path := range []string{"/", "/projects", "/get", "/release-notes"} {
		r, body := b.get(path)
		_, footer, ok := strings.Cut(body, "<footer>")
		if r.StatusCode != http.StatusOK || !ok || !strings.Contains(footer, `href="/release-notes"`) || !strings.Contains(footer, "Website "+websiteVersion()) {
			t.Errorf("%s lacks the website version or release notes link", path)
		}
	}
	for _, path := range []string{"/release-notes", "/release-notes?product=website"} {
		_, body := b.get(path)
		if !strings.Contains(body, `data-copy-link="/release-notes#website-0.2.4"`) || !strings.Contains(body, `src="/static/copy-link.js`) || strings.Count(body, "data-copy-link=") != strings.Count(body, `<article id="`) {
			t.Errorf("missing release links on %s", path)
		}
	}
	dir := filepath.Join(data, "app")
	if err := os.MkdirAll(dir, 0750); err != nil {
		t.Fatal(err)
	}
	put := func(file, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, empty := b.get("/release-notes?product=desktop")
	if !strings.Contains(empty, "There are no releases") || strings.Contains(empty, `href="#full-history"`) {
		t.Error("empty desktop history should not show page controls")
	}
	put("DRED_0.1.1_x64-setup.exe", "old")
	_, body := b.get("/release-notes")
	if !strings.Contains(body, "Desktop 0.1.1") || strings.Contains(body, "Desktop 0.1.2") {
		t.Error("show only available desktop releases")
	}
	put("DRED_0.1.2_windows_x64-setup.exe", "win")
	put("DRED_0.1.2_linux_amd64.AppImage", "lin")
	if _, body := b.get("/get"); strings.Contains(body, "DRED_0.1.2") {
		t.Error("staged installers became available before publishing the manifest")
	}
	put("downloads.json", `{"version":"0.1.2","platforms":{"windows-x86_64":{"url":"/app/DRED_0.1.2_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.1.2_linux_amd64.AppImage"}}}`)
	if resp, _ := b.get("/app/latest.json"); resp.StatusCode != http.StatusNoContent {
		t.Error("legacy updater must not offer a build signed by a new key")
	}
	for path, wants := range map[string][]string{
		"/release-notes": {
			"Website 0.2.0", "DRED Plugins in Browse", "Website 0.1.2", "Custom sounds for addons", "Website 0.1.1", "Archive an addon", "Website 0.1.0",
			"Desktop 0.1.2", "Desktop 0.1.1", "Desktop 0.1.0", `href="/get"`, `id="website-0.1.0"`, `id="desktop-0.1.2"`,
		},
		"/get": {"DRED_0.1.2_linux_amd64.AppImage", "DRED_0.1.2_windows_x64-setup.exe", `href="/release-notes#desktop-0.1.2"`, "0.1.1"},
	} {
		_, body := b.get(path)
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
	}

	_, desktop := b.get("/release-notes?product=desktop")
	if strings.Contains(desktop, `href="#full-history"`) || strings.Contains(desktop, `href="#page-`) {
		t.Error("one page should not show page controls")
	}
	_, after, found := strings.Cut(desktop, `<article id="desktop-0.1.2">`)
	entry, _, closed := strings.Cut(after, "</article>")
	if !found || !closed || !strings.Contains(entry, `<time datetime="2026-12-26">2026-12-26</time>`) ||
		!strings.Contains(entry, `data-copy-link="/release-notes#desktop-0.1.2"`) {
		t.Error("desktop 0.1.2 needs its original date and direct link on filtered pages")
	}

	for _, tc := range []struct{ filter, want, absent string }{
		{"website", "website-0.1.0", "desktop-0.1.2"},
		{"desktop", "desktop-0.1.2", "website-0.1.0"},
	} {
		_, body := b.get("/release-notes?product=" + tc.filter)
		if !strings.Contains(body, `id="`+tc.want+`"`) || strings.Contains(body, `id="`+tc.absent+`"`) {
			t.Errorf("wrong notes for %s", tc.filter)
		}
	}
	if _, body := b.get("/release-notes"); strings.Contains(body, "Desktop 0.2.0") {
		t.Error("plugin release visible before its installers")
	}
	put("DRED_0.2.0_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.0","platforms":{"linux-x86_64":{"url":"/app/DRED_0.2.0_linux_amd64.AppImage"}}}`)
	if _, body := b.get("/release-notes"); !strings.Contains(body, "Desktop 0.2.0") || !strings.Contains(body, "Open Developer") {
		t.Error("missing Local Server notes")
	}
	put("DRED_0.2.2_windows_x64-setup.exe", "windows")
	put("DRED_0.2.2_linux_amd64.AppImage", "linux")
	if _, body := b.get("/release-notes"); strings.Contains(body, "Desktop 0.2.2") {
		t.Error("staged files exposed the new notes before the offer changed")
	}
	put("downloads.json", `{"version":"0.2.2","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.2_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.2_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	for _, want := range []string{`id="desktop-0.2.2"`, "Desktop 0.2.2", "resumes", "Export log", "Desktop 0.2.1"} {
		if !strings.Contains(body, want) {
			t.Errorf("published desktop notes missing %q", want)
		}
	}
	if strings.Contains(body, "Desktop 0.2.3") {
		t.Error("NexusForever notes appeared before the desktop update")
	}
	put("DRED_0.2.3_windows_x64-setup.exe", "windows")
	put("DRED_0.2.3_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.3","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.3_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.3_linux_amd64.AppImage"}}}`)
	if _, body = b.get("/release-notes"); !strings.Contains(body, "Desktop 0.2.3") || !strings.Contains(body, "NexusForever") {
		t.Error("missing NexusForever notes")
	}
	if !strings.Contains(body, `id="website-0.2.9"`) || !strings.Contains(body, "dred-tbl") {
		t.Error("missing Client Data submission notes")
	}
	if strings.Contains(body, `id="desktop-0.2.4"`) {
		t.Error("Client Data desktop notes appeared before the update")
	}
	put("DRED_0.2.4_windows_x64-setup.exe", "windows")
	put("DRED_0.2.4_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.4","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.4_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.4_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	for _, want := range []string{`id="desktop-0.2.4"`, "Client Data", "My Addons", "server plugins"} {
		if !strings.Contains(body, want) {
			t.Errorf("desktop 0.2.4 notes missing %q", want)
		}
	}
	if strings.Contains(body, `id="desktop-0.2.5"`) {
		t.Error("archive compatibility notes appeared before the update")
	}
	put("DRED_0.2.5_windows_x64-setup.exe", "windows")
	put("DRED_0.2.5_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.5","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.5_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.5_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	if !strings.Contains(body, `id="desktop-0.2.5"`) || !strings.Contains(body, "Expanded Race &amp; Class Choices") {
		t.Error("missing archive compatibility notes")
	}
	if strings.Contains(body, `id="desktop-0.2.6"`) {
		t.Error("game folder notes appeared before the update")
	}
	put("DRED_0.2.6_windows_x64-setup.exe", "windows")
	put("DRED_0.2.6_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.6","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.6_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.6_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	if !strings.Contains(body, `id="desktop-0.2.6"`) || !strings.Contains(body, "game folder") {
		t.Error("missing game folder notes")
	}
	if strings.Contains(body, `id="desktop-0.2.7"`) {
		t.Error("verification notes appeared before the update")
	}
	put("DRED_0.2.7_windows_x64-setup.exe", "windows")
	put("DRED_0.2.7_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.7","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.7_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.7_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	for _, want := range []string{`id="desktop-0.2.7"`, "Verify installation", "Copy diagnostics", "optional addon sync"} {
		if !strings.Contains(body, want) {
			t.Errorf("desktop 0.2.7 notes missing %q", want)
		}
	}

	if strings.Contains(body, `id="desktop-0.2.8"`) {
		t.Error("language pack notes appeared before the update")
	}
	put("DRED_0.2.8_windows_x64-setup.exe", "windows")
	put("DRED_0.2.8_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.8","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.8_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.8_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	for _, want := range []string{`id="desktop-0.2.8"`, "Language packs for WildStar", "English as the base language", "return to English", `id="desktop-0.2.7"`} {
		if !strings.Contains(body, want) {
			t.Errorf("desktop 0.2.8 notes missing %q", want)
		}
	}

	if strings.Contains(body, `id="desktop-0.2.9"`) {
		t.Fatal("Client Data fix announced before the update was available")
	}
	put("DRED_0.2.9_windows_x64-setup.exe", "windows")
	put("DRED_0.2.9_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.9","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.9_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.9_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes?product=desktop")
	for _, want := range []string{`id="desktop-0.2.9"`, "unused blocks", "KCAP header", "Copy diagnostics"} {
		if !strings.Contains(body, want) {
			t.Errorf("desktop 0.2.9 notes missing %q", want)
		}
	}

	if strings.Contains(body, `id="desktop-0.2.10"`) {
		t.Fatal("components announced before the update was available")
	}
	put("DRED_0.2.10_windows_x64-setup.exe", "windows")
	put("DRED_0.2.10_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.10","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.10_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.10_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes")
	if !strings.Contains(body, "Optional components on Windows and Linux") {
		t.Fatal("missing component notes")
	}
	if strings.Contains(body, `id="desktop-0.2.11"`) {
		t.Fatal("progress announced before the update was available")
	}
	put("DRED_0.2.11_windows_x64-setup.exe", "windows")
	put("DRED_0.2.11_linux_amd64.AppImage", "linux")
	put("downloads.json", `{"version":"0.2.11","platforms":{"windows-x86_64":{"url":"/app/DRED_0.2.11_windows_x64-setup.exe"},"linux-x86_64":{"url":"/app/DRED_0.2.11_linux_amd64.AppImage"}}}`)
	_, body = b.get("/release-notes")
	if !strings.Contains(body, "Follow updates in My Addons") {
		t.Fatal("missing progress notes")
	}
	// Same-day releases must stay in publication order across both products.
	for _, anchor := range []string{"website-0.2.25", "website-0.2.24", "website-0.2.23", "desktop-0.2.11", "desktop-0.2.10", "website-0.2.22", "desktop-0.2.9", "website-0.2.21", "desktop-0.2.8", "website-0.2.19", "website-0.2.18", "desktop-0.2.7", "website-0.2.17"} {
		var found bool
		_, body, found = strings.Cut(body, `<article id="`+anchor+`">`)
		if !found {
			t.Fatalf("missing or out of order in combined history: %s", anchor)
		}
	}

	// The fragment stays in the browser. Keep older permalinks in the document
	// and split each filtered list independently, after sorting.
	for _, filter := range []string{"", "website", "desktop"} {
		_, body := b.get("/release-notes?product=" + filter)
		pages := strings.Split(body, `<section class="notes-page" id="page-`)[1:]
		if len(pages) < 2 || !strings.Contains(body, `href="#full-history"`) {
			t.Errorf("%q missing release navigation", filter)
			continue
		}
		for i, page := range pages {
			n := strings.Count(page, `<article id="`)
			if n < 1 || n > 6 || (n != 6 && i < len(pages)-1) {
				t.Errorf("%q page %d has %d notes", filter, i+1, n)
			}
			if !strings.HasPrefix(page, fmt.Sprintf(`%d"`, i+1)) ||
				strings.Contains(page, fmt.Sprintf(`href="#page-%d"`, i)) != (i > 0) ||
				strings.Contains(page, fmt.Sprintf(`href="#page-%d"`, i+2)) != (i+1 < len(pages)) {
				t.Errorf("%q wrong neighbours on page %d", filter, i+1)
			}
		}
	}
}

func TestReleaseHistory(t *testing.T) {
	previous := make(map[string]catalog.Version)
	for i, n := range releaseHistory {
		v, err := catalog.ParseVersion(n.Version)
		if err != nil || (n.Product != "Website" && n.Product != "Desktop") {
			t.Fatalf("invalid release %q %q", n.Product, n.Version)
		}
		if _, err := time.Parse(time.DateOnly, n.Date); err != nil {
			t.Fatal(err)
		}
		if i > 0 && releaseHistory[i-1].Date < n.Date {
			t.Errorf("release dates must be newest first, check %s", n.Anchor())
		}
		if last, ok := previous[n.Product]; ok && last.Compare(v) <= 0 {
			t.Errorf("versions must be newest first, check %s", n.Anchor())
		}
		previous[n.Product] = v
	}
	if len(previous) != 2 {
		t.Error("history must include website and desktop releases")
	}
}
