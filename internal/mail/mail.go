// Package mail sends DRED's plain notices (a release approved or held, a
// report received) over SMTP. It uses the standard library only. A notice is
// text, never HTML, and nothing a visitor typed goes into a header.
package mail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"
	"unicode"
)

// Sender sends one message.
type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// SMTP sends through one SMTP server.
type SMTP struct {
	Addr     string // host:port
	From     string // the sender's address: noreply@example.org
	Username string // optional; with a password, PLAIN authentication, and only over TLS
	Password string
	// TLS is "starttls" (the default: refuse to send without it), "implicit"
	// (TLS from the first byte, port 465) or "none" (for a trial on this machine).
	TLS string
	// Timeout bounds the whole conversation; 30 seconds when zero.
	Timeout time.Duration
}

var errBadAddress = errors.New("mail: not a plain email address")

// cleanAddr accepts only a plain addr-spec: no name part, no angle brackets, no
// white space or control characters, so an address cannot add a header or a recipient.
func cleanAddr(a string) (string, error) {
	if a == "" || len(a) > 254 || strings.Count(a, "@") != 1 || strings.HasPrefix(a, "@") || strings.HasSuffix(a, "@") {
		return "", errBadAddress
	}
	for _, r := range a {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("<>(),;:\\\"[]", r) || unicode.IsControl(r) {
			return "", errBadAddress
		}
	}
	return a, nil
}

func cleanSubject(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

// Message builds the message: plain text, UTF-8, the body in base64 so no line
// or byte of it can be taken for protocol.
func (m SMTP) Message(to, subject, body string) ([]byte, error) {
	from, err := cleanAddr(m.From)
	if err != nil {
		return nil, fmt.Errorf("from: %w", err)
	}
	rcpt, err := cleanAddr(to)
	if err != nil {
		return nil, fmt.Errorf("to: %w", err)
	}
	var id [12]byte
	rand.Read(id[:])
	domain := from[strings.IndexByte(from, '@')+1:]
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	var wrapped strings.Builder
	for len(enc) > 76 {
		wrapped.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	wrapped.WriteString(enc + "\r\n")
	h := []string{
		"From: " + from,
		"To: " + rcpt,
		"Subject: " + mime.QEncoding.Encode("utf-8", cleanSubject(subject)),
		"Date: " + time.Now().UTC().Format(time.RFC1123Z),
		"Message-ID: <" + hex.EncodeToString(id[:]) + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: base64",
		"Auto-Submitted: auto-generated",
	}
	return []byte(strings.Join(h, "\r\n") + "\r\n\r\n" + wrapped.String()), nil
}

// Send delivers one message, or says why not. The password never appears in an error.
func (m SMTP) Send(ctx context.Context, to, subject, body string) error {
	msg, err := m.Message(to, subject, body)
	if err != nil {
		return err
	}
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	host, _, err := net.SplitHostPort(m.Addr)
	if err != nil {
		return fmt.Errorf("mail: smtp address %q: %w", m.Addr, err)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", m.Addr)
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	mode := m.TLS
	if mode == "" {
		mode = "starttls"
	}
	if mode == "implicit" {
		conn = tls.Client(conn, tlsCfg)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("mail: %w", err)
	}
	defer c.Close()
	secure := mode == "implicit"
	if mode == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("mail: the server does not offer STARTTLS, and tls is not \"none\"")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("mail: starttls: %w", err)
		}
		secure = true
	}
	if m.Username != "" {
		if !secure {
			return errors.New("mail: a password is not sent without TLS")
		}
		if err := c.Auth(smtp.PlainAuth("", m.Username, m.Password, host)); err != nil {
			return errors.New("mail: the server refused the username and password")
		}
	}
	from, _ := cleanAddr(m.From)
	rcpt, _ := cleanAddr(to)
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if err := c.Rcpt(rcpt); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	return c.Quit()
}
