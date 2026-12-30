package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestAddonSync(t *testing.T) {
	a := newApp(t, nil)
	b := a.browser()
	const page = "/account/sync"
	if r, _ := b.get(page); r.StatusCode != 303 {
		t.Fatal(r.StatusCode)
	}
	b.signInStaff()
	if r, _ := b.post(page, url.Values{"csrf": {"bad"}, "action": {"pair"}}); r.StatusCode != 403 {
		t.Fatal(r.StatusCode)
	}
	api := func(method, path, key, body string, code int) string {
		t.Helper()
		req, _ := http.NewRequest(method, a.srv.URL+"/api/v1/sync"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		r, data := b.do(req)
		if r.StatusCode != code || r.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: got %d want %d", method, path, r.StatusCode, code)
		}
		return data
	}
	pair := func() string {
		r, pageBody := b.post(page, url.Values{"action": {"pair"}})
		match := regexp.MustCompile(`data-code="([A-Za-z0-9_-]+)"`).FindStringSubmatch(pageBody)
		if r.StatusCode != 200 || len(match) != 2 {
			t.Fatal("missing code")
		}
		raw := api("POST", "/pair", match[1], "", 200)
		api("POST", "/pair", match[1], "", 401)
		var response struct{ Token string }
		if json.Unmarshal([]byte(raw), &response) != nil || len(response.Token) != 43 {
			t.Fatal("bad sync credential")
		}
		return response.Token
	}
	x, y := pair(), pair()
	api("GET", "", "bad", "", 401)
	for _, body := range []string{`{}`, `{"revision":0,"addons":{"../bad":"release"}}`, `{"revision":0,"addons":{"kit":"weird"}}`, `{"revision":0,"addons":{},"path":"no"}`} {
		api("PUT", "", x, body, 400)
	}
	list := `{"revision":0,"addons":{"kit":"beta"}}`
	api("PUT", "", x, list, 200)
	api("PUT", "", y, list, 409)
	if !strings.Contains(api("GET", "", y, "", 200), `"kit":"beta"`) {
		t.Fatal("second device didn't get changes")
	}
	b.post(page, url.Values{"action": {"forget"}})
	api("GET", "", x, "", 401)
	api("PUT", "", y, list, 401)
}
