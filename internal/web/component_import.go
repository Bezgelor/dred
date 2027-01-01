package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"dred/internal/catalog"
	"dred/internal/github"
)

var componentAsset = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,180}\.tar\.gz$`)
var componentDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// No uploaded binaries or arbitrary download URLs. A moderator selects one
// stable GitHub asset and supplies independently checked archive and DLL pins.
func (s *Server) importComponent(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, 403, "Form expired", "Reload the page and try again.")
		return
	}
	refuse := func(msg string) { s.errorPage(w, r, 422, "Cannot import this component", msg) }
	ctx := r.Context()
	rules, err := s.store.Component(ctx, p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !builtNative(p) || rules == nil || (!rules.Windows && !rules.Linux) {
		refuse("This project must be registered as a shared native component first.")
		return
	}
	if s.signer == nil {
		s.errorPage(w, r, 503, "Signing required", "Connect the signing service before importing a binary package.")
		return
	}
	get := func(key string) string { return strings.TrimSpace(r.PostFormValue(key)) }
	repo, err := github.ParseRepo(get("repo"))
	if err != nil || repo.Owner == "." || repo.Owner == ".." {
		refuse("Enter the original public GitHub repository URL.")
		return
	}
	tag := get("tag")
	v, err := catalog.ParseVersion(github.VersionFromTag(tag))
	if err != nil {
		refuse("Choose a stable release tag such as v1.2.3.")
		return
	}
	build, err := strconv.Atoi(get("client_build"))
	if err != nil || build < 1 || build > 1000000 {
		refuse("Enter the target client build number.")
		return
	}
	src := &catalog.UpstreamPackage{Repository: repo.String(), Tag: tag, ReleaseURL: repo.URL() + "/releases/tag/" + tag, Asset: get("asset"), ArchiveSHA256: strings.ToLower(get("sha256"))}
	if !componentAsset.MatchString(src.Asset) || !componentDigest.MatchString(src.ArchiveSHA256) {
		refuse("Enter the .tar.gz asset name and its complete SHA-256.")
		return
	}
	files, pins, err := componentPins(get("files"))
	if err != nil {
		refuse(err.Error())
		return
	}
	src.Files = files
	if _, err := s.store.Release(ctx, p.ID, v); err == nil {
		s.errorPage(w, r, 409, "Version already exists", "A version can never be replaced.")
		return
	} else if !errors.Is(err, catalog.ErrNotFound) {
		s.serverError(w, r, err)
		return
	}
	data, err := s.componentArchive(ctx, repo, src)
	if err != nil {
		refuse(err.Error())
		return
	}
	payload, err := componentDLLs(data, pins, int64(s.cfg.MaxUploadMB)<<20)
	if err != nil {
		refuse(err.Error())
		return
	}
	packed, listed, err := packNativeFiles(files, payload)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	actor := viewerFrom(r).User.ID
	rel, ref, err := s.stageNative(ctx, p, catalog.Release{ProjectID: p.ID, Version: v, ClientBuild: build, SourceURL: src.ReleaseURL, Upstream: src,
		Checks: catalog.CheckedUpstream, Files: listed, UploadedBy: actor, UploadAddr: s.clientAddr(r)}, packed)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if ref != nil {
		s.errorPage(w, r, ref.Status, "Cannot import this component", ref.Msg)
		return
	}
	s.audit(r, actor, "component.import", "project:"+p.ID, fmt.Sprintf("%s %s %s %s", src.Repository, tag, src.Asset, src.ArchiveSHA256))
	http.Redirect(w, r, "/p/"+p.ID+"/v/"+rel.Version.String(), http.StatusSeeOther)
}

func componentPins(text string) ([]catalog.NativeFile, map[string]string, error) {
	var paths, hashes []string
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		if len(parts) != 4 || parts[2] != "->" || !componentDigest.MatchString(strings.ToLower(parts[0])) || !strings.HasSuffix(strings.ToLower(parts[1]), ".dll") || !strings.HasSuffix(strings.ToLower(parts[3]), ".dll") {
			return nil, nil, errors.New("Use one line per DLL with its SHA-256, archive path, -> and client path.")
		}
		paths = append(paths, strings.Join(parts[1:], " "))
		hashes = append(hashes, strings.ToLower(parts[0]))
	}
	files, err := parseNativeFiles(strings.Join(paths, "\n"))
	if err != nil {
		return nil, nil, err
	}
	pins := map[string]string{}
	for i, f := range files {
		pins[f.From] = hashes[i]
	}
	return files, pins, nil
}

func (s *Server) componentArchive(ctx context.Context, repo github.Repo, src *catalog.UpstreamPackage) ([]byte, error) {
	// Public releases only. Do not send the build dispatcher's token.
	client := github.Client{API: s.gh.API, HTTP: s.gh.HTTP}
	releases, err := client.Releases(ctx, repo)
	if err != nil {
		return nil, errors.New("Could not read the public GitHub releases. Try again later.")
	}
	for _, release := range releases {
		if release.Draft || release.Prerelease || release.Tag != src.Tag || release.HTMLURL != src.ReleaseURL {
			continue
		}
		for _, asset := range release.Assets {
			if asset.Name != src.Asset {
				continue
			}
			if asset.ID <= 0 || asset.Size <= 0 || asset.Size > upstreamLimit || asset.DownloadURL != repo.URL()+"/releases/download/"+src.Tag+"/"+src.Asset || asset.Digest != "sha256:"+src.ArchiveSHA256 {
				return nil, errors.New("Check the upstream asset URL, size (up to 32 MiB) and GitHub SHA-256.")
			}
			data, err := client.Download(ctx, asset, asset.Size)
			if err != nil || int64(len(data)) != asset.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != src.ArchiveSHA256 {
				return nil, errors.New("The download failed or did not match the pinned size and SHA-256.")
			}
			src.AssetID = asset.ID
			return data, nil
		}
	}
	return nil, errors.New("The asset was not found among the latest 30 public releases. Choose a stable tag.")
}

// Read in memory, never extract to disk. Bound even unselected data, reject
// aliases and links, and consume the gzip trailer before accepting the archive.
func componentDLLs(data []byte, pins map[string]string, limit int64) (map[string][]byte, error) {
	raw := bytes.NewReader(data)
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return nil, errors.New("Invalid gzip archive.")
	}
	defer gz.Close()
	gz.Multistream(false)
	input := &io.LimitedReader{R: gz, N: 200 << 20}
	tr := tar.NewReader(input)
	seen := map[string]bool{}
	out := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(seen) >= 4096 {
			return nil, errors.New("Invalid or oversized tar archive.")
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		} else if h.Typeflag != tar.TypeReg {
			return nil, errors.New("Only regular files and folders are allowed in the archive.")
		}
		lower := strings.ToLower(name)
		if len(name) > 512 || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || seen[lower] {
			return nil, errors.New("Unsafe or duplicate archive path.")
		}
		seen[lower] = true
		want, selected := pins[name]
		if !selected || h.Typeflag == tar.TypeDir {
			continue
		}
		if h.Size < 1 || h.Size > limit {
			return nil, errors.New("The selected DLLs are empty or exceed the upload limit.")
		}
		limit -= h.Size
		file, err := io.ReadAll(tr)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(file)) != want {
			return nil, fmt.Errorf("SHA-256 mismatch for %s.", name)
		}
		if !x64DLL(file) {
			return nil, fmt.Errorf("%s is missing an x64 DLL header.", name)
		}
		out[name] = file
	}
	if _, err := io.Copy(io.Discard, input); err != nil || input.N == 0 || raw.Len() != 0 {
		return nil, errors.New("Corrupt, oversized or concatenated gzip archive.")
	}
	if len(out) != len(pins) {
		return nil, errors.New("One or more requested DLLs are missing. Check the exact archive paths.")
	}
	return out, nil
}

// Check PE machine, DLL flag and PE32+ magic. This is a format check only.
func x64DLL(b []byte) bool {
	if len(b) < 64 || string(b[:2]) != "MZ" {
		return false
	}
	off := binary.LittleEndian.Uint32(b[60:])
	if off < 64 || uint64(off)+26 > uint64(len(b)) {
		return false
	}
	pe := b[off:]
	return string(pe[:4]) == "PE\x00\x00" && binary.LittleEndian.Uint16(pe[4:]) == 0x8664 && binary.LittleEndian.Uint16(pe[22:])&0x2000 != 0 && binary.LittleEndian.Uint16(pe[24:]) == 0x20b
}
