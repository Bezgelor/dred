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
	// For a native client mod instead of an addon: it has no zip, for DRED builds it.
	Native *ListedNative `json:"native"`
}

// ListedNative is how DRED builds a listed native client mod (spec 1.4.2).
type ListedNative struct {
	Source      string   `json:"source"` // the public repository DRED mirrors
	Recipe      string   `json:"recipe"`
	ClientBuild int      `json:"client_build"`
	Files       []string `json:"files"` // each "build/version.dll -> version.dll"
}

// Shot is a screenshot in a Listing.
type Shot struct {
	File    string `json:"file"`
	Caption string `json:"caption"`
}

func (l Listing) form(kind catalog.Kind) projectForm {
	return projectForm{ID: l.ID, Kind: string(kind), Name: l.Name, Author: l.Author, Summary: l.Summary, Description: l.Description,
		License: l.License, SourceURL: l.SourceURL, IssuesURL: l.IssuesURL, Categories: strings.Join(l.Categories, ","), State: string(catalog.StateListed)}
}

// ImportListing lists an addon under owner and publishes its zip, with the
// checks, the scan and the signature of an upload; read gets the files it
// names. What the owner has already is left as it is: the project, the version,
// the picture, and the screenshots when there are any. So an import that
// stopped half-way can be run again, and pictures can follow later. With dry
// set it only checks. It returns what it did, or would do.
func (s *Server) ImportListing(ctx context.Context, owner catalog.User, l Listing, read func(name string) ([]byte, error), dry bool) (string, error) {
	if l.Native != nil {
		return s.importNative(ctx, owner, l, read, dry)
	}
	f := l.form(catalog.KindAddon)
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
	p, isNew, err := s.listProject(ctx, owner, p, l.Forge, dry)
	if err != nil {
		return "", err
	}
	did, publish := []string{}, true
	if isNew {
		did = append(did, "project")
	} else if _, err := s.store.Release(ctx, p.ID, m.Version); err == nil {
		publish = false
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return "", err
	}
	more, err := s.importPictures(ctx, owner, p, pics, dry)
	if err != nil {
		return "", err
	}
	did = append(did, more...)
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

// listProject finds the listing's project, or creates it under owner.
func (s *Server) listProject(ctx context.Context, owner catalog.User, p catalog.Project, onForge, dry bool) (catalog.Project, bool, error) {
	have, err := s.store.Project(ctx, p.ID)
	if err == nil {
		if !slices.ContainsFunc(have.Owners, func(u catalog.User) bool { return u.ID == owner.ID }) {
			return p, false, errors.New("a project with that id belongs to another account")
		}
		return have, false, nil
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return p, false, err
	}
	if dry {
		return p, true, nil
	}
	p.CreatedAt, p.UpdatedAt = s.now(), s.now()
	if onForge {
		if err := s.makeForgeRepo(ctx, &p); err != nil {
			return p, true, err
		}
	}
	if err := s.store.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
		if onForge {
			if derr := s.forge.DeleteRepo(ctx, p.ID); derr != nil {
				s.log.Error("removing the repository of a project that was refused", "project", p.ID, "err", derr)
			}
		}
		if errors.Is(err, catalog.ErrNameTaken) {
			return p, true, errors.New("another project has that name")
		}
		return p, true, err
	}
	s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.create", Target: "project:" + p.ID, Detail: "by dred import"})
	s.syncCollaborator(ctx, p, owner, true)
	return p, true, nil
}

// importPictures adds the pictures the project does not have yet.
func (s *Server) importPictures(ctx context.Context, owner catalog.User, p catalog.Project, pics pictures, dry bool) ([]string, error) {
	var did []string
	if pics.icon != nil && p.Icon == "" {
		did = append(did, "picture")
		if !dry {
			sum, _, err := s.blobs.Put(bytes.NewReader(pics.icon), ".png")
			if err != nil {
				return nil, err
			}
			if err := s.store.SetProjectIcon(ctx, p.ID, sum); err != nil {
				return nil, err
			}
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.picture", Target: "project:" + p.ID, Detail: "by dred import, sha256 " + sum})
		}
	}
	if len(pics.shots) > 0 {
		old, err := s.store.Screenshots(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if len(old) == 0 {
			did = append(did, fmt.Sprintf("%d screenshots", len(pics.shots)))
			for _, sh := range pics.shots {
				if dry {
					break
				}
				sum, _, err := s.blobs.Put(bytes.NewReader(sh.data), sh.Ext)
				if err != nil {
					return nil, err
				}
				sc := sh.Screenshot
				sc.ProjectID, sc.SHA256, sc.CreatedBy, sc.CreatedAt = p.ID, sum, owner.ID, s.now()
				if sc, err = s.store.AddScreenshot(ctx, sc); err != nil {
					return nil, err
				}
				s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.screenshot", Target: "project:" + p.ID, Detail: fmt.Sprintf("added %d by dred import, sha256 %s", sc.ID, sum)})
			}
		}
	}
	return did, nil
}

// importNative lists a native client mod, mirrors its source onto the forge and
// sets how DRED builds it. It releases nothing: a tag is built, and a person
// reviews the result (spec 1.4).
func (s *Server) importNative(ctx context.Context, owner catalog.User, l Listing, read func(name string) ([]byte, error), dry bool) (string, error) {
	if s.forge == nil {
		return "", errors.New("native: DRED builds native mods only with a forge, and this one has none configured")
	}
	if l.Zip != "" || l.Channel != "" || l.Changelog != "" || l.Forge {
		return "", errors.New("native: DRED builds a native mod from its source, so it takes no zip, channel, changelog or forge")
	}
	n := l.Native
	source, err := mirrorURL(n.Source, s.cfg.Forge.MirrorHosts)
	if err != nil {
		return "", err
	}
	if _, known := recipeNamed(n.Recipe); !known {
		return "", errors.New("recipe: choose one of DRED's")
	}
	if n.ClientBuild < 1 || n.ClientBuild > 1_000_000 {
		return "", errors.New("client_build: the build number the mod targets, such as 16042")
	}
	files, err := parseNativeFiles(strings.Join(n.Files, "\n"))
	if err != nil {
		return "", err
	}
	f := l.form(catalog.KindNative)
	f.ExternalURL = source
	p, err := f.validate(s.cfg.Bezgelor.Enabled)
	if err != nil {
		return "", err
	}
	pics, err := readPictures(l, read)
	if err != nil {
		return "", err
	}
	p, isNew, err := s.listProject(ctx, owner, p, false, dry)
	if err != nil {
		return "", err
	}
	var did []string
	if isNew {
		did = append(did, "project")
	} else if p.Kind != catalog.KindNative {
		return "", errors.New("the project with that id is not a native client mod")
	} else if p.ForgeRepo != "" && p.Repo != source {
		return "", errors.New("the project with that id is built from another source")
	}
	if p.ForgeRepo == "" {
		did = append(did, "a mirror of "+source)
		if !dry {
			if err := s.mirrorProject(ctx, &p, source); err != nil {
				return "", err
			}
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "project.mirror", Target: "project:" + p.ID, Detail: source + " mirrored as " + p.ForgeRepo + " by dred import"})
		}
	}
	if _, err := s.store.NativeBuild(ctx, p.ID); errors.Is(err, catalog.ErrNotFound) {
		did = append(did, "build settings")
		if !dry {
			if err := s.store.SetNativeBuild(ctx, catalog.NativeBuild{ProjectID: p.ID, Recipe: n.Recipe, ClientBuild: n.ClientBuild, Files: files, UpdatedBy: owner.ID, UpdatedAt: s.now()}); err != nil {
				return "", err
			}
			s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: owner.ID, Action: "native.settings", Target: "project:" + p.ID,
				Detail: fmt.Sprintf("%s, client %d, files: %s, by dred import", n.Recipe, n.ClientBuild, strings.Join(n.Files, "; "))})
		}
	} else if err != nil {
		return "", err
	}
	more, err := s.importPictures(ctx, owner, p, pics, dry)
	if err != nil {
		return "", err
	}
	if did = append(did, more...); len(did) == 0 {
		return "nothing to do: it is there", nil
	} else if dry {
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
