package web

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"dred/internal/catalog"
	"dred/internal/github"
)

// The new-project form (spec 3.2) helps rather than asks: it suggests the
// categories in use, explains licences, and fills itself in from a GitHub
// repository's own page, which the author then corrects.

// licence is one the form offers. Any SPDX expression is taken.
type licence struct{ ID, About string }

var licences = []licence{
	{"MIT", "Anyone may use, change and share it, if your copyright notice stays."},
	{"Apache-2.0", "Like MIT, with a promise about patents."},
	{"GPL-3.0-only", "Changed versions must be shared under the same licence, with their source."},
	{"GPL-3.0-or-later", "GPL 3, or any later version of it."},
	{"GPL-2.0-only", "The older GPL: changed versions stay open, with their source."},
	{"LGPL-3.0-only", "For libraries: other addons may use it, changes to it stay open."},
	{"AGPL-3.0-only", "GPL 3, and people who run it as a service must share their source too."},
	{"MPL-2.0", "Changes to its files stay open; code beside them need not be."},
	{"BSD-2-Clause", "Much like MIT."},
	{"BSD-3-Clause", "Much like MIT, and your name may not be used to promote copies."},
	{"CC0-1.0", "You give up your rights: anyone may do anything with it."},
	{"Unlicense", "Public domain: anyone may do anything with it."},
}

// commonCategories are offered even before a project uses them, so that the
// first author to need one does not invent another word for it.
var commonCategories = []string{"action-bars", "auction", "automation", "chat", "class", "combat", "controls", "crafting", "economy", "fun", "graphics",
	"group", "guild", "housing", "inventory", "library", "map", "nameplates", "performance", "pvp", "quests", "raid", "roleplay", "tools", "ui", "unit-frames"}

// knownCategories are those in use, most used first, then the common ones nobody uses yet.
func (s *Server) knownCategories(ctx context.Context) []catalog.CategoryCount {
	known, err := s.store.Categories(ctx)
	if err != nil {
		s.log.Error("categories", "err", err) // the form works without suggestions
	}
	for _, c := range commonCategories {
		if !slices.ContainsFunc(known, func(k catalog.CategoryCount) bool { return k.Name == c }) {
			known = append(known, catalog.CategoryCount{Name: c})
		}
	}
	return known
}

type draftLink struct {
	ID, Name   string
	ConnectGit bool
}

// Keep the owner's private list separate from public profiles and staff search.
func (s *Server) ownedDrafts(r *http.Request) ([]draftLink, error) {
	v := viewerFrom(r)
	if v == nil || v.User.ID == 0 {
		return nil, nil
	}
	q := catalog.SearchQuery{OwnerID: v.User.ID, IncludeHidden: true, Sort: catalog.SortName, Limit: 200}
	var links []draftLink
	for {
		projects, total, err := s.store.SearchProjects(r.Context(), q)
		if err != nil {
			return nil, err
		}
		for _, p := range projects {
			if p.State == catalog.StateDraft && ownsProject(p, v.User.ID) {
				links = append(links, draftLink{p.ID, p.Name, v.Publisher && s.canConnectGit(v, p)})
			}
		}
		q.Offset += len(projects)
		if len(projects) == 0 || q.Offset >= total {
			return links, nil
		}
	}
}

// renderNew shows the new-project form.
func (s *Server) renderNew(w http.ResponseWriter, r *http.Request, status int, f projectForm) {
	drafts, err := s.ownedDrafts(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f.Drafts = drafts
	f.Known = s.knownCategories(r.Context())
	f.ConnectGit = s.gitSetupAvailable()
	s.render(w, r, status, "project_new", "New project", f)
}

// newProjectForm is the empty form or, with ?repo=, one filled in from that GitHub repository.
func (s *Server) newProjectForm(w http.ResponseWriter, r *http.Request) {
	f := projectForm{Kind: string(catalog.KindAddon), State: string(catalog.StateListed)}
	f.From = strings.TrimSpace(r.URL.Query().Get("repo"))
	if f.From == "" {
		s.renderNew(w, r, http.StatusOK, f)
		return
	}
	repo, err := github.ParseRepo(f.From)
	if err != nil {
		f.FromError = "Give the address of a GitHub repository, such as https://github.com/owner/name."
		s.renderNew(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	about, err := s.gh.About(r.Context(), repo)
	if err != nil {
		f.FromError = githubMessage(err)
		s.renderNew(w, r, http.StatusBadGateway, f)
		return
	}
	f.fill(repo, about, s.knownCategories(r.Context()))
	s.renderNew(w, r, http.StatusOK, f)
}

// fill takes what a repository says of itself. Its topics become categories
// only where DRED has that category: most topics say what it is written in.
func (f *projectForm) fill(repo github.Repo, a github.About, known []catalog.CategoryCount) {
	f.Filled = repo.String()
	f.Name, f.ID = a.Name, catalog.Slugify(a.Name)
	f.Author = a.Owner.Login
	f.Summary = cut(strings.TrimSpace(a.Description), 200)
	f.Description = cut(plainReadme(a.Readme, a.Name), 4000)
	f.License = spdxOf(a.License.SPDX)
	f.SourceURL = repo.URL()
	if a.HasIssues {
		f.IssuesURL = repo.URL() + "/issues"
	}
	if strings.Contains(a.Homepage, "discord.gg/") || strings.Contains(a.Homepage, "discord.com/invite/") {
		f.DiscordURL = a.Homepage
	}
	if a.Language == "C" || a.Language == "C++" || a.Language == "Rust" {
		f.Kind, f.ExternalURL = string(catalog.KindNative), repo.URL()
	}
	var cats []string
	for _, t := range a.Topics {
		if len(cats) < 5 && slices.ContainsFunc(known, func(k catalog.CategoryCount) bool { return k.Name == t }) {
			cats = append(cats, t)
		}
	}
	f.Categories = strings.Join(cats, ", ")
}

// spdxOf is GitHub's licence id as DRED wants it. GitHub does not say whether a
// GNU licence is "only" or "or later", so the stricter reading is offered.
func spdxOf(id string) string {
	switch {
	case id == "NOASSERTION":
		return ""
	case strings.HasPrefix(id, "GPL-") || strings.HasPrefix(id, "LGPL-") || strings.HasPrefix(id, "AGPL-"):
		if !strings.HasSuffix(id, "-only") && !strings.HasSuffix(id, "-or-later") {
			return id + "-only"
		}
	}
	return id
}

var (
	mdComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	mdFence   = regexp.MustCompile("(?s)```.*?(```|$)")
	mdImage   = regexp.MustCompile(`!\[[^\]]*\](\([^)]*\)|\[[^\]]*\])`)
	mdLink    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdTag     = regexp.MustCompile(`</?[A-Za-z][^>]*>`)
	mdHeading = regexp.MustCompile(`(?m)^\s{0,3}#{1,6}\s+(.*?)\s*#*\s*$`)
	mdBullet  = regexp.MustCompile(`(?m)^(\s*)[*+-]\s+`)
	mdRule    = regexp.MustCompile(`(?m)^\s*([-*_=]\s*){3,}$|^\s*\|.*$`)
	mdStrong  = regexp.MustCompile(`(\*\*|__)([^*_\n]+?)(\*\*|__)`)
	mdCode    = regexp.MustCompile("`([^`\n]+)`")
	blanks    = regexp.MustCompile(`\n{3,}`)
)

// plainReadme turns a README into the plain text a description is: its words
// without the Markdown, and without a first heading that only says the name.
func plainReadme(md, name string) string {
	t := strings.ReplaceAll(strings.ToValidUTF8(md, ""), "\r", "")
	t = mdComment.ReplaceAllString(t, "")
	t = mdFence.ReplaceAllString(t, "")
	t = mdImage.ReplaceAllString(t, "")
	t = mdLink.ReplaceAllString(t, "$1")
	t = mdTag.ReplaceAllString(t, "")
	t = mdRule.ReplaceAllString(t, "")
	t = mdHeading.ReplaceAllString(t, "\n$1\n")
	t = mdBullet.ReplaceAllString(t, "$1• ")
	t = mdStrong.ReplaceAllString(t, "$2")
	t = mdCode.ReplaceAllString(t, "$1")
	lines := strings.Split(t, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	t = strings.TrimSpace(blanks.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	if first, rest, ok := strings.Cut(t, "\n"); ok && catalog.NameKey(first) == catalog.NameKey(name) {
		t = strings.TrimSpace(rest)
	}
	return t
}

// cut shortens text to at most n characters, at the end of a paragraph or word.
func cut(t string, n int) string {
	if utf8.RuneCountInString(t) <= n {
		return t
	}
	t = string([]rune(t)[:n-1])
	if i := strings.LastIndex(t, "\n\n"); i > len(t)/2 {
		return t[:i]
	}
	if i := strings.LastIndexAny(t, " \n"); i > len(t)/2 {
		t = t[:i]
	}
	return t + "…"
}
