package signing

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Client is a Signer that asks the signing service on a unix socket. It
// checks every signature it is given against the service's public key, so a
// wrong or broken service fails closed.
type Client struct {
	hc  *http.Client
	id  string
	pub ed25519.PublicKey
}

// Dial connects to the service at socket and learns its public key.
func Dial(ctx context.Context, socket string) (*Client, error) {
	c := &Client{hc: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns: 2,
	}}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://signer/key", nil)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("signing service at %s: %w", socket, err)
	}
	defer resp.Body.Close()
	var k keyReply
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&k) != nil {
		return nil, fmt.Errorf("signing service at %s: unexpected answer %d", socket, resp.StatusCode)
	}
	pub, err := base64.StdEncoding.DecodeString(k.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize || KeyID(pub) != k.KeyID {
		return nil, errors.New("signing service: its public key does not match its key id")
	}
	c.id, c.pub = k.KeyID, pub
	return c, nil
}

// KeyID names the service's key.
func (c *Client) KeyID() string { return c.id }

// PublicKey is the key records are verified with.
func (c *Client) PublicKey() ed25519.PublicKey { return c.pub }

// Sign asks the service to sign r and verifies what comes back.
func (c *Client) Sign(ctx context.Context, r Record) (Signed, error) {
	body, _ := json.Marshal(r)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://signer/sign", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return Signed{}, fmt.Errorf("signing service: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode == http.StatusConflict {
		return Signed{}, ErrConflict
	}
	if resp.StatusCode != http.StatusOK {
		return Signed{}, fmt.Errorf("signing service refused: %d %s", resp.StatusCode, bytes.TrimSpace(raw))
	}
	var sr signReply
	if err := json.Unmarshal(raw, &sr); err != nil {
		return Signed{}, fmt.Errorf("signing service: bad answer: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(sr.Signature)
	if err != nil {
		return Signed{}, fmt.Errorf("signing service: bad signature encoding: %w", err)
	}
	r.PublishedAt = r.PublishedAt.UTC().Truncate(time.Second)
	out := Signed{Record: r, KeyID: sr.KeyID, Signature: sig}
	if out.KeyID != c.id {
		return Signed{}, errors.New("signing service: signed with a different key than it announced")
	}
	if err := Verify(c.pub, out); err != nil {
		return Signed{}, err
	}
	return out, nil
}
