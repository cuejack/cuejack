package service

import (
	"context"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// OpenSessions names the sessions that are open in the directory at path now,
// for the cleanup that is about to remove it (executor.Options.Sessions). It
// first brings the roster up to date, so a session that only its harness lists
// counts too.
func (s *Service) OpenSessions(ctx context.Context, path string) ([]worktree.OpenSession, error) {
	pass := harness.NewPass()
	defer pass.Close()
	if _, _, _, _, err := s.roster(ctx, pass, false, nil); err != nil {
		return nil, err
	}
	return s.openSessions(ctx, path)
}

// openSessions names the attached sessions that the roster has in the directory
// at path or below it, and the open loads there without a session yet. A
// session counts until it ended or its process is gone, on evidence: idle and
// unknown ones do. Executors never do: their contexts keep their workspace.
func (s *Service) openSessions(ctx context.Context, path string) ([]worktree.OpenSession, error) {
	// The loads first: one that binds from here on was read without a session, one
	// that bound before has its entry in the ledger (BindLoad).
	loads := s.loads.open()
	list, err := s.store.OpenSessions(ctx)
	if err != nil {
		return nil, err
	}
	in := list[:0:0]
	for _, a := range list {
		if worktree.Holds(path, a.Cwd) {
			in = append(in, a)
		}
	}
	var open []worktree.OpenSession
	if len(in) > 0 {
		pass := harness.NewPass()
		defer pass.Close()
		seen, err := s.observe(ctx, pass, in, false)
		if err != nil {
			return nil, err
		}
		for _, a := range in {
			if o := seen[a.Handle]; o.Status != task.StatusStopped && o.Status != task.StatusGone && !o.ProcessGone {
				open = append(open, worktree.OpenSession{Handle: a.Handle, Forget: a.Kind == task.KindSession})
			}
		}
	}
	for _, l := range loads {
		if l.originator == "" && l.cwd != "" && worktree.Holds(path, l.cwd) {
			open = append(open, worktree.OpenSession{Handle: loadHandle(l.harness, l.id)})
		}
	}
	return open, nil
}
