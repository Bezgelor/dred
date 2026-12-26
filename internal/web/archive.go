package web

import (
	"context"
	"errors"
	"strings"
	"time"

	"dred/internal/catalog"
)

var errArchiveForge = errors.New("could not change the hosted repository's archive status")

// saveProject serializes visibility changes across edit and moderation requests.
// Archive the hosted source before committing the catalogue change. If saving
// fails (e.g. a name collision), put the repository back as it was.
func (s *Server) saveProject(ctx context.Context, p catalog.Project, state catalog.ProjectState, save func() error) error {
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	current, err := s.store.Project(ctx, p.ID)
	if err != nil {
		return err
	}
	if current.State != p.State || current.ForgeRepo != p.ForgeRepo {
		return catalog.ErrConflict
	}

	archive := state == catalog.StateArchived
	if p.Kind != catalog.KindAddon || p.ForgeRepo == "" || p.ArchivedAddon() == archive {
		if err := save(); err != nil {
			return err
		}
		if p.State.Public() != state.Public() {
			s.syncForge(ctx, p, state)
		}
		return nil
	}
	org, name, ok := strings.Cut(p.ForgeRepo, "/")
	if !ok || s.forge == nil || org != s.forge.Org || name != p.ID {
		return errArchiveForge
	}
	previous, err := s.forge.Repo(ctx, name)
	if err != nil || previous.FullName != p.ForgeRepo {
		s.log.Error("reading hosted source before archive change", "project", p.ID, "err", err)
		return errArchiveForge
	}
	private := !state.Public()
	if previous.Archived == archive && previous.Private == private {
		return save()
	}
	restore := func() {
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := s.forge.SetArchive(rollback, name, previous.Archived, previous.Private); err != nil {
			s.log.Error("restoring hosted source after failed project change", "project", p.ID, "err", err)
		}
	}
	if err := s.forge.SetArchive(ctx, name, archive, private); err != nil {
		s.log.Error("changing hosted source archive status", "project", p.ID, "err", err)
		restore()
		return errArchiveForge
	}
	if err := save(); err != nil {
		restore()
		return err
	}
	return nil
}
