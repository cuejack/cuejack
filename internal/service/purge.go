package service

import (
	"context"
	"errors"
	"sort"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/task"
)

// Session purge: the owner deletes the harness sessions that closed contexts
// kept although they asked for deletion (the adapter could not, or was not
// running).

// Purger is the executor's session purge (executor.Purger).
type Purger interface {
	Candidates(ctx context.Context) ([]executor.PurgeSession, error)
	Unconfirmed(ctx context.Context) ([]executor.PurgeSession, error)
	Purge(ctx context.Context, sessionID string, confirmStopped bool) (executor.PurgeSession, error)
}

// SetPurger sets the session purge; without it (a daemon that drives no
// sessions) purge is unavailable.
func (s *Service) SetPurger(p Purger) { s.purger = p }

type PurgeSession = executor.PurgeSession

// PurgeRequest: ConfirmStopped is the owner's assertion that a session's
// recorded processes whose start cannot be compared (recorded by an older
// Cuejack) stopped.
type PurgeRequest struct {
	ConfirmStopped bool `json:"confirmStopped,omitempty"`
}

// PurgeList is the candidates with a total per provider: Bytes sums the
// harness files found, Unknown counts the sessions whose files were not
// found.
type PurgeList struct {
	Sessions  []PurgeSession `json:"sessions"`
	Providers []PurgeTotal   `json:"providers"`
	// Unconfirmed are the kept sessions whose host journal cannot confirm
	// them, each with its Evidence; a purge skips them.
	Unconfirmed []PurgeSession `json:"unconfirmed,omitempty"`
}

type PurgeTotal struct {
	Provider string `json:"provider"`
	Count    int    `json:"count"`
	Bytes    int64  `json:"bytes"`
	Unknown  int    `json:"unknown,omitempty"`
}

// PurgeCandidates lists the sessions a purge would delete. Owner only.
func (s *Service) PurgeCandidates(ctx context.Context, role Role, in PurgeRequest) (PurgeList, error) {
	if err := require(role, Owner, "session purge"); err != nil {
		return PurgeList{}, err
	}
	if s.purger == nil {
		return PurgeList{}, fail(Unavailable, "this daemon drives no executor sessions")
	}
	list, err := s.purger.Candidates(ctx)
	if err != nil {
		return PurgeList{}, translate(err, messages{})
	}
	unconfirmed, err := s.purger.Unconfirmed(ctx)
	if err != nil {
		return PurgeList{}, translate(err, messages{})
	}
	out := PurgeList{Sessions: list, Providers: []PurgeTotal{}, Unconfirmed: unconfirmed}
	totals := map[string]*PurgeTotal{}
	for _, c := range list {
		t := totals[c.Provider]
		if t == nil {
			t = &PurgeTotal{Provider: c.Provider}
			totals[c.Provider] = t
		}
		t.Count++
		if c.Bytes < 0 {
			t.Unknown++
		} else {
			t.Bytes += c.Bytes
		}
	}
	for _, t := range totals {
		out.Providers = append(out.Providers, *t)
	}
	sort.Slice(out.Providers, func(i, j int) bool { return out.Providers[i].Provider < out.Providers[j].Provider })
	return out, nil
}

// PurgeOne deletes one candidate's harness session and returns what became
// of it. Owner only. The purger checks the whole candidate predicate again:
// a context that keeps its session, also by recording no choice, is
// refused.
func (s *Service) PurgeOne(ctx context.Context, role Role, sessionID string, in PurgeRequest) (PurgeSession, error) {
	if err := require(role, Owner, "session purge"); err != nil {
		return PurgeSession{}, err
	}
	if s.purger == nil {
		return PurgeSession{}, fail(Unavailable, "this daemon drives no executor sessions")
	}
	out, err := s.purger.Purge(ctx, sessionID, in.ConfirmStopped)
	switch {
	case errors.Is(err, executor.ErrKept):
		return out, fail(Conflict, "session "+sessionID+" is not a purge candidate: its context keeps its harness session")
	case errors.Is(err, executor.ErrNotCandidate):
		return out, fail(Conflict, "session "+sessionID+" is not a purge candidate: it is open, its harness session was deleted, or it has no host directory")
	case errors.Is(err, task.ErrNotFound):
		return out, fail(NotFound, "no session "+sessionID)
	case err != nil:
		return out, fail(Internal, err.Error())
	}
	return out, nil
}
