package web

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"dred/internal/catalog"
)

// Screenshots (spec 3.2). Each upload is decoded and encoded again, PNG as
// PNG and JPEG as JPEG: what is stored holds only pixels, so the re-encoding
// is what strips metadata (location, camera, names) and anything hidden after
// the image. The header is read first and an image over the pixel limit is
// refused before it is decoded, so a small file cannot claim a huge picture.

const (
	maxScreenshotBytes  = 5 << 20
	maxScreenshots      = 8
	maxScreenshotSide   = 4096
	maxScreenshotPixels = 4096 * 2304
	maxCaption          = 200
)

// reencode checks an uploaded picture and returns it re-encoded, with its extension and size.
func reencode(data []byte) (out []byte, ext string, w, h int, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return nil, "", 0, 0, errors.New("a screenshot must be a PNG or JPEG image")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxScreenshotSide || cfg.Height > maxScreenshotSide || cfg.Width*cfg.Height > maxScreenshotPixels {
		return nil, "", 0, 0, fmt.Errorf("a screenshot can be at most %d pixels a side and %d by %d in all; this one is %d by %d",
			maxScreenshotSide, 4096, 2304, cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", 0, 0, errors.New("the image could not be read: " + err.Error())
	}
	var buf bytes.Buffer
	if format == "png" {
		ext, err = ".png", (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, img)
	} else {
		ext, err = ".jpg", jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	}
	if err != nil {
		return nil, "", 0, 0, err
	}
	return buf.Bytes(), ext, cfg.Width, cfg.Height, nil
}

func (s *Server) addScreenshot(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxScreenshotBytes+64<<10)
	if err := r.ParseMultipartForm(maxScreenshotBytes); err != nil {
		if bodyStatus(err) == http.StatusRequestEntityTooLarge {
			s.screenshotError(w, r, p, http.StatusRequestEntityTooLarge, "A screenshot can be at most 5 MB.")
			return
		}
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	if !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	caption := strings.TrimSpace(r.FormValue("caption"))
	if utf8.RuneCountInString(caption) > maxCaption {
		s.screenshotError(w, r, p, http.StatusUnprocessableEntity, "A caption is at most 200 characters.")
		return
	}
	have, err := s.store.Screenshots(r.Context(), p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(have) >= maxScreenshots {
		s.screenshotError(w, r, p, http.StatusConflict, fmt.Sprintf("A project has at most %d screenshots: remove one first.", maxScreenshots))
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		s.screenshotError(w, r, p, http.StatusUnprocessableEntity, "Choose an image.")
		return
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	out, ext, wd, ht, err := reencode(data)
	if err != nil {
		s.screenshotError(w, r, p, http.StatusUnprocessableEntity, err.Error()+".")
		return
	}
	sum, _, err := s.blobs.Put(bytes.NewReader(out), ext)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := viewerFrom(r)
	sc, err := s.store.AddScreenshot(r.Context(), catalog.Screenshot{ProjectID: p.ID, SHA256: sum, Ext: ext, Width: wd, Height: ht, Caption: caption, CreatedBy: v.User.ID, CreatedAt: s.now()})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, v.User.ID, "project.screenshot", "project:"+p.ID, fmt.Sprintf("added %d (%dx%d%s, sha256 %s)", sc.ID, wd, ht, ext, sum))
	http.Redirect(w, r, "/p/"+p.ID+"/edit#screenshots", http.StatusSeeOther)
}

func (s *Server) deleteScreenshot(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	switch err := s.store.DeleteScreenshot(r.Context(), p.ID, id); {
	case errors.Is(err, catalog.ErrNotFound):
		s.notFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "project.screenshot", "project:"+p.ID, fmt.Sprintf("removed %d", id))
	http.Redirect(w, r, "/p/"+p.ID+"/edit#screenshots", http.StatusSeeOther)
}

func (s *Server) screenshotError(w http.ResponseWriter, r *http.Request, p catalog.Project, status int, msg string) {
	shots, _ := s.store.Screenshots(r.Context(), p.ID)
	s.render(w, r, status, "project_edit", "Edit "+p.Name, editData{P: p, F: formFromProject(p), Lock: s.editLocked(r, p), Shots: shots, ShotError: msg})
}

var shotName = regexp.MustCompile(`^([0-9a-f]{64})(\.png|\.jpg)$`)

// screenshot serves a project's screenshot to whoever can see the project.
// The name is the file's SHA-256, so it never changes and caches for good.
func (s *Server) screenshot(w http.ResponseWriter, r *http.Request) {
	m := shotName.FindStringSubmatch(r.PathValue("name"))
	p, ok, err := s.visibleProject(r, r.PathValue("id"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok || m == nil {
		http.NotFound(w, r)
		return
	}
	shots, err := s.store.Screenshots(r.Context(), p.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, sc := range shots {
		if sc.SHA256 != m[1] || sc.Ext != m[2] {
			continue
		}
		f, err := s.blobs.Open(sc.SHA256, sc.Ext)
		if err != nil {
			s.log.Error("screenshot missing", "project", p.ID, "sha256", sc.SHA256, "err", err)
			http.Error(w, "file unavailable", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		ct := "image/png"
		if sc.Ext == ".jpg" {
			ct = "image/jpeg"
		}
		w.Header().Set("Content-Type", ct)
		if p.State.Public() {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		io.Copy(w, f)
		return
	}
	http.NotFound(w, r)
}

// screenshotPath is where a screenshot is served.
func screenshotPath(sc catalog.Screenshot) string {
	return "/p/" + sc.ProjectID + "/s/" + sc.SHA256 + sc.Ext
}
