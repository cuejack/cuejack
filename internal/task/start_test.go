package task

import (
	"strings"
	"sync"
	"testing"
)

// A failed adjustment holds the tasks behind it until it is canceled.
func TestWorkspaceIdleGateBoundaries(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	worker := f.delegate("w", "work", withWorktree)
	if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	ws := f.session(worker)
	a := f.start(ws)
	wait := func(d *Delegate) { joining(worker.Workspace)(d); d.Start = StartWorkspaceIdle }
	one := f.delegate("one", "one", wait)
	two := f.delegate("two", "two", wait)
	s1, s2 := f.session(one), f.session(two)
	f.observe(ws, Observation{Kind: ObsRecovery, Turn: f.turnOf(a), Verdict: PhaseUncertain})
	if n := f.start(s1); n != nil {
		t.Fatal("uncertain did not hold")
	}
	if !strings.Contains(f.get(one.ID).Waiting, worker.ID) {
		t.Fatal("missing uncertain reason")
	}
	if _, err := f.s.Resolve(f.ctx, worker.ID, 0, "fixture stopped", true); err != nil {
		t.Fatal(err)
	}
	f.observe(ws, Observation{Kind: ObsResolved, Turn: f.turnOf(a), Basis: "owner-asserted"})
	// A failed head adjustment holds the following waiter, and owner cancellation releases it.
	c, err := f.s.Adjust(f.ctx, "orig", one.ContextID, Adjustment{Model: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.AdjustAnswered(f.ctx, one.ContextID, c.AdjustRevision, "refused"); err != nil {
		t.Fatal(err)
	}
	if f.start(s1) != nil || f.start(s2) != nil {
		t.Fatal("failed head did not hold")
	}
	if !strings.Contains(f.get(two.ID).Waiting, one.ID) {
		t.Fatal("head not visible")
	}
	if _, err = f.s.Cancel(f.ctx, CancelRequest{Originator: "", TaskID: one.ID, Reason: "owner unblocks"}); err != nil {
		t.Fatal(err)
	}
	// Concurrent passes all return the SAME pending attempt; exactly one row is inserted.
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := f.s.NextAttempt(f.ctx, s2, compose); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	as, err := f.s.Attempts(f.ctx, two.ID)
	if err != nil || len(as) != 1 {
		t.Fatalf("attempts=%+v err=%v", as, err)
	}
	a2 := as[0]
	f.observe(s2, Observation{Kind: ObsPrompt, AttemptID: a2.ID, Turn: 1})
	f.idle(s2, &a2)
	// A later message turn must not re-enter the workspace first-turn gate.
	other := f.delegate("other", "other", joining(worker.Workspace))
	so := f.session(other)
	if f.start(so) == nil {
		t.Fatal("plain task held")
	}
	f.message(two.ID, "m", "continue", FollowUp)
	if f.start(s2) == nil {
		t.Fatal("later message held")
	}
}
