package scan

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func sh(script string) []string { return []string{"sh", "-c", script} }

func TestScan(t *testing.T) {
	// A stand-in for clamscan: infected when standard input holds EVIL.
	s := New(sh(`if grep -q EVIL; then echo "stdin: Test.Signature FOUND"; exit 1; fi; exit 0`), 5*time.Second, 2)
	if r, err := s.Scan(context.Background(), []byte("fine")); err != nil || r.Infected {
		t.Errorf("clean file: %+v %v", r, err)
	}
	r, err := s.Scan(context.Background(), []byte("this is EVIL"))
	if err != nil || !r.Infected || r.Detail != "stdin: Test.Signature FOUND" {
		t.Errorf("infected file: %+v %v", r, err)
	}
	for name, script := range map[string]string{"exit 2": "exit 2", "no such command": "/nonexistent/clamscan"} {
		c := sh(script)
		if name == "no such command" {
			c = []string{script}
		}
		if _, err := New(c, 5*time.Second, 1).Scan(context.Background(), nil); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A scanner that hangs is unavailable, never clean, and never infected.
	start := time.Now()
	if r, err := New(sh("sleep 5"), 200*time.Millisecond, 1).Scan(context.Background(), nil); !errors.Is(err, ErrUnavailable) || r.Infected {
		t.Errorf("a hung scanner: %+v %v", r, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("the timeout did not stop the scanner")
	}
	if r, _ := New(sh("yes | head -c 1000; exit 1"), time.Second, 1).Scan(context.Background(), nil); len(r.Detail) > 120 || strings.Contains(r.Detail, "\n") {
		t.Errorf("detail not cut: %q", r.Detail)
	}
}

func TestScanWaitsForATurnOrGivesUp(t *testing.T) {
	s := New(sh("sleep 1"), 5*time.Second, 1)
	go s.Scan(context.Background(), nil)
	time.Sleep(100 * time.Millisecond) // the first scan holds the only place
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := s.Scan(ctx, nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a scan that never got a turn: %v", err)
	}
}
