package signing

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "sg") // a unix socket path is limited to about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestKeyFile(t *testing.T) {
	d := shortDir(t)
	path := filepath.Join(d, "key")
	pub, err := GenerateKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateKeyFile(path); err == nil {
		t.Error("a key file was overwritten")
	}
	priv, err := LoadKeyFile(path)
	if err != nil || KeyID(pub) != KeyID(priv.Public().(ed25519.PublicKey)) {
		t.Fatalf("load: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeyFile(path); err == nil || !strings.Contains(err.Error(), "readable by others") {
		t.Errorf("a world-readable key was loaded: %v", err)
	}
	os.Chmod(path, 0o600)
	os.WriteFile(path, []byte("not hex\n"), 0o600)
	if _, err := LoadKeyFile(path); err == nil {
		t.Error("garbage loaded as a key")
	}
}

func startService(t *testing.T, d string) (*Client, *Service) {
	t.Helper()
	path := filepath.Join(d, "key")
	if _, err := os.Stat(path); err != nil {
		if _, err := GenerateKeyFile(path); err != nil {
			t.Fatal(err)
		}
	}
	key, err := LoadKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(key, filepath.Join(d, "signed.log"))
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(d, "s")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { Serve(ctx, sock, svc); close(done) }()
	t.Cleanup(func() { cancel(); <-done; svc.Close() })
	var c *Client
	for i := 0; i < 100; i++ {
		if c, err = Dial(ctx, sock); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c, svc
}

func TestServiceSignsAndRemembers(t *testing.T) {
	d := shortDir(t)
	c, svc := startService(t, d)
	if c.KeyID() != svc.KeyID() || string(c.PublicKey()) != string(svc.PublicKey()) {
		t.Fatal("the client learned a different key")
	}
	r := Record{Project: "bezgelor-field-kit", Version: "1.1.14", Channel: "release", SHA256: strings.Repeat("ab", 32), PublishedAt: time.Unix(1_800_000_000, 5e8)}
	sg, err := c.Sign(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(c.PublicKey(), sg); err != nil {
		t.Fatalf("what the service signed does not verify: %v", err)
	}
	// The same file again is fine; a different file for the same version never.
	if _, err := c.Sign(context.Background(), r); err != nil {
		t.Errorf("signing the same record twice: %v", err)
	}
	other := r
	other.SHA256 = strings.Repeat("cd", 32)
	if _, err := c.Sign(context.Background(), other); !errors.Is(err, ErrConflict) {
		t.Errorf("a different file for a signed version: %v", err)
	}
	for name, bad := range map[string]Record{
		"project": {Project: "Bad Id", Version: "1.0.0", Channel: "release", SHA256: r.SHA256, PublishedAt: r.PublishedAt},
		"version": {Project: "p", Version: "1.0", Channel: "release", SHA256: r.SHA256, PublishedAt: r.PublishedAt},
		"channel": {Project: "p", Version: "1.0.0", Channel: "stable", SHA256: r.SHA256, PublishedAt: r.PublishedAt},
		"sha":     {Project: "p", Version: "1.0.0", Channel: "release", SHA256: "xyz", PublishedAt: r.PublishedAt},
		"time":    {Project: "p", Version: "1.0.0", Channel: "release", SHA256: r.SHA256},
	} {
		if _, err := c.Sign(context.Background(), bad); err == nil {
			t.Errorf("signed a record with a bad %s", name)
		}
	}
	log, _ := os.ReadFile(filepath.Join(d, "signed.log"))
	if n := strings.Count(string(log), "\n"); n != 2 || !strings.Contains(string(log), `"project":"bezgelor-field-kit"`) {
		t.Errorf("log has %d lines:\n%s", n, log)
	}

	// A restart remembers what it signed.
	key, _ := LoadKeyFile(filepath.Join(d, "key"))
	again, err := NewService(key, filepath.Join(d, "signed.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, err := again.Sign(context.Background(), other); !errors.Is(err, ErrConflict) {
		t.Errorf("after a restart: %v", err)
	}
}

func TestDialFailsWithoutAService(t *testing.T) {
	if _, err := Dial(context.Background(), filepath.Join(shortDir(t), "none")); err == nil {
		t.Error("dialled a socket nobody serves")
	}
}
