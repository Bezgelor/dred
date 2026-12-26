package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"dred/internal/auth"
	"dred/internal/catalog"
)

// Upload tokens and the upload API (spec 3.3, way 2): a token belongs to one
// project, is shown once, and publishes as the account that made it, through
// the same checks and the same hold rule as an upload by hand.

const (
	tokenPrefix   = "dred_"
	maxTokens     = 10 // active ones per project
	maxTokenName  = 40
	apiTokenLabel = "token "
)

// canPublishAs reports whether actor may publish releases of p right now: still
// allowed to publish, with 2-step verification on, and a staff member or an
// owner of the project. Webhooks and tokens act for an account without a session
// and are checked this way on every use.
func (s *Server) canPublishAs(r *http.Request, actor *viewer, p catalog.Project) bool {
	return s.canPublish(r.Context(), actor, p)
}

func (s *Server) canPublish(ctx context.Context, actor *viewer, p catalog.Project) bool {
	if actor == nil || !actor.Publisher || !(actor.Staff || ownsProject(p, actor.User.ID)) {
		return false
	}
	on, err := s.twoStepOn(ctx, actor.User.ID)
	return err == nil && on
}

type tokensData struct {
	P      catalog.Project
	Tokens []catalog.ProjectToken
	New    string // the token just made, shown this once
	Error  string
	URL    string
}

func (s *Server) renderTokens(w http.ResponseWriter, r *http.Request, status int, p catalog.Project, d tokensData) {
	ts, err := s.store.ProjectTokens(r.Context(), p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.P, d.Tokens, d.URL = p, ts, s.cfg.BaseURL+"/api/v1/projects/"+p.ID+"/releases"
	s.render(w, r, status, "tokens", "Upload tokens", d)
}

func (s *Server) tokensPage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.uploadProject(w, r)
	if !ok {
		return
	}
	s.renderTokens(w, r, http.StatusOK, p, tokensData{})
}

func (s *Server) tokensPost(w http.ResponseWriter, r *http.Request) {
	p, ok := s.uploadProject(w, r)
	if !ok {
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
		name := strings.TrimSpace(r.PostFormValue("name"))
		if name == "" || utf8.RuneCountInString(name) > maxTokenName {
			s.renderTokens(w, r, http.StatusUnprocessableEntity, p, tokensData{Error: "Name: 1 to 40 characters, so you can tell your tokens apart."})
			return
		}
		have, err := s.store.ProjectTokens(r.Context(), p.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		active := 0
		for _, t := range have {
			if t.Active() {
				active++
			}
		}
		if active >= maxTokens {
			s.renderTokens(w, r, http.StatusConflict, p, tokensData{Error: "This project has " + strconv.Itoa(maxTokens) + " working tokens: revoke one first."})
			return
		}
		raw := tokenPrefix + auth.RandomToken(32)
		t, err := s.store.CreateProjectToken(r.Context(), catalog.ProjectToken{ProjectID: p.ID, Name: name, CreatedBy: v.User.ID, CreatedAt: s.now()}, auth.HashToken(raw))
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.audit(r, v.User.ID, "token.create", "project:"+p.ID, "token "+strconv.FormatInt(t.ID, 10)+" "+name)
		s.renderTokens(w, r, http.StatusCreated, p, tokensData{New: raw})
		return
	case "revoke":
		id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
		if err := s.store.RevokeProjectToken(r.Context(), p.ID, id, s.now()); err != nil {
			s.renderTokens(w, r, http.StatusConflict, p, tokensData{Error: "That token is not working or does not exist."})
			return
		}
		s.audit(r, v.User.ID, "token.revoke", "project:"+p.ID, "token "+strconv.FormatInt(id, 10))
	default:
		s.errorPage(w, r, http.StatusBadRequest, "Unknown action", "Reload the page and try again.")
		return
	}
	http.Redirect(w, r, "/p/"+p.ID+"/tokens", http.StatusSeeOther)
}

type uploadReply struct {
	Project    string `json:"project"`
	Version    string `json:"version"`
	State      string `json:"state"` // published, or held for a moderator
	HoldReason string `json:"hold_reason,omitempty"`
	URL        string `json:"url"`
}

// apiUpload is POST /api/v1/projects/{id}/releases with a project token: a
// multipart form (file, channel, changelog, version) or a raw zip body with
// those as query parameters.
func (s *Server) apiUpload(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="dred"`)
		writeJSONError(w, http.StatusUnauthorized, "send the project's upload token as 'Authorization: Bearer <token>'")
		return
	}
	if !s.authLimit.Allow("token:" + s.clientAddr(r)) {
		writeJSONError(w, http.StatusTooManyRequests, "too many attempts from this address")
		return
	}
	t, err := s.store.ProjectTokenByHash(r.Context(), auth.HashToken(strings.TrimSpace(tok)), s.now())
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="dred", error="invalid_token"`)
		writeJSONError(w, http.StatusUnauthorized, "that token is not valid, or was revoked")
		return
	}
	if t.ProjectID != r.PathValue("id") {
		writeJSONError(w, http.StatusForbidden, "that token is for another project")
		return
	}
	p, err := s.store.Project(r.Context(), t.ProjectID)
	if err != nil {
		s.log.Error("api upload project", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	if p.ArchivedAddon() {
		writeJSONError(w, http.StatusConflict, "This addon is archived.")
		return
	}
	if p.Kind != catalog.KindAddon {
		writeJSONError(w, http.StatusConflict, "only addon zips are taken")
		return
	}
	actor := s.loadActor(r, t.CreatedBy)
	if !s.canPublishAs(r, actor, p) {
		writeJSONError(w, http.StatusForbidden, "the account that made this token can no longer publish this project; make a new token")
		return
	}
	limit := int64(s.cfg.MaxUploadMB) << 20
	r.Body = http.MaxBytesReader(w, r.Body, limit+1<<20)
	var data []byte
	in := publishInput{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			writeJSONError(w, bodyStatus(err), "the form could not be read, or the file is larger than the limit")
			return
		}
		defer r.MultipartForm.RemoveAll()
		file, _, err := r.FormFile("file")
		if err != nil {
			writeJSONError(w, http.StatusUnprocessableEntity, "send the zip as the form field 'file'")
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, limit+1))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "the file could not be read")
			return
		}
		in.Channel, in.Changelog, in.WantVersion = catalog.Channel(r.PostFormValue("channel")), strings.TrimSpace(r.PostFormValue("changelog")), strings.TrimSpace(r.PostFormValue("version"))
	} else {
		var err error
		if data, err = io.ReadAll(io.LimitReader(r.Body, limit+1)); err != nil {
			writeJSONError(w, bodyStatus(err), "the body could not be read, or is larger than the limit")
			return
		}
		q := r.URL.Query()
		in.Channel, in.Changelog, in.WantVersion = catalog.Channel(q.Get("channel")), strings.TrimSpace(q.Get("changelog")), strings.TrimSpace(q.Get("version"))
	}
	if int64(len(data)) > limit {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "the file is larger than the "+strconv.Itoa(s.cfg.MaxUploadMB)+" MB limit")
		return
	}
	if len(in.Changelog) > 20000 {
		writeJSONError(w, http.StatusUnprocessableEntity, "changelog: at most 20,000 characters")
		return
	}
	in.Data = data
	addr := apiTokenLabel + t.Name + " " + s.clientAddr(r)
	rel, refused, err := s.publish(r.Context(), p, actor.User.ID, addr, in)
	if err != nil {
		s.log.Error("api upload", "project", p.ID, "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	if refused != nil {
		writeJSONError(w, refused.Status, refused.Msg)
		return
	}
	s.audit(r, actor.User.ID, "release."+releaseAction(rel), "project:"+p.ID+"@"+rel.Version.String(), "sha256 "+rel.FileSHA256+holdNote(rel)+" (token "+strconv.FormatInt(t.ID, 10)+")")
	writeJSON(w, http.StatusCreated, uploadReply{Project: p.ID, Version: rel.Version.String(), State: string(rel.State), HoldReason: rel.HoldReason,
		URL: s.cfg.BaseURL + "/p/" + p.ID + "/v/" + rel.Version.String()})
}

func bodyStatus(err error) int {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}
