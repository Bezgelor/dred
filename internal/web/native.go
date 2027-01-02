package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dred/internal/catalog"
	"dred/internal/github"
)

// Native client mods built by DRED (spec 1.4). A moderator sets how a native
// project kept on the forge is built: one of DRED's recipes, the client build
// it targets, and the files it installs. A signed tag then builds it like an
// addon (builds.go), with the recipe's workflow on the native runners; DRED
// packs the declared files under their client-folder names, lists each with
// its hash, and holds every release for a person, who sees the source diff
// against the release before.

// nativeRecipe is one of DRED's ways of building a native mod.
type nativeRecipe struct {
	Name     string
	Workflow string // the workflow file in the builder repository
	About    string // for the settings form
}

// nativeHold is why every native release waits for a person (spec 1.4, rule 3).
const nativeHold = "a native client mod: every release is reviewed by a person (spec 1.4)"

//go:embed recipes
var recipeFiles embed.FS

var nativeRecipes = []nativeRecipe{{
	Name:     "meson-mingw64",
	Workflow: "native-meson-mingw64.yml",
	About:    "Meson and Ninja, cross-compiled for 64-bit Windows with MinGW-w64; the project's tests run (Wine is there for those that need it). meson.build must declare the tag's version. Built in the directory build/.",
}}

// nativeWorkflow runs a recipe on the forge's native runners: %[1]s is the
// recipe's name, %[2]s the runner label and %[3]s its script, recipes/NAME.sh.
const nativeWorkflow = `# DRED's native build workflow, recipe %[1]s (spec 1.4). DRED writes this file and puts it back if it is changed.
on:
  workflow_dispatch:
    inputs:
      build:
        description: DRED's build id
        required: true
      dred:
        description: DRED's address
        required: true
      token:
        description: this build's one-time token
        required: true
      version:
        description: the tag's version, which the source must declare
        required: true
      files:
        description: the built files to send back, space separated
        required: true
jobs:
  build:
    runs-on: %[2]s
    steps:
      - name: Build
        env:
          DRED_URL: ${{ inputs.dred }}
          BUILD: ${{ inputs.build }}
          TOKEN: ${{ inputs.token }}
          VERSION: ${{ inputs.version }}
          FILES: ${{ inputs.files }}
        run: |
          set -u
          cat > build.sh <<'EOS'
%[3]s
          EOS
          if curl -fsS -H "Authorization: Bearer $TOKEN" -o src.tar.gz "$DRED_URL/forge/builds/$BUILD/source" && sh build.sh > build.log 2>&1; then
            cat build.log
            curl -fsS -H "Authorization: Bearer $TOKEN" -F file=@release.zip -F log=@build.log "$DRED_URL/forge/builds/$BUILD/result"
          else
            touch build.log
            cat build.log
            curl -fsS -H "Authorization: Bearer $TOKEN" -F failed=1 -F log=@build.log "$DRED_URL/forge/builds/$BUILD/result"
            exit 1
          fi
`

// workflow is the recipe as a workflow file for the runners with that label.
func (r nativeRecipe) workflow(label string) string {
	script, err := recipeFiles.ReadFile("recipes/" + r.Name + ".sh")
	if err != nil {
		panic(err) // embedded with the binary
	}
	const indent = "          "
	return fmt.Sprintf(nativeWorkflow, r.Name, label, indent+strings.ReplaceAll(strings.TrimRight(string(script), "\n"), "\n", "\n"+indent))
}

func recipeNamed(name string) (nativeRecipe, bool) {
	for _, r := range nativeRecipes {
		if r.Name == name {
			return r, true
		}
	}
	return nativeRecipe{}, false
}

// builderWorkflows is every workflow file DRED keeps in the builder repository.
func (s *Server) builderWorkflows() map[string]string {
	w := map[string]string{"build.yml": fmt.Sprintf(buildWorkflow, s.cfg.Forge.BuildLabel)}
	for _, r := range nativeRecipes {
		w[r.Workflow] = r.workflow(s.cfg.Forge.NativeLabel)
	}
	return w
}

const maxNativeFiles = 20

// nativePathRe is a relative path of plain names: no spaces, no "..", nothing
// a shell or the client folder could read two ways.
var nativePathRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// parseNativeFiles reads the settings form's file list, one "from -> to" a line.
func parseNativeFiles(text string) ([]catalog.NativeFile, error) {
	var out []catalog.NativeFile
	from, to := map[string]bool{}, map[string]bool{}
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		a, b, ok := strings.Cut(line, "->")
		a, b = strings.TrimSpace(a), strings.TrimSpace(b)
		if !ok || a == "" || b == "" {
			return nil, fmt.Errorf("Files, line %d: write it as build/version.dll -> version.dll.", i+1)
		}
		for _, p := range []string{a, b} {
			if !nativePathRe.MatchString(p) || len(p) > 200 {
				return nil, fmt.Errorf("Files, line %d: %q is not a plain relative path (letters, digits, dot, dash, underscore and /).", i+1, p)
			}
		}
		if lower := strings.ToLower(b); from[a] || to[lower] {
			return nil, fmt.Errorf("Files, line %d: each file and each name in the client folder once.", i+1)
		} else {
			from[a], to[lower] = true, true
		}
		out = append(out, catalog.NativeFile{From: a, To: b})
	}
	if len(out) == 0 || len(out) > maxNativeFiles {
		return nil, fmt.Errorf("Files: one to %d files.", maxNativeFiles)
	}
	return out, nil
}

func nativeFilesText(fs []catalog.NativeFile) string {
	var b strings.Builder
	for _, f := range fs {
		b.WriteString(f.From + " -> " + f.To + "\n")
	}
	return b.String()
}

// nativeForm is the moderators' build settings form on the edit page.
type nativeForm struct {
	Recipe      string
	ClientBuild string
	Files       string
	Mirror      string // the source repository to mirror, for a project not yet on the forge
	Error       string
	Saved       bool
	// Shown, not posted: where the source is, and a mirror's webhook (mirror.go).
	OnForge  bool
	ByHand   bool // no runners: an administrator starts each build
	Mirrored string
	Hook     *catalog.ProjectHook
	HookURL  string
	Hosts    []string
}

// builtNative reports whether p is a native mod DRED builds (not a discovery listing).
func builtNative(p catalog.Project) bool {
	return p.Kind == catalog.KindNative && !p.Discovery && p.ForgeRepo != ""
}

func (s *Server) loadNativeForm(ctx context.Context, p catalog.Project) *nativeForm {
	if p.Kind != catalog.KindNative || s.forge == nil {
		return nil
	}
	f := &nativeForm{Recipe: nativeRecipes[0].Name, ClientBuild: "16042"}
	if nb, err := s.store.NativeBuild(ctx, p.ID); err == nil {
		f = &nativeForm{Recipe: nb.Recipe, ClientBuild: strconv.Itoa(nb.ClientBuild), Files: nativeFilesText(nb.Files), Saved: true}
	} else if !errors.Is(err, catalog.ErrNotFound) {
		s.log.Error("native build settings", "project", p.ID, "err", err)
	}
	s.fillNativeForm(ctx, p, f)
	return f
}

// fillNativeForm adds what the form shows but does not post.
func (s *Server) fillNativeForm(ctx context.Context, p catalog.Project, f *nativeForm) {
	f.OnForge, f.ByHand, f.Hosts = p.ForgeRepo != "", !s.nativeRunner(), s.cfg.Forge.MirrorHosts
	if p.ForgeRepo != "" && p.Repo != "" {
		f.Mirrored, f.HookURL = p.Repo, s.hookURL(p.ID)
		if h, err := s.store.ProjectHook(ctx, p.ID); err == nil {
			f.Hook = &h
		}
	}
}

// saveNative sets a native project's build, for moderators.
func (s *Server) saveNative(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	if p.Kind != catalog.KindNative || s.forge == nil {
		s.errorPage(w, r, http.StatusConflict, "Not a native mod", "Build settings belong to a native client mod, and DRED builds only with its forge.")
		return
	}
	g := r.PostFormValue
	f := nativeForm{Recipe: g("recipe"), ClientBuild: strings.TrimSpace(g("client_build")), Files: g("files"), Mirror: strings.TrimSpace(g("mirror"))}
	s.fillNativeForm(r.Context(), p, &f)
	var mirror string
	nb := catalog.NativeBuild{ProjectID: p.ID, Recipe: f.Recipe, UpdatedBy: viewerFrom(r).User.ID, UpdatedAt: s.now()}
	var err error
	if _, known := recipeNamed(f.Recipe); !known {
		err = errors.New("Recipe: choose one of DRED's.")
	} else if nb.ClientBuild, err = strconv.Atoi(f.ClientBuild); err != nil || nb.ClientBuild < 1 || nb.ClientBuild > 1_000_000 {
		err = errors.New("Client build: the build number the mod targets, such as 16042.")
	} else if nb.Files, err = parseNativeFiles(f.Files); err == nil && p.ForgeRepo == "" {
		mirror, err = mirrorURL(f.Mirror, s.cfg.Forge.MirrorHosts)
	}
	if err == nil && p.ForgeRepo == "" {
		// A discovery listing becomes a project DRED builds: its source is
		// mirrored onto the forge, and it keeps its id (spec 1.4.1).
		if err = s.mirrorProject(r.Context(), &p, mirror); err == nil {
			s.audit(r, nb.UpdatedBy, "project.mirror", "project:"+p.ID, mirror+" mirrored as "+p.ForgeRepo)
		}
	}
	if err == nil {
		err = s.store.SetNativeBuild(r.Context(), nb)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.audit(r, nb.UpdatedBy, "native.settings", "project:"+p.ID, fmt.Sprintf("%s, client %d, files: %s", nb.Recipe, nb.ClientBuild, strings.TrimSpace(strings.ReplaceAll(nativeFilesText(nb.Files), "\n", "; "))))
		http.Redirect(w, r, "/p/"+p.ID+"/edit#native", http.StatusSeeOther)
		return
	}
	f.Error = err.Error()
	shots, _ := s.store.Screenshots(r.Context(), p.ID)
	s.renderEdit(w, r, http.StatusUnprocessableEntity, editData{P: p, F: formFromProject(p), Lock: s.editLocked(r, p), Shots: shots, Native: &f, Recipes: nativeRecipes})
}

// nativeDispatch is what startBuild needs to build a native project: the
// recipe's workflow and its inputs, or a refusal for the author.
func (s *Server) nativeDispatch(ctx context.Context, p catalog.Project, v catalog.Version) (string, map[string]string, int, string) {
	nb, err := s.store.NativeBuild(ctx, p.ID)
	if errors.Is(err, catalog.ErrNotFound) {
		return "", nil, http.StatusUnprocessableEntity, "a moderator has not yet set how " + p.ID + " is built (recipe and files); ask on the project's page, then push the tag again"
	} else if err != nil {
		s.log.Error("native build settings", "project", p.ID, "err", err)
		return "", nil, http.StatusInternalServerError, "server error"
	}
	rc, ok := recipeNamed(nb.Recipe)
	if !ok {
		return "", nil, http.StatusUnprocessableEntity, "the build recipe " + nb.Recipe + " is no longer DRED's; a moderator needs to choose another"
	}
	from := make([]string, len(nb.Files))
	for i, f := range nb.Files {
		from[i] = f.From
	}
	return rc.Workflow, map[string]string{"version": v.String(), "files": strings.Join(from, " ")}, 0, ""
}

// nativeZipTime is every entry's time in a native release's zip, so the same
// files always give the same zip.
var nativeZipTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// packNative takes the job's zip of built files and makes the release's: the
// declared files alone, under their names in the client folder, with each
// one's hash and size.
func packNative(data []byte, files []catalog.NativeFile, limit int64) ([]byte, []catalog.ReleaseFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, errors.New("the build's result is not a zip")
	}
	built := map[string]*zip.File{}
	for _, f := range zr.File {
		built[f.Name] = f
	}
	payload := map[string][]byte{}
	var total int64
	for _, nf := range files {
		f := built[nf.From]
		if f == nil || f.FileInfo().IsDir() {
			return nil, nil, fmt.Errorf("the build did not produce %s", nf.From)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %v", nf.From, err)
		}
		content, err := io.ReadAll(io.LimitReader(rc, limit-total+1))
		rc.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %v", nf.From, err)
		}
		if total += int64(len(content)); total > limit {
			return nil, nil, errors.New("the built files are larger than the upload limit")
		}
		payload[nf.From] = content
	}
	return packNativeFiles(files, payload)
}

// packNativeFiles writes only declared paths in manifest order.
func packNativeFiles(files []catalog.NativeFile, payload map[string][]byte) ([]byte, []catalog.ReleaseFile, error) {
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	var listed []catalog.ReleaseFile
	for _, nf := range files {
		content, ok := payload[nf.From]
		if !ok {
			return nil, nil, fmt.Errorf("missing file %s", nf.From)
		}
		sum := sha256.Sum256(content)
		listed = append(listed, catalog.ReleaseFile{Name: nf.To, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content))})
		w, err := zw.CreateHeader(&zip.FileHeader{Name: nf.To, Method: zip.Deflate, Modified: nativeZipTime})
		if err != nil {
			return nil, nil, err
		}
		if _, err := w.Write(content); err != nil {
			return nil, nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}
	return out.Bytes(), listed, nil
}

// publishNative stores a native build's result as a release held for review
// (after the scan queue, when there is one).
func (s *Server) publishNative(ctx context.Context, p catalog.Project, b catalog.Build, data []byte) (catalog.Release, *refusal, error) {
	nb, err := s.store.NativeBuild(ctx, p.ID)
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "The project has no build settings any more."}, nil
	} else if err != nil {
		return catalog.Release{}, nil, err
	}
	v, err := catalog.ParseVersion(b.Version)
	if err != nil {
		return catalog.Release{}, nil, err
	}
	staff, err := s.isStaff(ctx, b.ActorID)
	if err != nil {
		return catalog.Release{}, nil, err
	}
	if !staff {
		if got, err := s.store.TermsAccepted(ctx, b.ActorID); err != nil {
			return catalog.Release{}, nil, err
		} else if got != termsVersion {
			return catalog.Release{}, &refusal{http.StatusForbidden, "Accept the upload terms first, at /terms, then push a new tag."}, nil
		}
	}
	if _, err := s.store.Release(ctx, p.ID, v); err == nil {
		return catalog.Release{}, &refusal{http.StatusConflict, "Version " + v.String() + " already exists. Versions are never replaced: raise the version."}, nil
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return catalog.Release{}, nil, err
	}
	packed, files, err := packNative(data, nb.Files, int64(s.cfg.MaxUploadMB)<<20)
	if err != nil {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "The build was refused: " + err.Error() + "."}, nil
	}
	rel := catalog.Release{Checks: catalog.CheckedNative, ProjectID: p.ID, Version: v, ClientBuild: nb.ClientBuild, Files: files,
		UploadedBy: b.ActorID, UploadAddr: "forge-build", SourceURL: s.commitURL(p.ID, b.CommitSHA)}
	// Take one snapshot before moderation. Missing notes or a GitHub outage
	// must never stop a build, and later edits must not bypass review.
	if mirrored(p) && github.VersionFromTag(b.Tag) == b.Version {
		if repo, err := github.ParseRepo(p.Repo); err == nil {
			lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
			notes, err := s.gh.BuildNotes(lookup, repo, b.Tag, b.CommitSHA)
			cancel()
			if err != nil {
				s.log.Warn("GitHub release notes unavailable", "project", p.ID, "tag", b.Tag, "err", err)
			} else {
				rel.Changelog = releaseChangelog(notes)
			}
		}
	}
	return s.stageNative(ctx, p, rel, packed)
}

// Both build sources pass through the same takedown, scanning and moderation gates.
func (s *Server) stageNative(ctx context.Context, p catalog.Project, rel catalog.Release, packed []byte) (catalog.Release, *refusal, error) {
	digest := sha256.Sum256(packed)
	if gone, err := s.store.FileDeleted(ctx, hex.EncodeToString(digest[:])); err != nil {
		return catalog.Release{}, nil, err
	} else if gone {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "These files were removed from DRED for legal reasons or as malware, so they are not accepted again."}, nil
	}
	sum, size, err := s.blobs.Put(bytes.NewReader(packed), ".zip")
	if err != nil {
		return catalog.Release{}, nil, err
	}
	rel.FileSHA256, rel.FileSize, rel.FileName = sum, size, p.ID+"-"+rel.Version.String()+"-win64.zip"
	rel.State, rel.HoldReason, rel.Channel, rel.CreatedAt = catalog.ReleaseHeld, nativeHold, catalog.ChannelRelease, s.now()
	if s.scanner != nil {
		rel.State = catalog.ReleaseChecking
	} else {
		rel.Checks |= catalog.ScanDisabled
	}
	if rel, err = s.store.CreateRelease(ctx, rel); errors.Is(err, catalog.ErrConflict) {
		return catalog.Release{}, &refusal{http.StatusConflict, "Version " + rel.Version.String() + " already exists. Versions are never replaced: raise the version."}, nil
	} else if err != nil {
		return catalog.Release{}, nil, err
	}
	if rel.State == catalog.ReleaseChecking {
		s.kickScan()
	} else {
		s.mailHeld(p, rel)
	}
	return rel, nil, nil
}

// nativeReview is what a moderator reads before approving a native release:
// the source diff against the release before, or the whole source for a first.
type nativeReview struct {
	Compare string // the forge's diff from the previous release's tag
	Since   string // that tag
	Source  string // the commit, for a first release
	Tag     string
}

func (s *Server) reviewOf(ctx context.Context, p catalog.Project, rel catalog.Release) *nativeReview {
	if p.Kind != catalog.KindNative {
		return nil
	}
	b, ok := s.releaseBuild(ctx, rel)
	if !ok {
		return nil
	}
	return s.reviewBuild(ctx, p, b, rel.Version)
}

func (s *Server) reviewBuild(ctx context.Context, p catalog.Project, b catalog.Build, v catalog.Version) *nativeReview {
	rv := &nativeReview{Tag: b.Tag, Source: s.commitURL(p.ID, b.CommitSHA)}
	builds, err := s.store.Builds(ctx, p.ID, 200)
	if err != nil {
		s.log.Error("builds", "project", p.ID, "err", err)
		return rv
	}
	var best catalog.Version
	for _, o := range builds {
		ov, err := catalog.ParseVersion(o.Version)
		if err != nil || o.ReleaseID == 0 || o.ID == b.ID || ov.Compare(v) >= 0 || (rv.Since != "" && best.Compare(ov) >= 0) {
			continue
		}
		if or, err := s.store.Release(ctx, p.ID, ov); err != nil || or.PublishedAt.IsZero() {
			continue // only a release that was public is a baseline
		}
		best, rv.Since = ov, o.Tag
	}
	if rv.Since != "" {
		base := s.cfg.Forge.URL + "/" + p.ForgeRepo
		if p.Repo != "" {
			base = p.Repo // a mirror's diff on its source host: the forge shows no compare for mirrors
		}
		rv.Compare = base + "/compare/" + rv.Since + "..." + b.Tag
	}
	return rv
}

// renderEdit shows the edit page, with the build settings for staff when the
// project is a built native mod.
func (s *Server) renderEdit(w http.ResponseWriter, r *http.Request, status int, d editData) {
	if err := s.componentSettings(r.Context(), &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	if builtNative(d.P) {
		builds, err := s.store.Builds(r.Context(), d.P.ID, 10)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Builds = builds
	}
	if v := viewerFrom(r); v != nil && v.Staff && d.Native == nil {
		d.Native = s.loadNativeForm(r.Context(), d.P)
	}
	if !viewerFrom(r).Staff && d.P.State == catalog.StateDraft {
		published, err := s.store.EverPublished(r.Context(), d.P.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.AwaitingFirst = !published
	}
	d.F.Known = s.knownCategories(r.Context())
	if d.Native != nil {
		d.Recipes = nativeRecipes
	}
	s.render(w, r, status, "project_edit", "Edit "+d.P.Name, d)
}
