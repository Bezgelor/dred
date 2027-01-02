package web

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"dred/internal/addonzip"
	"dred/internal/catalog"
	"dred/internal/forge"
)

// A direct upload has no build commit. Only use forge metadata when every
// uploaded file matches one tagged tree. The ZIP itself is the last source.
func (s *Server) uploadNotes(ctx context.Context, p catalog.Project, in publishInput, m addonzip.Manifest, files []catalog.ReleaseFile) string {
	if in.Changelog != "" || in.SourceURL != "" || p.ForgeRepo == "" || p.Repo != "" {
		return in.Changelog
	}
	version := m.Version.String()
	if s.forge != nil && p.State.Public() && p.ForgeRepo == s.cfg.Forge.Org+"/"+p.ID {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if notes := s.matchingTagNotes(ctx, p.ID, version, m.Folder, files); notes != "" {
			return notes
		}
	}
	if len(m.Changelog) > 0 && utf8.Valid(m.Changelog) {
		return releaseChangelog(versionSection(m.Changelog, version))
	}
	return ""
}

func (s *Server) matchingTagNotes(ctx context.Context, repo, version, folder string, files []catalog.ReleaseFile) string {
	name := "v" + version
	tag, err := s.forge.Tag(ctx, repo, name)
	if errors.Is(err, forge.ErrNotFound) {
		name = version
		tag, err = s.forge.Tag(ctx, repo, name)
	}
	if err != nil || tag.Name != name || tag.CommitSHA == "" {
		return ""
	}
	body, _ := s.forge.ReleaseNotes(ctx, repo, name)
	src, err := s.forge.Archive(ctx, repo, tag.CommitSHA)
	if err != nil {
		return ""
	}
	defer src.Close()
	if !matchesUpload(src, folder, files) {
		return ""
	}
	// Confirm the tag still points to the tree we compared.
	current, err := s.forge.Tag(ctx, repo, name)
	if err != nil || current.Name != name || current.CommitSHA != tag.CommitSHA {
		return ""
	}
	return s.tagOrFileNotes(ctx, repo, version, body, current)
}

// Compare hashes while streaming, without unpacking untrusted source to disk.
// Addon files must all be rooted together. A ZIP may bundle the repository's
// top-level documentation alongside an addon in a subdirectory.
func matchesUpload(src io.Reader, folder string, files []catalog.ReleaseFile) bool {
	if len(files) == 0 {
		return false
	}
	gz, err := gzip.NewReader(io.LimitReader(src, maxSourceArchive))
	if err != nil {
		return false
	}
	defer gz.Close()
	limit := &io.LimitedReader{R: gz, N: 200 << 20}
	tr := tar.NewReader(limit)
	sums := map[string]string{}
	for _, f := range files {
		sums[f.Name] = ""
		if name, ok := strings.CutPrefix(f.Name, folder+"/"); ok {
			sums[name] = ""
		}
	}
	for {
		h, err := tr.Next()
		if err == io.EOF && limit.N > 0 {
			break
		}
		if err != nil {
			return false
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		_, name, ok := strings.Cut(h.Name, "/")
		if !ok {
			return false
		}
		prev, needed := sums[name]
		if !needed {
			continue
		}
		if prev != "" {
			return false
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, tr); err != nil {
			return false
		}
		sums[name] = hex.EncodeToString(sum.Sum(nil))
	}
	nested, root := true, true
	for _, f := range files {
		name, main := strings.CutPrefix(f.Name, folder+"/")
		root = root && main && sums[name] == f.SHA256
		hash := sums[f.Name]
		if main && hash == "" {
			switch strings.ToUpper(name) {
			case "README.MD", "CHANGELOG.MD", "LICENSE", "LICENSE.TXT", "LICENCE", "COPYING", "NOTICE":
				hash = sums[name]
			}
		}
		nested = nested && hash == f.SHA256
	}
	return nested || root
}
