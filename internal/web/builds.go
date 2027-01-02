package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"dred/internal/addonzip"
	"dred/internal/auth"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/forge"
)

// Builds on the forge (spec 7). A signed tag pushed to a project's forge
// repository reaches DRED through the projects' organisation's webhook. DRED
// checks it (signed, on the default branch, pushed by an owner), records a
// build and starts its own workflow, which lives in a private organisation
// only the forge's administrators can change: what a build runs is DRED's,
// never an author's. The job holds one secret, a token for that build alone:
// it fetches the tagged source from DRED with it and sends the result back,
// which DRED publishes as the owner who pushed the tag, through the same
// checks, scan, hold rules and signing as an upload.

// buildTTL is how long a build's token works, queue time included.
const buildTTL = 6 * time.Hour

const (
	maxSourceArchive = 100 << 20
	maxBuildLog      = 1 << 20
)

// buildWorkflow is DRED's build recipe for an addon: the tagged source, its
// dot-files left out, zipped in the folder its toc.xml names. The runner's
// image (label forge.build_label) is the pinned toolchain: sh, curl, tar, zip.
// Inputs reach the script as variables, never as text inside it.
const buildWorkflow = `# DRED's build workflow (spec 7). DRED writes this file and puts it back if it is changed.
on:
  workflow_dispatch:
    inputs:
      build:
        description: DRED's build id
        required: true
      folder:
        description: the addon folder, from toc.xml
        required: true
      dred:
        description: DRED's address
        required: true
      token:
        description: this build's one-time token
        required: true
jobs:
  build:
    runs-on: %s
    steps:
      - name: Build
        env:
          DRED_URL: ${{ inputs.dred }}
          BUILD: ${{ inputs.build }}
          FOLDER: ${{ inputs.folder }}
          TOKEN: ${{ inputs.token }}
        run: |
          set -u
          cat > build.sh <<'EOS'
          set -eu
          curl -fsS -H "Authorization: Bearer $TOKEN" -o src.tar.gz "$DRED_URL/forge/builds/$BUILD/source"
          sha256sum src.tar.gz
          mkdir src out
          tar -xzf src.tar.gz -C src --strip-components=1
          mv src "out/$FOLDER"
          find "out/$FOLDER" -mindepth 1 -name '.*' -prune -exec rm -rf {} +
          (cd out && zip -X -q -r ../release.zip "$FOLDER")
          sha256sum release.zip
          EOS
          if sh build.sh > build.log 2>&1; then
            cat build.log
            curl -fsS -H "Authorization: Bearer $TOKEN" -F file=@release.zip -F log=@build.log "$DRED_URL/forge/builds/$BUILD/result"
          else
            cat build.log
            curl -fsS -H "Authorization: Bearer $TOKEN" -F failed=1 -F log=@build.log "$DRED_URL/forge/builds/$BUILD/result"
            exit 1
          fi
`

func (s *Server) buildsOn() bool { return s.forge != nil && s.cfg.Forge.HookSecret != "" }

// ensureBuilds sets up the builder repository and the webhook once the forge
// answers; until it has worked, each new forge project tries again.
func (s *Server) ensureBuilds(ctx context.Context) {
	if !s.buildsOn() {
		return
	}
	s.buildsMu.Lock()
	defer s.buildsMu.Unlock()
	if s.buildsReady {
		return
	}
	if err := s.forge.EnsureBuilder(ctx, s.cfg.Forge.BuildOrg, s.builderWorkflows()); err != nil {
		s.log.Error("forge builder repository", "err", err)
		return
	}
	if err := s.forge.EnsureHook(ctx, s.cfg.BaseURL+"/hooks/forge", s.cfg.Forge.HookSecret); err != nil {
		s.log.Error("forge webhook", "err", err)
		return
	}
	s.buildsReady = true
}

type buildReply struct {
	Build   int64  `json:"build,omitempty"`
	Release string `json:"release,omitempty"`
	State   string `json:"state,omitempty"`
	Skipped string `json:"skipped,omitempty"`
	Error   string `json:"error,omitempty"`
}

func writeBuildReply(w http.ResponseWriter, status int, b buildReply) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(b)
}

// forgeHook receives the forge's push deliveries; a new tag starts a build.
func (s *Server) forgeHook(w http.ResponseWriter, r *http.Request) {
	if !s.buildsOn() {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hookBodyLimit))
	if err != nil {
		writeBuildReply(w, http.StatusRequestEntityTooLarge, buildReply{Error: "body too large"})
		return
	}
	if !validSignature(s.cfg.Forge.HookSecret, r.Header.Get("X-Hub-Signature-256"), body) {
		s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), Action: "hook.refused", Target: "forge", Detail: "bad signature", Addr: s.clientAddr(r)})
		writeBuildReply(w, http.StatusUnauthorized, buildReply{Error: "bad signature"})
		return
	}
	if ev := r.Header.Get("X-Forgejo-Event"); ev != "push" {
		writeBuildReply(w, http.StatusAccepted, buildReply{Skipped: "only pushes of tags start builds"})
		return
	}
	var ev struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Repository struct {
			FullName      string `json:"full_name"`
			Name          string `json:"name"`
			DefaultBranch string `json:"default_branch"`
		} `json:"repository"`
		Pusher struct {
			Login string `json:"login"`
		} `json:"pusher"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		writeBuildReply(w, http.StatusBadRequest, buildReply{Error: "not a push event"})
		return
	}
	tag, isTag := strings.CutPrefix(ev.Ref, "refs/tags/")
	if !isTag || strings.Trim(ev.After, "0") == "" {
		writeBuildReply(w, http.StatusAccepted, buildReply{Skipped: "not a new tag"})
		return
	}
	b, status, msg := s.startBuild(r, ev.Repository.FullName, ev.Repository.Name, ev.Repository.DefaultBranch, tag, ev.Pusher.Login)
	if msg != "" {
		if status >= 400 {
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), Action: "build.refused", Target: ev.Repository.FullName + " " + tag, Detail: msg, Addr: s.clientAddr(r)})
			writeBuildReply(w, status, buildReply{Error: msg})
		} else {
			writeBuildReply(w, status, buildReply{Build: b.ID, Skipped: msg})
		}
		return
	}
	writeBuildReply(w, http.StatusCreated, buildReply{Build: b.ID, State: string(b.State)})
}

// startBuild checks a pushed tag and starts its build. A message comes back
// when it did not start: with a status of 400 or more it was refused.
func (s *Server) startBuild(r *http.Request, fullName, repo, branch, tag, pusher string) (catalog.Build, int, string) {
	ctx := r.Context()
	if fullName != s.cfg.Forge.Org+"/"+repo {
		return catalog.Build{}, http.StatusAccepted, "not a project's repository"
	}
	p, err := s.store.Project(ctx, repo)
	if err != nil || p.ForgeRepo != fullName {
		return catalog.Build{}, http.StatusNotFound, "no project on DRED has this repository"
	}
	if p.ArchivedAddon() {
		return catalog.Build{}, http.StatusAccepted, "the addon is archived"
	}
	if p.Kind != catalog.KindAddon && !builtNative(p) {
		return catalog.Build{}, http.StatusAccepted, "builds of " + string(p.Kind) + " projects are not ready yet"
	}
	if p.Repo != "" {
		// A mirror: its tags arrive by sync, not by an author's push (mirror.go).
		return catalog.Build{}, http.StatusAccepted, "a mirror of " + p.Repo + "; its tags are built when DRED syncs it"
	}
	v, err := catalog.ParseVersion(strings.TrimPrefix(tag, "v"))
	if err != nil {
		return catalog.Build{}, http.StatusAccepted, "tag " + tag + " is not a version (v1.2.3), so nothing is built"
	}
	u, err := s.store.UserByHandle(ctx, pusher)
	actor := (*viewer)(nil)
	if err == nil {
		actor = s.loadActor(r, u.ID)
	}
	if actor == nil || !s.canPublishAs(r, actor, p) {
		return catalog.Build{}, http.StatusForbidden, "tag " + tag + " was pushed by " + pusher + ", who cannot publish " + p.ID + " on DRED"
	}
	t, err := s.forge.Tag(ctx, repo, tag)
	if err != nil {
		s.log.Error("forge tag", "project", p.ID, "tag", tag, "err", err)
		return catalog.Build{}, http.StatusBadGateway, "the forge did not answer about tag " + tag
	}
	if !t.Signed && !s.cfg.Forge.UnsignedTags {
		why := t.Reason
		if why == "" {
			why = "not verified"
		}
		return catalog.Build{}, http.StatusUnprocessableEntity, "tag " + tag + " is not signed with a key the forge verifies (" + why + "); sign it (git tag -s) and push it again"
	}
	if !s.cfg.Forge.UnsignedTags && !s.signerCanPublish(r, p, t.SignerEmail) {
		return catalog.Build{}, http.StatusForbidden, "tag " + tag + " is signed by " + t.SignerEmail + ", who cannot publish " + p.ID + " on DRED"
	}
	if on, err := s.forge.OnBranch(ctx, repo, branch, t.CommitSHA); err != nil {
		s.log.Error("forge compare", "project", p.ID, "tag", tag, "err", err)
		return catalog.Build{}, http.StatusBadGateway, "the forge did not answer about tag " + tag
	} else if !on {
		return catalog.Build{}, http.StatusUnprocessableEntity, "tag " + tag + " is not on " + branch + "; releases are built from the default branch"
	}
	return s.queueBuild(ctx, p, tag, t.CommitSHA, v, actor.User.ID, s.clientAddr(r))
}

// byHand is why a build does not start by itself on a DRED without runners.
const byHand = "this DRED starts builds by hand for now: ask an administrator to build the tag"

func (s *Server) nativeRunner() bool {
	return s.buildsOn() || (s.forge != nil && len(s.cfg.Forge.NativeCommand) > 0)
}

// GitHub Actions receives only public parameters. Other private dispatchers
// retain the original token-on-stdin protocol.
func (s *Server) dispatchNative(ctx context.Context, workflow string, inputs map[string]string) error {
	command := s.cfg.Forge.NativeCommand
	inputs["recipe"] = strings.TrimSuffix(strings.TrimPrefix(workflow, "native-"), ".yml")
	payload := inputs
	if s.cfg.Forge.Actions != nil {
		payload = map[string]string{}
		for _, k := range []string{"build", "recipe", "version", "files"} {
			payload[k] = inputs[k]
		}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "DRED_ACTIONS_TOKEN=" + os.Getenv("DRED_ACTIONS_TOKEN")}
	cmd.Stdin = bytes.NewReader(data)
	if s.cfg.Forge.Actions == nil {
		return cmd.Run()
	}
	out, err := cmd.Output()
	if err != nil {
		return errors.New("GitHub Actions dispatch failed")
	}
	run := strings.TrimSpace(string(out))
	id, err := parseID(inputs["build"])
	if err != nil || !config.RunID(run) || inputs["token"] == "" {
		return errors.New("invalid GitHub Actions dispatch response")
	}
	return s.store.SwapBuildCredential(ctx, id, auth.HashToken(inputs["token"]), actionsRun(run), s.now().Add(-buildTTL))
}

// queueBuild records a build of a checked tag and starts the class's
// workflow on the forge.
func (s *Server) queueBuild(ctx context.Context, p catalog.Project, tag, commit string, v catalog.Version, actorID int64, addr string) (catalog.Build, int, string) {
	external := mirrored(p) && len(s.cfg.Forge.NativeCommand) > 0
	if !external && !s.buildsOn() {
		return catalog.Build{}, http.StatusConflict, byHand
	}
	b, workflow, inputs, status, msg := s.recordBuild(ctx, p, tag, commit, v, actorID, false, 0)
	if msg != "" {
		return b, status, msg
	}
	var run int64
	var err error
	if external {
		err = s.dispatchNative(ctx, workflow, inputs)
	} else {
		run, err = s.forge.Dispatch(ctx, s.cfg.Forge.BuildOrg, workflow, inputs)
	}
	if err != nil {
		s.log.Error("build dispatch", "project", p.ID, "build", b.ID, "err", err)
		b.State, b.Message, b.FinishedAt = catalog.BuildFailed, "the runner did not start the build", s.now()
		s.store.UpdateBuild(ctx, b)
		return b, http.StatusBadGateway, b.Message
	}
	detail := fmt.Sprintf("tag %s commit %s, native command", tag, commit)
	if !external {
		detail = fmt.Sprintf("tag %s commit %s, forge run %d", tag, commit, run)
		b.RunID = run
		if err := s.store.UpdateBuild(ctx, b); err != nil {
			s.log.Error("build", "build", b.ID, "err", err)
		}
	}
	s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: actorID, Action: "build.start",
		Target: "project:" + p.ID + "@" + v.String(), Detail: detail, Addr: addr})
	return b, http.StatusCreated, ""
}

// recordBuild records a build of a checked tag: the workflow that makes it and
// that workflow's inputs, its one-time token among them. With again set, a tag
// whose build did not succeed is built anew.
func (s *Server) recordBuild(ctx context.Context, p catalog.Project, tag, commit string, v catalog.Version, actorID int64, again bool, failedID int64) (catalog.Build, string, map[string]string, int, string) {
	_, repo, _ := strings.Cut(p.ForgeRepo, "/")
	workflow, inputs := forge.BuildWorkflow, map[string]string{}
	if p.Kind == catalog.KindNative {
		var status int
		var msg string
		if workflow, inputs, status, msg = s.nativeDispatch(ctx, p, v); msg != "" {
			return catalog.Build{}, "", nil, status, msg
		}
	} else {
		toc, err := s.forge.File(ctx, repo, "toc.xml", commit)
		if errors.Is(err, forge.ErrNotFound) {
			return catalog.Build{}, "", nil, http.StatusUnprocessableEntity, "no toc.xml at the top of the repository at " + tag
		} else if err != nil {
			s.log.Error("forge file", "project", p.ID, "tag", tag, "err", err)
			return catalog.Build{}, "", nil, http.StatusBadGateway, "the forge did not answer about tag " + tag
		}
		folder, err := addonzip.TocName(toc)
		if err != nil {
			return catalog.Build{}, "", nil, http.StatusUnprocessableEntity, err.Error()
		}
		inputs["folder"] = folder
	}
	raw := auth.RandomToken(32)
	nb := catalog.Build{ProjectID: p.ID, Tag: tag, CommitSHA: commit, Version: v.String(), ActorID: actorID, State: catalog.BuildQueued, CreatedAt: s.now()}
	var b catalog.Build
	var err error
	if failedID == 0 {
		b, err = s.store.CreateBuild(ctx, nb, auth.HashToken(raw))
	}
	if failedID != 0 || (again && errors.Is(err, catalog.ErrConflict)) {
		nb.ID = failedID
		b, err = s.store.RestartBuild(ctx, nb, auth.HashToken(raw))
	}
	if errors.Is(err, catalog.ErrConflict) {
		return catalog.Build{}, "", nil, http.StatusOK, "tag " + tag + " has been built already; a release is never replaced, so raise the version"
	} else if err != nil {
		s.log.Error("build", "project", p.ID, "err", err)
		return catalog.Build{}, "", nil, http.StatusInternalServerError, "server error"
	}
	inputs["build"], inputs["dred"], inputs["token"] = strconv.FormatInt(b.ID, 10), s.cfg.BaseURL, raw
	return b, workflow, inputs, http.StatusCreated, ""
}

// signerCanPublish reports whether the key that signed a tag belongs to a
// forge account of DRED's (its noreply address names the handle) that may
// publish p: a key on someone else's account does not stand for an owner.
func (s *Server) signerCanPublish(r *http.Request, p catalog.Project, email string) bool {
	handle, ok := strings.CutSuffix(email, s.forgeEmail(catalog.User{}))
	if !ok || handle == "" {
		return false
	}
	u, err := s.store.UserByHandle(r.Context(), handle)
	if err != nil {
		return false
	}
	actor := s.loadActor(r, u.ID)
	return actor != nil && s.canPublishAs(r, actor, p)
}

// buildFromToken finds the build the request's bearer token belongs to, if it
// is the one in the path, still open and not expired.
func (s *Server) buildFromToken(w http.ResponseWriter, r *http.Request) (catalog.Build, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	b, err := s.store.BuildByToken(r.Context(), auth.HashToken(strings.TrimSpace(tok)))
	if !ok || err != nil || strconv.FormatInt(b.ID, 10) != r.PathValue("id") {
		writeBuildReply(w, http.StatusUnauthorized, buildReply{Error: "not this build's token"})
		return b, false
	}
	if b.State.Done() || s.now().After(b.CreatedAt.Add(buildTTL)) {
		writeBuildReply(w, http.StatusGone, buildReply{Error: "this build is over"})
		return b, false
	}
	return b, true
}

// buildSource gives the job the tagged commit's source, and records its hash.
func (s *Server) buildSource(w http.ResponseWriter, r *http.Request) {
	b, ok := s.buildFromToken(w, r)
	if !ok {
		return
	}
	p, err := s.store.Project(r.Context(), b.ProjectID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_, repo, _ := strings.Cut(p.ForgeRepo, "/")
	src, err := s.forge.Archive(r.Context(), repo, b.CommitSHA)
	if err != nil {
		s.log.Error("forge archive", "build", b.ID, "err", err)
		writeBuildReply(w, http.StatusBadGateway, buildReply{Error: "the forge did not give the source"})
		return
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, maxSourceArchive+1))
	if err != nil || len(data) > maxSourceArchive {
		writeBuildReply(w, http.StatusBadGateway, buildReply{Error: "the source archive could not be read, or is over 100 MB"})
		return
	}
	sum := sha256.Sum256(data)
	b.State, b.SourceSHA256 = catalog.BuildRunning, hex.EncodeToString(sum[:])
	if err := s.store.UpdateBuild(r.Context(), b); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-DRED-Source-SHA256", b.SourceSHA256)
	w.Write(data)
}

// buildResult takes the job's zip and log, and publishes the release.
func (s *Server) buildResult(w http.ResponseWriter, r *http.Request) {
	b, ok := s.buildFromToken(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if b.State != catalog.BuildRunning {
		writeBuildReply(w, http.StatusConflict, buildReply{Error: "fetch the source first"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.MaxUploadMB)<<20+maxBuildLog+64<<10)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeBuildReply(w, bodyStatus(err), buildReply{Error: "a form with file and log, at most the upload limit"})
		return
	}
	finish := func(state catalog.BuildState, msg string) {
		b.State, b.Message, b.FinishedAt = state, msg, s.now()
		if err := s.store.UpdateBuild(ctx, b); err != nil {
			s.log.Error("build", "build", b.ID, "err", err)
		}
		s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: b.ActorID, Action: "build." + string(state),
			Target: "project:" + b.ProjectID + "@" + b.Version, Detail: fmt.Sprintf("build %d: %s", b.ID, msg), Addr: "forge-build"})
	}
	logText := r.FormValue("log")
	if f, _, err := r.FormFile("log"); err == nil {
		data, _ := io.ReadAll(io.LimitReader(f, maxBuildLog))
		f.Close()
		logText = string(data)
	}
	if logText != "" {
		if sum, _, err := s.blobs.Put(strings.NewReader(logText), ".log"); err == nil {
			b.LogSHA256 = sum
		} else {
			s.log.Error("build log", "build", b.ID, "err", err)
		}
	}
	if r.FormValue("failed") != "" {
		finish(catalog.BuildFailed, "The runner reported a failure.")
		writeBuildReply(w, http.StatusOK, buildReply{Build: b.ID, State: string(b.State)})
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeBuildReply(w, http.StatusBadRequest, buildReply{Error: "no file"})
		return
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p, err := s.store.Project(ctx, b.ProjectID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var rel catalog.Release
	var refused *refusal
	if p.Kind == catalog.KindNative {
		rel, refused, err = s.publishNative(ctx, p, b, data)
	} else {
		rel, refused, err = s.publish(ctx, p, b.ActorID, "forge-build", publishInput{
			Data: data, Changelog: s.forgeAddonNotes(r, p, b), WantVersion: b.Version,
			WantedBy: "The tag " + b.Tag, SourceURL: s.cfg.Forge.URL + "/" + p.ForgeRepo + "/src/commit/" + b.CommitSHA,
		})
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if refused != nil {
		finish(catalog.BuildFailed, refused.Msg)
		writeBuildReply(w, refused.Status, buildReply{Build: b.ID, State: string(b.State), Error: refused.Msg})
		return
	}
	b.ReleaseID = rel.ID
	msg := "published " + rel.Version.String()
	switch rel.State {
	case catalog.ReleaseHeld:
		msg = rel.Version.String() + " is held for a moderator: " + rel.HoldReason
	case catalog.ReleaseChecking:
		msg = rel.Version.String() + " is in the virus scan queue"
	}
	finish(catalog.BuildSucceeded, msg)
	writeBuildReply(w, http.StatusCreated, buildReply{Build: b.ID, State: string(b.State), Release: rel.Version.String()})
}

// releaseBuild is the forge build that made a release, if it was built there.
func (s *Server) releaseBuild(ctx context.Context, rel catalog.Release) (catalog.Build, bool) {
	b, err := s.store.BuildByRelease(ctx, rel.ID)
	if err != nil {
		if !errors.Is(err, catalog.ErrNotFound) {
			s.log.Error("build of a release", "release", rel.ID, "err", err)
		}
		return b, false
	}
	return b, true
}

// commitURL is a commit's page on the forge.
func (s *Server) commitURL(projectID, commit string) string {
	return s.cfg.Forge.URL + "/" + s.cfg.Forge.Org + "/" + projectID + "/commit/" + commit
}
