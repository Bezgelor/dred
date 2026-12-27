// Package plugins publishes reviewed, data-only desktop extensions. Only
// manifests compiled into the server can be published through this command.
package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/signing"
)

//go:embed local-server.json
var manifest []byte

func Publish(ctx context.Context, st catalog.Store, blobs *blob.Store, now time.Time, sg signing.Signer) (bool, error) {
	if sg == nil {
		return false, errors.New("plugin publication requires a release signer")
	}
	var m struct{ Project, Name, Description, Version, MinDred string }
	if err := json.Unmarshal(manifest, &m); err != nil {
		return false, err
	}
	v, err := catalog.ParseVersion(m.Version)
	if err != nil {
		return false, err
	}
	if _, err = catalog.ParseVersion(m.MinDred); err != nil {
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
	p := catalog.Project{ID: m.Project, Kind: catalog.KindPlugin, Name: m.Name, Author: "Bezgelor", Summary: m.Description,
		Description: "This beta requires DRED 0.2.0 or newer and your own WildStar client (build 16042). After installing the plugin, open Bezgelor Server to download the server and set up a private world. Nothing starts automatically. Back up your characters before updating. The Developer tab lets you test changes in a separate world.",
		License:     "BSD-3-Clause", SourceURL: "https://github.com/Bezgelor/dred", Categories: []string{"tools"}, State: catalog.StateListed, CreatedAt: now, UpdatedAt: now}
	if err = st.CreateProject(ctx, p, nil); err != nil {
		if !errors.Is(err, catalog.ErrConflict) {
			return false, err
		}
		existing, e := st.Project(ctx, p.ID)
		if e != nil {
			return false, e
		}
		if existing.Kind != catalog.KindPlugin || existing.State != catalog.StateListed {
			return false, errors.New("reserved project unavailable")
		}
	}
	old, err := st.Release(ctx, p.ID, v)
	if err == nil {
		if old.FileSHA256 != sum || old.MinDred != m.MinDred || old.Channel != catalog.ChannelBeta {
			return false, errors.New("plugin changed without a version bump")
		}
		return false, nil
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return false, err
	}
	rel := catalog.Release{ProjectID: p.ID, Version: v, MinDred: m.MinDred, Channel: catalog.ChannelBeta,
		FileSHA256: sum, FileSize: size, FileName: p.ID + "-" + m.Version + ".zip", State: catalog.ReleasePublished,
		Changelog: "Bezgelor Server beta with backups and optional developer tools.", CreatedAt: now, PublishedAt: now}
	sig, err := sg.Sign(ctx, signing.Record{Project: p.ID, Version: m.Version, Channel: string(rel.Channel), SHA256: sum, PublishedAt: now})
	if err != nil {
		return false, err
	}
	rel.KeyID, rel.Signature = sig.KeyID, sig.Signature
	if _, err = st.CreateRelease(ctx, rel); err != nil {
		return false, err
	}
	st.Audit(ctx, catalog.AuditEntry{Action: "release.publish", Target: "project:" + p.ID, Detail: "published reviewed plugin " + m.Version})
	return true, nil
}
