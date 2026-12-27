package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
)

var runtimeDigest = regexp.MustCompile("^[0-9a-f]{64}$")

// Runtime packages are signed offline. Only the active offer and immutable
// package files are public, never arbitrary files from a staging directory.
func (s *Server) runtimeFile(w http.ResponseWriter, r *http.Request) {
	target, name := r.PathValue("target"), r.PathValue("name")
	if target != "windows-x86_64" && target != "linux-x86_64" {
		s.notFound(w, r)
		return
	}
	root, err := os.OpenRoot(filepath.Join(s.cfg.DataDir, "runtimes", "bezgelor", target))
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

// launcherFile serves only staged, content-addressed portable files. The signed
// plugin contains the allowed names, exact lengths and digests.
func (s *Server) launcherFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !runtimeDigest.MatchString(name) {
		s.notFound(w, r)
		return
	}
	root, err := os.OpenRoot(filepath.Join(s.cfg.DataDir, "runtimes", "launcher"))
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<20 {
		s.notFound(w, r)
		return
	}
	file, err := root.Open(name)
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, info.ModTime(), file)
}
