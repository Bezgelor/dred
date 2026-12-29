package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"dred/internal/catalog"
)

var runtimeDigest = regexp.MustCompile("^[0-9a-f]{64}$")

// Runtime packages are signed offline. Only the active offer and immutable
// package files are public, never arbitrary files from a staging directory.
func (s *Server) runtimeFile(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if !catalog.ValidProjectID(service) {
		s.notFound(w, r)
		return
	}
	target, name := r.PathValue("target"), r.PathValue("name")
	if target != "windows-x86_64" && target != "linux-x86_64" && target != "macos-aarch64" {
		s.notFound(w, r)
		return
	}
	// Earlier signed plugins use the two original feed locations. All new
	// feeds must be explicitly promoted under published, away from staging.
	base := filepath.Join(s.cfg.DataDir, "runtimes")
	if service != "bezgelor" && service != "nexus-forever" {
		base = filepath.Join(base, "published")
	}
	dir := filepath.Join(base, service)
	for _, path := range []string{dir, filepath.Join(dir, target)} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			s.notFound(w, r)
			return
		}
	}
	root, err := os.OpenRoot(filepath.Join(dir, target))
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer root.Close()
	path, mime, cache, maxSize := name, "application/octet-stream", "no-store", int64(256<<20)
	switch name {
	case "manifest.json":
		path = filepath.Join("active", name)
		mime = "application/json"
		maxSize = 128 << 10
	case "manifest.sig":
		path = filepath.Join("active", name)
		maxSize = 64
	default:
		if !runtimeDigest.MatchString(name) {
			s.notFound(w, r)
			return
		}
		cache = "public, max-age=31536000, immutable"
	}
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxSize {
		s.notFound(w, r)
		return
	}
	f, err := root.Open(path)
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("Content-Type", mime)
	http.ServeContent(w, r, name, info.ModTime(), f)
}
