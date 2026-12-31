package service

import (
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Hook serves one call from a session's own turn hook: at a turn
// start (UserPromptSubmit) or a turn's end (Stop) it hands the session one
// digest of its pending notices, the same digest a push would carry, which
// the ledger records as delivered in the same transaction; an
// that the hook ran is recorded on the originator. After a tool
// call (PostToolUse) it gives at most a pointer.
func (s *Service) Hook(ctx context.Context, role Role, in HookRequest) (HookAnswer, error) {
	if err := require(role, Agent, "serving a turn hook"); err != nil {
		return HookAnswer{}, err
	}
	if in.Originator == "" {
		return HookAnswer{}, fail(InvalidArgument, "originator is required")
	}
	if err := ctx.Err(); err != nil {
		return HookAnswer{}, translate(err, messages{})
	}
	plugin := ""
	p, ok := s.plugins.For(in.Originator)
	if ok {
		plugin = p.Name()
	}
	tools := delivery.ToolsOf(p)
	switch in.Event {
	case harness.HookPromptSubmit, harness.HookStop:
	case harness.HookPostToolUse:
		return s.point(ctx, in.Originator, plugin, tools)
	default:
		return HookAnswer{}, fail(InvalidArgument, "event must be UserPromptSubmit, Stop or PostToolUse")
	}
	d, err := s.store.HandDigest(ctx, in.Originator, plugin, in.TurnID, task.DigestOptions{Fit: tools.Fit})
	if err != nil {
		return HookAnswer{}, translate(err, messages{invalid: "a hook call needs the originator and a turn id of at most 128 bytes"})
	}
	if d == nil {
		return HookAnswer{}, nil
	}
	s.withdraw(ctx, in.Originator)
	return HookAnswer{Digest: d.ID, Text: tools.Text(*d)}, nil
}

// point answers a PostToolUse hook: while the originator has
// notices not yet delivered, a pointer that names how many and the tool
// that reads them, on every call. It carries no id and no content and
// writes nothing, so a pointer Codex drops or the model ignores loses
// nothing: the notices stay pending for the pull, the hooks and the
// doorbell, and the next tool call points again. A pull delivers them, so
// the pointer stops.
func (s *Service) point(ctx context.Context, originator, plugin string, tools delivery.Tools) (HookAnswer, error) {
	count, err := s.store.PendingFor(ctx, originator, plugin)
	if err != nil || count == 0 {
		return HookAnswer{}, translate(err, messages{})
	}
	return HookAnswer{Text: tools.Pointer(count)}, nil
}

// withdrawWait bounds one withdrawal (harness.Withdrawer).
const withdrawWait = 15 * time.Second

// withdraw lets the originator's plugin take back its queued wake, in the
// background: the hook's answer never waits for it. At most one
// withdrawal runs per originator. A handoff while one runs asks it to
// withdraw once more when it ends, since a wake may have been queued after
// its list; so a burst of handoffs makes at most two withdrawals in a row and
// never a queue of goroutines.
func (s *Service) withdraw(ctx context.Context, originator string) {
	p, native, ok := s.nativeOf(ctx, originator)
	w, can := p.(harness.Withdrawer)
	if !ok || !can {
		return
	}
	s.withdrawMu.Lock()
	if s.withdrawals == nil {
		s.withdrawals = map[string]bool{}
	}
	if _, running := s.withdrawals[originator]; running {
		s.withdrawals[originator] = true
		s.withdrawMu.Unlock()
		return
	}
	s.withdrawals[originator] = false
	s.withdrawMu.Unlock()
	go func() {
		for {
			s.withdrawOnce(w, originator, native)
			s.withdrawMu.Lock()
			if !s.withdrawals[originator] {
				delete(s.withdrawals, originator)
				s.withdrawMu.Unlock()
				return
			}
			s.withdrawals[originator] = false
			s.withdrawMu.Unlock()
		}
	}()
}

// withdrawIfSettled withdraws the originator's queued wake after the agent
// acknowledged notices itself or accepted reports, when no unsent notice
// remains: the wake would start a turn with nothing to hand. A
// notice that arrives after this check is not lost: the withdrawal forgets
// what the wake was for, so the dispatcher's next pass rings for it again.
func (s *Service) withdrawIfSettled(ctx context.Context, originator string) {
	p, ok := s.plugins.For(originator)
	if _, can := p.(harness.Withdrawer); !ok || !can {
		return
	}
	if newest, err := s.store.NewestUnsent(ctx, originator); err == nil && newest == 0 {
		s.withdraw(ctx, originator)
	}
}

// withdrawOnce is one bounded withdrawal.
func (s *Service) withdrawOnce(w harness.Withdrawer, originator, native string) {
	ctx, cancel := context.WithTimeout(context.Background(), withdrawWait)
	defer cancel()
	o, err := s.store.OriginatorByID(ctx, originator)
	if err != nil || len(nonEmpty(o.Address)) == 0 {
		return
	}
	_ = w.Withdraw(ctx, harness.Target{Originator: originator, Native: native, Address: o.Address})
}
