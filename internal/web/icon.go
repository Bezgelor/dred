package web

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"

	"dred/internal/catalog"
)

// A project's picture (spec 3.2): one small square shown beside its name in
// lists, on its page and in the app. What an author uploads is cut to its
// middle square and scaled down to iconSide, so a list of fifty stays light,
// and stored as PNG, which keeps transparency and drops metadata.

const (
	iconSide    = 256
	minIconSide = 64
)

// makeIcon turns an uploaded picture into the stored one.
func makeIcon(data []byte) ([]byte, error) {
	img, _, err := decodeImage(data, "picture")
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	if side < minIconSide {
		return nil, fmt.Errorf("a picture must be at least %d pixels a side; this one is %d by %d", minIconSide, b.Dx(), b.Dy())
	}
	sq := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(sq, sq.Bounds(), img, image.Pt(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2), draw.Src)
	if side > iconSide {
		sq = shrink(sq, iconSide)
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, sq); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// shrink scales a square picture down to side, each pixel the average of the
// ones it covers. The colours are premultiplied, so clear pixels add none.
func shrink(src *image.RGBA, side int) *image.RGBA {
	from := src.Bounds().Dx()
	out := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		y0, y1 := y*from/side, (y+1)*from/side
		for x := 0; x < side; x++ {
			x0, x1 := x*from/side, (x+1)*from/side
			var sum [4]int
			for sy := y0; sy < y1; sy++ {
				line := src.Pix[sy*src.Stride+x0*4 : sy*src.Stride+x1*4]
				for i, v := range line {
					sum[i%4] += int(v)
				}
			}
			n := (y1 - y0) * (x1 - x0)
			avg := func(i int) uint8 { return uint8((sum[i] + n/2) / n) }
			out.SetRGBA(x, y, color.RGBA{R: avg(0), G: avg(1), B: avg(2), A: avg(3)})
		}
	}
	return out
}

func (s *Server) saveIcon(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	data, status, msg := s.postedImage(w, r, "picture")
	if status == http.StatusForbidden {
		s.errorPage(w, r, status, "Form expired", "Reload the page and try again.")
		return
	} else if status != 0 {
		s.iconError(w, r, p, status, msg)
		return
	}
	out, err := makeIcon(data)
	if err != nil {
		s.iconError(w, r, p, http.StatusUnprocessableEntity, err.Error()+".")
		return
	}
	sum, _, err := s.blobs.Put(bytes.NewReader(out), ".png")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setIcon(w, r, p, sum, "set, sha256 "+sum)
}

func (s *Server) deleteIcon(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, http.StatusForbidden, "Form expired", "Reload the page and try again.")
		return
	}
	s.setIcon(w, r, p, "", "removed")
}

func (s *Server) setIcon(w http.ResponseWriter, r *http.Request, p catalog.Project, sum, what string) {
	switch err := s.store.SetProjectIcon(r.Context(), p.ID, sum); {
	case errors.Is(err, catalog.ErrNotFound):
		s.notFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "project.picture", "project:"+p.ID, what)
	http.Redirect(w, r, "/p/"+p.ID+"/edit#picture", http.StatusSeeOther)
}

func (s *Server) iconError(w http.ResponseWriter, r *http.Request, p catalog.Project, status int, msg string) {
	shots, _ := s.store.Screenshots(r.Context(), p.ID)
	s.renderEdit(w, r, status, editData{P: p, F: formFromProject(p), Lock: s.editLocked(r, p), Shots: shots, IconError: msg})
}

// iconPath is where a project's picture is served, "" when it has none.
func iconPath(p catalog.Project) string {
	if p.Icon == "" {
		return ""
	}
	return "/p/" + p.ID + "/s/" + p.Icon + ".png"
}
