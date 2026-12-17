package web

import (
	"context"
	"encoding/base64"
	"net/http"

	"dred/internal/catalog"
	"dred/internal/signing"
)

// signRelease signs a release's record (spec 3.5) as it is published. With no
// signer it returns nothing, and the release is published unsigned.
func (s *Server) signRelease(ctx context.Context, r catalog.Release) (string, []byte, error) {
	if s.signer == nil {
		return "", nil, nil
	}
	sg, err := s.signer.Sign(ctx, signing.Record{Project: r.ProjectID, Version: r.Version.String(), Channel: string(r.Channel), SHA256: r.FileSHA256, PublishedAt: r.PublishedAt})
	if err != nil {
		return "", nil, err
	}
	return sg.KeyID, sg.Signature, nil
}

type apiSignature struct {
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"` // base64 Ed25519 over the canonical record
}

// apiKey is the public key releases are verified with, for apps and anyone who
// wants to check a record. 404 on a DRED that signs nothing.
func (s *Server) apiKey(w http.ResponseWriter, r *http.Request) {
	if s.signer == nil {
		writeJSONError(w, http.StatusNotFound, "this DRED does not sign releases")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key_id": s.signer.KeyID(), "algorithm": "ed25519", "public_key": base64.StdEncoding.EncodeToString(s.signer.PublicKey())})
}
