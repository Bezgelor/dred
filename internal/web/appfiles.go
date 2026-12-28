package web

import (
	"html/template"
	"net/http"
	"os"
	"regexp"

	"dred/internal/catalog"
)

// appFeed is the list of the newest desktop app, as Tauri's updater reads it.
const appFeed = "latest.json"

// Keep the website manifest separate. The legacy updater trusts the retired key.
const downloadManifest = "downloads.json"

var appFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,120}$`)

// appFile serves the desktop app's own updates (spec 6.3) from <data_dir>/app. DRED
// does not sign or check them: the app does, with a key that is never on this host.
func (s *Server) appFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !appFileName.MatchString(name) {
		s.notFound(w, r)
		return
	}
	f, err := openAppFile(s.cfg.AppDir(), name)
	if err != nil && !os.IsNotExist(err) {
		s.log.Error("app file", "name", name, "err", err)
	}
	if err != nil {
		if name == appFeed { // no app published here: the updater takes 204 for "nothing newer"
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.notFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		s.notFound(w, r)
		return
	}
	if name == appFeed || name == downloadManifest {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// installLink opens the addon in the desktop app (spec 6.5), or is empty while this
// DRED offers no app: a link nothing answers would only puzzle people.
func (s *Server) installLink(p catalog.Project) template.URL {
	if (p.Kind != catalog.KindAddon && p.Kind != catalog.KindNative && p.Kind != catalog.KindPlugin && p.Kind != catalog.KindClientData) || p.Discovery || !p.State.Public() || p.ArchivedAddon() {
		return ""
	}
	if !s.appOffered() {
		return ""
	}
	return template.URL("dred://install/" + p.ID) // an id is lowercase letters, digits and hyphens
}

// appOffered reports whether there is an app to open the link: a feed, or installers.
func (s *Server) appOffered() bool {
	root, err := os.OpenRoot(s.cfg.AppDir())
	if err != nil {
		return false
	}
	defer root.Close()
	if _, err := root.Stat(downloadManifest); err == nil {
		return true
	}
	if _, err := root.Stat(appFeed); err == nil {
		return true
	}
	_, names := newestInstallers(root)
	return len(names) > 0
}

// openAppFile opens a file inside dir, not following a link out of it.
func openAppFile(dir, name string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(name)
}
