package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"dred/internal/auth"
	"dred/internal/catalog"
)

func (s *Server) syncPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v := viewerFrom(r)
	if v == nil {
		http.Redirect(w, r, "/signin?return=/account/sync", 303)
		return
	}
	var data struct {
		Code   string
		Forgot bool
	}
	if r.Method == "POST" {
		if !s.checkPost(r) {
			http.Error(w, "Invalid form", 403)
			return
		}
		var err error
		switch r.PostFormValue("action") {
		case "pair":
			data.Code = auth.RandomToken(24)
			err = s.store.StartSync(r.Context(), v.User.ID, auth.HashToken(data.Code), s.now().Add(10*time.Minute).Unix())
		case "forget":
			err = s.store.ForgetSync(r.Context(), v.User.ID)
			data.Forgot = true
		default:
			http.Error(w, "Invalid action", 400)
			return
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, 200, "sync", "Addon sync", data)
}

// This endpoint never accepts website cookies or project upload tokens. Unlike
// the public catalogue, no response may be cached or shared with other origins.
func (s *Server) syncAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		w.WriteHeader(401)
		return
	}
	key := auth.HashToken(token)
	ctx := r.Context()
	var out any
	var err error
	switch r.Method {
	case "POST":
		device := auth.RandomToken(32)
		err = s.store.PairSync(ctx, key, auth.HashToken(device), s.now().Unix())
		out = map[string]string{"token": device}
	case "PUT":
		var payload struct {
			Revision *int64                     `json:"revision"`
			Addons   map[string]catalog.Channel `json:"addons"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if dec.Decode(&payload) != nil || dec.Decode(&struct{}{}) != io.EOF || payload.Revision == nil || *payload.Revision < 0 || payload.Addons == nil || len(payload.Addons) > 500 {
			w.WriteHeader(400)
			return
		}
		for id, ch := range payload.Addons {
			if !catalog.ValidProjectID(id) || !ch.Valid() {
				w.WriteHeader(400)
				return
			}
		}
		raw, _ := json.Marshal(payload.Addons)
		err = s.store.WriteSync(ctx, key, *payload.Revision, string(raw))
		out = map[string]int64{"revision": *payload.Revision + 1}
	default:
		var rev int64
		var raw string
		rev, raw, err = s.store.ReadSync(ctx, key)
		out = struct {
			Revision int64           `json:"revision"`
			Addons   json.RawMessage `json:"addons"`
		}{rev, json.RawMessage(raw)}
	}
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		w.WriteHeader(401)
	case errors.Is(err, catalog.ErrConflict):
		w.WriteHeader(409)
	case err != nil:
		s.serverError(w, r, err)
	default:
		json.NewEncoder(w).Encode(out)
	}
}
