package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"dred/internal/auth"
	"dred/internal/catalog"
)

// The database holds a tagged run ID only while waiting for the exchange.
// Normal bearer authentication looks up a SHA-256 hex digest, so knowing
// this public ID cannot grant access to the source or result endpoints.
func circleRun(run string) string { return "circleci:" + run }

type circleVerifier interface {
	Verify(context.Context, string) (string, error)
}

func (s *Server) exchangeCircleCI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, err := parseID(r.PathValue("id"))
	if !ok || err != nil || id < 0 || s.circle == nil {
		http.Error(w, "job identity required", http.StatusUnauthorized)
		return
	}
	run, err := s.circle.Verify(r.Context(), raw)
	if err != nil || run != r.Header.Get("X-DRED-Run") {
		// Never log the bearer token or the caller's claims.
		if err != nil {
			s.log.Warn("CircleCI identity rejected", "reason", err)
		}
		http.Error(w, "job identity rejected", http.StatusUnauthorized)
		return
	}
	if id == 0 {
		// A live configuration check authenticates the job but grants no access.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	token := auth.RandomToken(32)
	err = s.store.SwapBuildCredential(r.Context(), id, circleRun(run), auth.HashToken(token), s.now().Add(-buildTTL))
	if errors.Is(err, catalog.ErrNotFound) {
		http.Error(w, "no pending build for this run", http.StatusForbidden)
		return
	}
	if err != nil {
		s.log.Error("CircleCI exchange", "build", id, "err", err)
		http.Error(w, "exchange failed", http.StatusInternalServerError)
		return
	}
	s.log.Info("CircleCI build claimed", "build", id, "run", run)
	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte(token))
}
