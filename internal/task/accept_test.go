package task

import (
	"errors"
	"slices"
	"testing"
)

func TestCloseIfSettled(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	done := func(key string, edit ...func(*Delegate)) Task {
		tk := f.delegate(key, "brief "+key, edit...)
		session := f.session(tk)
		a := f.start(session)
		f.report(session, a, "succeeded", false)
		f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
		return tk
	}
	first := done("a")
	same := func(d *Delegate) { d.ContextID = first.ContextID }
	second := done("b", same) // it accepted first
	check := func(wantOpen []string, wantClosed bool) {
		t.Helper()
		c, open, err := f.s.CloseIfSettled(f.ctx, "orig", first.ContextID)
		if err != nil || !slices.Equal(open, wantOpen) || c.Closed != wantClosed || c.ID != first.ContextID {
			t.Fatalf("CloseIfSettled = %v closed=%v %v, want %v closed=%v", open, c.Closed, err, wantOpen, wantClosed)
		}
	}
	if _, already, err := f.s.Accept(f.ctx, "orig", first.ID); err != nil || !already {
		t.Fatal(already, err)
	}
	// An ended task with a report not accepted keeps the context.
	check([]string{second.ID}, false)
	if _, already, err := f.s.Accept(f.ctx, "orig", second.ID); err != nil || already {
		t.Fatal(already, err)
	}
	if _, already, err := f.s.Accept(f.ctx, "orig", second.ID); err != nil || !already {
		t.Fatal("a repeat accept must say already", already, err)
	}
	// A task not ended keeps it too.
	waiting := f.delegate("c", "brief c", same)
	check([]string{waiting.ID}, false)
	if got := f.get(waiting.ID); got.State != Submitted {
		t.Fatal("a kept context changed its task", got.State)
	}
	// A task canceled before it reported has no report to accept.
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: waiting.ID, Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.CloseIfSettled(f.ctx, "other", first.ContextID); !errors.Is(err, ErrNotFound) {
		t.Fatal("another originator's context", err)
	}
	check(nil, true)
	check(nil, true) // a repeat is harmless
}

func TestCloseIfSettledKeepsAPeerContext(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	c, open, err := p.s.CloseIfSettled(p.ctx, "claude:lead", tk.ContextID)
	if err != nil || c.Closed || !slices.Equal(open, []string{tk.ID}) {
		t.Fatal(open, c.Closed, err)
	}
	if got := p.get(tk.ID); got.State == Canceled {
		t.Fatal("a kept peer context canceled its task", got)
	}
}
