package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"dred/internal/catalog"
	"dred/internal/forge"
)

// Mirrors (spec 7.1): a native mod whose source lives on GitHub or another
// outside forge is mirrored read-only onto DRED's forge, and its tags are built
// there like a forge project's. A tag reaches DRED as a release webhook from
// the outside repository, or a moderator's "Build tag"; DRED syncs the mirror,
// waits for the tag, checks it is on the default branch, and starts the native
// workflow. The forge cannot verify a signature made on another host, so a
// mirror's tags are not held to the signed-tag rule: the project was linked by
// a moderator, and every native release is read by a person before it is public.

// mirrorWait is how long DRED waits for a synced mirror to show a tag.
var mirrorWait = time.Minute

// mirrorHistory is how far back on the default branch a mirror's tag may be.
const mirrorHistory = 1000

var mirrorPathRe = regexp.MustCompile(`^/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// mirrorURL checks a repository address a moderator gave: http(s), a host DRED
// mirrors from, /owner/name; it comes back without a trailing .git or slash.
func mirrorURL(raw string, hosts []string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if raw == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("Source repository: the full address of a public repository, such as https://github.com/owner/name.")
	}
	known := false
	for _, h := range hosts {
		known = known || strings.EqualFold(u.Host, h)
	}
	if !known {
		return "", fmt.Errorf("Source repository: DRED mirrors from %s.", strings.Join(hosts, " and "))
	}
	path := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if !mirrorPathRe.MatchString(path) {
		return "", errors.New("Source repository: the address of the repository itself, /owner/name.")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + path, nil
}

// mirrorProject makes p's mirror on the forge and records it.
func (s *Server) mirrorProject(ctx context.Context, p *catalog.Project, source string) error {
	if err := s.forge.EnsureOrg(ctx); err != nil {
		s.log.Error("forge organisation", "err", err)
		return errors.New("The forge is not answering, so the mirror could not be made. Try again shortly.")
	}
	repo, err := s.forge.CreateMirror(ctx, p.ID, source+".git", p.Summary, !p.State.Public())
	switch {
	case errors.Is(err, forge.ErrExists):
		return errors.New("A repository by this project's id is on the forge already.")
	case err != nil:
		s.log.Error("forge mirror", "project", p.ID, "source", source, "err", err)
		return errors.New("The forge could not mirror " + source + ": is it public? Try again shortly.")
	}
	if err := s.store.MirrorProject(ctx, p.ID, source, repo.FullName); err != nil {
		return err
	}
	p.Repo, p.ForgeRepo, p.Discovery = source, repo.FullName, false
	s.ensureBuilds(ctx)
	return nil
}

func mirrored(p catalog.Project) bool { return builtNative(p) && p.Repo != "" }

// buildMirrored syncs a mirror and builds one of its tags as actorID. A
// message comes back when it did not start: with a status of 400 or more it
// was refused, and the refusal is in the audit log.
func (s *Server) buildMirrored(ctx context.Context, p catalog.Project, tag string, actorID int64, addr string) (catalog.Build, int, string) {
	b, status, msg := s.tryMirrored(ctx, p, tag, actorID, addr)
	if status >= 400 {
		s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: actorID, Action: "build.refused", Target: p.ForgeRepo + " " + tag, Detail: msg, Addr: addr})
	}
	return b, status, msg
}

func (s *Server) tryMirrored(ctx context.Context, p catalog.Project, tag string, actorID int64, addr string) (catalog.Build, int, string) {
	if !mirrored(p) {
		return catalog.Build{}, http.StatusConflict, p.ID + " is not a mirrored native mod"
	}
	if !s.canPublish(ctx, s.actorFor(ctx, actorID), p) {
		return catalog.Build{}, http.StatusForbidden, "the account asking for the build cannot publish " + p.ID
	}
	v, err := catalog.ParseVersion(strings.TrimPrefix(tag, "v"))
	if err != nil {
		return catalog.Build{}, http.StatusUnprocessableEntity, "tag " + tag + " is not a version (v1.2.3), so nothing is built"
	}
	_, name, _ := strings.Cut(p.ForgeRepo, "/")
	if err := s.forge.SyncMirror(ctx, name); err != nil {
		s.log.Error("forge mirror sync", "project", p.ID, "err", err)
		return catalog.Build{}, http.StatusBadGateway, "the forge did not sync the mirror"
	}
	var t forge.Tag
	deadline := s.now().Add(mirrorWait)
	for {
		t, err = s.forge.Tag(ctx, name, tag)
		if err == nil || !errors.Is(err, forge.ErrNotFound) || s.now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return catalog.Build{}, http.StatusGatewayTimeout, "gave up waiting for the mirror"
		case <-time.After(time.Second):
		}
	}
	if errors.Is(err, forge.ErrNotFound) {
		return catalog.Build{}, http.StatusUnprocessableEntity, "tag " + tag + " is not in " + p.Repo + " (after syncing the mirror)"
	} else if err != nil {
		s.log.Error("forge tag", "project", p.ID, "tag", tag, "err", err)
		return catalog.Build{}, http.StatusBadGateway, "the forge did not answer about tag " + tag
	}
	repo, err := s.forge.Repo(ctx, name)
	if err != nil {
		s.log.Error("forge repository", "project", p.ID, "err", err)
		return catalog.Build{}, http.StatusBadGateway, "the forge did not answer about the mirror"
	}
	if on, err := s.forge.InHistory(ctx, name, repo.DefaultBranch, t.CommitSHA, mirrorHistory); err != nil {
		s.log.Error("forge compare", "project", p.ID, "tag", tag, "err", err)
		return catalog.Build{}, http.StatusBadGateway, "the forge did not answer about tag " + tag
	} else if !on {
		return catalog.Build{}, http.StatusUnprocessableEntity, fmt.Sprintf("tag %s is not among the newest %d commits of %s; releases are built from the default branch", tag, mirrorHistory, repo.DefaultBranch)
	}
	return s.queueBuild(ctx, p, tag, t.CommitSHA, v, actorID, addr)
}

// buildMirroredLater runs buildMirrored after the request has been answered:
// a sync takes longer than a webhook waits.
func (s *Server) buildMirroredLater(p catalog.Project, tag string, actorID int64, addr string) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), mirrorWait+time.Minute)
		defer cancel()
		if _, status, msg := s.buildMirrored(ctx, p, tag, actorID, addr); status >= 400 {
			s.log.Warn("mirror build not started", "project", p.ID, "tag", tag, "why", msg)
		}
	}()
}

// buildTag is a moderator's "Build tag" for a mirrored native mod.
func (s *Server) buildTag(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	if !mirrored(p) {
		s.errorPage(w, r, http.StatusConflict, "Not a mirror", "Only a mirrored native mod is built by hand; a project on the forge is built from a signed tag.")
		return
	}
	tag := strings.TrimSpace(r.PostFormValue("tag"))
	if _, err := catalog.ParseVersion(strings.TrimPrefix(tag, "v")); err != nil || len(tag) > 64 {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "Not a version tag", "Give a tag such as v1.2.3.")
		return
	}
	actor := viewerFrom(r).User.ID
	s.audit(r, actor, "build.request", "project:"+p.ID, "tag "+tag+" of "+p.Repo)
	s.buildMirroredLater(p, tag, actor, s.clientAddr(r))
	http.Redirect(w, r, "/p/"+p.ID+"/edit?building="+url.QueryEscape(tag)+"#native", http.StatusSeeOther)
}
