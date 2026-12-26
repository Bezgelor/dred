package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"

	"dred/internal/addonzip"
	"dred/internal/catalog"
)

// Fingerprints (spec 6.1): every addon release lists its files with their
// hashes, and carries its folder's fingerprint, so the app can recognise an
// addon a player installed by hand and manage it from then on.

func fingerprint(data []byte) ([]catalog.ReleaseFile, string, error) {
	sums, folder, err := addonzip.Fingerprint(data)
	if err != nil {
		return nil, "", err
	}
	files := make([]catalog.ReleaseFile, len(sums))
	for i, f := range sums {
		files[i] = catalog.ReleaseFile{Name: f.Path, SHA256: f.SHA256, Size: f.Size}
	}
	return files, folder, nil
}

// Backfill fingerprints the addon releases stored before fingerprints were
// kept, a few at a time, until none is left or ctx is done.
func (s *Server) Backfill(ctx context.Context) {
	for ctx.Err() == nil {
		rels, err := s.store.Unfingerprinted(ctx, 20)
		if err != nil {
			s.log.Error("fingerprint backfill", "err", err)
			return
		}
		if len(rels) == 0 {
			return
		}
		done := 0
		for _, rel := range rels {
			if s.backfillOne(ctx, rel) {
				done++
			}
		}
		if done == 0 {
			return // nothing more can be done now (files missing); the log says which
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *Server) backfillOne(ctx context.Context, rel catalog.Release) bool {
	f, err := s.blobs.Open(rel.FileSHA256, ".zip")
	if err != nil {
		s.log.Error("fingerprint backfill: file", "release", rel.ID, "err", err)
		return false
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		s.log.Error("fingerprint backfill: read", "release", rel.ID, "err", err)
		return false
	}
	files, folder, err := fingerprint(data)
	if err == nil {
		err = s.store.SetFingerprint(ctx, rel.ID, folder, files)
	}
	if err != nil {
		s.log.Error("fingerprint backfill", "release", rel.ID, "err", err)
		return false
	}
	return true
}

const maxFingerprintQuery = 500

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

type fingerprintMatch struct {
	Folder  string `json:"folder_sha256"`
	Project string `json:"project"`
	Version string `json:"version"`
	URL     string `json:"url"`
}

// apiFingerprints answers which published releases have the given folder
// fingerprints: POST {"folders": ["<sha256>", ...]}, at most 500. Nothing
// about the asker is kept.
func (s *Server) apiFingerprints(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Folders []string `json:"folders"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, `a JSON body: {"folders": ["<sha256>", ...]}`)
		return
	}
	if len(in.Folders) > maxFingerprintQuery {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "at most 500 folders a request")
		return
	}
	for _, f := range in.Folders {
		if !sha256Re.MatchString(f) {
			writeJSONError(w, http.StatusBadRequest, "each folder is a lower-case hex SHA-256")
			return
		}
	}
	rels, err := s.store.ReleasesByFolder(r.Context(), in.Folders)
	if err != nil {
		s.log.Error("fingerprints", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "server error")
		return
	}
	out := struct {
		Matches []fingerprintMatch `json:"matches"`
	}{Matches: []fingerprintMatch{}}
	for _, rel := range rels {
		p, err := s.store.Project(r.Context(), rel.ProjectID)
		if err != nil || !p.State.Public() || p.ArchivedAddon() {
			continue
		}
		out.Matches = append(out.Matches, fingerprintMatch{Folder: rel.FolderSHA256, Project: rel.ProjectID, Version: rel.Version.String(),
			URL: s.cfg.BaseURL + "/api/v1/projects/" + rel.ProjectID + "/releases/" + rel.Version.String()})
	}
	writeJSON(w, http.StatusOK, out)
}
