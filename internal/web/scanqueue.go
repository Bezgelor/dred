package web

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"dred/internal/catalog"
	"dred/internal/scan"
)

// The scan queue (spec 3.4, decision 6). With a scanner configured, an upload
// is stored as "checking" and the request returns; RunScans takes releases
// oldest first, a couple at a time (the scanner's own limit), and each ends
// published, held for a person, or removed as malware. The queue is the
// database, so a restart loses nothing.

const scanPoll = 10 * time.Second

// RunScans works the queue until ctx is done. Run it in its own goroutine
// when a scan command is configured.
func (s *Server) RunScans(ctx context.Context) {
	if s.scanner == nil {
		return
	}
	t := time.NewTicker(scanPoll)
	defer t.Stop()
	for {
		s.scanPending(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.scanKick:
		case <-t.C:
		}
	}
}

// kickScan wakes the worker; a wake already waiting is enough.
func (s *Server) kickScan() {
	select {
	case s.scanKick <- struct{}{}:
	default:
	}
}

// scanPending takes every release now checking through the scanner and
// returns when they are done.
func (s *Server) scanPending(ctx context.Context) {
	if s.scanner == nil {
		return
	}
	rels, _, err := s.store.ReleasesInState(ctx, catalog.ReleaseChecking, 200, 0)
	if err != nil {
		s.log.Error("scan queue", "err", err)
		return
	}
	var wg sync.WaitGroup
	for _, rel := range rels {
		s.scanMu.Lock()
		busy := s.scanning[rel.ID]
		s.scanning[rel.ID] = true
		s.scanMu.Unlock()
		if busy {
			continue
		}
		wg.Add(1)
		go func(rel catalog.Release) {
			defer wg.Done()
			defer func() {
				s.scanMu.Lock()
				delete(s.scanning, rel.ID)
				s.scanMu.Unlock()
			}()
			s.checkRelease(ctx, rel)
		}(rel)
	}
	wg.Wait()
}

// scanStored runs the scanner over a release's stored file.
func (s *Server) scanStored(ctx context.Context, rel catalog.Release) (scan.Result, error) {
	f, err := s.blobs.Open(rel.FileSHA256, ".zip")
	if err != nil {
		return scan.Result{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return scan.Result{}, err
	}
	return s.scanner.Scan(ctx, data)
}

// checkRelease ends one release's wait: clean ones are published or, when the
// upload rules held them, held; a flagged file is removed; one the scanner
// could not check goes to a person.
func (s *Server) checkRelease(ctx context.Context, rel catalog.Release) {
	p, err := s.store.Project(ctx, rel.ProjectID)
	if err != nil {
		s.log.Error("scan queue: project", "project", rel.ProjectID, "err", err)
		return
	}
	res, err := s.scanStored(ctx, rel)
	switch {
	case ctx.Err() != nil:
		return // shutting down: it stays in the queue
	case errors.Is(err, scan.ErrUnavailable):
		s.log.Error("scanner", "project", p.ID, "version", rel.Version.String(), "err", err)
		rel.Checks |= catalog.ScanUnavailable
		s.holdChecked(ctx, p, rel, "the virus scanner could not check it")
	case err != nil:
		s.log.Error("scan queue: reading the file", "project", p.ID, "version", rel.Version.String(), "err", err)
	case res.Infected:
		s.log.Warn("scanner flagged an upload", "project", p.ID, "version", rel.Version.String(), "found", res.Detail)
		s.condemn(ctx, p, rel, res.Detail, 0, "scan queue")
	default:
		rel.Checks |= catalog.ScanClean
		switch {
		case p.ArchivedAddon():
			s.holdChecked(ctx, p, rel, "the addon was archived during checks")
		case rel.HoldReason != "":
			s.holdChecked(ctx, p, rel, "")
		default:
			s.publishChecked(ctx, p, rel)
		}
	}
}

// holdChecked moves a checked release to the moderators' queue, with the
// reasons it came in with plus extra.
func (s *Server) holdChecked(ctx context.Context, p catalog.Project, rel catalog.Release, extra string) {
	reasons := rel.HoldReason
	if extra != "" {
		if reasons != "" {
			reasons += "; "
		}
		reasons += extra
	}
	if err := s.store.FinishCheck(ctx, rel.ID, catalog.ReleaseHeld, reasons, rel.Checks, s.now(), "", nil); err != nil {
		if !errors.Is(err, catalog.ErrNotFound) {
			s.log.Error("scan queue: holding", "release", rel.ID, "err", err)
		}
		return
	}
	rel.State, rel.HoldReason = catalog.ReleaseHeld, reasons
	s.mailHeld(p, rel)
}

func (s *Server) publishChecked(ctx context.Context, p catalog.Project, rel catalog.Release) {
	at := s.now()
	signed := rel
	signed.PublishedAt = at
	keyID, sig, err := s.signRelease(ctx, signed)
	if err != nil {
		s.log.Error("signing a checked release", "project", p.ID, "version", rel.Version.String(), "err", err)
		return // still checking: the next pass tries again
	}
	if err := s.store.FinishCheck(ctx, rel.ID, catalog.ReleasePublished, "", rel.Checks, at, keyID, sig); errors.Is(err, catalog.ErrArchived) {
		s.holdChecked(ctx, p, rel, "the addon was archived during checks")
		return
	} else if err != nil {
		if !errors.Is(err, catalog.ErrNotFound) {
			s.log.Error("scan queue: publishing", "release", rel.ID, "err", err)
		}
		return
	}
	rel.State, rel.PublishedAt, rel.KeyID, rel.Signature = catalog.ReleasePublished, at, keyID, sig
	if staff, err := s.isStaff(ctx, rel.UploadedBy); err == nil && !staff {
		s.listAfterFirst(ctx, p)
	}
	s.announceRelease(p, rel)
	s.mailDecision(p, rel, "published", "")
}

// condemn removes a release whose file the scanner flagged: the record stays
// (the version is never used again), the file goes unless another release
// shares it, and the author is told. actor is 0 for the queue itself.
func (s *Server) condemn(ctx context.Context, p catalog.Project, rel catalog.Release, detail string, actor int64, addr string) {
	reason := "Removed as malware: the virus scanner flagged the file (" + detail + ")"
	if err := s.store.DeleteRelease(ctx, rel.ID, reason); err != nil {
		if !errors.Is(err, catalog.ErrNotFound) {
			s.log.Error("removing a flagged release", "release", rel.ID, "err", err)
		}
		return
	}
	if used, err := s.store.FileInUse(ctx, rel.FileSHA256); err != nil {
		s.log.Error("file in use", "sha256", rel.FileSHA256, "err", err)
	} else if !used {
		if err := s.blobs.Remove(rel.FileSHA256, ".zip"); err != nil {
			s.log.Error("removing a flagged file", "sha256", rel.FileSHA256, "err", err)
		}
	}
	if err := s.store.Audit(ctx, catalog.AuditEntry{At: s.now(), ActorID: actor, Action: "release.delete", Target: "project:" + p.ID + "@" + rel.Version.String(),
		Detail: reason + " (sha256 " + rel.FileSHA256 + ")", Addr: addr}); err != nil {
		s.log.Error("audit write failed", "action", "release.delete", "err", err)
	}
	s.mailDecision(p, rel, "rejected", reason)
	if rel.State == catalog.ReleasePublished {
		s.mailDependents(ctx, p, rel, "deleted", reason)
	}
}

// scanPlace is how many releases are ahead of rel in the scan queue, and
// whether it is in it.
func (s *Server) scanPlace(ctx context.Context, rel catalog.Release) (int, bool) {
	if rel.State != catalog.ReleaseChecking {
		return 0, false
	}
	rels, _, err := s.store.ReleasesInState(ctx, catalog.ReleaseChecking, 1000, 0)
	if err != nil {
		return 0, false
	}
	for i, r := range rels {
		if r.ID == rel.ID {
			return i, true
		}
	}
	return 0, false
}
