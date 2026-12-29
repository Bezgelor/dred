package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"dred/internal/catalog"
	"dred/internal/github"
)

// RunUpstreams reconciles the newest stable GitHub release at startup and
// hourly. A missed webhook needs no replay. Checking never publishes a release.
func (s *Server) RunUpstreams(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		s.checkUpstreams(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) checkUpstreams(ctx context.Context) {
	ids, err := s.store.LinkedProjects(ctx)
	if err != nil {
		s.log.Error("linked projects", "err", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		p, err := s.store.Project(ctx, id)
		if err != nil {
			s.log.Error("linked project", "project", id, "err", err)
			continue
		}
		repo, err := github.ParseRepo(p.Repo)
		if err != nil || p.State != catalog.StateListed || (p.Kind != catalog.KindAddon && !mirrored(p)) {
			continue
		}
		if err := s.checkUpstream(ctx, p, repo); err != nil {
			s.log.Error("checking GitHub", "project", id, "err", err)
		}
	}
}

func stableReleases(all []github.Release) []github.Release {
	var stable []github.Release
	for _, r := range all {
		if _, err := catalog.ParseVersion(strings.TrimPrefix(r.Tag, "v")); err == nil && !r.Draft && !r.Prerelease {
			stable = append(stable, r)
		}
	}
	slices.SortFunc(stable, func(a, b github.Release) int {
		av, _ := catalog.ParseVersion(strings.TrimPrefix(a.Tag, "v"))
		bv, _ := catalog.ParseVersion(strings.TrimPrefix(b.Tag, "v"))
		return bv.Compare(av)
	})
	return stable
}

func (s *Server) checkUpstream(ctx context.Context, p catalog.Project, repo github.Repo) error {
	c, err := s.store.Upstream(ctx, p)
	if err != nil {
		return err
	}
	c.CheckedAt = s.now()
	all, err := s.gh.Releases(ctx, repo)
	if err != nil {
		c.Problem = "GitHub could not be checked. DRED will retry next hour."
		if errors.Is(err, github.ErrNotFound) {
			c.Problem = "GitHub repository " + repo.String() + " is missing or private (404). Check the address and repository visibility."
			if p.Kind == catalog.KindAddon {
				c.Problem += " If the addon has moved, update or clear the address on the import page."
			}
		}
		s.log.Warn("GitHub releases", "project", p.ID, "err", err)
		return s.store.SaveUpstream(ctx, p, c)
	}
	c.Tag, c.Problem = "", ""
	stable := stableReleases(all)
	if len(stable) == 0 {
		c.Fingerprints = nil
		return s.store.SaveUpstream(ctx, p, c)
	}
	c.Tag = stable[0].Tag
	if mirrored(p) {
		nb, err := s.store.NativeBuild(ctx, p.ID)
		if errors.Is(err, catalog.ErrNotFound) {
			c.Problem = "A moderator needs to set the native build recipe."
			c.Fingerprints = nil
			return s.store.SaveUpstream(ctx, p, c)
		}
		if err != nil {
			return err
		}
		c.Fingerprints, c.Problem = s.upstreamFingerprints(ctx, repo, nb, stable, c.Fingerprints)
		// Store the pending tag before trying to dispatch. Queue status comes
		// from the build and release records, including manual runs and webhooks.
		if err := s.store.SaveUpstream(ctx, p, c); err != nil {
			return err
		}
		status, err := s.upstreamStatus(ctx, p, c)
		if err != nil {
			return err
		}
		if status.Pending && s.nativeRunner() {
			if len(s.cfg.Forge.NativeCommand) == 0 {
				s.ensureBuilds(ctx)
			}
			if _, code, msg := s.buildMirrored(ctx, p, c.Tag, nb.UpdatedBy, "github-poll"); code >= 400 {
				c.Problem = strings.TrimSpace(c.Problem + " Build could not start. " + msg)
				return s.store.SaveUpstream(ctx, p, c)
			}
		}
		return nil
	}
	return s.store.SaveUpstream(ctx, p, c)
}

type upstreamItem struct {
	Project  catalog.Project
	Check    catalog.UpstreamCheck
	Pending  bool
	Status   string
	Failed   *catalog.Build
	LogTail  string
	CanRetry bool
}

func (s *Server) upstreamStatus(ctx context.Context, p catalog.Project, c catalog.UpstreamCheck) (upstreamItem, error) {
	item := upstreamItem{Project: p, Check: c}
	v, err := catalog.ParseVersion(strings.TrimPrefix(c.Tag, "v"))
	if err != nil {
		return item, nil
	}
	rs, err := s.store.Releases(ctx, p.ID, false)
	if err != nil {
		return item, err
	}
	for _, r := range rs {
		if r.Version == v || (r.Channel == catalog.ChannelRelease && r.Version.Compare(v) > 0) {
			return item, nil
		}
	}
	if p.Kind == catalog.KindAddon {
		item.Status = "Ready to import"
		return item, nil
	}
	builds, err := s.store.Builds(ctx, p.ID, 100)
	if err != nil {
		return item, err
	}
	for _, b := range builds {
		if b.Version != v.String() {
			continue
		}
		switch {
		case b.State == catalog.BuildFailed:
			item.Failed = &b
			item.Status = fmt.Sprintf("Build #%d failed.", b.ID)
			if b.Message != "" && b.Message != "the build failed; its log says why" {
				item.Status += " " + b.Message
			}
		case b.State == catalog.BuildSucceeded:
			return item, nil
		case s.now().After(b.CreatedAt.Add(buildTTL)):
			item.Status = "Build timed out. Restart it with dred build-native."
		default:
			item.Status = "Build " + string(b.State)
		}
		return item, nil
	}
	item.Pending = true
	item.Status = "Queued for build"
	if !s.nativeRunner() {
		item.Status += ". An administrator can start it with dred build-native."
	}
	return item, nil
}

const upstreamLimit = 32 << 20

// For a single-DLL mod, map the binary to the moderator's configured path,
// never to a path chosen by an external zip. Only its fingerprint is kept.
func (s *Server) upstreamFingerprints(ctx context.Context, repo github.Repo, nb catalog.NativeBuild, stable []github.Release, old []catalog.UpstreamDLL) ([]catalog.UpstreamDLL, string) {
	var name string
	for _, f := range nb.Files {
		if strings.EqualFold(path.Ext(f.To), ".dll") {
			if name != "" {
				return nil, ""
			}
			name = f.To
		}
	}
	if name == "" {
		return nil, ""
	}
	var out []catalog.UpstreamDLL
	var problem string
	// Limit initial backfill and traffic even for a repository with many tags.
	downloads := 0
	for _, r := range stable {
		assets := r.Zips()
		if len(assets) != 1 {
			continue
		}
		a := assets[0]
		version := strings.TrimPrefix(r.Tag, "v")
		i := slices.IndexFunc(old, func(f catalog.UpstreamDLL) bool {
			return f.Version == version && f.Name == name && f.ClientBuild == nb.ClientBuild
		})
		if i >= 0 {
			// Never silently switch to a re-upload.
			out = append(out, old[i])
			if a.Digest != "sha256:"+old[i].Archive {
				problem = "The GitHub archive changed for " + r.Tag + ". Check the original before trusting a replacement."
			}
			continue
		}
		if downloads >= 3 || a.Size <= 0 || a.Size > upstreamLimit || len(a.Digest) != 71 || !strings.HasPrefix(a.Digest, "sha256:") {
			continue
		}
		// Only the repository's own release asset is a valid source.
		if a.DownloadURL != repo.URL()+"/releases/download/"+r.Tag+"/"+url.PathEscape(a.Name) && !strings.HasPrefix(a.DownloadURL, s.gh.API+"/") {
			continue
		}
		downloads++
		data, err := s.gh.Download(ctx, a, upstreamLimit)
		var file catalog.UpstreamDLL
		if err == nil {
			file, err = upstreamDLL(data, a, name)
		}
		if err != nil {
			s.log.Warn("upstream fingerprint", "repo", repo.String(), "tag", r.Tag, "err", err)
			problem = "Could not verify the GitHub DLL for " + r.Tag + "."
			continue
		}
		file.Version, file.ClientBuild = version, nb.ClientBuild
		out = append(out, file)
	}
	return out, problem
}

func upstreamDLL(data []byte, a github.Asset, name string) (catalog.UpstreamDLL, error) {
	var file catalog.UpstreamDLL
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if int64(len(data)) != a.Size || a.Digest != "sha256:"+digest {
		return file, errors.New("GitHub archive checksum mismatch")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return file, err
	}
	for _, f := range z.File {
		if !strings.EqualFold(path.Ext(f.Name), ".dll") {
			continue
		}
		if file.Name != "" || !fs.ValidPath(f.Name) || strings.Contains(f.Name, "\\") || !f.Mode().IsRegular() || !strings.EqualFold(path.Base(f.Name), path.Base(name)) || f.UncompressedSize64 == 0 || f.UncompressedSize64 > upstreamLimit {
			return file, errors.New("unexpected DLL in release")
		}
		r, err := f.Open()
		if err != nil {
			return file, err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(r, upstreamLimit+1))
		r.Close()
		if err != nil || n != int64(f.UncompressedSize64) {
			return file, errors.New("bad DLL in release")
		}
		file = catalog.UpstreamDLL{Name: name, Size: n, SHA256: fmt.Sprintf("%x", h.Sum(nil)), Archive: digest}
	}
	if file.Name == "" {
		return file, errors.New("no DLL in release")
	}
	return file, nil
}
