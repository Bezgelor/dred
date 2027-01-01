package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"dred/internal/catalog"
)

// The open read API (spec 3.6): JSON, no key, cached, limited per address.
// Only listed and archived projects, and their published and withdrawn
// releases, are visible through it.

type apiOwner struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type apiLinks struct {
	Page    string `json:"page"`
	Source  string `json:"source,omitempty"`
	Issues  string `json:"issues,omitempty"`
	Discord string `json:"discord,omitempty"`
	Repo    string `json:"repo,omitempty"` // linked GitHub repository (decision 13)
}

type apiProject struct {
	Component   *catalog.ComponentRules  `json:"component,omitempty"`
	Components  []catalog.ComponentOffer `json:"components,omitempty"`
	ID          string                   `json:"id"`
	Kind        catalog.Kind             `json:"kind"`
	Name        string                   `json:"name"`
	Author      string                   `json:"author,omitempty"`
	Icon        string                   `json:"icon,omitempty"` // a square PNG, at most 256 pixels a side
	Summary     string                   `json:"summary"`
	Description string                   `json:"description,omitempty"`
	License     string                   `json:"license"`
	Categories  []string                 `json:"categories"`
	State       string                   `json:"state"`
	Owners      []apiOwner               `json:"owners"`
	Links       apiLinks                 `json:"links"`
	Downloads   int64                    `json:"downloads"`
	CreatedAt   time.Time                `json:"created_at"`
	UpdatedAt   time.Time                `json:"updated_at"`
	Latest      map[string]string        `json:"latest,omitempty"` // channel -> version
	// Discovery: listed for discovery only (spec 1.4.1), not built, hosted or
	// installed by DRED; ExternalURL is its author's page. Left out of lists
	// unless ?discovery=1.
	Discovery   bool                  `json:"discovery,omitempty"`
	ExternalURL string                `json:"external_url,omitempty"`
	Upstream    []catalog.UpstreamDLL `json:"upstream,omitempty"`
	Screenshots []apiScreenshot       `json:"screenshots,omitempty"`

	ArchiveReason string `json:"archive_reason,omitempty"`
}

type apiScreenshot struct {
	URL     string `json:"url"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Caption string `json:"caption,omitempty"`
}

type apiFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

type apiRelease struct {
	LanguagePack    bool                     `json:"language_pack,omitempty"`
	MinDred         string                   `json:"min_dred,omitempty"`
	Project         string                   `json:"project"`
	Version         string                   `json:"version"`
	Channel         catalog.Channel          `json:"channel"`
	State           catalog.ReleaseState     `json:"state"`
	WithdrawnReason string                   `json:"withdrawn_reason,omitempty"`
	APIVersions     []int                    `json:"api_versions"`
	Bezgelor        string                   `json:"bezgelor,omitempty"`
	Dependencies    []catalog.Dependency     `json:"dependencies"`
	Changelog       string                   `json:"changelog,omitempty"`
	File            *apiFile                 `json:"file,omitempty"`
	PublishedAt     time.Time                `json:"published_at"`
	Downloads       int64                    `json:"downloads"`
	Upstream        *catalog.UpstreamPackage `json:"upstream_package,omitempty"`
	SourceURL       string                   `json:"source_url,omitempty"` // the GitHub release it was imported from
	Signed          *apiSignature            `json:"signed,omitempty"`     // the signed release record (spec 3.5)
	Build           *apiBuild                `json:"build,omitempty"`      // how it was built on the forge (spec 7)
	// A native mod's (spec 1.4): the client build it targets and every file it
	// installs in the client folder; the app installs those and nothing else.
	ClientBuild int              `json:"client_build,omitempty"`
	Files       []apiReleaseFile `json:"files,omitempty"`
	// An addon's folder fingerprint (spec 6.1): files lists its files then, by path under the addons folder.
	FolderSHA256 string `json:"folder_sha256,omitempty"`
}

type apiReleaseFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// apiBuild says what a release was built from, so anyone can rebuild it and compare.
type apiBuild struct {
	Tag          string `json:"tag"`
	Commit       string `json:"commit"`
	CommitURL    string `json:"commit_url"`
	SourceSHA256 string `json:"source_sha256"`
	LogURL       string `json:"log_url,omitempty"`
}

func (s *Server) toAPIProject(p catalog.Project, full bool) apiProject {
	a := apiProject{ID: p.ID, Kind: p.Kind, Name: p.Name, Author: p.Author, Summary: p.Summary, License: p.License, Categories: p.Categories, State: string(p.State), ArchiveReason: p.ArchiveReason,
		Links:     apiLinks{Page: s.cfg.BaseURL + "/p/" + p.ID, Source: p.SourceURL, Issues: p.IssuesURL, Discord: p.DiscordURL, Repo: p.Repo},
		Downloads: p.Downloads, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Owners: []apiOwner{}, Discovery: p.Discovery, ExternalURL: p.ExternalURL}
	if a.Categories == nil {
		a.Categories = []string{}
	}
	for _, o := range p.Owners {
		a.Owners = append(a.Owners, apiOwner{o.ID, o.DisplayName})
	}
	if path := iconPath(p); path != "" {
		a.Icon = s.cfg.BaseURL + path
	}
	if full {
		a.Description = p.Description
	}
	return a
}

func (s *Server) toAPIRelease(ctx context.Context, r catalog.Release) apiRelease {
	a := apiRelease{LanguagePack: r.LanguagePack(), MinDred: r.MinDred, Project: r.ProjectID, Version: r.Version.String(), Channel: r.Channel, State: r.State, WithdrawnReason: r.WithdrawnReason, SourceURL: r.SourceURL, Upstream: r.Upstream,
		APIVersions: r.APIVersions, Bezgelor: r.Bezgelor, Dependencies: r.Dependencies, Changelog: r.Changelog,
		PublishedAt: r.PublishedAt, Downloads: r.Downloads}
	a.ClientBuild, a.FolderSHA256 = r.ClientBuild, r.FolderSHA256
	for _, f := range r.Files {
		a.Files = append(a.Files, apiReleaseFile{Name: f.Name, SHA256: f.SHA256, Size: f.Size})
	}
	if len(r.Signature) > 0 {
		a.Signed = &apiSignature{KeyID: r.KeyID, Signature: base64.StdEncoding.EncodeToString(r.Signature)}
	}
	if a.APIVersions == nil {
		a.APIVersions = []int{}
	}
	if a.Dependencies == nil {
		a.Dependencies = []catalog.Dependency{}
	}
	if !s.cfg.Bezgelor.Enabled {
		a.Bezgelor = ""
	}
	if r.State == catalog.ReleasePublished {
		a.File = &apiFile{Name: r.FileName, Size: r.FileSize, SHA256: r.FileSHA256,
			URL: s.cfg.BaseURL + "/p/" + r.ProjectID + "/v/" + r.Version.String() + "/download"}
	}
	if b, ok := s.releaseBuild(ctx, r); ok {
		a.Build = &apiBuild{Tag: b.Tag, Commit: b.CommitSHA, CommitURL: s.commitURL(r.ProjectID, b.CommitSHA), SourceSHA256: b.SourceSHA256}
		if b.LogSHA256 != "" {
			a.Build.LogURL = s.cfg.BaseURL + "/p/" + r.ProjectID + "/v/" + r.Version.String() + "/build.log"
		}
	}
	return a
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if status == http.StatusOK {
		w.Header().Set("Cache-Control", "public, max-age=60")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) apiProjects(w http.ResponseWriter, r *http.Request) {
	sq, pg := searchFromQuery(r.URL.Query())
	w.Header().Add("Vary", "User-Agent")
	if ua, app := strings.CutPrefix(r.UserAgent(), "dred-app/"); app {
		have, err := catalog.ParseVersion(ua)
		need, _ := catalog.ParseVersion(clientDataMin)
		sq.ExcludeClientData = err != nil || have.Compare(need) < 0
	}
	sq.Limit, sq.Offset = 50, (pg-1)*50
	ps, total, err := s.store.SearchProjects(r.Context(), sq)
	if err != nil {
		s.log.Error("api projects", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	out := struct {
		Projects []apiProject `json:"projects"`
		Total    int          `json:"total"`
		Page     int          `json:"page"`
		PerPage  int          `json:"per_page"`
	}{Projects: []apiProject{}, Total: total, Page: pg, PerPage: 50}
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		if !p.ArchivedAddon() {
			ids = append(ids, p.ID)
		}
	}
	latest, err := s.store.LatestVersions(r.Context(), ids)
	if err != nil {
		s.log.Error("api latest versions", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	for _, p := range ps {
		a := s.toAPIProject(p, false)
		// The app offers Install from a list, so it needs to know what there is.
		a.Latest = map[string]string{}
		for ch, v := range latest[p.ID] {
			a.Latest[string(ch)] = v.String()
		}
		out.Projects = append(out.Projects, a)
	}
	writeJSON(w, http.StatusOK, out)
}

// publicProject loads a project for the API: listed or archived only.
func (s *Server) publicProject(w http.ResponseWriter, r *http.Request) (catalog.Project, bool) {
	id := r.PathValue("id")
	if !catalog.ValidProjectID(id) {
		writeJSONError(w, http.StatusNotFound, "no such project")
		return catalog.Project{}, false
	}
	p, err := s.store.Project(r.Context(), id)
	if errors.Is(err, catalog.ErrNotFound) || (err == nil && !p.State.Public()) {
		writeJSONError(w, http.StatusNotFound, "no such project")
		return catalog.Project{}, false
	}
	if err != nil {
		s.log.Error("api project", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return catalog.Project{}, false
	}
	return p, true
}

func (s *Server) publicReleases(w http.ResponseWriter, r *http.Request, p catalog.Project) ([]catalog.Release, bool) {
	if p.ArchivedAddon() {
		return nil, true
	}
	rs, err := s.store.Releases(r.Context(), p.ID, false)
	if err != nil {
		s.log.Error("api releases", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return nil, false
	}
	var out []catalog.Release
	for _, rel := range rs {
		if releaseVisible(rel, false) {
			out = append(out, rel)
		}
	}
	return out, true
}

func (s *Server) apiProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.publicProject(w, r)
	if !ok {
		return
	}
	rs, ok := s.publicReleases(w, r, p)
	if !ok {
		return
	}
	a := s.toAPIProject(p, true)
	if err := s.componentAPI(r.Context(), p, &a); err != nil {
		s.log.Error("api components", "err", err)
		writeJSONError(w, 500, "server error")
		return
	}
	if mirrored(p) {
		check, err := s.store.Upstream(r.Context(), p)
		if err != nil {
			s.log.Error("api upstream", "err", err)
			writeJSONError(w, 500, "server error")
			return
		}
		a.Upstream = check.Fingerprints
	}
	shots, err := s.store.Screenshots(r.Context(), p.ID)
	if err != nil {
		s.log.Error("api screenshots", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	for _, sc := range shots {
		a.Screenshots = append(a.Screenshots, apiScreenshot{URL: s.cfg.BaseURL + screenshotPath(sc), Width: sc.Width, Height: sc.Height, Caption: sc.Caption})
	}
	a.Latest = map[string]string{}
	for _, l := range latestByChannel(rs) {
		a.Latest[string(l.Channel)] = l.Release.Version.String()
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) apiReleases(w http.ResponseWriter, r *http.Request) {
	p, ok := s.publicProject(w, r)
	if !ok {
		return
	}
	rs, ok := s.publicReleases(w, r, p)
	if !ok {
		return
	}
	out := struct {
		Releases []apiRelease `json:"releases"`
	}{Releases: []apiRelease{}}
	for _, rel := range rs {
		out.Releases = append(out.Releases, s.toAPIRelease(r.Context(), rel))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiRelease(w http.ResponseWriter, r *http.Request) {
	p, ok := s.publicProject(w, r)
	if !ok {
		return
	}
	v, err := catalog.ParseVersion(r.PathValue("version"))
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "no such release")
		return
	}
	rel, err := s.store.Release(r.Context(), p.ID, v)
	if errors.Is(err, catalog.ErrNotFound) || (err == nil && !releaseVisible(rel, false)) {
		writeJSONError(w, http.StatusNotFound, "no such release")
		return
	}
	if err != nil {
		s.log.Error("api release", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	if p.ArchivedAddon() {
		writeJSONError(w, http.StatusGone, "This addon has been archived.")
		return
	}
	writeJSON(w, http.StatusOK, s.toAPIRelease(r.Context(), rel))
}
