package signing

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"sync"
	"time"
)

// The signing service keeps the private key in a process of its own, so a
// compromise of the web application does not hand over the key (spec 3.5). It
// cannot tell a real release from a forged one, so it does what it can:
// it signs only well-formed records, refuses to sign a different file for a
// project version it has already signed, and keeps a log of everything it
// signed that the operator can compare with the catalogue.

var (
	sha256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	versionRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	projectRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
)

// ErrConflict is the service refusing to sign a second, different file for a
// project version.
var ErrConflict = errors.New("signing: that project version was already signed for a different file")

type keyReply struct {
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"` // base64
}

type signReply struct {
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"` // base64
}

// logEntry is one line of the service's log.
type logEntry struct {
	SignedAt time.Time `json:"signed_at"`
	Record   Record    `json:"record"`
	KeyID    string    `json:"key_id"`
	// Signature is base64.
	Signature string `json:"signature"`
}

// Service signs release records with a private key it alone holds.
type Service struct {
	key  ed25519.PrivateKey
	id   string
	mu   sync.Mutex
	seen map[string]string // project@version -> file sha256
	log  *os.File
	now  func() time.Time
}

// NewService opens (or starts) the log at logPath, replaying it so a restart
// remembers what was signed.
func NewService(key ed25519.PrivateKey, logPath string) (*Service, error) {
	s := &Service{key: key, id: KeyID(key.Public().(ed25519.PublicKey)), seen: map[string]string{}, now: time.Now}
	f, err := os.OpenFile(logPath, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		var e logEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			f.Close()
			return nil, fmt.Errorf("%s: unreadable line: %w", logPath, err)
		}
		s.seen[e.Record.Project+"@"+e.Record.Version] = e.Record.SHA256
	}
	if err := sc.Err(); err != nil {
		f.Close()
		return nil, err
	}
	s.log = f
	return s, nil
}

// Close closes the log.
func (s *Service) Close() error { return s.log.Close() }

// KeyID names the service's key.
func (s *Service) KeyID() string { return s.id }

// PublicKey is the key releases are verified with.
func (s *Service) PublicKey() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }

func validRecord(r Record) error {
	switch {
	case !projectRe.MatchString(r.Project):
		return errors.New("bad project id")
	case !versionRe.MatchString(r.Version):
		return errors.New("bad version")
	case r.Channel != "release" && r.Channel != "beta" && r.Channel != "alpha":
		return errors.New("bad channel")
	case !sha256Re.MatchString(r.SHA256):
		return errors.New("bad sha256")
	case r.PublishedAt.IsZero() || r.PublishedAt.Unix() <= 0:
		return errors.New("bad published_at")
	}
	return nil
}

// Sign signs a record, writing it to the log first: a signature that is not
// in the log is never handed out.
func (s *Service) Sign(_ context.Context, r Record) (Signed, error) {
	if err := validRecord(r); err != nil {
		return Signed{}, err
	}
	r.PublishedAt = r.PublishedAt.UTC().Truncate(time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	k := r.Project + "@" + r.Version
	if have, ok := s.seen[k]; ok && have != r.SHA256 {
		return Signed{}, ErrConflict
	}
	sig := ed25519.Sign(s.key, r.Canonical())
	line, err := json.Marshal(logEntry{SignedAt: s.now().UTC(), Record: r, KeyID: s.id, Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		return Signed{}, err
	}
	if _, err := s.log.Write(append(line, '\n')); err != nil {
		return Signed{}, err
	}
	if err := s.log.Sync(); err != nil {
		return Signed{}, err
	}
	s.seen[k] = r.SHA256
	return Signed{Record: r, KeyID: s.id, Signature: sig}, nil
}

// Handler serves the service's two calls: GET /key and POST /sign.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /key", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(keyReply{KeyID: s.id, PublicKey: base64.StdEncoding.EncodeToString(s.PublicKey())})
	})
	mux.HandleFunc("POST /sign", func(w http.ResponseWriter, r *http.Request) {
		var rec Record
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&rec); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		sg, err := s.Sign(r.Context(), rec)
		switch {
		case errors.Is(err, ErrConflict):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil && validRecord(rec) != nil:
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		case err != nil:
			http.Error(w, "signing failed", http.StatusInternalServerError)
		default:
			json.NewEncoder(w).Encode(signReply{KeyID: sg.KeyID, Signature: base64.StdEncoding.EncodeToString(sg.Signature)})
		}
	})
	return mux
}

// Serve answers on a unix socket (mode 0660, so the web application's group
// can reach it and nobody else) until ctx is done.
func Serve(ctx context.Context, socket string, s *Service) error {
	os.Remove(socket) // a stale socket from the last run
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(socket, 0o660); err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}
