package totp

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

// The RFC 6238 appendix B vectors for SHA-1, cut to six digits.
func TestCodeMatchesRFC6238(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	for _, tt := range []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	} {
		got, err := Code(secret, time.Unix(tt.unix, 0))
		if err != nil || got != tt.want {
			t.Errorf("Code at %d = %q, %v; want %q", tt.unix, got, err, tt.want)
		}
	}
}

func TestNewSecret(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if a == b || len(a) != 32 || strings.ToUpper(a) != a {
		t.Fatalf("secrets %q %q: want two different 32-character base32 strings", a, b)
	}
	if _, err := Code(a, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestVerify(t *testing.T) {
	secret := NewSecret()
	now := time.Unix(1_800_000_015, 0)
	step := now.Unix() / Period
	at := func(d time.Duration) string { c, _ := Code(secret, now.Add(d)); return c }

	for _, tt := range []struct {
		name     string
		code     string
		last     int64
		wantStep int64
		ok       bool
	}{
		{"current", at(0), 0, step, true},
		{"one step early", at(-Period * time.Second), 0, step - 1, true},
		{"one step late", at(Period * time.Second), 0, step + 1, true},
		{"two steps early", at(-2 * Period * time.Second), 0, 0, false},
		{"already used", at(0), step, 0, false},
		{"newer than the last use", at(0), step - 1, step, true},
		{"spaces and dashes are ignored", at(0)[:3] + " " + at(0)[3:], 0, step, true},
		{"wrong", "000000", 0, 0, false},
		{"short", at(0)[:5], 0, 0, false},
		{"not digits", "abcdef", 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "wrong" && at(0) == "000000" {
				t.Skip("the current code happens to be 000000")
			}
			got, ok := Verify(secret, tt.code, now, tt.last)
			if ok != tt.ok || (ok && got != tt.wantStep) {
				t.Fatalf("Verify = %d, %v; want %d, %v", got, ok, tt.wantStep, tt.ok)
			}
		})
	}
	if _, ok := Verify("not base32!", at(0), now, 0); ok {
		t.Fatal("a bad secret verified")
	}
}

func TestURI(t *testing.T) {
	got := URI("DRED", "Kaihanga", "JBSWY3DPEHPK3PXP")
	want := "otpauth://totp/DRED:Kaihanga?algorithm=SHA1&digits=6&issuer=DRED&period=30&secret=JBSWY3DPEHPK3PXP"
	if got != want {
		t.Fatalf("URI = %q\nwant %q", got, want)
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes := RecoveryCodes(10)
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 11 || c[5] != '-' || seen[c] {
			t.Fatalf("code %q: want xxxxx-xxxxx, all different", c)
		}
		seen[c] = true
		if HashRecovery(c) != HashRecovery(" "+strings.ToUpper(c)+" ") {
			t.Fatalf("hash of %q depends on case or spacing", c)
		}
		if HashRecovery(strings.ReplaceAll(c, "-", "")) != HashRecovery(c) {
			t.Fatalf("hash of %q depends on the dash", c)
		}
	}
	if len(codes) != 10 {
		t.Fatalf("%d codes", len(codes))
	}
}
