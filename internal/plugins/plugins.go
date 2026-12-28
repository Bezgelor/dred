// Package plugins publishes administrator-reviewed, data-only desktop extensions.
package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/signing"
)

func Publish(ctx context.Context, st catalog.Store, blobs *blob.Store, now time.Time, sg signing.Signer, owner catalog.User, manifest []byte) (bool, error) {
	if owner.ID <= 0 || owner.DisplayName == "" || owner.Banned {
		return false, errors.New("a named, active project owner is required")
	}
	if sg == nil {
		return false, errors.New("plugin publication requires a release signer")
	}
	if len(manifest) > 64<<10 {
		return false, errors.New("plugin manifest too large")
	}
	var m struct {
		Service                                                                                              string
		Protocol                                                                                             int
		Runtime                                                                                              json.RawMessage
		Permissions                                                                                          []string
		Project, Name, Author, Description, Overview, Version, MinDred, License, Source, Changelog, Kind, ID string
		HostAPI                                                                                              int
		Views                                                                                                []json.RawMessage
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return false, err
	}
	u, err := url.Parse(m.Source)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || !catalog.ValidProjectID(m.Project) || m.ID == "" || m.Kind != "plugin" || m.HostAPI != 2 || len(m.Views) == 0 || m.Name == "" || m.Author == "" || m.License == "" || m.Overview == "" {
		return false, errors.New("invalid plugin identity, source or screens")
	}
	v, err := catalog.ParseVersion(m.Version)
	if err != nil {
		return false, err
	}
	minVersion, err := catalog.ParseVersion(m.MinDred)
	if err != nil {
		return false, err
	}
	if err := checkRuntime(m.Runtime, m.Project, m.Service, m.Protocol, minVersion, m.Permissions); err != nil {
		return false, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("plugin.json")
	if err != nil {
		return false, err
	}
	if _, err = w.Write(manifest); err != nil {
		return false, err
	}
	if err = zw.Close(); err != nil {
		return false, err
	}
	sum, size, err := blobs.Put(&buf, ".zip")
	if err != nil {
		return false, err
	}
	p := catalog.Project{ID: m.Project, Kind: catalog.KindPlugin, Name: m.Name, Author: m.Author, Summary: m.Description,
		Description: m.Overview, License: m.License, SourceURL: m.Source, Categories: []string{"tools"}, State: catalog.StateListed, CreatedAt: now, UpdatedAt: now}
	var previous *catalog.Project
	if err = st.CreateProject(ctx, p, []int64{owner.ID}); err != nil {
		if !errors.Is(err, catalog.ErrConflict) {
			return false, err
		}
		existing, e := st.Project(ctx, p.ID)
		if e != nil {
			return false, e
		}
		owned := false
		for _, o := range existing.Owners {
			if o.ID == owner.ID {
				owned = true
			}
		}
		if !owned || existing.Kind != catalog.KindPlugin || existing.State != catalog.StateListed {
			return false, errors.New("reserved project unavailable")
		}
		previous = &existing
	}
	// Only the newest package controls the public listing. A retry can finish
	// updating metadata after a failed write, without rolling it back.
	syncListing := func() error {
		if previous == nil {
			return nil
		}
		versions, err := st.LatestVersions(ctx, []string{p.ID})
		if err != nil {
			return err
		}
		if versions[p.ID][catalog.ChannelBeta] != v {
			return nil
		}
		previous.Name, previous.Author, previous.Summary = p.Name, p.Author, p.Summary
		previous.Description, previous.License, previous.SourceURL = p.Description, p.License, p.SourceURL
		return st.UpdateProject(ctx, *previous)
	}
	old, err := st.Release(ctx, p.ID, v)
	if err == nil {
		if old.FileSHA256 != sum || old.MinDred != m.MinDred || old.Channel != catalog.ChannelBeta {
			return false, errors.New("plugin changed without a version bump")
		}
		return false, syncListing()
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return false, err
	}
	if previous != nil && catalog.NameKey(previous.Name) != catalog.NameKey(p.Name) {
		_, free, err := st.ProjectAvailable(ctx, "", p.Name)
		if err != nil {
			return false, err
		}
		if !free {
			return false, catalog.ErrNameTaken
		}
	}
	rel := catalog.Release{ProjectID: p.ID, Version: v, MinDred: m.MinDred, Channel: catalog.ChannelBeta,
		FileSHA256: sum, FileSize: size, FileName: p.ID + "-" + m.Version + ".zip", State: catalog.ReleasePublished,
		Changelog: m.Changelog, CreatedAt: now, PublishedAt: now}
	sig, err := sg.Sign(ctx, signing.Record{Project: p.ID, Version: m.Version, Channel: string(rel.Channel), SHA256: sum, PublishedAt: now})
	if err != nil {
		return false, err
	}
	rel.KeyID, rel.Signature = sig.KeyID, sig.Signature
	if _, err = st.CreateRelease(ctx, rel); err != nil {
		return false, err
	}
	st.Audit(ctx, catalog.AuditEntry{Action: "release.publish", Target: "project:" + p.ID, Detail: "published reviewed plugin " + m.Version})
	return true, syncListing()
}
