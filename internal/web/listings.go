package web

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"dred/internal/addonzip"
	"dred/internal/catalog"
)

// Listing is one addon for "dred import": a project and its first release, as
// the new-project and upload forms would take them.
type Listing struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Author      string   `json:"author"` // who made it, when that is not the account it is listed under
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	License     string   `json:"license"`
	SourceURL   string   `json:"source_url"`
	IssuesURL   string   `json:"issues_url"`
	Categories  []string `json:"categories"`
	Forge       bool     `json:"forge"` // keep its source in a new repository on the forge
	Zip         string   `json:"zip"`   // its file, relative to the list
	Channel     string   `json:"channel"`
	Changelog   string   `json:"changelog"`
}

// ImportListing lists an addon under owner and publishes its zip, with the
// checks, the scan and the signature of an upload. A project the owner has
// already is left as it is, and so is a version it has already, so an import
// that stopped half-way can be run again. With dry set it only checks. It
// returns what it did, or would do.
func (s *Server) ImportListing(ctx context.Context, owner catalog.User, l Listing, zip []byte, dry bool) (string, error) {
	f := projectForm{ID: l.ID, Kind: string(catalog.KindAddon), Name: l.Name, Author: l.Author, Summary: l.Summary, Description: l.Description,
		License: l.License, SourceURL: l.SourceURL, IssuesURL: l.IssuesURL, Categories: strings.Join(l.Categories, ","), State: string(catalog.StateListed)}
	p, err := f.validate(s.cfg.Bezgelor.Enabled)
	if err != nil {
		return "", err
	}
	if l.Forge && s.forge == nil {
		return "", errors.New("forge: this DRED has none configured")
	}
	m, err := addonzip.Inspect(zip)
	if err != nil {
		return "", fmt.Errorf("the zip was refused: %w", err)
	}
	if _, err := releaseFromManifest(p, m, catalog.Channel(l.Channel)); err != nil {
		return "", err
	}
	have, err := s.store.Project(ctx, p.ID)
	isNew := errors.Is(err, catalog.ErrNotFound)
	if err != nil && !isNew {
		return "", err
	}
	did := []string{}
	if isNew {
		did = append(did, "project")
		if !dry {
			p.CreatedAt, p.UpdatedAt = s.now(), s.now()
			if l.Forge {
				if err := s.makeForgeRepo(ctx, &p); err != nil {
					return "", err
				}
			}
			if err := s.store.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
				if l.Forge {
					if derr := s.forge.DeleteRepo(ctx, p.ID); derr != nil {
						s.log.Error("removing the repository of a project that was refused", "project", p.ID, "err", derr)
					}
				}
				if errors.Is(err, catalog.ErrNameTaken) {
					return "", errors.New("another project has that name")
				}
				return "", err
			}
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.create", Target: "project:" + p.ID, Detail: "by dred import"})
			s.syncCollaborator(ctx, p, owner, true)
		}
	} else {
		if !slices.ContainsFunc(have.Owners, func(u catalog.User) bool { return u.ID == owner.ID }) {
			return "", errors.New("a project with that id belongs to another account")
		}
		p = have
		if _, err := s.store.Release(ctx, p.ID, m.Version); err == nil {
			return "nothing to do: " + m.Version.String() + " is there", nil
		} else if !errors.Is(err, catalog.ErrNotFound) {
			return "", err
		}
	}
	did = append(did, fmt.Sprintf("release %s (API %v, %d files in %s)", m.Version, m.APIVersions, m.Files, strings.Join(m.Folders, ", ")))
	if dry {
		if len(m.Flags) > 0 {
			did = append(did, "review flags: "+strings.Join(m.Flags, ", "))
		}
		return "would add " + strings.Join(did, "; "), nil
	}
	rel, refused, err := s.publish(ctx, p, owner.ID, "", publishInput{Data: zip, Channel: catalog.Channel(l.Channel), Changelog: l.Changelog})
	if err != nil {
		return "", err
	}
	if refused != nil {
		return "", errors.New(refused.Msg)
	}
	s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "release." + releaseAction(rel), Target: "project:" + p.ID + "@" + rel.Version.String(),
		Detail: "by dred import, sha256 " + rel.FileSHA256 + holdNote(rel)})
	return "added " + strings.Join(did, "; ") + ", " + string(rel.State), nil
}
