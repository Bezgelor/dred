package web

import (
	"bytes"
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"dred/internal/catalog"
	"dred/internal/forge"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Snapshot notes once at handoff to DRED's normal publishing checks. A
// deleted or moved tag can still use the file at the original commit.
func (s *Server) forgeAddonNotes(r *http.Request, p catalog.Project, b catalog.Build) string {
	if s.forge == nil || p.Kind != catalog.KindAddon || p.ForgeRepo != s.cfg.Forge.Org+"/"+p.ID ||
		b.CommitSHA == "" || strings.TrimPrefix(b.Tag, "v") != b.Version {
		return ""
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	body, _ := s.forge.ReleaseNotes(ctx, p.ID, b.Tag)
	tag, err := s.forge.Tag(ctx, p.ID, b.Tag)
	if err == nil && tag.Name == b.Tag && tag.CommitSHA == b.CommitSHA &&
		(s.cfg.Forge.UnsignedTags || tag.Signed && s.signerCanPublish(r, p, tag.SignerEmail)) {
		return s.tagOrFileNotes(ctx, p.ID, b.Version, body, tag)
	}
	return s.fileNotes(ctx, p.ID, b.Version, b.CommitSHA)
}

func (s *Server) tagOrFileNotes(ctx context.Context, repo, version, body string, tag forge.Tag) string {
	if notes := releaseChangelog(body); notes != "" {
		return notes
	}
	if tag.Annotated {
		if notes := tagNotes(tag.Message, version); notes != "" {
			return notes
		}
	}
	return s.fileNotes(ctx, repo, version, tag.CommitSHA)
}

func (s *Server) fileNotes(ctx context.Context, repo, version, commit string) string {
	data, err := s.forge.File(ctx, repo, "CHANGELOG.md", commit)
	if err != nil || len(data) == 1<<20 || !utf8.Valid(data) {
		return ""
	}
	return releaseChangelog(versionSection(data, version))
}

// Some forge versions include the detached signature in the annotation.
var signatureLine = regexp.MustCompile(`(?m)^-----BEGIN (?:PGP SIGNATURE|SSH SIGNATURE|SIGNED MESSAGE)-----\r?$`)

func tagNotes(message, version string) string {
	if i := signatureLine.FindStringIndex(message); i != nil {
		message = message[:i[0]]
	}
	notes := releaseChangelog(message)
	title := strings.ToLower(notes)
	title = strings.TrimPrefix(title, "release ")
	title = strings.TrimPrefix(title, "version ")
	if strings.TrimPrefix(title, "v") == version {
		return ""
	}
	return notes
}

// Accept Keep a Changelog headings, simple versions and linked versions.
// A prerelease or a longer patch number must not match a stable version.
var versionTitle = regexp.MustCompile(`(?i)^(?:(?:release|version)\s+)?(?:v?([0-9]+\.[0-9]+\.[0-9]+)|\[v?([0-9]+\.[0-9]+\.[0-9]+)\](?:\([^)]*\))?)(?:$|[\s:])`)

// Use real Markdown headings so code examples and blockquotes cannot start
// a section. Keep subheadings and the author's original Markdown.
func versionSection(data []byte, version string) string {
	if len(data) == 0 {
		return ""
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	doc := overviewMarkdown.Parser().Parse(text.NewReader(data))
	start, level := 0, 0
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.Heading)
		if !ok || h.Lines().Len() == 0 {
			continue
		}
		line := h.Lines().At(0)
		offset := bytes.LastIndexByte(data[:line.Start], '\n') + 1
		match := versionTitle.FindSubmatch(bytes.TrimSpace(line.Value(data)))
		if level != 0 {
			if h.Level <= level || match != nil {
				return strings.TrimSpace(string(data[start:offset]))
			}
			continue
		}
		if h.Lines().Len() != 1 || match == nil || (string(match[1]) != version && string(match[2]) != version) {
			continue
		}
		level = h.Level
		// Setext headings use a separate underline.
		_, rest, _ := bytes.Cut(data[offset:], []byte("\n"))
		if !bytes.HasPrefix(bytes.TrimSpace(data[offset:line.Stop]), []byte("#")) {
			_, rest, _ = bytes.Cut(rest, []byte("\n"))
		}
		start = len(data) - len(rest)
	}
	if level == 0 {
		return ""
	}
	return strings.TrimSpace(string(data[start:]))
}
