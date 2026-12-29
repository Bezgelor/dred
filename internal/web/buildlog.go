package web

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"dred/internal/catalog"
)

func buildLogPath(b catalog.Build) string {
	return fmt.Sprintf("/p/%s/builds/%d/log", b.ProjectID, b.ID)
}

// projectBuild binds a build number to the project in the URL before disclosing
// anything about it. A failed build has no release to authorize against.
func (s *Server) projectBuild(w http.ResponseWriter, r *http.Request) (catalog.Project, catalog.Build, bool) {
	var p catalog.Project
	var b catalog.Build
	id, err := parseID(r.PathValue("build"))
	if err == nil && id > 0 && viewerFrom(r) != nil {
		p, err = s.store.Project(r.Context(), r.PathValue("id"))
		if err == nil && s.privileged(r, p) {
			b, err = s.store.Build(r.Context(), id)
			if err == nil && b.ProjectID == p.ID {
				return p, b, true
			}
		}
		if err != nil && !errors.Is(err, catalog.ErrNotFound) {
			s.serverError(w, r, err)
			return p, b, false
		}
	}
	http.NotFound(w, r)
	return p, b, false
}

func (s *Server) privateBuildLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, b, ok := s.projectBuild(w, r); ok {
		s.serveBuildLog(w, r, b)
	}
}

func (s *Server) serveBuildLog(w http.ResponseWriter, r *http.Request, b catalog.Build) {
	if b.LogSHA256 == "" {
		http.NotFound(w, r)
		return
	}
	f, err := s.blobs.Open(b.LogSHA256, ".log")
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.log.Error("build log missing", "build", b.ID, "err", err)
		http.Error(w, "log unavailable", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.Copy(w, f)
}

// Bound both lines and bytes. A single line can be the entire log. Keep the
// result as plain text so html/template escapes output from untrusted code.
func (s *Server) buildLogTail(b catalog.Build) string {
	const limit = 16 << 10
	f, err := s.blobs.Open(b.LogSHA256, ".log")
	if err != nil {
		s.log.Warn("build log preview", "build", b.ID, "err", err)
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	data, err := io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-limit), limit))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-40):], "\n")
}

func (s *Server) canRetry(v *viewer, p catalog.Project) bool {
	return v.Admin && mirrored(p) && ownsProject(p, v.User.ID) && s.cfg.Forge.CircleCI != nil && len(s.cfg.Forge.NativeCommand) > 0
}

func (s *Server) retryBuild(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, b, ok := s.projectBuild(w, r)
	if !ok {
		return
	}
	v := viewerFrom(r)
	if !s.canRetry(v, p) || b.State != catalog.BuildFailed {
		s.errorPage(w, r, http.StatusConflict, "Cannot retry this build", "Refresh the queue to check the current build status.")
		return
	}
	if _, err := s.buildByHand(r.Context(), v.User, p.ID, b.Tag, b.ID); err != nil {
		s.log.Error("retry build", "build", b.ID, "err", err)
		s.errorPage(w, r, http.StatusConflict, "Cannot retry this build", "Check the tag and the current build status before trying again.")
		return
	}
	http.Redirect(w, r, "/staff/queue#upstream", http.StatusSeeOther)
}
