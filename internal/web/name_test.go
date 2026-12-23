package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCheckPublicName(t *testing.T) {
	for raw, want := range map[string]string{
		"  Mondo   Zax ": "Mondo Zax", "Zoë": "Zoë", "D'ak_2.0-x": "D'ak_2.0-x",
		"x": "", "": "", strings.Repeat("a", 33): "", "123": "", "Bezgelor": "", "dred admin": "", "<b>hi</b>": "",
		"me@example.org": "", "ab\u202ecd": "", "a\u200bb": "", "a\xffb": "",
	} {
		name, msg := checkPublicName(raw)
		if (msg == "") != (want != "") || (want != "" && name != want) {
			t.Errorf("%q: %q, %q", raw, name, msg)
		}
	}
}

func TestChooseName(t *testing.T) {
	a := newApp(t, nil)
	staff, anon, b := a.browser(), a.browser(), a.browser()
	staff.signInStaff()

	// Whoever arrives without a name is asked for one, and their email is not used.
	resp, body := b.signIn("stub", a.stub, "quiet-1")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="name-form"`) || strings.Contains(body, "quiet@") {
		t.Fatalf("first sign-in: %d\n%s", resp.StatusCode, body)
	}
	uid := itoa(b.viewer().User.ID)
	if resp, _ := b.get("/projects?q=x"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/account/name?return=%2Fprojects%3Fq%3Dx" {
		t.Errorf("another page: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := b.get("/static/dred.css"); resp.StatusCode != http.StatusOK {
		t.Errorf("the style sheet: %d", resp.StatusCode)
	}
	if resp, _ := anon.get("/u/" + uid); resp.StatusCode != http.StatusNotFound {
		t.Errorf("public page without a name: %d", resp.StatusCode)
	}
	if _, body := staff.get("/staff/audit"); !strings.Contains(body, "no name yet") {
		t.Error("the audit log does not mark an account without a name")
	}

	choose := func(name string) (*http.Response, string) {
		return b.post("/account/name", url.Values{"name": {name}, "return": {"/projects"}})
	}
	for _, bad := range []string{"", "kaihanga", "Bezgelor", "quiet@example.org"} {
		if resp, body := choose(bad); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "banner bad") {
			t.Errorf("%q: %d", bad, resp.StatusCode)
		}
	}
	if resp, body := choose(" Mondo  Zax "); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/projects" {
		t.Fatalf("choosing: %d\n%s", resp.StatusCode, body)
	}
	if resp, body := b.get("/projects"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Mondo Zax") {
		t.Errorf("after choosing: %d", resp.StatusCode)
	}
	if resp, body := anon.get("/u/" + uid); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Mondo Zax") {
		t.Errorf("public page: %d", resp.StatusCode)
	}
	if resp, _ := b.get("/account/name"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/account" {
		t.Errorf("asking again: %d", resp.StatusCode)
	}
	// The next sign-in does not ask.
	again := a.browser()
	if _, body := again.signIn("stub", a.stub, "quiet-1"); strings.Contains(body, `id="name-form"`) || !strings.Contains(body, "Mondo Zax") {
		t.Error("asked a second time")
	}
}

func TestFavicon(t *testing.T) {
	a := newApp(t, nil)
	if resp, body := a.browser().get("/favicon.ico"); resp.StatusCode != http.StatusOK || !strings.HasPrefix(body, "\x00\x00\x01\x00") {
		t.Errorf("favicon: %d", resp.StatusCode)
	}
	if resp, _ := a.browser().get("/static/favicon.svg"); resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Errorf("favicon.svg: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestNameAvailability(t *testing.T) {
	a := newApp(t, nil)
	staff, b := a.browser(), a.browser()
	staff.signInStaff()
	_, page := b.signIn("stub", a.stub, "quiet-1")
	if !strings.Contains(page, "/static/name.js") || !strings.Contains(page, `role="status"`) {
		t.Error("missing live name check")
	}
	const path = "/account/name/check"
	for _, who := range []*browser{a.browser(), staff} {
		if resp, _ := who.post(path, url.Values{"name": {"Mondo"}}); resp.StatusCode != http.StatusForbidden {
			t.Errorf("lookup outside name selection: %d", resp.StatusCode)
		}
	}
	if resp, _ := b.post(path, url.Values{"name": {"Mondo"}, "csrf": {"bad"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("invalid CSRF: %d", resp.StatusCode)
	}
	for _, tc := range []struct{ name, problem string }{
		{"  Mondo   Zax ", ""}, {"  KAIHANGA ", "already"}, {"DRED", "reserved"}, {"123", "letter"}, {"a", "32"},
	} {
		resp, body := b.post(path, url.Values{"name": {tc.name}})
		want := http.StatusNoContent
		if tc.problem != "" {
			want = http.StatusUnprocessableEntity
		}
		if resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" ||
			resp.Header.Get("Access-Control-Allow-Origin") != "" || !strings.Contains(body, tc.problem) {
			t.Errorf("%q: %d %q", tc.name, resp.StatusCode, body)
		}
	}
	if b.viewer().User.DisplayName != "" {
		t.Error("checking a name claimed it")
	}
}
