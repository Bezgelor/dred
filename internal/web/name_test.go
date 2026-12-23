package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dred/internal/config"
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

func TestLinkUnfinishedSignup(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.Admins = []string{"local:Kaihanga"} })
	old, local, next := a.browser(), a.browser(), a.browser()
	old.signIn("stub", a.stub, "quiet-1")
	u := addLocal(t, a, "Kaihanga", "a long enough password")
	if resp, _ := old.get("/auth/other/login?link=1"); resp.Header.Get("Location") != "/account/name" {
		t.Fatal("unfinished signup can initiate a link")
	}
	credentials := url.Values{"name": {"Kaihanga"}, "password": {"a long enough password"}}
	local.post("/signin/local", credentials)
	local.enrol("Kaihanga")
	createFieldKit(t, local, "draft")
	local.post("/signout", url.Values{})
	local.signIn("stub", a.stub, "quiet-1")
	if resp, _ := local.post("/signout", url.Values{"switch": {"1"}}); resp.Header.Get("Location") != "/signin?return=/account" {
		t.Fatal("account switch did not lead to sign-in")
	}
	local.post("/signin/local", credentials)
	if resp, _ := local.get("/auth/stub/login?link=1"); resp.Header.Get("Location") != "/signin" {
		t.Fatal("pending two-step session can initiate a link")
	}
	local.post("/signin/2fa", url.Values{"code": {a.code(a.secrets["Kaihanga"])}})
	a.stub.AutoLogin = "quiet-1"
	if resp, _ := local.follow("/auth/stub/login?link=1"); resp.StatusCode != http.StatusOK {
		t.Fatalf("link from local account: %d", resp.StatusCode)
	}
	if old.viewer() != nil {
		t.Fatal("unfinished signup session survived linking")
	}
	if _, body := next.signIn("stub", a.stub, "quiet-1"); !strings.Contains(body, `id="two-step"`) {
		t.Fatal("linked sign-in skipped two-step verification")
	}
	next.post("/signin/2fa", url.Values{"code": {a.code(a.secrets["Kaihanga"])}})
	if v := next.viewer(); v == nil || v.User.ID != u.ID || v.User.DisplayName != "Kaihanga" || !v.Admin || v.Pending {
		t.Fatal("provider did not reach the original account")
	}
	if _, body := next.get("/account"); !strings.Contains(body, "<td>local</td>") || !strings.Contains(body, "<td>stub</td>") {
		t.Fatal("expected both sign-in methods")
	}
	if resp, _ := next.get("/p/bezgelor-field-kit/edit"); resp.StatusCode != http.StatusOK {
		t.Fatal("lost access to draft")
	}
}
