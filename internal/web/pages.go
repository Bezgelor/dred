package web

import (
	"context"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dred/internal/catalog"
	"dred/internal/github"
)

const pageSize = 20

// shelfSize is how many projects a shelf on the landing page holds, and gallerySize how
// many of the most downloaded ones are shown there with a screenshot.
const (
	shelfSize   = 12
	gallerySize = 6
)

// gallerySlide is one project in the landing page's gallery.
type gallerySlide struct {
	P       catalog.Project
	Shot    catalog.Screenshot
	Install template.URL // empty if this DRED offers no app
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	recent, total, err := s.store.SearchProjects(r.Context(), catalog.SearchQuery{Sort: catalog.SortUpdated, ExcludeArchivedAddons: true, Limit: shelfSize})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	popular, _, err := s.store.SearchProjects(r.Context(), catalog.SearchQuery{Sort: catalog.SortDownloads, ExcludeArchivedAddons: true, Limit: shelfSize})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var gallery []gallerySlide
	for _, p := range popular {
		if len(gallery) == gallerySize {
			break
		}
		shots, err := s.store.Screenshots(r.Context(), p.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if len(shots) > 0 {
			gallery = append(gallery, gallerySlide{P: p, Shot: shots[0], Install: s.installLink(p)})
		}
	}
	s.render(w, r, http.StatusOK, "home", "", map[string]any{"Recent": recent, "Popular": popular, "Gallery": gallery, "Total": total})
}

// searchFromQuery reads the browse filters shared by the page and the API.
func searchFromQuery(q url.Values) (catalog.SearchQuery, int) {
	sq := catalog.SearchQuery{
		Text:     strings.TrimSpace(q.Get("q")),
		Kind:     catalog.Kind(q.Get("kind")),
		Category: q.Get("category"),
		Channel:  catalog.Channel(q.Get("channel")),
		Sort:     q.Get("sort"),
		Author:   strings.TrimSpace(q.Get("author")),
	}
	if len(sq.Author) > 100 {
		sq.Author = "" // longer than any author's name
	}
	if len(sq.Text) > 100 {
		sq.Text = sq.Text[:100]
	}
	if !sq.Kind.Valid() {
		sq.Kind = ""
	}
	if !sq.Channel.Valid() {
		sq.Channel = ""
	}
	if !slices.Contains(catalog.Sorts, sq.Sort) {
		sq.Sort = catalog.SortUpdated
	}
	sq.IncludeDiscovery = q.Get("discovery") == "1"
	sq.ExcludeArchivedAddons = q.Get("archived") != "1"
	if n, err := strconv.Atoi(q.Get("api")); err == nil && n > 0 {
		sq.APIVersion = n
	}
	// Build 16042 uses API 16. Both the site and the app should include
	// native mods and Client Data for that build in the same results.
	if sq.APIVersion == 16 {
		sq.NativeBuild = 16042
	}
	page, _ := strconv.Atoi(q.Get("page"))
	return sq, max(page, 1)
}

// browseRow is a project in the browse list, with the release its buttons give.
type browseRow struct {
	P       catalog.Project
	Latest  *catalog.Release
	Install template.URL // opens it in the desktop app; empty if this DRED offers none
}

// browseLink is a link to the same list with one filter changed.
type browseLink struct {
	Label string
	URL   string
	N     int
	On    bool
}

type browseData struct {
	Q            catalog.SearchQuery
	Rows         []browseRow
	Total        int
	Page         int
	Pages        int
	PrevURL      string
	NextURL      string
	Cards        bool // pictures side by side instead of a list
	ListURL      string
	CardsURL     string
	Kinds        []browseLink
	Categories   []browseLink
	Channels     []browseLink
	Sorts        []browseLink            // Label is the order's name in the address
	Heads        map[string]string       // a column's own order, for its heading
	Active       []browseLink            // the filters in force; each link takes one away
	Keep         []struct{ K, V string } // what the sort menu's form sends along
	ArchiveURL   string
	DiscoveryURL string // native mods DRED has not built too, when they are left out
	AllURL       string // staff: drafts and hidden too
}

var sortNames = map[string]string{catalog.SortUpdated: "Latest update", catalog.SortDownloads: "Total downloads", catalog.SortNew: "Newest",
	catalog.SortName: "Name", catalog.SortAuthor: "Author", catalog.SortRelevance: "Best match"}

var kindNames = map[catalog.Kind]string{catalog.KindClientData: "Client Data", catalog.KindPlugin: "DRED Plugins", catalog.KindAddon: "Addons", catalog.KindNative: "Native client mods", catalog.KindModule: "Server modules"}

func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sq, pg := searchFromQuery(q)
	if sq.Text != "" && q.Get("sort") == "" {
		sq.Sort = catalog.SortRelevance
	}
	sq.Limit, sq.Offset = pageSize, (pg-1)*pageSize
	staff := false
	if v := viewerFrom(r); v != nil && v.Staff {
		staff, sq.IncludeHidden = true, q.Get("all") == "1"
	}
	ps, total, err := s.store.SearchProjects(r.Context(), sq)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cats, err := s.store.Categories(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := browseData{Q: sq, Total: total, Page: pg, Pages: max((total+pageSize-1)/pageSize, 1), Cards: q.Get("view") == "cards", Heads: map[string]string{}}
	for _, p := range ps {
		row := browseRow{P: p, Install: s.installLink(p)}
		rs, err := s.store.Releases(r.Context(), p.ID, true)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if l := latestByChannel(rs); len(l) > 0 && !p.ArchivedAddon() {
			row.Latest = &l[0].Release
		}
		d.Rows = append(d.Rows, row)
	}
	// with is this list's address with k set to v, from its first page; an empty v leaves k out.
	with := func(k, v string) string {
		c := url.Values{}
		for _, key := range []string{"q", "kind", "category", "channel", "api", "author", "discovery", "archived", "all", "sort", "view"} {
			if x := q.Get(key); x != "" {
				c.Set(key, x)
			}
		}
		c.Del(k)
		if v != "" {
			c.Set(k, v)
		}
		if len(c) == 0 {
			return "/projects"
		}
		return "/projects?" + c.Encode()
	}
	if pg > 1 {
		d.PrevURL = with("page", strconv.Itoa(pg-1))
	}
	if pg < d.Pages {
		d.NextURL = with("page", strconv.Itoa(pg+1))
	}
	d.ListURL, d.CardsURL = with("view", ""), with("view", "cards")
	if staff && !sq.IncludeHidden {
		d.AllURL = with("all", "1")
	}
	if sq.ExcludeArchivedAddons && (sq.Kind == "" || sq.Kind == catalog.KindAddon) && sq.Channel == "" && sq.APIVersion == 0 {
		d.ArchiveURL = with("archived", "1")
	}
	if !sq.IncludeDiscovery && sq.Kind != catalog.KindNative && !sq.IncludeHidden {
		d.DiscoveryURL = with("discovery", "1")
	}
	d.Kinds = []browseLink{{Label: "Everything", URL: with("kind", ""), On: sq.Kind == ""}}
	kinds := []catalog.Kind{catalog.KindAddon, catalog.KindNative, catalog.KindClientData, catalog.KindPlugin}
	if s.cfg.Bezgelor.Enabled {
		kinds = append(kinds, catalog.KindModule)
	}
	for _, k := range kinds {
		d.Kinds = append(d.Kinds, browseLink{Label: kindNames[k], URL: with("kind", string(k)), On: sq.Kind == k})
	}
	for _, c := range cats {
		d.Categories = append(d.Categories, browseLink{Label: c.Name, URL: with("category", c.Name), N: c.N, On: sq.Category == c.Name})
	}
	d.Channels = []browseLink{{Label: "Any", URL: with("channel", ""), On: sq.Channel == ""}}
	for _, c := range catalog.Channels {
		d.Channels = append(d.Channels, browseLink{Label: "Has a " + string(c), URL: with("channel", string(c)), On: sq.Channel == c})
	}
	for _, o := range catalog.Sorts {
		if o == catalog.SortRelevance && sq.Text == "" {
			continue
		}
		d.Sorts = append(d.Sorts, browseLink{Label: o, On: sq.Sort == o})
		d.Heads[o] = with("sort", o)
	}
	for _, f := range []struct {
		key, label string
		on         bool
	}{
		{"q", "“" + sq.Text + "”", sq.Text != ""},
		{"kind", kindNames[sq.Kind], sq.Kind != ""},
		{"category", sq.Category, sq.Category != ""},
		{"channel", "has a " + string(sq.Channel), sq.Channel != ""},
		{"api", "API " + strconv.Itoa(sq.APIVersion), sq.APIVersion != 0},
		{"author", "by " + sq.Author, sq.Author != ""},
		{"discovery", "native mods DRED has not built", sq.IncludeDiscovery},
		{"archived", "include archived addons", !sq.ExcludeArchivedAddons},
		{"all", "drafts and hidden", sq.IncludeHidden},
	} {
		if f.on {
			d.Active = append(d.Active, browseLink{Label: f.label, URL: with(f.key, "")})
		}
	}
	for _, k := range []string{"q", "kind", "category", "channel", "api", "author", "discovery", "archived", "all", "view"} {
		if v := q.Get(k); v != "" {
			d.Keep = append(d.Keep, struct{ K, V string }{k, v})
		}
	}
	s.render(w, r, http.StatusOK, "browse", "Browse", d)
}

// visibleProject loads a project the viewer may see: listed and archived ones
// for everyone, the rest for staff and its owners.
func (s *Server) visibleProject(r *http.Request, id string) (catalog.Project, bool, error) {
	if !catalog.ValidProjectID(id) {
		return catalog.Project{}, false, nil
	}
	p, err := s.store.Project(r.Context(), id)
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.Project{}, false, nil
	}
	if err != nil {
		return catalog.Project{}, false, err
	}
	if p.State.Public() || s.privileged(r, p) {
		return p, true, nil
	}
	return catalog.Project{}, false, nil
}

// privileged reports whether the viewer is staff or an owner of p.
func (s *Server) privileged(r *http.Request, p catalog.Project) bool {
	v := viewerFrom(r)
	if v == nil {
		return false
	}
	return v.Staff || ownsProject(p, v.User.ID)
}

// releaseVisible: published releases and withdrawn ones that were published
// are public (withdrawn ones stay listed with their reason, spec 3.2);
// checking, held and rejected ones only for staff and owners.
func releaseVisible(r catalog.Release, privileged bool) bool {
	// A release rejected before it was ever published was never public.
	return privileged || r.State == catalog.ReleasePublished ||
		((r.State == catalog.ReleaseWithdrawn || r.State == catalog.ReleaseDeleted) && !r.PublishedAt.IsZero())
}

type channelLatest struct {
	Channel catalog.Channel
	Release catalog.Release
}

type projectData struct {
	OwnDraft    bool
	P           catalog.Project
	Releases    []catalog.Release
	Latest      []channelLatest
	Current     *catalog.Release
	Install     template.URL // opens it in the desktop app; empty if this DRED offers none
	Dependents  []string
	CanWithdraw bool
	CanUpload   bool
	CanEdit     bool
	ConnectGit  bool
	RepoName    string // owner/name of a linked GitHub repository
	Issues      string // the issues link: the project's, else the linked repository's
	Shots       []catalog.Screenshot
	Team        []maker
	Relations   bool // needs something, or something needs it
}

// maker is one person (or team) in the box about who made a project.
type maker struct {
	Name      string
	Role      string
	URL       string // all their projects
	Projects  int
	Downloads int64
	More      []catalog.Project // their most downloaded others
}

// moreShown is how many of a maker's other projects a project's page shows.
const moreShown = 4

// team finds who made p and what else they have here: the credited author if it
// names one, who need not have an account, and otherwise its owners.
func (s *Server) team(ctx context.Context, p catalog.Project) ([]maker, error) {
	load := func(m maker, q catalog.SearchQuery) (maker, error) {
		q.Sort, q.Limit = catalog.SortDownloads, 200
		ps, total, err := s.store.SearchProjects(ctx, q)
		if err != nil {
			return m, err
		}
		m.Projects = total
		for _, o := range ps {
			m.Downloads += o.Downloads
			if o.ID != p.ID && len(m.More) < moreShown {
				m.More = append(m.More, o)
			}
		}
		return m, nil
	}
	if p.Author != "" {
		m, err := load(maker{Name: p.Author, Role: "author", URL: "/projects?author=" + url.QueryEscape(p.Author)}, catalog.SearchQuery{Author: p.Author})
		return []maker{m}, err
	}
	var out []maker
	for _, o := range p.Owners {
		m, err := load(maker{Name: o.DisplayName, Role: "owner", URL: "/u/" + itoa(o.ID)}, catalog.SearchQuery{OwnerID: o.ID})
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// latestByChannel picks the newest published release of each channel
// (releases come newest first).
func latestByChannel(rs []catalog.Release) []channelLatest {
	var out []channelLatest
	for _, ch := range catalog.Channels {
		for _, r := range rs {
			if r.Channel == ch && r.State == catalog.ReleasePublished {
				out = append(out, channelLatest{ch, r})
				break
			}
		}
	}
	return out
}

// Keep the detail and version pages out of public browsing. The app still
// needs the API and the normal signed release download for installs and updates.
func (s *Server) standalonePage(w http.ResponseWriter, r *http.Request, p catalog.Project) bool {
	if p.Kind != catalog.KindNative || s.privileged(r, p) {
		return true
	}
	c, err := s.store.Component(r.Context(), p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return false
	}
	if c != nil {
		s.notFound(w, r)
		return false
	}
	return true
}

func (s *Server) project(w http.ResponseWriter, r *http.Request) {
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.standalonePage(w, r, p) {
		return
	}
	priv := s.privileged(r, p)
	all, err := s.store.Releases(r.Context(), p.ID, false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var rs []catalog.Release
	for _, rel := range all {
		if releaseVisible(rel, priv) {
			rs = append(rs, rel)
		}
	}
	deps, err := s.store.Dependents(r.Context(), p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := projectData{P: p, Releases: rs, Dependents: deps, Issues: p.IssuesURL, CanWithdraw: priv}
	if !p.ArchivedAddon() {
		d.Latest = latestByChannel(rs)
	}
	if repo, err := github.ParseRepo(p.Repo); err == nil {
		d.RepoName = repo.String()
		if d.Issues == "" {
			d.Issues = repo.URL() + "/issues"
		}
	}
	if len(d.Latest) > 0 {
		d.Current = &d.Latest[0].Release
		d.Install = s.installLink(p)
	}
	d.Relations = len(d.Dependents) > 0 || (d.Current != nil && len(d.Current.Dependencies) > 0)
	if d.Shots, err = s.store.Screenshots(r.Context(), p.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Team, err = s.team(r.Context(), p); err != nil {
		s.serverError(w, r, err)
		return
	}
	if v := viewerFrom(r); v != nil && v.Publisher && s.privileged(r, p) {
		d.OwnDraft = p.State == catalog.StateDraft && ownsProject(p, v.User.ID)
		d.CanEdit = p.Kind != catalog.KindPlugin
		d.ConnectGit = s.canConnectGit(v, p)
		d.CanUpload = (p.Kind == catalog.KindAddon || p.Kind == catalog.KindClientData) && !p.ArchivedAddon()
	}
	s.render(w, r, http.StatusOK, "project", p.Name, d)
}

// Only insert shell-safe, site-controlled origins and repository names in copyable commands.
var gitOrigin = regexp.MustCompile(`^(https://[a-zA-Z0-9.-]+|http://(localhost|127\.0\.0\.1))(:[0-9]+)?$`)

func (s *Server) gitSetupAvailable() bool {
	return s.forgeSignIn() && gitOrigin.MatchString(s.cfg.Forge.URL)
}

func (s *Server) canConnectGit(v *viewer, p catalog.Project) bool {
	// Mirrors have both a forge repository and an upstream. They are read-only.
	return s.gitSetupAvailable() && !mirrored(p) && (p.State == catalog.StateDraft || p.State == catalog.StateListed) &&
		p.ForgeRepo == s.cfg.Forge.Org+"/"+p.ID && ownsProject(p, v.User.ID)
}

func (s *Server) connectGit(w http.ResponseWriter, r *http.Request) {
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok || !s.canConnectGit(viewerFrom(r), p) {
		s.notFound(w, r)
		return
	}
	s.render(w, r, http.StatusOK, "connect_git", "Connect Git", p)
}

// loadRelease resolves /p/{id}/v/{version} for the viewer.
func (s *Server) loadRelease(r *http.Request) (catalog.Project, catalog.Release, bool, error) {
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil || !ok {
		return catalog.Project{}, catalog.Release{}, false, err
	}
	v, err := catalog.ParseVersion(r.PathValue("version"))
	if err != nil {
		return catalog.Project{}, catalog.Release{}, false, nil
	}
	rel, err := s.store.Release(r.Context(), p.ID, v)
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.Project{}, catalog.Release{}, false, nil
	}
	if err != nil {
		return catalog.Project{}, catalog.Release{}, false, err
	}
	if !releaseVisible(rel, s.privileged(r, p)) {
		return catalog.Project{}, catalog.Release{}, false, nil
	}
	return p, rel, true, nil
}

func (s *Server) release(w http.ResponseWriter, r *http.Request) {
	p, rel, ok, err := s.loadRelease(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.standalonePage(w, r, p) {
		return
	}
	d := map[string]any{"P": p, "R": rel, "Sig": base64.StdEncoding.EncodeToString(rel.Signature),
		"CanWithdraw": rel.State == catalog.ReleasePublished && s.privileged(r, p)}
	if b, ok := s.releaseBuild(r.Context(), rel); ok {
		d["B"], d["CommitURL"] = b, s.commitURL(p.ID, b.CommitSHA)
		if repo, err := github.ParseRepo(p.Repo); err == nil && mirrored(p) && rel.Changelog != "" {
			d["NotesURL"] = repo.URL() + "/releases/tag/" + url.PathEscape(b.Tag)
		}
	}
	if ahead, ok := s.scanPlace(r.Context(), rel); ok {
		d["Ahead"] = ahead
	}
	s.render(w, r, http.StatusOK, "release", p.Name+" "+rel.Version.String(), d)
}

// buildLog shows the log of the build that made a release, to whoever can see the release.
func (s *Server) buildLog(w http.ResponseWriter, r *http.Request) {
	_, rel, ok, err := s.loadRelease(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	b, built := s.releaseBuild(r.Context(), rel)
	if !ok || !built {
		http.NotFound(w, r)
		return
	}
	s.serveBuildLog(w, r, b)
}

// download serves a published release's file and counts it (a number per
// release per day; nothing about who). The front web server may serve the
// same files directly; this path keeps a lone DRED complete.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	p, rel, ok, err := s.loadRelease(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	if p.ArchivedAddon() {
		http.Error(w, "This addon has been archived.", http.StatusGone)
		return
	}
	if rel.State != catalog.ReleasePublished {
		http.Error(w, "this release is "+string(rel.State)+": "+rel.WithdrawnReason, http.StatusGone)
		return
	}
	if p.Kind == catalog.KindPlugin || p.Kind == catalog.KindClientData {
		w.Header().Add("Vary", "User-Agent")
		w.Header().Set("Cache-Control", "private, no-store")
		ua, ok := strings.CutPrefix(r.UserAgent(), "dred-app/")
		have, e1 := catalog.ParseVersion(ua)
		need, e2 := catalog.ParseVersion(rel.MinDred)
		if !ok || e1 != nil || e2 != nil || have.Compare(need) < 0 || len(rel.Signature) == 0 {
			http.Error(w, "Install with DRED "+rel.MinDred+" or newer.", http.StatusUpgradeRequired)
			return
		}
	}
	f, err := s.blobs.Open(rel.FileSHA256, ".zip")
	if err != nil {
		s.log.Error("release file missing", "project", rel.ProjectID, "version", rel.Version.String(), "sha256", rel.FileSHA256, "err", err)
		http.Error(w, "file unavailable", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "file unavailable", http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodGet && r.Header.Get("Range") == "" { // HEAD and range requests are not downloads
		if err := s.store.CountDownload(r.Context(), rel.ID, s.now()); err != nil {
			s.log.Error("count download", "err", err)
		}
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="`+rel.FileName+`"`)
	h.Set("X-Checksum-Sha256", rel.FileSHA256)
	if p.Kind != catalog.KindPlugin && p.Kind != catalog.KindClientData {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (s *Server) author(w http.ResponseWriter, r *http.Request) {
	uid, err := strconv.ParseInt(r.PathValue("uid"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return
	}
	u, err := s.store.User(r.Context(), uid)
	if v := viewerFrom(r); errors.Is(err, catalog.ErrNotFound) || (err == nil && u.DisplayName == "") || (err == nil && u.Banned && (v == nil || !v.Admin)) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ps, _, err := s.store.SearchProjects(r.Context(), catalog.SearchQuery{OwnerID: uid, Sort: catalog.SortName, Limit: 200})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data := map[string]any{"U": u, "Projects": ps}
	if v := viewerFrom(r); v != nil && v.Admin {
		roles, err := s.store.Roles(r.Context(), uid)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		data["Staff"] = catalog.IsStaff(roles)
		data["Unlimited"] = catalog.HasRole(roles, catalog.RoleUnlimitedDrafts)
		data["Limit"] = maxUnpublished
	}
	s.render(w, r, http.StatusOK, "author", u.DisplayName, data)
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	pg, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pg = max(pg, 1)
	es, err := s.store.AuditLog(r.Context(), 100, (pg-1)*100)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Name each actor once; an account that cannot be read shows as its number.
	actors := map[int64]string{}
	for _, e := range es {
		if _, seen := actors[e.ActorID]; e.ActorID == 0 || seen {
			continue
		}
		if u, err := s.store.User(r.Context(), e.ActorID); err == nil {
			if actors[e.ActorID] = u.DisplayName; u.DisplayName == "" {
				actors[e.ActorID] = "no name yet"
			}
		} else {
			actors[e.ActorID] = ""
		}
	}
	s.render(w, r, http.StatusOK, "audit", "Audit log", map[string]any{"Entries": es, "Page": pg, "More": len(es) == 100, "Actors": actors})
}

// shortAddress is a link's text: its address without the scheme, and for a
// GitHub one without the host, which the narrow column has no room for.
func shortAddress(raw string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	return strings.TrimSuffix(strings.TrimPrefix(s, "github.com/"), "/")
}
