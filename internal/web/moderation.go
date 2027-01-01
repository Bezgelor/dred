package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dred/internal/catalog"
)

// termsVersion names the upload terms an author accepts (spec 3.7). Change it
// when the terms change and every author is asked again.
const termsVersion = "2026-12-17"

// newAuthorReleases is how many approved releases make an author established.
const newAuthorReleases = 3

func ownsProject(p catalog.Project, userID int64) bool {
	for _, o := range p.Owners {
		if o.ID == userID {
			return true
		}
	}
	return false
}

func (s *Server) isStaff(ctx context.Context, userID int64) (bool, error) {
	roles, err := s.store.Roles(ctx, userID)
	return catalog.IsStaff(roles), err
}

// holdReasons says why a release must be looked at by a moderator before it
// is published (spec 3.4). Staff publish at once. Everyone else is held for
// a project's first release, until three of their releases have been
// approved, and when they upload from an address they have not used before.
func (s *Server) holdReasons(ctx context.Context, p catalog.Project, actor int64, addr string, staff bool, flags []string) ([]string, error) {
	if staff {
		return nil, nil
	}
	var why []string
	published, err := s.store.EverPublished(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if !published {
		why = append(why, "the project's first release")
	}
	n, err := s.store.PublishedBy(ctx, actor)
	if err != nil {
		return nil, err
	}
	if n < newAuthorReleases {
		why = append(why, "a new author (fewer than "+strconv.Itoa(newAuthorReleases)+" approved releases)")
	} else if seen, err := s.store.UploadAddrSeen(ctx, actor, addr); err != nil {
		return nil, err
	} else if !seen {
		why = append(why, "uploaded from a new address")
	}
	if len(flags) > 0 {
		why = append(why, "review flags: "+strings.Join(flags, ", "))
	}
	return why, nil
}

// needsTerms reports whether the viewer must still accept the upload terms to publish.
func (s *Server) needsTerms(r *http.Request) bool {
	v := viewerFrom(r)
	if v == nil || v.Staff {
		return false
	}
	got, err := s.store.TermsAccepted(r.Context(), v.User.ID)
	return err != nil || got != termsVersion
}

// takeTerms records the terms as accepted when the form's box is ticked.
func (s *Server) takeTerms(r *http.Request) {
	v := viewerFrom(r)
	if v == nil || r.PostFormValue("terms") != "on" || !s.needsTerms(r) {
		return
	}
	if err := s.store.AcceptTerms(r.Context(), v.User.ID, termsVersion, s.now()); err != nil {
		s.log.Error("accept terms", "err", err)
		return
	}
	s.audit(r, v.User.ID, "terms.accept", "user:"+strconv.FormatInt(v.User.ID, 10), termsVersion)
}

func (s *Server) termsPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "terms", "Upload terms", map[string]any{"Version": termsVersion})
}

// acceptTerms records the upload terms as accepted, from the import page's
// box, and goes back to where the author came from.
func (s *Server) acceptTerms(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	s.takeTerms(r)
	http.Redirect(w, r, safeReturn(r.PostFormValue("return")), http.StatusSeeOther)
}

type queueItem struct {
	P        catalog.Project
	R        catalog.Release
	Uploader string
	Checks   []reviewCheck
	Review   *nativeReview // a native release's source diff (native.go)
}

type queueData struct {
	Upstream []upstreamItem
	Items    []queueItem
	Total    int
	Reports  []reportItem
	NReport  int
	Error    string
	// Scans: approving scans the file first. Approved: the release just approved.
	Scans    bool
	Approved *catalog.Release
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func parseID(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }

const queueLimit = 50

func (s *Server) queueItems(r *http.Request, project, version string) (queueData, error) {
	ctx := r.Context()
	rels, total, err := s.store.ReleasesInState(ctx, catalog.ReleaseHeld, queueLimit, 0)
	if err != nil {
		return queueData{}, err
	}
	// A direct link from Discord must work even beyond the first queue page.
	if total > len(rels) && project != "" {
		if v, err := catalog.ParseVersion(version); err == nil {
			if rel, err := s.store.Release(ctx, project, v); err == nil && rel.State == catalog.ReleaseHeld {
				rels = []catalog.Release{rel}
			}
		}
	}
	d := queueData{Total: total, Scans: s.scanner != nil}
	ids, err := s.store.LinkedProjects(ctx)
	if err != nil {
		return queueData{}, err
	}
	for _, id := range ids {
		p, err := s.store.Project(ctx, id)
		if err != nil {
			return queueData{}, err
		}
		c, err := s.store.Upstream(ctx, p)
		if err != nil {
			return queueData{}, err
		}
		item, err := s.upstreamStatus(ctx, p, c)
		if err != nil {
			return queueData{}, err
		}
		if item.Status != "" || c.Problem != "" {
			if b := item.Failed; b != nil {
				item.CanRetry = s.canRetry(viewerFrom(r), p)
				if b.LogSHA256 != "" {
					item.LogTail = s.buildLogTail(*b)
				}
			}
			d.Upstream = append(d.Upstream, item)
		}
	}
	reps, nrep, err := s.store.OpenReports(ctx, queueLimit, 0)
	if err != nil {
		return queueData{}, err
	}
	d.NReport = nrep
	for _, rep := range reps {
		p, err := s.store.Project(ctx, rep.ProjectID)
		if err != nil {
			return queueData{}, err
		}
		d.Reports = append(d.Reports, reportItem{R: rep, P: p})
	}
	for _, rel := range rels {
		p, err := s.store.Project(ctx, rel.ProjectID)
		if err != nil {
			return queueData{}, err
		}
		it := queueItem{P: p, R: rel, Checks: reviewChecks(rel.Checks), Review: s.reviewOf(ctx, p, rel)}
		if u, err := s.store.User(ctx, rel.UploadedBy); err == nil {
			it.Uploader = u.DisplayName
		}
		d.Items = append(d.Items, it)
	}
	return d, nil
}

// queue lists the releases waiting for a moderator, oldest first.
func (s *Server) queue(w http.ResponseWriter, r *http.Request) {
	d, err := s.queueItems(r, r.URL.Query().Get("project"), r.URL.Query().Get("version"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Just approved: named only when it is so, whatever the address says.
	if v, err := catalog.ParseVersion(r.FormValue("version")); err == nil {
		if rel, err := s.store.Release(r.Context(), r.FormValue("approved"), v); err == nil && rel.State == catalog.ReleasePublished {
			d.Approved = &rel
		}
	}
	s.render(w, r, http.StatusOK, "queue", "Review queue", d)
}

const maxReason = 500

// reasonFrom validates the reason for a release decision.
func reasonFrom(r *http.Request) (string, string) {
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	switch {
	case reason == "":
		return "", "Give a reason for this decision."
	case utf8.RuneCountInString(reason) > maxReason:
		return "", "The reason is at most 500 characters."
	}
	return reason, ""
}

// decide approves or rejects a held release.
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return
	}
	// The authenticated form is complete. A moderator may leave the queue
	// while this release waits for a scanner slot or the signing service.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 4*time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	held, _, err := s.store.ReleasesInState(r.Context(), catalog.ReleaseHeld, 100000, 0)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var rel *catalog.Release
	for i := range held {
		if held[i].ID == id {
			rel = &held[i]
		}
	}
	if rel == nil {
		s.errorPage(w, r, http.StatusConflict, "Already decided", "That release is no longer waiting: someone else decided it, or it was never held.")
		return
	}
	p, err := s.store.Project(r.Context(), rel.ProjectID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	target := "project:" + p.ID + "@" + rel.Version.String()
	actor := viewerFrom(r).User.ID
	next := "/staff/queue"
	switch r.PostFormValue("action") {
	case "approve":
		if p.ArchivedAddon() {
			s.errorPage(w, r, http.StatusConflict, "Archived addon", "Restore this addon before approving a release.")
			return
		}
		next += "?" + url.Values{"approved": {p.ID}, "version": {rel.Version.String()}}.Encode()
		// A held release is scanned again before it is public: the signatures
		// may have learned something since the upload, or the first scan may
		// not have run at all.
		if s.scanner != nil {
			res, serr := s.scanStored(r.Context(), *rel)
			switch {
			case serr != nil:
				s.log.Error("scan before approval", "project", p.ID, "version", rel.Version.String(), "err", serr)
				s.errorPage(w, r, http.StatusServiceUnavailable, "The scan is not answering", "A release is scanned again before it is approved, and the scanner could not check this one. Try again shortly.")
				return
			case res.Infected:
				s.condemn(r.Context(), p, *rel, res.Detail, actor, s.clientAddr(r))
				s.errorPage(w, r, http.StatusUnprocessableEntity, "Flagged by the scan", "The virus scanner flagged this file ("+res.Detail+"). It was removed as malware, the record kept, and the author told.")
				return
			}
		}
		at := s.now()
		signed := *rel
		signed.PublishedAt = at
		if (p.Kind == catalog.KindClientData || rel.Upstream != nil) && s.signer == nil {
			s.errorPage(w, r, http.StatusServiceUnavailable, "Signing required", "This release must be signed before publication.")
			return
		}
		keyID, sig, serr := s.signRelease(r.Context(), signed)
		if serr != nil {
			s.log.Error("signing a release", "project", p.ID, "version", rel.Version.String(), "err", serr)
			s.errorPage(w, r, http.StatusServiceUnavailable, "Signing is down", "The signing service is not answering, so nothing can be approved right now. Try again shortly.")
			return
		}
		// Serialize the short commit and first listing with other decisions and
		// visibility edits. Scans and signing can still run concurrently.
		s.projectMu.Lock()
		err = s.store.ApproveRelease(r.Context(), rel.ID, at, keyID, sig)
		if err == nil {
			s.listAfterFirst(r.Context(), p)
		}
		s.projectMu.Unlock()
		if errors.Is(err, catalog.ErrArchived) {
			s.errorPage(w, r, http.StatusConflict, "Archived addon", "Restore this addon before approving a release.")
			return
		}
		if err == nil {
			s.audit(r, actor, "release.approve", target, "held for: "+rel.HoldReason)
			rel.State, rel.PublishedAt, rel.KeyID, rel.Signature = catalog.ReleasePublished, at, keyID, sig
			s.announceRelease(p, *rel)
			s.mailDecision(p, *rel, "approved and published", "")
		}
	case "reject":
		reason, msg := reasonFrom(r)
		if msg != "" {
			d, derr := s.queueItems(r, "", "")
			if derr != nil {
				s.serverError(w, r, derr)
				return
			}
			d.Error = msg
			s.render(w, r, http.StatusUnprocessableEntity, "queue", "Review queue", d)
			return
		}
		err = s.store.SetReleaseState(r.Context(), rel.ID, catalog.ReleaseHeld, catalog.ReleaseWithdrawn, reason, s.now())
		if err == nil {
			s.audit(r, actor, "release.reject", target, reason)
			s.mailDecision(p, *rel, "rejected", reason)
		}
	default:
		s.errorPage(w, r, http.StatusBadRequest, "Bad request", "Choose approve or reject.")
		return
	}
	if errors.Is(err, catalog.ErrNotFound) {
		s.errorPage(w, r, http.StatusConflict, "Already decided", "That release is no longer waiting.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if r.PostFormValue("inline") == "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// withdrawRelease takes a published release back, with a reason the public sees (spec 3.2).
func (s *Server) withdrawRelease(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, rel, ok, err := s.loadRelease(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.privileged(r, p) {
		s.errorPage(w, r, http.StatusForbidden, "Cannot withdraw release", "Only project owners and DRED staff can withdraw a release.")
		return
	}
	reason, msg := reasonFrom(r)
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "Public reason needed", msg)
		return
	}
	if err := s.store.SetReleaseState(r.Context(), rel.ID, catalog.ReleasePublished, catalog.ReleaseWithdrawn, reason, s.now()); errors.Is(err, catalog.ErrNotFound) {
		s.errorPage(w, r, http.StatusConflict, "Not published", "Only a published release can be withdrawn.")
		return
	} else if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "release.withdraw", "project:"+p.ID+"@"+rel.Version.String(), reason)
	s.mailDecision(p, rel, "withdrawn", reason)
	s.mailDependents(r.Context(), p, rel, "withdrawn", reason)
	http.Redirect(w, r, "/p/"+p.ID+"/v/"+rel.Version.String(), http.StatusSeeOther)
}

// deleteGrounds are the only reasons a release is deleted rather than withdrawn (spec 3.2).
var deleteGrounds = map[string]string{
	"law":     "Removed for legal reasons",
	"malware": "Removed as malware",
}

// deleteRelease removes a release's file for law or malware (admins). The
// record stays, marked deleted with the reason, so the version is never used
// again and the app can tell a player why it is gone.
func (s *Server) deleteRelease(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, rel, ok, err := s.loadRelease(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	grounds, known := deleteGrounds[r.PostFormValue("grounds")]
	if !known {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "Grounds needed", "A release is deleted only for law or malware; otherwise withdraw it.")
		return
	}
	reason, msg := reasonFrom(r)
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "Reason needed", msg)
		return
	}
	if r.PostFormValue("confirm") != rel.Version.String() {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "Not confirmed", "Type the version, "+rel.Version.String()+", to delete its file for good.")
		return
	}
	full := grounds + ": " + reason
	switch err := s.store.DeleteRelease(r.Context(), rel.ID, full); {
	case errors.Is(err, catalog.ErrNotFound):
		s.errorPage(w, r, http.StatusConflict, "Deleted already", "This release was deleted before.")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	// The same file can belong to another release (content addressing): it goes only when nothing else has it.
	if used, err := s.store.FileInUse(r.Context(), rel.FileSHA256); err != nil {
		s.log.Error("file in use", "sha256", rel.FileSHA256, "err", err)
	} else if !used {
		if err := s.blobs.Remove(rel.FileSHA256, ".zip"); err != nil {
			s.log.Error("removing a deleted release's file", "sha256", rel.FileSHA256, "err", err)
		}
	}
	s.audit(r, viewerFrom(r).User.ID, "release.delete", "project:"+p.ID+"@"+rel.Version.String(), full+" (sha256 "+rel.FileSHA256+")")
	s.mailDecision(p, rel, "deleted", full)
	if rel.State == catalog.ReleasePublished {
		s.mailDependents(r.Context(), p, rel, "deleted", full)
	}
	http.Redirect(w, r, "/p/"+p.ID+"/v/"+rel.Version.String(), http.StatusSeeOther)
}

// Describe the checks performed on this submission. Current settings alone
// cannot tell us whether a particular upload was scanned.
type reviewCheck struct{ Name, Status string }

func reviewChecks(c catalog.UploadChecks) []reviewCheck {
	var rows []reviewCheck
	add := func(name, status string) { rows = append(rows, reviewCheck{name, status}) }
	switch {
	case c&catalog.CheckedAddon != 0:
		add("ZIP paths, sizes and file types", "Passed")
		add("Known executable headers", "Passed")
		add("Addon manifests", "Passed")
		if c&catalog.NoLuaFiles != 0 {
			add("Lua 5.1 syntax", "No scripts")
		} else if c&catalog.CheckedLua != 0 {
			add("Lua 5.1 syntax", "Passed")
		} else {
			add("Lua 5.1 syntax", "Not run")
		}
		if c&catalog.LuaReviewFlag != 0 {
			add("Lua review flags", "Review")
		} else {
			add("Lua review flags", "None")
		}
	case c&catalog.CheckedUpstream != 0:
		add("Upstream archive SHA-256", "Passed")
		add("x64 DLLs and checksums", "Passed")
		add("Upstream publisher and licence", "Review")
	case c&catalog.CheckedNative != 0:
		add("Native build file list", "Passed")
		add("Native source changes", "Review")
	case c&catalog.CheckedLanguage != 0:
		add("Language dictionary format", "Passed")
		add("Translated text", "Review")
	case c&catalog.CheckedRecipe != 0:
		add("Client Data patch format", "Passed")
		add("Proposed changes", "Review")
	default:
		add("Package checks", "Not recorded")
	}
	switch {
	case c&catalog.ScanUnavailable != 0:
		add("Virus scan", "Unavailable")
	case c&catalog.ScanClean != 0:
		add("Virus scan", "Passed")
	case c&catalog.ScanDisabled != 0:
		add("Virus scan", "Not run")
	default:
		add("Virus scan", "Not recorded")
	}
	return rows
}
