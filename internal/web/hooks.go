package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"dred/internal/auth"
	"dred/internal/catalog"
	"dred/internal/github"
)

// GitHub webhooks for linked projects (decision 13): a release published on
// the linked repository is imported as if the staff member who set the hook
// up had pressed Import. GitHub signs each delivery with the project's secret
// (X-Hub-Signature-256); anything unsigned, or signed with another secret, is
// refused. The reply says what happened, and GitHub shows it to the author
// under the hook's recent deliveries.

const hookBodyLimit = 1 << 20

func (s *Server) hookURL(projectID string) string {
	return s.cfg.BaseURL + "/hooks/github/" + projectID
}

// hookSetup creates, replaces or removes a project's webhook (staff).
func (s *Server) hookSetup(w http.ResponseWriter, r *http.Request) {
	back := "/import#webhook"
	var p catalog.Project
	var ok bool
	if q, _, err := s.visibleProject(r, r.PathValue("id")); err == nil && mirrored(q) && viewerFrom(r).Staff {
		// A mirrored native mod's hook starts builds; its settings are for moderators.
		p, ok, back = q, true, "/edit#native"
	} else if p, ok = s.importProject(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	v := viewerFrom(r)
	switch r.PostFormValue("action") {
	case "create":
		if p.Repo == "" {
			s.renderImport(w, r, http.StatusConflict, p, importData{Error: "Link a GitHub repository first."})
			return
		}
		h := catalog.ProjectHook{ProjectID: p.ID, Secret: auth.RandomToken(32), CreatedBy: v.User.ID, CreatedAt: s.now()}
		if err := s.store.SetProjectHook(r.Context(), h); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.audit(r, v.User.ID, "project.hook", "project:"+p.ID, "new secret; imports publish as this account")
	case "delete":
		if err := s.store.DeleteProjectHook(r.Context(), p.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.audit(r, v.User.ID, "project.hook", "project:"+p.ID, "removed")
	default:
		s.errorPage(w, r, http.StatusBadRequest, "Unknown action", "Reload the page and try again.")
		return
	}
	http.Redirect(w, r, "/p/"+p.ID+back, http.StatusSeeOther)
}

type hookReply struct {
	Imported string `json:"imported,omitempty"`
	Building string `json:"building,omitempty"` // a mirrored native mod's tag, built on the forge
	Skipped  string `json:"skipped,omitempty"`
	Error    string `json:"error,omitempty"`
}

func writeHookReply(w http.ResponseWriter, status int, h hookReply) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(h)
}

// githubHook receives a delivery for a linked project.
func (s *Server) githubHook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hookBodyLimit))
	if err != nil {
		writeHookReply(w, http.StatusRequestEntityTooLarge, hookReply{Error: "body too large"})
		return
	}
	h, err := s.store.ProjectHook(ctx, id)
	if errors.Is(err, catalog.ErrNotFound) {
		writeHookReply(w, http.StatusNotFound, hookReply{Error: "no webhook for this project"})
		return
	}
	if err != nil {
		s.log.Error("hook", "project", id, "err", err)
		writeHookReply(w, http.StatusInternalServerError, hookReply{Error: "server error"})
		return
	}
	if !validSignature(h.Secret, r.Header.Get("X-Hub-Signature-256"), body) {
		s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), Action: "hook.refused", Target: "project:" + id, Detail: "bad signature", Addr: s.clientAddr(r)})
		writeHookReply(w, http.StatusUnauthorized, hookReply{Error: "bad signature"})
		return
	}
	switch r.Header.Get("X-GitHub-Event") {
	case "ping":
		writeHookReply(w, http.StatusOK, hookReply{Skipped: "ping: the webhook works"})
		return
	case "release":
	default:
		writeHookReply(w, http.StatusAccepted, hookReply{Skipped: "only release events are used"})
		return
	}
	var ev struct {
		Action     string         `json:"action"`
		Release    github.Release `json:"release"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		writeHookReply(w, http.StatusBadRequest, hookReply{Error: "not a release event"})
		return
	}
	if ev.Action != "published" {
		writeHookReply(w, http.StatusAccepted, hookReply{Skipped: "release " + ev.Action + ": only published releases are imported"})
		return
	}
	p, err := s.store.Project(ctx, id)
	if err != nil {
		writeHookReply(w, http.StatusNotFound, hookReply{Error: "no such project"})
		return
	}
	if p.ArchivedAddon() {
		writeHookReply(w, http.StatusAccepted, hookReply{Skipped: "This addon is archived."})
		return
	}
	if mirrored(p) {
		if _, path, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(p.Repo, "https://"), "http://"), "/"); !strings.EqualFold(path, ev.Repository.FullName) {
			writeHookReply(w, http.StatusConflict, hookReply{Error: "this project mirrors " + p.Repo + ", not " + ev.Repository.FullName})
			return
		}
		// A native mod is built from its tag on the forge's mirror, never imported (spec 1.4).
		if !s.canPublishAs(r, s.loadActor(r, h.CreatedBy), p) {
			writeHookReply(w, http.StatusForbidden, hookReply{Error: "the account that set up this webhook can no longer publish; set it up again"})
			return
		}
		s.buildMirroredLater(p, ev.Release.Tag, h.CreatedBy, "github-webhook "+s.clientAddr(r))
		writeHookReply(w, http.StatusAccepted, hookReply{Building: ev.Release.Tag})
		return
	}
	repo, err := github.ParseRepo(p.Repo)
	if err != nil || !strings.EqualFold(repo.String(), ev.Repository.FullName) {
		writeHookReply(w, http.StatusConflict, hookReply{Error: "this project is not linked to " + ev.Repository.FullName})
		return
	}
	if p.Kind != catalog.KindAddon {
		writeHookReply(w, http.StatusConflict, hookReply{Error: "only addon releases are imported"})
		return
	}
	// The account that set the hook up must still be allowed to publish this project, as an import by hand would need.
	actor := s.loadActor(r, h.CreatedBy)
	if !s.canPublishAs(r, actor, p) {
		writeHookReply(w, http.StatusForbidden, hookReply{Error: "the account that set up this webhook can no longer publish; set it up again"})
		return
	}
	zips := ev.Release.Zips()
	if len(zips) != 1 {
		writeHookReply(w, http.StatusAccepted, hookReply{Skipped: "the release has " + zipCount(len(zips)) + "; import it by hand on DRED"})
		return
	}
	addr := "github-webhook " + s.clientAddr(r)
	rel, refused, err := s.importGitHubRelease(ctx, p, ev.Release, zips[0], h.CreatedBy, addr)
	if err != nil {
		s.log.Error("hook import", "project", id, "err", err)
		writeHookReply(w, http.StatusInternalServerError, hookReply{Error: "server error"})
		return
	}
	if refused != nil {
		s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: h.CreatedBy, Action: "release.import.refused", Target: "project:" + id + " " + ev.Release.Tag, Detail: refused.Msg, Addr: addr})
		writeHookReply(w, http.StatusUnprocessableEntity, hookReply{Error: refused.Msg})
		return
	}
	s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: h.CreatedBy, Action: "release.import",
		Target: "project:" + p.ID + "@" + rel.Version.String(), Detail: ev.Release.HTMLURL + " sha256 " + rel.FileSHA256 + " (webhook)", Addr: addr})
	writeHookReply(w, http.StatusCreated, hookReply{Imported: rel.Version.String()})
}

func zipCount(n int) string {
	switch n {
	case 0:
		return "no zip"
	case 1:
		return "one zip"
	}
	return "several zips"
}

// validSignature checks GitHub's "sha256=<hex HMAC of the body>".
func validSignature(secret, header string, body []byte) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(sig, m.Sum(nil))
}

// loadActor is an account and its roles, without a session; nil if it is gone or banned.
func (s *Server) loadActor(r *http.Request, userID int64) *viewer {
	return s.actorFor(r.Context(), userID)
}

func (s *Server) actorFor(ctx context.Context, userID int64) *viewer {
	u, err := s.store.User(ctx, userID)
	if err != nil || u.Banned {
		return nil
	}
	roles, err := s.store.Roles(ctx, u.ID)
	if err != nil {
		return nil
	}
	return &viewer{User: u, Roles: roles, Staff: catalog.IsStaff(roles), Admin: catalog.HasRole(roles, catalog.RoleAdmin), Publisher: catalog.IsStaff(roles) || s.cfg.OpenUploads}
}
