// Package scan runs an antivirus command over an upload (spec 3.4, decision 6):
// on demand, a couple at a time, nothing resident between uploads. The command
// is whatever the operator configures (clamscan reading standard input is the
// intended one); DRED trusts only its exit status.
package scan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Result is a scan that ran to the end.
type Result struct {
	Infected bool
	Detail   string // the scanner's own words about what it found, cut short
}

// ErrUnavailable means the scan could not be completed: the command did not
// run, timed out, or exited with something other than clean or infected.
var ErrUnavailable = errors.New("scan: the scanner is unavailable")

// Scanner runs Command with the file on standard input. Exit status 0 is
// clean, 1 is infected (clamscan's convention) and anything else is an error.
type Scanner struct {
	Command []string
	Timeout time.Duration
	sem     chan struct{}
}

// New makes a scanner that runs at most parallel scans at once.
func New(command []string, timeout time.Duration, parallel int) *Scanner {
	if parallel < 1 {
		parallel = 1
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &Scanner{Command: command, Timeout: timeout, sem: make(chan struct{}, parallel)}
}

// Scan checks data. It waits its turn, and gives up when ctx is done.
func (s *Scanner) Scan(ctx context.Context, data []byte) (Result, error) {
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, ctx.Err())
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Command[0], s.Command[1:]...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.WaitDelay = 500 * time.Millisecond // after the kill, do not wait on a grandchild that keeps the output open
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err == nil {
		return Result{}, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 && ctx.Err() == nil {
		return Result{Infected: true, Detail: firstLine(out.String())}, nil
	}
	return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 120 {
		s = s[:120]
	}
	return strings.ToValidUTF8(s, "")
}
