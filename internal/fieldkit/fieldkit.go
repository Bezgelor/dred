// Package fieldkit seeds the Bezgelor Field Kit as DRED's first listing
// (spec 4). This is Bezgelor's integration, not part of DRED itself: the
// real zip is built by the Bezgelor portal, so a fixture stands in for it
// until the portal publishes its releases here.
package fieldkit

import (
	"archive/zip"
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"time"

	"dred/internal/addonzip"
	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/signing"
)

// ProjectID is the Field Kit's DRED id.
const ProjectID = "bezgelor-field-kit"

//go:embed fixture
var fixtureFS embed.FS

// Project is the Field Kit's listing.
func Project(now time.Time) catalog.Project {
	return catalog.Project{
		ID: ProjectID, Kind: catalog.KindAddon, Name: "Bezgelor Field Kit", Author: "Bezgelor",
		Summary: "Testing and bug reporting for Bezgelor servers.",
		Description: "The Field Kit is an in-game addon for Bezgelor servers: guided test cases, quest and retest tracking, " +
			"and bug reports sent straight from the game.\n\n" +
			"This listing was seeded with a fixture that stands in for the zip the Bezgelor portal builds; " +
			"its releases will be published here by the portal's release step.",
		License: "AGPL-3.0-only", Categories: []string{"testing", "tools"}, State: catalog.StateListed,
		CreatedAt: now, UpdatedAt: now,
	}
}

// FixtureZip builds the fixture zip, byte for byte the same every time.
func FixtureZip() ([]byte, error) {
	var names []string
	err := fs.WalkDir(fixtureFS, "fixture", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, p)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	stamp := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	for _, n := range names {
		body, err := fixtureFS.ReadFile(n)
		if err != nil {
			return nil, err
		}
		h := &zip.FileHeader{Name: path.Clean(n[len("fixture/"):]), Method: zip.Deflate, Modified: stamp}
		h.SetMode(0o644)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Seed lists the Field Kit (if it is not listed yet) and publishes the
// release in data (if that version is not there yet). It reports whether it
// published a release. With a signer (nil for none) the release carries a signed record.
func Seed(ctx context.Context, st catalog.Store, blobs *blob.Store, data []byte, owners []int64, now time.Time, sg signing.Signer) (bool, error) {
	m, err := addonzip.Inspect(data)
	if err != nil {
		return false, fmt.Errorf("field kit zip: %w", err)
	}
	if m.DRED != nil && m.DRED.ID != ProjectID {
		return false, fmt.Errorf("field kit zip: dred.json id is %q, not %q", m.DRED.ID, ProjectID)
	}
	p := Project(now)
	if err := st.CreateProject(ctx, p, owners); err != nil && !errors.Is(err, catalog.ErrConflict) {
		return false, err
	}
	if _, err := st.Release(ctx, ProjectID, m.Version); err == nil {
		return false, nil
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return false, err
	}
	sum, size, err := blobs.Put(bytes.NewReader(data), ".zip")
	if err != nil {
		return false, err
	}
	rel := catalog.Release{ProjectID: ProjectID, Version: m.Version, Channel: catalog.ChannelRelease, APIVersions: m.APIVersions,
		FileSHA256: sum, FileSize: size, FileName: m.Folder + "-" + m.Version.String() + ".zip", State: catalog.ReleasePublished,
		Changelog: "Seeded as DRED's first listing.", CreatedAt: now, PublishedAt: builtAt(data, now)}
	if m.DRED != nil {
		if m.DRED.Channel != "" {
			rel.Channel = m.DRED.Channel
		}
		rel.Dependencies, rel.Bezgelor = m.DRED.Dependencies, m.DRED.Bezgelor
	}
	if sg != nil {
		s, err := sg.Sign(ctx, signing.Record{Project: rel.ProjectID, Version: rel.Version.String(), Channel: string(rel.Channel), SHA256: rel.FileSHA256, PublishedAt: rel.PublishedAt})
		if err != nil {
			return false, fmt.Errorf("signing the release: %w", err)
		}
		rel.KeyID, rel.Signature = s.KeyID, s.Signature
	}
	if _, err := st.CreateRelease(ctx, rel); err != nil {
		return false, err
	}
	return true, nil
}

// builtAt is when the zip was made: its newest entry's time, or fallback when
// the zip carries none. A seeded release is dated by its build, not the seeding.
func builtAt(data []byte, fallback time.Time) time.Time {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fallback
	}
	var t time.Time
	for _, f := range zr.File {
		if f.Modified.After(t) {
			t = f.Modified
		}
	}
	if t.IsZero() || t.After(fallback) {
		return fallback
	}
	return t.UTC()
}
