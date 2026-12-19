package web

import (
	"net/http"
	"os"
	"regexp"
)

// appFeed is the list of the newest desktop app, as Tauri's updater reads it.
const appFeed = "latest.json"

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
	if name == appFeed {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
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
