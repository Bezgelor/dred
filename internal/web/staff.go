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
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"dred/internal/addonzip"
	"dred/internal/catalog"
	"dred/internal/forge"
)

var (
	categoryRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	// An SPDX licence expression, loosely: ids joined by AND, OR or WITH.
	spdxRe = regexp.MustCompile(`^[A-Za-z0-9.+-]+(?: (?:AND|OR|WITH) [A-Za-z0-9.+-]+)*$`)
)

type projectForm struct {
	Drafts                                                                                                                  []draftLink
	ArchiveReason                                                                                                           string
	Host                                                                                                                    string // "forge": keep the source in a new repository on DRED's forge
	ID, Kind, Name, Author, Summary, Description, License, SourceURL, IssuesURL, DiscordURL, ExternalURL, Categories, State string
	Error                                                                                                                   string
	// Shown, not posted (prefill.go): the repository the form was filled in from, or why it was not, and the categories to suggest.
	From, Filled, FromError string
	Known                   []catalog.CategoryCount
	ConnectGit              bool
}

func validURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && len(raw) <= 300
}

// validate checks the form and builds the project.
func (f *projectForm) validate(bezgelor bool) (catalog.Project, error) {
	p := catalog.Project{
		ID: strings.TrimSpace(f.ID), Kind: catalog.Kind(f.Kind), Name: strings.TrimSpace(f.Name), Author: strings.TrimSpace(f.Author), Summary: strings.TrimSpace(f.Summary),
		Description: strings.TrimSpace(f.Description), License: strings.TrimSpace(f.License), SourceURL: strings.TrimSpace(f.SourceURL),
		IssuesURL: strings.TrimSpace(f.IssuesURL), DiscordURL: strings.TrimSpace(f.DiscordURL), State: catalog.ProjectState(f.State),
	}
	switch {
	case !catalog.ValidProjectID(p.ID):
		return p, errors.New(idRuleMsg)
	case !p.Kind.Valid() || p.Kind == catalog.KindPlugin:
		return p, errors.New("Kind: addon, Client Data, server module or native client mod.")
	case p.Kind == catalog.KindNative && f.Host != "forge" && (strings.TrimSpace(f.ExternalURL) == "" || !validURL(strings.TrimSpace(f.ExternalURL))):
		return p, errors.New("Author's page: a native client mod not kept on DRED's forge is listed for discovery only, so it needs the full http(s) address of the page players get it from.")
	case p.Kind == catalog.KindNative && !validURL(strings.TrimSpace(f.ExternalURL)):
		return p, errors.New("Author's page: a full http(s) address, or empty.")
	case p.Kind == catalog.KindModule && !bezgelor:
		return p, errors.New("Server modules are a Bezgelor feature, off on this DRED.")
	case p.Name == "" || utf8.RuneCountInString(p.Name) > 80:
		return p, errors.New("Name: 1 to 80 characters.")
	case utf8.RuneCountInString(p.Author) > 80:
		return p, errors.New("Author: at most 80 characters.")
	case utf8.RuneCountInString(p.Summary) > 200:
		return p, errors.New("Summary: at most 200 characters.")
	case len(p.Description) > 20000:
		return p, errors.New("Description: at most 20,000 characters.")
	case !spdxRe.MatchString(p.License) || len(p.License) > 100:
		return p, errors.New("Licence: an SPDX identifier or expression, such as MIT or AGPL-3.0-only.")
	case !validURL(p.SourceURL) || !validURL(p.IssuesURL) || !validURL(p.DiscordURL):
		return p, errors.New("Links: full http(s) addresses, or empty.")
	case !p.State.Valid():
		return p, errors.New("State: draft, listed, hidden or archived.")
	}
	for _, c := range strings.Split(f.Categories, ",") {
		if c = strings.ToLower(strings.TrimSpace(c)); c == "" {
			continue
		}
		if !categoryRe.MatchString(c) {
			return p, fmt.Errorf("Category %q: lower case letters, digits and dashes.", c)
		}
		p.Categories = append(p.Categories, c)
	}
	if len(p.Categories) > 5 {
		return p, errors.New("At most five categories.")
	}
	if p.Kind == catalog.KindNative {
		// One kept on the forge is built by DRED (spec 1.4); any other is a
		// discovery listing (spec 1.4.1).
		p.Discovery, p.ExternalURL = f.Host != "forge", strings.TrimSpace(f.ExternalURL)
	}
	return p, nil
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	g := r.PostFormValue
	if strings.TrimSpace(g("id")) == "" {
		r.PostForm.Set("id", catalog.Slugify(g("name")))
	}
	f := projectForm{Host: g("host"), ID: g("id"), Kind: g("kind"), Name: g("name"), Summary: g("summary"), Description: g("description"), License: g("license"),
		Author: g("author"), SourceURL: g("source_url"), IssuesURL: g("issues_url"), DiscordURL: g("discord_url"), ExternalURL: g("external_url"), Categories: g("categories"), State: g("state")}
	if s.forge == nil {
		f.Host = ""
	}
	if !viewerFrom(r).Staff && f.State == "" {
		f.State = string(catalog.StateDraft) // the form does not ask them: below, it is a draft either way
	}
	p, err := f.validate(s.cfg.Bezgelor.Enabled)
	if err == nil {
		err = s.checkNewProject(r, p)
	}
	if err == nil {
		v := viewerFrom(r)
		if !v.Staff {
			// Seen by its owners alone until a moderator approves its first release.
			p.State = catalog.StateDraft
		}
		p.CreatedAt, p.UpdatedAt = s.now(), s.now()
		onForge := s.forge != nil && g("host") == "forge"
		if onForge {
			// The repository first: a project on the forge never exists without one.
			if err = s.makeForgeRepo(r.Context(), &p); err != nil {
				f.Error = err.Error()
				s.renderNew(w, r, http.StatusUnprocessableEntity, f)
				return
			}
		}
		if v.Staff || catalog.HasRole(v.Roles, catalog.RoleUnlimitedDrafts) {
			err = s.store.CreateProject(r.Context(), p, []int64{v.User.ID})
		} else {
			err = s.store.CreateLimitedDraft(r.Context(), p, v.User.ID, maxUnpublished)
		}
		if err != nil && onForge {
			if derr := s.forge.DeleteRepo(r.Context(), p.ID); derr != nil {
				s.log.Error("removing the repository of a project that was refused", "project", p.ID, "err", derr)
			}
		}
		if errors.Is(err, catalog.ErrDraftLimit) {
			err = draftLimitError()
		} else if errors.Is(err, catalog.ErrConflict) {
			err = errors.New(idTakenMsg)
		} else if errors.Is(err, catalog.ErrNameTaken) {
			err = errors.New(nameTakenMsg)
		} else if err != nil {
			s.serverError(w, r, err)
			return
		} else {
			s.audit(r, v.User.ID, "project.create", "project:"+p.ID, string(p.State))
			s.syncCollaborator(r.Context(), p, v.User, true)
			http.Redirect(w, r, "/p/"+p.ID, http.StatusSeeOther)
			return
		}
	}
	f.Error = err.Error()
	s.renderNew(w, r, http.StatusUnprocessableEntity, f)
}

const maxUnpublished = 10

func draftLimitError() error {
	return fmt.Errorf("You’ve reached the limit of %d unpublished projects. Each first release that passes review frees a slot. An administrator can lift this limit.", maxUnpublished)
}

// checkNewProject holds a non-staff author to the rules for creating a project:
// listed or draft only. Check capacity before creating a repository on the forge.
func (s *Server) checkNewProject(r *http.Request, p catalog.Project) error {
	v := viewerFrom(r)
	if p.ArchivedAddon() {
		return errors.New("Create a listed addon or draft before archiving it.")
	}
	if v.Staff {
		return nil
	}
	if p.State != catalog.StateListed && p.State != catalog.StateDraft {
		return errors.New("State: listed or draft. A moderator hides a project.")
	}
	if s.forge == nil || r.PostFormValue("host") != "forge" || catalog.HasRole(v.Roles, catalog.RoleUnlimitedDrafts) {
		return nil
	}
	n, err := s.store.UnpublishedCount(r.Context(), v.User.ID)
	if err != nil {
		return err
	}
	if n >= maxUnpublished {
		return draftLimitError()
	}
	return nil
}

const (
	nameTakenMsg = "Name not available"
	idTakenMsg   = "Id not available"
	idRuleMsg    = "Id: lower case letters, digits and dashes, up to 64, no dash at either end. It never changes."
)

type checkField struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// checkProject answers the new-project form as it is filled in: is the id (or,
// when none is given, the id made from the name) free and valid, and is the
// name free. The form posts again and the server checks again on submit.
func (s *Server) checkProject(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("name"))
	suggested := catalog.Slugify(name)
	id := strings.TrimSpace(q.Get("id"))
	if id == "" {
		id = suggested
	}
	var out struct {
		ID        checkField `json:"id"`
		Name      checkField `json:"name"`
		Suggested string     `json:"suggested_id"`
	}
	out.Suggested = suggested
	idFree, nameFree, err := s.store.ProjectAvailable(r.Context(), id, name)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "check failed")
		return
	}
	switch {
	case id == "":
	case !catalog.ValidProjectID(id):
		out.ID.Message = idRuleMsg
	case !idFree:
		out.ID.Message = idTakenMsg
	default:
		out.ID.OK = true
	}
	switch {
	case name == "":
	case utf8.RuneCountInString(name) > 80:
		out.Name.Message = "Name: 1 to 80 characters."
	case !nameFree:
		out.Name.Message = nameTakenMsg
	default:
		out.Name.OK = true
	}
	// Not writeJSON: this answer is private to staff, so no CORS and no caching.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

type uploadData struct {
	Expected  string
	Confirm   string // digest of the original zip awaiting confirmation
	P         catalog.Project
	NeedTerms bool // the author has not yet accepted the upload terms
	Channel   string
	Changelog string
	Error     string
	MaxMB     int
}

func (s *Server) uploadProject(w http.ResponseWriter, r *http.Request) (catalog.Project, bool) {
	p, ok := s.releaseProject(w, r)
	if ok && p.Kind != catalog.KindAddon {
		s.errorPage(w, r, http.StatusConflict, "Addon required", "Use Upload release to submit Client Data for review.")
		return p, false
	}
	return p, ok
}

func (s *Server) releaseProject(w http.ResponseWriter, r *http.Request) (catalog.Project, bool) {
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil {
		s.serverError(w, r, err)
		return p, false
	}
	if !ok {
		s.notFound(w, r)
		return p, false
	}
	if !s.privileged(r, p) {
		s.errorPage(w, r, http.StatusForbidden, "Not your project", "Only a project's owners and DRED staff can upload releases to it.")
		return p, false
	}
	if p.ArchivedAddon() {
		s.errorPage(w, r, http.StatusConflict, "Archived addon", "Restore this addon before publishing another release.")
		return p, false
	}
	if p.Kind == catalog.KindNative {
		s.errorPage(w, r, http.StatusConflict, "Built by DRED", "A native client mod is never uploaded. DRED builds it from a signed tag on its forge repository; a mod kept elsewhere is a discovery listing that links to the author's page.")
		return p, false
	}
	if p.Kind != catalog.KindAddon && p.Kind != catalog.KindClientData {
		s.errorPage(w, r, http.StatusConflict, "Not yet", "Server module releases come with phase 1c; this project cannot take uploads.")
		return p, false
	}
	return p, true
}

func (s *Server) uploadForm(w http.ResponseWriter, r *http.Request) {
	p, ok := s.releaseProject(w, r)
	if !ok {
		return
	}
	s.render(w, r, http.StatusOK, "upload", "Upload a release", uploadData{P: p, Channel: string(catalog.ChannelRelease), MaxMB: s.cfg.MaxUploadMB, NeedTerms: s.needsTerms(r)})
}

// uploadRelease takes a staff upload of an addon zip: the version, API
// versions and dependencies are read from its toc.xml and dred.json, the file
// is stored under its SHA-256, and the release is published or held for review.
func (s *Server) uploadRelease(w http.ResponseWriter, r *http.Request) {
	p, ok := s.releaseProject(w, r)
	if !ok {
		return
	}
	limit := int64(s.cfg.MaxUploadMB) << 20
	if p.Kind == catalog.KindClientData {
		limit = min(limit, languageLimit)
		select {
		case s.recipeSlots <- struct{}{}:
			defer func() { <-s.recipeSlots }()
		case <-r.Context().Done():
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+1<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.render(w, r, http.StatusRequestEntityTooLarge, "upload", "Upload a release", uploadData{P: p, MaxMB: s.cfg.MaxUploadMB,
				Error: fmt.Sprintf("The file is larger than %d MB.", s.cfg.MaxUploadMB)})
			return
		}
		s.errorPage(w, r, http.StatusBadRequest, "Bad upload", "The form could not be read.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	if !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	d := uploadData{P: p, Channel: r.PostFormValue("channel"), Changelog: strings.TrimSpace(r.PostFormValue("changelog")), MaxMB: s.cfg.MaxUploadMB}
	s.takeTerms(r)
	fail := func(status int, msg string) {
		d.NeedTerms = s.needsTerms(r)
		d.Error = msg
		s.render(w, r, status, "upload", "Upload a release", d)
	}
	if len(d.Changelog) > 20000 {
		fail(http.StatusUnprocessableEntity, "Changelog: at most 20,000 characters.")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		fail(http.StatusUnprocessableEntity, "Choose a file.")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if p.Kind == catalog.KindClientData && int64(len(data)) > limit {
		fail(http.StatusRequestEntityTooLarge, fmt.Sprintf("Choose a Client Data file up to %d MiB.", limit>>20))
		return
	}
	if int64(len(data)) > limit {
		fail(http.StatusRequestEntityTooLarge, fmt.Sprintf("The file is larger than %d MB.", s.cfg.MaxUploadMB))
		return
	}
	d.Expected = strings.TrimSpace(r.PostFormValue("version"))
	var rel catalog.Release
	var refused *refusal
	in := publishInput{Data: data, Channel: catalog.Channel(d.Channel), Changelog: d.Changelog, WantVersion: d.Expected}
	if p.Kind == catalog.KindClientData {
		var review []string
		rel, review, err = packageRecipe(p, &in)
		if err != nil {
			fail(http.StatusUnprocessableEntity, err.Error())
			return
		}

		previous, errRead := s.store.Releases(r.Context(), p.ID, false)
		if errRead != nil {
			s.serverError(w, r, errRead)
			return
		}
		for _, release := range previous {
			if (release.State == catalog.ReleasePublished || release.State == catalog.ReleaseHeld) && release.LanguagePack() != rel.LanguagePack() {
				fail(http.StatusUnprocessableEntity, "Use a separate project for each Client Data subtype. This project already has a different type of release.")
				return
			}
		}
		rel, refused, err = s.storeRelease(r.Context(), p, viewerFrom(r).User.ID, s.clientAddr(r), in, rel, nil, review)
	} else {
		var m addonzip.Manifest
		m, err = addonzip.InspectUpload(data)
		if err != nil {
			fail(http.StatusUnprocessableEntity, "The zip was refused: "+err.Error()+".")
			return
		}
		confirm := r.PostFormValue("confirm")
		if confirm != "" && (m.Prerelease == "" || confirm != fmt.Sprintf("%x", sha256.Sum256(data)) || d.Channel != string(m.Prerelease)) {
			fail(http.StatusUnprocessableEntity, "The zip or channel changed. Check your file and upload it again.")
			return
		}
		if m.Prerelease != "" {
			if d.Expected != "" && !m.MatchesVersion(d.Expected) {
				fail(http.StatusUnprocessableEntity, fmt.Sprintf("You expected %s but toc.xml says %s (%s).", d.Expected, m.Version, m.Prerelease))
				return
			}
			d.Expected = m.Version.String()
			d.Channel = string(m.Prerelease)
			in.WantVersion, in.Channel = d.Expected, m.Prerelease
			if confirm == "" {
				if _, err := releaseFromManifest(p, m, m.Prerelease); err != nil {
					fail(http.StatusUnprocessableEntity, err.Error())
					return
				}
				d.NeedTerms = s.needsTerms(r)
				d.Confirm = fmt.Sprintf("%x", sha256.Sum256(data))
				s.render(w, r, http.StatusOK, "upload", "Confirm "+d.Channel+" release", d)
				return
			}
		}
		rel, refused, err = s.publishInspected(r.Context(), p, viewerFrom(r).User.ID, s.clientAddr(r), in, m)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if refused != nil {
		fail(refused.Status, refused.Msg)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "release."+releaseAction(rel), "project:"+p.ID+"@"+rel.Version.String(), "sha256 "+rel.FileSHA256+holdNote(rel))
	http.Redirect(w, r, "/p/"+p.ID+"/v/"+rel.Version.String(), http.StatusSeeOther)
}

func releaseAction(r catalog.Release) string {
	switch r.State {
	case catalog.ReleaseHeld:
		return "hold"
	case catalog.ReleaseChecking:
		return "upload"
	}
	return "publish"
}

func holdNote(r catalog.Release) string {
	if r.State == catalog.ReleaseHeld {
		return "; held: " + r.HoldReason
	}
	return ""
}

// publishInput is an addon zip and what came with it.
type publishInput struct {
	Data        []byte
	Channel     catalog.Channel // "" lets dred.json decide, else release
	Changelog   string
	WantVersion string // if set, toc.xml must say this version
	WantedBy    string // what set WantVersion, for the message ("You", "The tag v1.2.3")
	SourceURL   string // the page it came from, for an import
}

// refusal is why an upload or import was not published, for the author.
type refusal struct {
	Status int
	Msg    string
}

// publish checks an addon zip against the project, stores it under its
// SHA-256 and publishes the release as actor, from addr, or holds it for a
// moderator (holdReasons). With a scanner configured the release first waits
// in the scan queue (scanqueue.go).
func (s *Server) publish(ctx context.Context, p catalog.Project, actor int64, addr string, in publishInput) (catalog.Release, *refusal, error) {
	if p.ArchivedAddon() {
		return catalog.Release{}, &refusal{http.StatusConflict, "This addon is archived."}, nil
	}
	m, err := addonzip.Inspect(in.Data)
	if err != nil {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "The zip was refused: " + err.Error() + "."}, nil
	}
	return s.publishInspected(ctx, p, actor, addr, in, m)
}

func (s *Server) publishInspected(ctx context.Context, p catalog.Project, actor int64, addr string, in publishInput, m addonzip.Manifest) (catalog.Release, *refusal, error) {
	if p.Kind != catalog.KindAddon {
		return catalog.Release{}, &refusal{http.StatusConflict, "Only addons accept addon zips."}, nil
	}
	rel, err := releaseFromManifest(p, m, in.Channel)
	if err != nil {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, err.Error()}, nil
	}
	if rel.Files, rel.FolderSHA256, err = fingerprint(in.Data); err != nil {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "The zip was refused: " + err.Error() + "."}, nil
	}
	if in.WantVersion != "" && in.WantVersion != m.Version.String() {
		who := in.WantedBy
		if who == "" {
			who = "You expected"
		}
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, fmt.Sprintf("%s version %s but toc.xml says %s.", who, in.WantVersion, m.Version)}, nil
	}
	in.Changelog = s.uploadNotes(ctx, p, in, m, rel.Files)
	rel.Checks = catalog.CheckedAddon
	if len(m.Flags) > 0 {
		rel.Checks |= catalog.LuaReviewFlag
	}
	return s.storeRelease(ctx, p, actor, addr, in, rel, m.Flags, nil)
}

func (s *Server) storeRelease(ctx context.Context, p catalog.Project, actor int64, addr string, in publishInput, rel catalog.Release, flags, requiredReview []string) (catalog.Release, *refusal, error) {
	staff, err := s.isStaff(ctx, actor)
	if err != nil {
		return catalog.Release{}, nil, err
	}
	if !staff {
		if v, err := s.store.TermsAccepted(ctx, actor); err != nil {
			return catalog.Release{}, nil, err
		} else if v != termsVersion {
			return catalog.Release{}, &refusal{http.StatusForbidden, "Accept the upload terms first: tick the box on the upload or import page, or read them at /terms."}, nil
		}
	}
	// A version is never replaced, and a file deleted for law or malware is
	// not taken again: both are refused before anything is stored.
	if _, err := s.store.Release(ctx, p.ID, rel.Version); err == nil {
		return catalog.Release{}, &refusal{http.StatusConflict, "Version " + rel.Version.String() + " already exists. Versions are never replaced: raise the version."}, nil
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return catalog.Release{}, nil, err
	}
	digest := sha256.Sum256(in.Data)
	if gone, err := s.store.FileDeleted(ctx, hex.EncodeToString(digest[:])); err != nil {
		return catalog.Release{}, nil, err
	} else if gone {
		return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "This file was removed from DRED for legal reasons or as malware, so it is not accepted again."}, nil
	}
	if p.Kind == catalog.KindAddon && s.cfg.CheckLua {
		select {
		case s.luaSlots <- struct{}{}:
		case <-ctx.Done():
			return catalog.Release{}, nil, ctx.Err()
		}
		count, err := addonzip.CheckLua(ctx, in.Data)
		<-s.luaSlots
		if errors.Is(err, addonzip.ErrChecker) {
			s.log.Error("checking Lua syntax", "project", p.ID, "err", err)
			return catalog.Release{}, &refusal{http.StatusServiceUnavailable, "DRED could not check Lua syntax. Try again shortly. This version is still available."}, nil
		}
		if err != nil {
			return catalog.Release{}, &refusal{http.StatusUnprocessableEntity, "Lua 5.1 check failed in " + err.Error() + " Rebuild the ZIP and submit the same version again."}, nil
		}
		if count > 0 {
			rel.Checks |= catalog.CheckedLua
		} else {
			rel.Checks |= catalog.NoLuaFiles
		}
	}
	reasons, err := s.holdReasons(ctx, p, actor, addr, staff, flags)
	if err != nil {
		return catalog.Release{}, nil, err
	}
	reasons = append(reasons, requiredReview...)
	if s.scanner == nil {
		rel.Checks |= catalog.ScanDisabled
	}
	sum, size, err := s.blobs.Put(bytes.NewReader(in.Data), ".zip")
	if err != nil {
		return catalog.Release{}, nil, err
	}
	now := s.now()
	rel.Changelog, rel.FileSHA256, rel.FileSize, rel.SourceURL = in.Changelog, sum, size, in.SourceURL
	rel.UploadedBy, rel.UploadAddr, rel.CreatedAt = actor, addr, now
	if s.scanner != nil {
		// Into the scan queue (scanqueue.go): the hold reasons wait with it, and
		// whatever the scan finds decides what happens next.
		rel.State, rel.HoldReason = catalog.ReleaseChecking, strings.Join(reasons, "; ")
	} else if len(reasons) > 0 {
		rel.State, rel.HoldReason = catalog.ReleaseHeld, strings.Join(reasons, "; ")
	} else {
		rel.State, rel.PublishedAt = catalog.ReleasePublished, now
		if rel.KeyID, rel.Signature, err = s.signRelease(ctx, rel); err != nil {
			s.log.Error("signing a release", "project", p.ID, "version", rel.Version.String(), "err", err)
			return catalog.Release{}, &refusal{http.StatusServiceUnavailable, "Publishing is paused: the signing service is not answering. Try again shortly."}, nil
		}
	}
	if rel, err = s.store.CreateRelease(ctx, rel); errors.Is(err, catalog.ErrArchived) {
		return catalog.Release{}, &refusal{http.StatusConflict, "This addon is archived."}, nil
	} else if errors.Is(err, catalog.ErrConflict) {
		return catalog.Release{}, &refusal{http.StatusConflict, "Version " + rel.Version.String() + " already exists. Versions are never replaced: raise the version."}, nil
	} else if err != nil {
		return catalog.Release{}, nil, err
	}
	switch rel.State {
	case catalog.ReleaseChecking:
		s.kickScan()
	case catalog.ReleasePublished:
		if !staff {
			s.listAfterFirst(ctx, p)
		}
		s.announceRelease(p, rel)
	default:
		s.mailHeld(p, rel)
	}
	return rel, nil, nil
}

// releaseFromManifest checks a zip's manifest against the project and the
// form's channel, and builds the release.
func releaseFromManifest(p catalog.Project, m addonzip.Manifest, channel catalog.Channel) (catalog.Release, error) {
	rel := catalog.Release{ProjectID: p.ID, Version: m.Version, APIVersions: m.APIVersions, FileName: m.Folder + "-" + m.Version.String() + ".zip"}
	if m.Prerelease != "" && channel != m.Prerelease {
		return rel, fmt.Errorf("The version in toc.xml requires the %s channel.", m.Prerelease)
	}
	if channel != "" && !channel.Valid() {
		return rel, errors.New("Channel: release, beta or alpha.")
	}
	rel.Channel = channel
	if m.DRED != nil {
		if m.DRED.ID != p.ID {
			return rel, fmt.Errorf("dred.json says this is %q, not %q.", m.DRED.ID, p.ID)
		}
		if m.DRED.Channel != "" {
			if channel != "" && channel != m.DRED.Channel {
				return rel, fmt.Errorf("The form says channel %s but dred.json says %s.", channel, m.DRED.Channel)
			}
			rel.Channel = m.DRED.Channel
		}
		if m.DRED.License != "" && m.DRED.License != p.License {
			return rel, fmt.Errorf("dred.json licence %s differs from the project's %s.", m.DRED.License, p.License)
		}
		rel.Dependencies, rel.Bezgelor = m.DRED.Dependencies, m.DRED.Bezgelor
	}
	if rel.Channel == "" {
		rel.Channel = catalog.ChannelRelease
	}
	return rel, nil
}

// editableProject loads a project the viewer owns (or staff), for the edit page.
func (s *Server) editableProject(w http.ResponseWriter, r *http.Request) (catalog.Project, bool) {
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil {
		s.serverError(w, r, err)
		return p, false
	}
	if !ok {
		s.notFound(w, r)
		return p, false
	}
	if !s.privileged(r, p) {
		s.errorPage(w, r, http.StatusForbidden, "Not your project", "Only a project's owners and DRED staff can change it.")
		return p, false
	}
	return p, true
}

type editData struct {
	CanBeComponent bool
	Component      *catalog.ComponentRules
	Offers         []catalog.ComponentOffer
	P              catalog.Project
	F              projectForm
	Lock           bool // a hidden project's state is for moderators to change
	AwaitingFirst  bool
	// Screenshots, managed on the same page with forms of their own.
	Shots     []catalog.Screenshot
	ShotError string
	IconError string // the project's picture (icon.go)
	// A built native mod's build settings, for moderators (native.go).
	Builds  []catalog.Build
	Native  *nativeForm
	Recipes []nativeRecipe
}

func formFromProject(p catalog.Project) projectForm {
	return projectForm{ArchiveReason: p.ArchiveReason, ID: p.ID, Kind: string(p.Kind), Name: p.Name, Author: p.Author, Summary: p.Summary, Description: p.Description, License: p.License,
		SourceURL: p.SourceURL, IssuesURL: p.IssuesURL, DiscordURL: p.DiscordURL, ExternalURL: p.ExternalURL, Categories: strings.Join(p.Categories, ", "), State: string(p.State)}
}

func (s *Server) editLocked(r *http.Request, p catalog.Project) bool {
	return p.State == catalog.StateHidden && !viewerFrom(r).Staff
}

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	shots, err := s.store.Screenshots(r.Context(), p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderEdit(w, r, http.StatusOK, editData{P: p, F: formFromProject(p), Lock: s.editLocked(r, p), Shots: shots})
}

// listDraft changes visibility alone. Never accept project fields from the
// listing button, and recheck approval even when the page is out of date.
func (s *Server) listDraft(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	actor := viewerFrom(r).User.ID
	if !ownsProject(p, actor) || (p.Kind != catalog.KindAddon && p.Kind != catalog.KindClientData) || p.State != catalog.StateDraft {
		s.errorPage(w, r, http.StatusConflict, "Cannot list this project", "Only an owner can make a draft addon public. Reload the project to see its current status.")
		return
	}
	err := s.saveProject(r.Context(), p, catalog.StateListed, func() error {
		releases, err := s.store.Releases(r.Context(), p.ID, true)
		if err != nil {
			return err
		}
		if len(releases) == 0 {
			return catalog.ErrConflict
		}
		return s.store.SetProjectState(r.Context(), p.ID, catalog.StateListed)
	})
	if errors.Is(err, catalog.ErrConflict) {
		s.errorPage(w, r, http.StatusConflict, "Cannot list this project", "A draft needs an approved, published release. Reload the project to check its status.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, actor, "project.state", "project:"+p.ID, "draft to listed by owner")
	http.Redirect(w, r, "/p/"+p.ID, http.StatusSeeOther)
}

func (s *Server) editSave(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	g := r.PostFormValue
	lock := s.editLocked(r, p)
	f := projectForm{ArchiveReason: strings.TrimSpace(g("archive_reason")), ID: p.ID, Kind: string(p.Kind), Name: g("name"), Summary: g("summary"), Description: g("description"), License: g("license"),
		Author: g("author"), SourceURL: g("source_url"), IssuesURL: g("issues_url"), DiscordURL: g("discord_url"), ExternalURL: g("external_url"), Categories: g("categories"), State: g("state")}
	// A draft form opened before approval has a hidden state field. Save
	// the owner's edits without silently undoing the moderator's decision.
	if lock || (p.State == catalog.StateListed && g("original_state") == "draft" && f.State == "draft") {
		f.State = string(p.State)
	}
	if p.ForgeRepo != "" {
		f.Host = "forge"
	}
	fail := func(status int, msg string) {
		f.Error = msg
		shots, _ := s.store.Screenshots(r.Context(), p.ID)
		s.renderEdit(w, r, status, editData{P: p, F: f, Lock: lock, Shots: shots})
	}
	action := g("archive_action")
	if action != "" {
		// This separate form never posts or overwrites the listing fields.
		f = formFromProject(p)
		switch {
		case p.Kind == catalog.KindAddon && p.State == catalog.StateListed && action == "archive":
			f.State = string(catalog.StateArchived)
			f.ArchiveReason = strings.TrimSpace(g("archive_reason"))
		case p.ArchivedAddon() && action == "restore":
			f.State = string(catalog.StateListed)
		default:
			fail(http.StatusConflict, "This addon has changed. Reload the page and try again.")
			return
		}
	}
	np, err := f.validate(s.cfg.Bezgelor.Enabled)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !viewerFrom(r).Staff && !lock && np.State != catalog.StateListed && np.State != catalog.StateDraft && np.State != catalog.StateArchived {
		fail(http.StatusUnprocessableEntity, "State: listed, draft or archived. A moderator hides a project.")
		return
	}
	if !viewerFrom(r).Staff && !p.State.Public() && np.State.Public() {
		if published, rerr := s.store.EverPublished(r.Context(), p.ID); rerr != nil {
			s.serverError(w, r, rerr)
			return
		} else if !published {
			fail(http.StatusUnprocessableEntity, "This project stays private until its first release has been approved.")
			return
		}
	}
	if p.State == catalog.StateListed && np.ArchivedAddon() && action != "archive" {
		fail(http.StatusConflict, "This addon has changed. Reload the page to archive it.")
		return
	}
	if p.ArchivedAddon() && !np.ArchivedAddon() && action != "restore" {
		fail(http.StatusConflict, "This addon was archived. Reload the page to restore it.")
		return
	}
	if np.ArchivedAddon() {
		if utf8.RuneCountInString(f.ArchiveReason) > 500 {
			fail(http.StatusUnprocessableEntity, "Keep the archive reason to 500 characters or fewer.")
			return
		}
		np.ArchiveReason = f.ArchiveReason
	}
	np.Repo, np.Discovery = p.Repo, p.Discovery
	switch err := s.saveProject(r.Context(), p, np.State, func() error { return s.store.UpdateProject(r.Context(), np) }); {
	case errors.Is(err, errArchiveForge):
		fail(http.StatusServiceUnavailable, "DRED could not confirm the source repository change. The project was not saved. Try again shortly.")
		return
	case errors.Is(err, catalog.ErrConflict):
		fail(http.StatusConflict, "This project has changed. Reload the page and try again.")
		return
	case errors.Is(err, catalog.ErrNameTaken):
		fail(http.StatusUnprocessableEntity, nameTakenMsg)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}

	s.audit(r, viewerFrom(r).User.ID, "project.edit", "project:"+p.ID, changedFields(p, np))
	http.Redirect(w, r, "/p/"+p.ID, http.StatusSeeOther)
}

// changedFields names what an edit changed, for the audit log (never the texts themselves).
func changedFields(old, nw catalog.Project) string {
	var ch []string
	add := func(name string, differs bool) {
		if differs {
			ch = append(ch, name)
		}
	}
	add("name", old.Name != nw.Name)
	add("author", old.Author != nw.Author)
	add("summary", old.Summary != nw.Summary)
	add("archive reason", old.ArchiveReason != nw.ArchiveReason)
	add("description", old.Description != nw.Description)
	add("license", old.License != nw.License)
	add("links", old.SourceURL != nw.SourceURL || old.IssuesURL != nw.IssuesURL || old.DiscordURL != nw.DiscordURL || old.ExternalURL != nw.ExternalURL)
	add("categories", strings.Join(old.Categories, ",") != strings.Join(nw.Categories, ","))
	add("state "+string(old.State)+" to "+string(nw.State), old.State != nw.State)
	if len(ch) == 0 {
		return "nothing changed"
	}
	return strings.Join(ch, ", ")
}

// listAfterFirst lists a draft project once its first release is published,
// which is when a new author's project becomes visible.
func (s *Server) listAfterFirst(ctx context.Context, p catalog.Project) {
	if p.State != catalog.StateDraft {
		return
	}
	current, err := s.store.Project(ctx, p.ID)
	if err != nil || current.State != catalog.StateDraft {
		return
	}
	pub, err := s.store.Releases(ctx, p.ID, true)
	if err != nil || len(pub) != 1 {
		return
	}
	if err := s.store.SetProjectState(ctx, p.ID, catalog.StateListed); err != nil {
		s.log.Error("listing a project after its first release", "project", p.ID, "err", err)
		return
	}
	s.syncForge(ctx, p, catalog.StateListed)
}

// makeForgeRepo makes the repository of a new project on the forge, private
// until the project is public, and records it on p.
func (s *Server) makeForgeRepo(ctx context.Context, p *catalog.Project) error {
	if err := s.forge.EnsureOrg(ctx); err != nil {
		s.log.Error("forge organisation", "err", err)
		return errors.New("The forge is not answering, so the repository could not be made. Try again shortly, or create the project without it.")
	}
	repo, err := s.forge.CreateRepo(ctx, p.ID, p.Summary, p.License, !p.State.Public())
	switch {
	case errors.Is(err, forge.ErrExists):
		return errors.New("A repository by that id is on the forge already. Choose another id.")
	case err != nil:
		s.log.Error("forge repository", "project", p.ID, "err", err)
		return errors.New("The forge is not answering, so the repository could not be made. Try again shortly, or create the project without it.")
	}
	p.ForgeRepo = repo.FullName
	s.ensureBuilds(ctx)
	return nil
}

// syncForge shows a project's forge repository when the project is public and
// hides it otherwise, so a draft or hidden project's source is not public either.
func (s *Server) syncForge(ctx context.Context, p catalog.Project, state catalog.ProjectState) {
	if s.forge == nil || p.ForgeRepo == "" {
		return
	}
	_, name, _ := strings.Cut(p.ForgeRepo, "/")
	if err := s.forge.SetPrivate(ctx, name, !state.Public()); err != nil {
		s.log.Error("forge repository visibility", "project", p.ID, "err", err)
	}
}
