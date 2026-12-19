package web

import (
	"encoding/json"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
)

// appDownload is the desktop app's installer for one system.
type appDownload struct{ System, Note, URL string }

// appSystems are the systems the app can be offered for, by the updater's names for them.
var appSystems = []struct{ key, name, note string }{
	{"windows-x86_64", "Windows", "64-bit installer"},
	{"linux-x86_64", "Linux and Steam Deck", "AppImage, 64-bit: make it executable and open it"},
	{"darwin-aarch64", "macOS", "Apple silicon"},
	{"darwin-x86_64", "macOS", "Intel"},
}

// appDownloads reads what the desktop app's feed (appfiles.go) offers: its
// version and an installer per system, or nothing while no app is published here.
func (s *Server) appDownloads() (string, []appDownload) {
	f, err := openAppFile(s.cfg.AppDir(), appFeed)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	var feed struct {
		Version   string `json:"version"`
		Platforms map[string]struct {
			URL string `json:"url"`
		} `json:"platforms"`
	}
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&feed); err != nil {
		s.log.Error("app feed", "err", err)
		return "", nil
	}
	var out []appDownload
	for _, sys := range appSystems {
		u := feed.Platforms[sys.key].URL
		// The file is handed out from here, wherever the feed was made for.
		if name := path.Base(u); strings.Contains(u, "/app/") && appFileName.MatchString(name) {
			out = append(out, appDownload{sys.name, sys.note, "/app/" + name})
		}
	}
	return feed.Version, out
}

// getApp is the page the header's "Get the app" leads to.
func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	version, files := s.appDownloads()
	if len(files) == 0 {
		s.render(w, r, http.StatusOK, "get_app", "Get the app", struct {
			Version string
			Files   []appDownload
		}{})
		return
	}
	// The visitor's own system first.
	agent := strings.ToLower(r.UserAgent())
	for i, f := range files {
		if sys := strings.ToLower(strings.Fields(f.System)[0]); strings.Contains(agent, sys) || sys == "macos" && strings.Contains(agent, "mac os") {
			files = slices.Insert(slices.Delete(files, i, i+1), 0, f)
			break
		}
	}
	s.render(w, r, http.StatusOK, "get_app", "Get the app", struct {
		Version string
		Files   []appDownload
	}{version, files})
}
