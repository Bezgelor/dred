package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"dred/internal/catalog"
)

// appDownload is the desktop app's installer for one system.
type appDownload struct {
	System, Needs, URL, Name string
	Size                     int64
	SHA256                   string
}

// appSystems are the systems the app can be offered for, by the updater's names for
// them, and how the name of each one's installer ends.
var appSystems = []struct{ key, name, needs, suffix string }{
	{"windows-x86_64", "Windows", "Windows 10 or 11, 64-bit", "_x64-setup.exe"},
	{"linux-x86_64", "Linux", "AppImage, 64-bit, for systems from 2022 on", "_amd64.AppImage"},
	{"darwin-aarch64", "macOS", "macOS 13 or later, Apple silicon", ""},
	{"darwin-x86_64", "macOS", "Intel", ""},
}

var appInstaller = regexp.MustCompile(`^DRED_([0-9.]+)(_[A-Za-z0-9_.-]+)$`)

// appDownloads is the version of the desktop app on offer and its installers. The
// download manifest selects the files. Before it exists, the newest legacy installers
// in the folder are offered.
func (s *Server) appDownloads() (string, []appDownload) {
	root, err := os.OpenRoot(s.cfg.AppDir())
	if err != nil {
		return "", nil
	}
	defer root.Close()
	version, names := s.appFeedFiles(root)
	if names == nil {
		version, names = newestInstallers(root)
	}
	var out []appDownload
	for _, sys := range appSystems {
		name := names[sys.key]
		if name == "" {
			continue
		}
		size, sum, err := s.appSums.of(root, name)
		if err != nil {
			s.log.Error("app installer", "name", name, "err", err)
			continue
		}
		out = append(out, appDownload{System: sys.name, Needs: sys.needs, URL: "/app/" + name, Name: name, Size: size, SHA256: sum})
	}
	return version, out
}

// appFeedFiles gives the installers the feed names, by system; nil without a feed.
func (s *Server) appFeedFiles(root *os.Root) (string, map[string]string) {
	f, err := root.Open(downloadManifest)
	if os.IsNotExist(err) {
		f, err = root.Open(appFeed)
	}
	if err != nil {
		return "", nil
	}
	defer f.Close()
	names := map[string]string{}
	var feed struct {
		Version   string `json:"version"`
		Platforms map[string]struct {
			URL string `json:"url"`
		} `json:"platforms"`
	}
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&feed); err != nil {
		s.log.Error("app feed", "err", err)
		return "", names
	}
	for key, p := range feed.Platforms {
		// The file is handed out from here, wherever the feed was made for.
		if name := path.Base(p.URL); strings.Contains(p.URL, "/app/") && appFileName.MatchString(name) {
			names[key] = name
		}
	}
	return feed.Version, names
}

// newestInstallers finds the highest version with an installer in the folder.
func newestInstallers(root *os.Root) (string, map[string]string) {
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return "", nil
	}
	var top catalog.Version
	names := map[string]string{}
	for _, f := range files {
		m := appInstaller.FindStringSubmatch(f.Name())
		if m == nil || !f.Type().IsRegular() {
			continue
		}
		v, err := catalog.ParseVersion(m[1])
		if err != nil {
			continue
		}
		for _, sys := range appSystems {
			if sys.suffix == "" || m[2] != sys.suffix {
				continue
			}
			if c := v.Compare(top); c > 0 || len(names) == 0 {
				top, names = v, map[string]string{}
			} else if c < 0 {
				continue
			}
			names[sys.key] = f.Name()
		}
	}
	return top.String(), names
}

// fileSums remembers the installers' hashes, so that a page view does not read them again.
type fileSums struct {
	mu   sync.Mutex
	seen map[string]fileSum
}

type fileSum struct {
	size int64
	mod  time.Time
	sum  string
}

func (c *fileSums) of(root *os.Root, name string) (int64, string, error) {
	f, err := root.Open(name)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	if !st.Mode().IsRegular() {
		return 0, "", fmt.Errorf("not a regular file")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if got, ok := c.seen[name]; ok && got.size == st.Size() && got.mod.Equal(st.ModTime()) {
		return got.size, got.sum, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return 0, "", err
	}
	if c.seen == nil {
		c.seen = map[string]fileSum{}
	}
	c.seen[name] = fileSum{st.Size(), st.ModTime(), hex.EncodeToString(h.Sum(nil))}
	return st.Size(), c.seen[name].sum, nil
}

// getApp is the page the header's "Get the app" leads to.
func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	version, files := s.appDownloads()
	// The visitor's own system first. Android calls itself Linux, and no phone runs the app.
	agent := strings.ToLower(r.UserAgent())
	theirs := false
	for i, f := range files {
		sys := strings.ToLower(f.System)
		if (strings.Contains(agent, sys) || sys == "macos" && strings.Contains(agent, "mac os")) && !strings.Contains(agent, "android") && !strings.Contains(agent, "iphone") {
			files = slices.Insert(slices.Delete(files, i, i+1), 0, f)
			theirs = true
			break
		}
	}
	s.render(w, r, http.StatusOK, "get_app", "Get the app", struct {
		Version string
		Early   bool // before 1.0
		Theirs  bool // the first file is for the visitor's system
		Mac     bool // there is a macOS app
		Files   []appDownload
	}{version, strings.HasPrefix(version, "0."), theirs, slices.ContainsFunc(files, func(f appDownload) bool { return f.System == "macOS" }), files})
}
