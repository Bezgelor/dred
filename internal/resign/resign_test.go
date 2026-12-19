package resign

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/signing"
	"dred/internal/sqlitestore"
)

func service(t *testing.T, seed byte, log string) *signing.Service {
	t.Helper()
	s, err := signing.NewService(ed25519.NewKeyFromSeed([]byte(strings.Repeat(string(rune(seed)), 32))), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRun(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	st, err := sqlitestore.Open(ctx, filepath.Join(dir, "dred.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	blobs, err := blob.New(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if err := st.CreateProject(ctx, catalog.Project{ID: "ledger", Kind: catalog.KindAddon, Name: "Ledger", State: catalog.StateListed, CreatedAt: at, UpdatedAt: at}, nil); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "signed.log")
	old, next := service(t, 'a', log), (*signing.Service)(nil)
	publish := func(version, body string, state catalog.ReleaseState, sg signing.Signer) catalog.Release {
		t.Helper()
		sum, size, err := blobs.Put(strings.NewReader(body), ".zip")
		if err != nil {
			t.Fatal(err)
		}
		v, err := catalog.ParseVersion(version)
		if err != nil {
			t.Fatal(err)
		}
		r := catalog.Release{ProjectID: "ledger", Version: v, Channel: "release", FileSHA256: sum, FileSize: size, FileName: "ledger.zip", State: state, CreatedAt: at, PublishedAt: at}
		if sg != nil {
			s, err := sg.Sign(ctx, signing.Record{Project: "ledger", Version: version, Channel: "release", SHA256: sum, PublishedAt: at})
			if err != nil {
				t.Fatal(err)
			}
			r.KeyID, r.Signature = s.KeyID, s.Signature
		}
		if r, err = st.CreateRelease(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	publish("1.0.0", "one", catalog.ReleasePublished, old)
	publish("1.1.0", "two", catalog.ReleasePublished, nil) // from before there was a signer
	publish("1.2.0", "three", catalog.ReleaseWithdrawn, old)
	gone := publish("1.3.0", "four", catalog.ReleasePublished, old)
	forged := publish("1.4.0", "five", catalog.ReleasePublished, nil)
	changed := publish("1.5.0", "six", catalog.ReleasePublished, old)

	if err := blobs.Remove(gone.FileSHA256, ".zip"); err != nil {
		t.Fatal(err)
	}
	f, err := blobs.Open(changed.FileSHA256, ".zip")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	os.Chmod(f.Name(), 0o600)
	if err := os.WriteFile(f.Name(), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The log says 1.4.0 was signed for another file than the catalogue names now.
	sum := sha256.Sum256([]byte("the real five"))
	if _, err := old.Sign(ctx, signing.Record{Project: "ledger", Version: "1.4.0", Channel: "release", SHA256: hex.EncodeToString(sum[:]), PublishedAt: at}); err != nil {
		t.Fatal(err)
	}

	next = service(t, 'b', log) // the new key, with the old key's log
	good, res, err := Run(ctx, st, blobs, next, false)
	if err != nil || good != 0 || len(res) != 5 {
		t.Fatalf("dry run: %d %+v %v", good, res, err)
	}
	v, _ := catalog.ParseVersion("1.0.0")
	if r, _ := st.Release(ctx, "ledger", v); r.KeyID != old.KeyID() {
		t.Error("a dry run changed a signature")
	}

	good, res, err = Run(ctx, st, blobs, next, true)
	if err != nil || good != 0 || len(res) != 5 {
		t.Fatalf("run: %d %+v %v", good, res, err)
	}
	for _, r := range res {
		version := r.Release.Version.String()
		if ok := version == "1.0.0" || version == "1.1.0"; ok != (r.Err == nil) {
			t.Errorf("%s: %v", version, r.Err)
		}
		if r.Release.ID == forged.ID && !errors.Is(r.Err, signing.ErrConflict) {
			t.Errorf("a file the log does not know: %v", r.Err)
		}
		now, err := st.Release(ctx, "ledger", r.Release.Version)
		if err != nil {
			t.Fatal(err)
		}
		if r.Err != nil {
			if now.KeyID != r.Release.KeyID {
				t.Errorf("%s was refused and changed", version)
			}
			continue
		}
		rec := signing.Record{Project: "ledger", Version: version, Channel: "release", SHA256: now.FileSHA256, PublishedAt: now.PublishedAt}
		if err := signing.Verify(next.PublicKey(), signing.Signed{Record: rec, KeyID: now.KeyID, Signature: now.Signature}); err != nil {
			t.Errorf("%s: %v", version, err)
		}
	}
	if good, res, err = Run(ctx, st, blobs, next, true); err != nil || good != 2 || len(res) != 3 {
		t.Errorf("a second run: %d %+v %v", good, res, err)
	}
}
