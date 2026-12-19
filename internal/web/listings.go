package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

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
	Icon        string   `json:"icon"`        // a PNG or JPEG file, relative to the list
	Screenshots []Shot   `json:"screenshots"` // likewise, in order
}

// Shot is a screenshot in a Listing.
type Shot struct {
	File    string `json:"file"`
	Caption string `json:"caption"`
}

// ImportListing lists an addon under owner and publishes its zip, with the
// checks, the scan and the signature of an upload; read gets the files it
// names. What the owner has already is left as it is: the project, the version,
// the picture, and the screenshots when there are any. So an import that
// stopped half-way can be run again, and pictures can follow later. With dry
// set it only checks. It returns what it did, or would do.
func (s *Server) ImportListing(ctx context.Context, owner catalog.User, l Listing, read func(name string) ([]byte, error), dry bool) (string, error) {
	f := projectForm{ID: l.ID, Kind: string(catalog.KindAddon), Name: l.Name, Author: l.Author, Summary: l.Summary, Description: l.Description,
		License: l.License, SourceURL: l.SourceURL, IssuesURL: l.IssuesURL, Categories: strings.Join(l.Categories, ","), State: string(catalog.StateListed)}
	p, err := f.validate(s.cfg.Bezgelor.Enabled)
	if err != nil {
		return "", err
	}
	if l.Forge && s.forge == nil {
		return "", errors.New("forge: this DRED has none configured")
	}
	zip, err := read(l.Zip)
	if err != nil {
		return "", err
	}
	m, err := addonzip.Inspect(zip)
	if err != nil {
		return "", fmt.Errorf("the zip was refused: %w", err)
	}
	if _, err := releaseFromManifest(p, m, catalog.Channel(l.Channel)); err != nil {
		return "", err
	}
	pics, err := readPictures(l, read)
	if err != nil {
		return "", err
	}
	have, err := s.store.Project(ctx, p.ID)
	isNew := errors.Is(err, catalog.ErrNotFound)
	if err != nil && !isNew {
		return "", err
	}
	did, publish := []string{}, true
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
			publish = false
		} else if !errors.Is(err, catalog.ErrNotFound) {
			return "", err
		}
	}
	if pics.icon != nil && p.Icon == "" {
		did = append(did, "picture")
		if !dry {
			sum, _, err := s.blobs.Put(bytes.NewReader(pics.icon), ".png")
			if err != nil {
				return "", err
			}
			if err := s.store.SetProjectIcon(ctx, p.ID, sum); err != nil {
				return "", err
			}
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.picture", Target: "project:" + p.ID, Detail: "by dred import, sha256 " + sum})
		}
	}
	if len(pics.shots) > 0 {
		old, err := s.store.Screenshots(ctx, p.ID)
		if err != nil {
			return "", err
		}
		if len(old) == 0 {
			did = append(did, fmt.Sprintf("%d screenshots", len(pics.shots)))
			for _, sh := range pics.shots {
				if dry {
					break
				}
				sum, _, err := s.blobs.Put(bytes.NewReader(sh.data), sh.Ext)
				if err != nil {
					return "", err
				}
				sc := sh.Screenshot
				sc.ProjectID, sc.SHA256, sc.CreatedBy, sc.CreatedAt = p.ID, sum, owner.ID, s.now()
				if sc, err = s.store.AddScreenshot(ctx, sc); err != nil {
					return "", err
				}
				s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.screenshot", Target: "project:" + p.ID, Detail: fmt.Sprintf("added %d by dred import, sha256 %s", sc.ID, sum)})
			}
		}
	}
	if publish {
		what := fmt.Sprintf("release %s (API %v, %d files in %s)", m.Version, m.APIVersions, m.Files, strings.Join(m.Folders, ", "))
		if dry {
			if len(m.Flags) > 0 {
				what += "; review flags: " + strings.Join(m.Flags, ", ")
			}
		} else {
			rel, refused, err := s.publish(ctx, p, owner.ID, "", publishInput{Data: zip, Channel: catalog.Channel(l.Channel), Changelog: l.Changelog})
			if err != nil {
				return "", err
			}
			if refused != nil {
				return "", errors.New(refused.Msg)
			}
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "release." + releaseAction(rel), Target: "project:" + p.ID + "@" + rel.Version.String(),
				Detail: "by dred import, sha256 " + rel.FileSHA256 + holdNote(rel)})
			what += ", " + string(rel.State)
		}
		did = append(did, what)
	}
	switch {
	case len(did) == 0:
		return "nothing to do: " + m.Version.String() + " is there", nil
	case dry:
		return "would add " + strings.Join(did, "; "), nil
	}
	return "added " + strings.Join(did, "; "), nil
}

type pictures struct {
	icon  []byte // ready to store; nil for none
	shots []importedShot
}

type importedShot struct {
	catalog.Screenshot
	data []byte
}

// readPictures reads and checks a listing's images as the upload forms do, and
// encodes them again.
func readPictures(l Listing, read func(string) ([]byte, error)) (pictures, error) {
	var out pictures
	get := func(name string) ([]byte, error) {
		b, err := read(name)
		if err == nil && len(b) > maxScreenshotBytes {
			err = errors.New("larger than 5 MB")
		}
		return b, err
	}
	if l.Icon != "" {
		b, err := get(l.Icon)
		if err == nil {
			out.icon, err = makeIcon(b)
		}
		if err != nil {
			return out, fmt.Errorf("%s: %w", l.Icon, err)
		}
	}
	if len(l.Screenshots) > maxScreenshots {
		return out, fmt.Errorf("%d screenshots, more than %d", len(l.Screenshots), maxScreenshots)
	}
	for _, sh := range l.Screenshots {
		if utf8.RuneCountInString(sh.Caption) > maxCaption {
			return out, fmt.Errorf("%s: a caption is at most %d characters", sh.File, maxCaption)
		}
		b, err := get(sh.File)
		if err != nil {
			return out, fmt.Errorf("%s: %w", sh.File, err)
		}
		data, ext, wd, ht, err := reencode(b)
		if err != nil {
			return out, fmt.Errorf("%s: %w", sh.File, err)
		}
		out.shots = append(out.shots, importedShot{catalog.Screenshot{Ext: ext, Width: wd, Height: ht, Caption: sh.Caption}, data})
	}
	return out, nil
}
