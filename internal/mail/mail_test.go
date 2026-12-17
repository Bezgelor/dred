package mail

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP answers the SMTP conversation on a local port and keeps what it was sent.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	msgs []string
	from []string
	rcpt []string
}

func newFakeSMTP(t *testing.T, offerStartTLS bool) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c, offerStartTLS)
		}
	}()
	return f
}

func (f *fakeSMTP) serve(c net.Conn, startTLS bool) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(s string) { fmt.Fprintf(c, "%s\r\n", s) }
	say("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			if startTLS {
				say("250-fake")
				say("250 STARTTLS")
			} else {
				say("250 fake")
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			f.mu.Lock()
			f.from = append(f.from, strings.TrimSpace(line[10:]))
			f.mu.Unlock()
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			f.mu.Lock()
			f.rcpt = append(f.rcpt, strings.TrimSpace(line[8:]))
			f.mu.Unlock()
			say("250 ok")
		case cmd == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, b.String())
			f.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 no")
		}
	}
}

func (f *fakeSMTP) addr() string { return f.ln.Addr().String() }

func TestSendPlain(t *testing.T) {
	f := newFakeSMTP(t, false)
	m := SMTP{Addr: f.addr(), From: "noreply@example.org", TLS: "none"}
	body := "Your release is waiting.\nÜber-line with ünïcode.\n" + strings.Repeat("long ", 60)
	if err := m.Send(context.Background(), "author@example.org", "Release held: Field Kit 1.2.0", body); err != nil {
		t.Fatal(err)
	}
	if len(f.msgs) != 1 || f.from[0] != "<noreply@example.org>" || f.rcpt[0] != "<author@example.org>" {
		t.Fatalf("envelope: %v %v %d", f.from, f.rcpt, len(f.msgs))
	}
	head, enc, _ := strings.Cut(f.msgs[0], "\r\n\r\n")
	for _, want := range []string{"From: noreply@example.org", "To: author@example.org", "Subject: Release held: Field Kit 1.2.0", "Content-Transfer-Encoding: base64", "Auto-Submitted: auto-generated", "@example.org>"} {
		if !strings.Contains(head, want) {
			t.Errorf("header lacks %q:\n%s", want, head)
		}
	}
	got, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(enc, "\r\n", ""))
	if err != nil || string(got) != body {
		t.Errorf("body: %v %q", err, got)
	}
	for _, line := range strings.Split(enc, "\r\n") {
		if len(line) > 76 {
			t.Errorf("a body line of %d characters", len(line))
		}
	}
	// A non-ASCII subject is encoded, not sent raw.
	if err := m.Send(context.Background(), "author@example.org", "Zwölf Boxkämpfer", "x"); err != nil {
		t.Fatal(err)
	}
	if head, _, _ := strings.Cut(f.msgs[1], "\r\n\r\n"); !strings.Contains(head, "Subject: =?utf-8?q?") {
		t.Errorf("subject not encoded:\n%s", head)
	}
}

func TestNothingATypistCanInject(t *testing.T) {
	f := newFakeSMTP(t, false)
	m := SMTP{Addr: f.addr(), From: "noreply@example.org", TLS: "none"}
	for _, to := range []string{"a@example.org\r\nBcc: x@example.org", "a@example.org, b@example.org", "<a@example.org>", "Name <a@example.org>", "a@b@example.org", "", "@example.org", "a b@example.org", "a@example.org>\r\nRCPT TO:<x@y"} {
		if err := m.Send(context.Background(), to, "s", "b"); err == nil {
			t.Errorf("sent to %q", to)
		}
	}
	if len(f.msgs) != 0 {
		t.Errorf("%d messages got through", len(f.msgs))
	}
	if err := m.Send(context.Background(), "a@example.org", "Subject\r\nBcc: x@example.org", "b"); err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(f.msgs[0], "\r\n\r\n")
	if strings.Contains(head, "\r\nBcc:") {
		t.Errorf("a subject added a header:\n%s", head)
	}
}

func TestTLSIsRequiredUnlessSaidOtherwise(t *testing.T) {
	f := newFakeSMTP(t, false) // offers no STARTTLS
	if err := (SMTP{Addr: f.addr(), From: "noreply@example.org"}).Send(context.Background(), "a@example.org", "s", "b"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("sent in the clear by default: %v", err)
	}
	err := SMTP{Addr: f.addr(), From: "noreply@example.org", TLS: "none", Username: "u", Password: "hunter2"}.Send(context.Background(), "a@example.org", "s", "b")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("a password over a clear connection: %v", err)
	}
	if len(f.msgs) != 0 {
		t.Error("a message was sent")
	}
}

func TestUnreachableServerFailsPromptly(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	start := time.Now()
	if err := (SMTP{Addr: addr, From: "noreply@example.org", TLS: "none", Timeout: 2 * time.Second}).Send(context.Background(), "a@example.org", "s", "b"); err == nil {
		t.Error("no server, no error")
	}
	if time.Since(start) > 5*time.Second {
		t.Error("took too long")
	}
}
