// Package totp is 2-step verification (spec 3.1): time-based one-time codes
// (RFC 6238, SHA-1, six digits, 30 seconds, what every authenticator app
// accepts) and one-time recovery codes. Only the standard library.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Period is the length of one step in seconds.
const Period = 30

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a new 160-bit secret in base32, as authenticator apps take it.
func NewSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return b32.EncodeToString(b)
}

func key(secret string) ([]byte, error) {
	k, err := b32.DecodeString(strings.ToUpper(strings.TrimRight(secret, "=")))
	if err != nil || len(k) == 0 {
		return nil, fmt.Errorf("totp: bad secret")
	}
	return k, nil
}

func codeAt(k []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, k)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

// Code is the code for the step that holds t.
func Code(secret string, t time.Time) (string, error) {
	k, err := key(secret)
	if err != nil {
		return "", err
	}
	return codeAt(k, t.Unix()/Period), nil
}

// Verify checks a code against the steps around now (one either side, for
// clock drift) that are newer than last, the step of the last code accepted,
// so a code is never accepted twice. It returns the step the code matched.
// Spaces and dashes in the code are ignored.
func Verify(secret, code string, now time.Time, last int64) (int64, bool) {
	code = strings.NewReplacer(" ", "", "-", "").Replace(code)
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return 0, false
	}
	k, err := key(secret)
	if err != nil {
		return 0, false
	}
	cur := now.Unix() / Period
	for _, step := range []int64{cur, cur - 1, cur + 1} {
		if step > last && hmac.Equal([]byte(codeAt(k, step)), []byte(code)) {
			return step, true
		}
	}
	return 0, false
}

// URI is the otpauth:// address an authenticator app takes to add the account.
func URI(issuer, account, secret string) string {
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {fmt.Sprint(Period)}}
	return "otpauth://totp/" + url.PathEscape(issuer) + ":" + url.PathEscape(account) + "?" + q.Encode()
}

// recoveryAlphabet leaves out 0, 1, i, l and o, which read alike.
const recoveryAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"

// RecoveryCodes returns n new one-time codes of the form xxxxx-xxxxx.
func RecoveryCodes(n int) []string {
	codes := make([]string, 0, n)
	seen := map[string]bool{}
	for len(codes) < n {
		var s strings.Builder
		for s.Len() < 11 {
			if s.Len() == 5 {
				s.WriteByte('-')
			}
			var c [1]byte
			rand.Read(c[:])
			if int(c[0]) >= 256/len(recoveryAlphabet)*len(recoveryAlphabet) {
				continue // keep every letter equally likely
			}
			s.WriteByte(recoveryAlphabet[int(c[0])%len(recoveryAlphabet)])
		}
		if c := s.String(); !seen[c] {
			seen[c] = true
			codes = append(codes, c)
		}
	}
	return codes
}

// HashRecovery is what is kept of a recovery code: the SHA-256 of its letters
// and digits, lower case, so case, spaces and the dash do not matter.
func HashRecovery(code string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(code) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
