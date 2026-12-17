package signing

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
)

func TestCanonicalIsStable(t *testing.T) {
	r := Record{Project: "bezgelor-field-kit", Version: "1.1.14", Channel: "release",
		SHA256: "ab", PublishedAt: time.Date(2026, 12, 17, 10, 0, 0, 0, time.FixedZone("x", 3600))}
	want := `{"channel":"release","project":"bezgelor-field-kit","published_at":"2026-12-17T09:00:00Z","sha256":"ab","version":"1.1.14"}`
	if got := string(r.Canonical()); got != want {
		t.Fatalf("canonical\n got %s\nwant %s", got, want)
	}
}

func TestVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	r := Record{Project: "p", Version: "1.0.0", Channel: "release", SHA256: "ab", PublishedAt: time.Unix(1_800_000_000, 0)}
	good := Signed{Record: r, KeyID: "k1", Signature: ed25519.Sign(priv, r.Canonical())}
	tampered := good
	tampered.SHA256 = "cd"
	tests := []struct {
		name string
		pub  ed25519.PublicKey
		s    Signed
		ok   bool
	}{
		{"good", pub, good, true},
		{"tampered hash", pub, tampered, false},
		{"other key", otherPub, good, false},
		{"no signature", pub, Signed{Record: r}, false},
		{"short key", ed25519.PublicKey{1, 2}, good, false},
	}
	for _, tt := range tests {
		if err := Verify(tt.pub, tt.s); (err == nil) != tt.ok {
			t.Errorf("%s: Verify err = %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}
