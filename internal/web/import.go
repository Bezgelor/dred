package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dred/internal/catalog"
	"dred/internal/github"
)

// Linked projects (decision 13, spec 7.1): a project linked to a GitHub
// repository takes its releases from there. Staff link the repository and
// import a release by its tag; the zip goes through the same checks as an
// upload. Webhooks come next.

type importRow struct {
	Tag, Name, URL string
	Published      time.Time
	Prerelease     bool
	Version        string
	Zips           []github.Asset
	Status         string // "imported", "importable", "no zip", "not a version"
}

type importData struct {
	P         catalog.Project
	Repo      string // owner/name
	Rows      []importRow
	MaxMB     int
	Error     string
	NeedTerms bool

	Hook    *catalog.ProjectHook
	HookBy  string // display name of the account its imports publish as
	HookURL string
}

// importProject loads the project for the import pages: an addon, as uploads.
func (s *Server) importProject(w http.ResponseWriter, r *http.Request) (catalog.Project, bool) {
	return s.uploadProject(w, r)
}

// importRows lists the repository's releases against the project's.
func (s *Server) importRows(r *http.Request, p catalog.Project, repo github.Repo) ([]importRow, []github.Release, error) {
	rels, err := s.gh.Releases(r.Context(), repo)
	if err != nil {
		return nil, nil, err
	}
	have, err := s.store.Releases(r.Context(), p.ID, false)
	if err != nil {
		return nil, nil, err
	}
	known := map[string]bool{}
	for _, h := range have {
		known[h.Version.String()] = true
	}
	var rows []importRow
	for _, gr := range rels {
		row := importRow{Tag: gr.Tag, Name: gr.Name, URL: gr.HTMLURL, Published: gr.PublishedAt, Prerelease: gr.Prerelease, Zips: gr.Zips()}
		v, err := catalog.ParseVersion(github.VersionFromTag(gr.Tag))
		switch {
		case err != nil:
			row.Status = "not a version"
		case known[v.String()]:
			row.Version, row.Status = v.String(), "imported"
		case len(row.Zips) == 0:
			row.Version, row.Status = v.String(), "no zip"
		default:
			row.Version, row.Status = v.String(), "importable"
		}
		rows = append(rows, row)
	}
	return rows, rels, nil
}

func (s *Server) renderImport(w http.ResponseWriter, r *http.Request, status int, p catalog.Project, d importData) {
	d.P, d.MaxMB, d.HookURL, d.NeedTerms = p, s.cfg.MaxUploadMB, s.hookURL(p.ID), s.needsTerms(r)
	if h, err := s.store.ProjectHook(r.Context(), p.ID); err == nil {
		d.Hook = &h
		if u, err := s.store.User(r.Context(), h.CreatedBy); err == nil {
			d.HookBy = u.DisplayName
		}
	}
	if repo, err := github.ParseRepo(p.Repo); err == nil {
		d.Repo = repo.String()
		if d.Rows == nil {
			rows, _, err := s.importRows(r, p, repo)
			if err != nil && d.Error == "" {
				d.Error = githubMessage(err)
			}
			d.Rows = rows
		}
	}
	s.render(w, r, status, "import", "Import from GitHub", d)
}

// githubMessage turns a GitHub error into words for staff.
func githubMessage(err error) string {
	switch {
	case errors.Is(err, github.ErrNotFound):
		return "GitHub has no such repository, or it is private. DRED reads public repositories only."
	case errors.Is(err, github.ErrTooLarge):
		return "That file is larger than the upload limit."
	}
	return "GitHub could not be read: " + strings.TrimPrefix(err.Error(), "github: ") + "."
}

func (s *Server) importPage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.importProject(w, r)
	if !ok {
		return
	}
	s.renderImport(w, r, http.StatusOK, p, importData{})
}

func (s *Server) linkRepo(w http.ResponseWriter, r *http.Request) {
	p, ok := s.importProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	raw := strings.TrimSpace(r.PostFormValue("repo"))
	repo := ""
	if raw != "" {
		gr, err := github.ParseRepo(raw)
		if err != nil {
			s.renderImport(w, r, http.StatusUnprocessableEntity, p, importData{Error: "Repository: " + err.Error() + "."})
			return
		}
		repo = gr.URL()
	}
	if err := s.store.SetProjectRepo(r.Context(), p.ID, repo); err != nil {
		s.serverError(w, r, err)
		return
	}
	detail := repo
	if detail == "" {
		detail = "unlinked"
	}
	s.audit(r, viewerFrom(r).User.ID, "project.repo", "project:"+p.ID, detail)
	http.Redirect(w, r, "/p/"+p.ID+"/import", http.StatusSeeOther)
}

// importRelease imports one GitHub release, picked by tag and asset id. The
// release list is read again from GitHub: the form only names what to take.
func (s *Server) importRelease(w http.ResponseWriter, r *http.Request) {
	p, ok := s.importProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	fail := func(status int, msg string) { s.renderImport(w, r, status, p, importData{Error: msg}) }
	repo, err := github.ParseRepo(p.Repo)
	if err != nil {
		fail(http.StatusConflict, "Link a GitHub repository first.")
		return
	}
	tag := r.PostFormValue("tag")
	assetID, _ := strconv.ParseInt(r.PostFormValue("asset"), 10, 64)
	_, rels, err := s.importRows(r, p, repo)
	if err != nil {
		fail(http.StatusBadGateway, githubMessage(err))
		return
	}
	var gr *github.Release
	for i := range rels {
		if rels[i].Tag == tag {
			gr = &rels[i]
		}
	}
	if gr == nil {
		fail(http.StatusNotFound, fmt.Sprintf("%s has no published release tagged %q.", repo, tag))
		return
	}
	var asset *github.Asset
	for _, a := range gr.Zips() {
		if a.ID == assetID {
			asset = &a
		}
	}
	if asset == nil {
		fail(http.StatusNotFound, "That release has no such zip.")
		return
	}
	rel, refused, err := s.importGitHubRelease(r.Context(), p, *gr, *asset, viewerFrom(r).User.ID, s.clientAddr(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if refused != nil {
		fail(refused.Status, refused.Msg)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "release.import", "project:"+p.ID+"@"+rel.Version.String(), gr.HTMLURL+" sha256 "+rel.FileSHA256)
	http.Redirect(w, r, "/p/"+p.ID+"/v/"+rel.Version.String(), http.StatusSeeOther)
}

// importGitHubRelease fetches a release's zip and publishes it through the
// same checks as an upload: the tag must be the version toc.xml gives, the
// notes become the changelog, and a pre-release goes on the beta channel.
func (s *Server) importGitHubRelease(ctx context.Context, p catalog.Project, gr github.Release, asset github.Asset, actor int64, addr string) (catalog.Release, *refusal, error) {
	version := github.VersionFromTag(gr.Tag)
	if _, err := catalog.ParseVersion(version); err != nil {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, fmt.Sprintf("The tag %q is not a version such as v1.2.3.", gr.Tag)}, nil
	}
	data, err := s.gh.Download(ctx, asset, int64(s.cfg.MaxUploadMB)<<20)
	if err != nil {
		return catalog.Release{}, &refusal{http.StatusBadGateway, githubMessage(err)}, nil
	}
	channel := catalog.Channel("")
	if gr.Prerelease {
		channel = catalog.ChannelBeta
	}
	rel, refused, err := s.publish(ctx, p, actor, addr, publishInput{Data: data, Channel: channel, Changelog: releaseChangelog(gr.Body),
		WantVersion: version, WantedBy: "The tag " + gr.Tag + " says", SourceURL: gr.HTMLURL})
	if refused != nil {
		refused.Msg = asset.Name + ": " + refused.Msg
	}
	return rel, refused, err
}

// Apply the upload limit to notes from both GitHub and the forge.
func releaseChangelog(body string) string {
	changelog := strings.TrimSpace(strings.ReplaceAll(body, "\x00", ""))
	if len(changelog) > 20000 {
		cut := 20000
		for cut > 0 && !utf8.RuneStart(changelog[cut]) {
			cut--
		}
		changelog = changelog[:cut]
	}
	return changelog
}
