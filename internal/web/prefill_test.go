package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"dred/internal/config"
)

func TestNewProjectFromGitHub(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/kai/QuestLog":
			w.Write([]byte(`{"name":"QuestLog","description":"A <b>better</b> quest log","language":"Lua","topics":["wildstar","quests","lua"],"has_issues":true,
				"homepage":"https://discord.gg/abc","owner":{"login":"kai"},"license":{"spdx_id":"GPL-3.0"}}`))
		case "/repos/kai/QuestLog/readme":
			w.Write([]byte("# Quest Log\n\n![shot](a.png)\n\nShows **quests** by [distance](x).\n\n- Type `/ql`\n"))
		case "/repos/kai/shades":
			w.Write([]byte(`{"name":"shades","language":"C","owner":{"login":"kai"},"license":{"spdx_id":"NOASSERTION"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	a := newApp(t, func(c *config.Config) { c.GitHub.API = gh.URL })
	staff := a.browser()
	staff.signInStaff()
	get := func(repo string) (int, string) {
		resp, body := staff.get("/projects/new?repo=" + url.QueryEscape(repo))
		return resp.StatusCode, body
	}
	code, body := get("https://github.com/kai/QuestLog")
	for _, want := range []string{`id="prefilled"`, `name="name" value="QuestLog"`, `name="id" value="questlog"`, `name="author" value="kai"`, `value="A &lt;b&gt;better&lt;/b&gt; quest log"`,
		`name="license" value="GPL-3.0-only"`, `name="categories" value="quests"`, `name="source_url" type="url" value="https://github.com/kai/QuestLog"`,
		`value="https://github.com/kai/QuestLog/issues"`, `value="https://discord.gg/abc"`, "Shows quests by distance.\n\n• Type /ql</textarea>", `value="addon" checked`} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("filled in: %d, missing %q", code, want)
		}
	}
	if _, body := get("https://github.com/kai/shades"); !strings.Contains(body, `value="native" checked`) || !strings.Contains(body, `name="license" value=""`) {
		t.Errorf("a C repository: %s", body)
	}
	for repo, want := range map[string]int{"https://example.org/a/b": http.StatusUnprocessableEntity, "https://github.com/kai/gone": http.StatusBadGateway} {
		if code, body := get(repo); code != want || !strings.Contains(body, `id="prefill-error"`) || !strings.Contains(body, `id="new-project"`) {
			t.Errorf("%s: %d", repo, code)
		}
	}
	// What it was filled in with can be sent as it is.
	if resp, body := staff.post("/projects", url.Values{"name": {"QuestLog"}, "kind": {"addon"}, "license": {"GPL-3.0-only"}, "categories": {"quests, ui"}, "state": {"listed"}}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("create: %d %s", resp.StatusCode, body)
	}
	// A category in use is suggested with its count; the common ones are there too.
	if _, body := staff.get("/projects/new"); !strings.Contains(body, `<i data-n="1">quests</i>`) || !strings.Contains(body, `<i data-n="0">housing</i>`) {
		t.Error("the form does not suggest categories")
	}
	if _, body := staff.get("/p/questlog/edit"); !strings.Contains(body, `<i data-n="1">quests</i>`) || !strings.Contains(body, `name="categories" value="quests, ui"`) {
		t.Error("the edit form does not suggest categories")
	}
}

func TestPlainReadme(t *testing.T) {
	for in, want := range map[string]string{
		"# Kit\nText": "Text",
		"Text\n\n```lua\nprint(1)\n```\n\n\n\nMore":       "Text\n\nMore",
		"<p align=center><img src=x></p>\n<!-- a -->Text": "Text",
		"| a | b |\n|---|---|\nText":                      "Text",
		"[![build](b.svg)](ci) Text\r\n":                  "Text",
		"snake_case_name and 2 * 3 * 4":                   "snake_case_name and 2 * 3 * 4",
	} {
		if got := strings.TrimSpace(plainReadme(in, "kit")); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := cut("one two three", 9); got != "one two…" {
		t.Errorf("cut: %q", got)
	}
}

func TestBrowse(t *testing.T) {
	a := newApp(t, nil)
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	createFieldKit(t, staff, "listed")
	if resp, body := staff.upload("bezgelor-field-kit", fieldKitZip(t, "1.1.14", ""), nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", resp.StatusCode, body)
	}
	for _, n := range []string{"Zeta Bars", "Alpha Map"} {
		staff.post("/projects", url.Values{"name": {n}, "kind": {"addon"}, "license": {"MIT"}, "categories": {"map"}, "author": {"Zed " + n}, "state": {"listed"}})
	}
	_, body := anon.get("/projects?sort=name")
	a1, z := strings.Index(body, ">Alpha Map</a>"), strings.Index(body, ">Zeta Bars</a>")
	if a1 < 0 || z < a1 {
		t.Errorf("not by name: %d %d", a1, z)
	}
	for _, want := range []string{"3 found", `<option value="name" selected>Name</option>`, "Total downloads", `href="/projects?category=map&amp;sort=name"><span>map</span><small>2</small>`,
		`href="/p/bezgelor-field-kit/v/1.1.14/download"`, "API 16", `<script src="/static/browse.js" defer></script>`} {
		if !strings.Contains(body, want) {
			t.Errorf("browse: missing %q", want)
		}
	}
	// A filter in force can be taken away alone, and sorting keeps it.
	_, body = anon.get("/projects?category=map&view=cards")
	for _, want := range []string{"2 found", `href="/projects?view=cards" aria-label="Remove the filter map"`, `<input type="hidden" name="category" value="map">`, `class="grid"`} {
		if !strings.Contains(body, want) {
			t.Errorf("filtered: missing %q", want)
		}
	}
	// A search puts the best match first, unless another order is asked for.
	if _, body = anon.get("/projects?q=map"); !strings.Contains(body, `<option value="relevance" selected>Best match</option>`) {
		t.Error("a search is not by best match")
	}
}
