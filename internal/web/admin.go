package web

import (
	"errors"
	"net/http"
	"strconv"

	"dred/internal/catalog"
)

// Only dred.admin may ban an author, change owners or lift the draft limit.

func (s *Server) admin(h http.HandlerFunc) http.HandlerFunc {
	return s.gate(func(v *viewer) bool { return v.Admin }, "Admins only", "Only an account with the dred.admin role can do this.", h)
}

func (s *Server) draftLimit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		s.notFound(w, r)
		return
	}
	if _, err := s.store.User(r.Context(), id); errors.Is(err, catalog.ErrNotFound) {
		s.notFound(w, r)
		return
	} else if err != nil {
		s.serverError(w, r, err)
		return
	}
	reason, msg := reasonFrom(r)
	if reason == "" {
		msg = "Give a reason for the audit log."
	}
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "A reason is needed", msg)
		return
	}
	actor := viewerFrom(r).User.ID
	action := r.PostFormValue("action")
	switch action {
	case "lift":
		err = s.store.GrantRole(r.Context(), id, catalog.RoleUnlimitedDrafts, actor)
	case "restore":
		err = s.store.RevokeRole(r.Context(), id, catalog.RoleUnlimitedDrafts)
	default:
		s.errorPage(w, r, http.StatusBadRequest, "Bad request", "Choose whether to lift or restore the limit.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	uid := strconv.FormatInt(id, 10)
	s.audit(r, actor, "user.draft-limit."+action, "user:"+uid, reason)
	http.Redirect(w, r, "/u/"+uid, http.StatusSeeOther)
}

// banUser bans an account or lifts the ban. A banned account cannot sign in,
// its sessions stop working, its tokens and webhooks stop publishing, and its
// page is gone. Its releases stay as they are: a moderator decides about them.
func (s *Server) banUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		s.notFound(w, r)
		return
	}
	reason, msg := reasonFrom(r)
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "A reason is needed", msg)
		return
	}
	actor := viewerFrom(r).User.ID
	ban := r.PostFormValue("action") == "ban"
	if !ban && r.PostFormValue("action") != "unban" {
		s.errorPage(w, r, http.StatusBadRequest, "Bad request", "Choose ban or unban.")
		return
	}
	if ban {
		if id == actor {
			s.errorPage(w, r, http.StatusConflict, "Not yourself", "An admin cannot ban their own account.")
			return
		}
		roles, err := s.store.Roles(r.Context(), id)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if catalog.HasRole(roles, catalog.RoleAdmin) {
			s.errorPage(w, r, http.StatusConflict, "An admin", "Take the dred.admin role away first (dred role revoke), then ban the account.")
			return
		}
	}
	switch err := s.store.SetBanned(r.Context(), id, ban); {
	case errors.Is(err, catalog.ErrNotFound):
		s.notFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.audit(r, actor, "user."+r.PostFormValue("action"), "user:"+strconv.FormatInt(id, 10), reason)
	if u, err := s.store.User(r.Context(), id); err == nil && u.Handle != "" && s.forge != nil && s.forgeSignIn() {
		// A ban reaches the forge: sign-in stops there too, and open forge sessions with it.
		if err := s.forge.SetLoginProhibited(r.Context(), s.forgeAccount(u), ban); err != nil {
			s.log.Error("forge ban", "user", id, "ban", ban, "err", err)
		}
	}
	http.Redirect(w, r, "/u/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// changeOwners adds an owner to a project or removes one; a project keeps at least one.
func (s *Server) changeOwners(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	p, ok := s.reportProject(w, r)
	if !ok {
		return
	}
	uid, err := parseID(r.PostFormValue("user"))
	if err != nil {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "Which account?", "Give the account's number, as in its author page address /u/<number>.")
		return
	}
	reason, msg := reasonFrom(r)
	if msg != "" {
		s.errorPage(w, r, http.StatusUnprocessableEntity, "A reason is needed", msg)
		return
	}
	action := r.PostFormValue("action")
	switch action {
	case "add":
		if u, uerr := s.store.User(r.Context(), uid); uerr == nil && u.DisplayName == "" {
			s.errorPage(w, r, http.StatusConflict, "No name yet", "That account has not chosen its public name, so it cannot be shown as an owner. Ask its owner to sign in and choose one.")
			return
		}
		err = s.store.AddProjectOwner(r.Context(), p.ID, uid)
	case "remove":
		err = s.store.RemoveProjectOwner(r.Context(), p.ID, uid)
	default:
		s.errorPage(w, r, http.StatusBadRequest, "Bad request", "Choose add or remove.")
		return
	}
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		s.errorPage(w, r, http.StatusNotFound, "No such owner", "That account does not exist, or is not an owner of this project.")
		return
	case errors.Is(err, catalog.ErrConflict):
		s.errorPage(w, r, http.StatusConflict, "The last owner", "A project keeps at least one owner: add the new one first.")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "project.owner."+action, "project:"+p.ID, "user "+strconv.FormatInt(uid, 10)+": "+reason)
	if u, err := s.store.User(r.Context(), uid); err == nil {
		s.syncCollaborator(r.Context(), p, u, action == "add")
	}
	http.Redirect(w, r, "/p/"+p.ID, http.StatusSeeOther)
}
