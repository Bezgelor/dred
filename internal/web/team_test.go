package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The box about a project's maker follows the credited author, not the account
// that lists it: one account may list the work of many people.
func TestAuthorBox(t *testing.T) {
	a := newApp(t, nil)
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	for _, p := range []struct{ id, author, state string }{
		{"disco", "Nart & Horn", "listed"}, {"speed", "nart & horn", "listed"}, {"secret-one", "Nart & Horn", "draft"},
		{"other", "Someone Else", "listed"}, {"mine", "", "listed"}, {"mine-too", "", "listed"},
	} {
		if resp, body := staff.post("/projects", url.Values{"id": {p.id}, "name": {"Name " + p.id}, "author": {p.author}, "kind": {"addon"}, "license": {"MIT"}, "state": {p.state}}); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("create %s: %d\n%s", p.id, resp.StatusCode, body)
		}
	}
	box := func(id string) string {
		_, body := anon.get("/p/" + id)
		_, rest, ok := strings.Cut(body, `id="team"`)
		if !ok {
			t.Fatalf("%s has no author box:\n%s", id, body)
		}
		rest, _, _ = strings.Cut(rest, "<aside")
		return rest
	}
	b := box("disco")
	for _, want := range []string{"Nart &amp; Horn", "2 projects here", `href="/projects?author=Nart&#43;%26&#43;Horn"`, `href="/p/speed"`} {
		if !strings.Contains(b, want) {
			t.Errorf("credited author: missing %q in\n%s", want, b)
		}
	}
	for _, not := range []string{"/p/disco\"", "secret-one", "/p/other", "/p/mine", "Kaihanga"} {
		if strings.Contains(b, not) {
			t.Errorf("credited author: shows %q", not)
		}
	}
	if b := box("other"); !strings.Contains(b, "1 project here") || strings.Contains(b, "More from") {
		t.Errorf("an author of one project:\n%s", b)
	}
	if b := box("mine"); !strings.Contains(b, "Kaihanga") || !strings.Contains(b, "More from Kaihanga") {
		t.Errorf("no credited author:\n%s", b)
	}
	_, body := anon.get("/projects?author=" + url.QueryEscape("Nart & Horn"))
	if !strings.Contains(body, "By Nart &amp; Horn</h1>") || !strings.Contains(body, "2 found") || strings.Contains(body, "/p/other") {
		t.Errorf("all of an author's projects:\n%s", body)
	}
}
