// Package signing defines DRED's signed release records (spec 3.5). Phase 1a
// ships the record format, the Signer interface and verification only: no key
// and no signer. The signer arrives with phase 1b and runs outside the web
// application's reach (a small signing service on the host, or a hardware
// token), so a compromised web process cannot sign.
package signing

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"time"
)

// Record is what is signed for each published release.
type Record struct {
	Project     string    `json:"project"`
	Version     string    `json:"version"`
	Channel     string    `json:"channel"`
	SHA256      string    `json:"sha256"`
	PublishedAt time.Time `json:"published_at"`
}

// Canonical is the exact byte string signed: JSON with the keys in sorted
// order, no spaces, the time in UTC to the second.
func (r Record) Canonical() []byte {
	m := map[string]string{ // encoding/json sorts map keys
		"project":      r.Project,
		"version":      r.Version,
		"channel":      r.Channel,
		"sha256":       r.SHA256,
		"published_at": r.PublishedAt.UTC().Truncate(time.Second).Format(time.RFC3339),
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err) // a map of strings always marshals
	}
	return b
}

// Signed is a record with its Ed25519 signature.
type Signed struct {
	Record
	KeyID     string `json:"key_id"`
	Signature []byte `json:"signature"`
}

// Signer signs release records. Implementations keep the private key out of
// the web process; DRED's server only ever holds a client to one.
type Signer interface {
	KeyID() string
	PublicKey() ed25519.PublicKey
	Sign(ctx context.Context, r Record) (Signed, error)
}

// ErrBadSignature is returned by Verify for any record that does not check.
var ErrBadSignature = errors.New("signing: bad signature")

// Verify checks a signed record against a public key, failing closed.
func Verify(pub ed25519.PublicKey, s Signed) error {
	if len(pub) != ed25519.PublicKeySize || len(s.Signature) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, s.Record.Canonical(), s.Signature) {
		return ErrBadSignature
	}
	return nil
}
