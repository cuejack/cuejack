package task

import (
	"testing"
)

// unsentTo is the newest notice a push or automatic route would take for
// originator (0 for none), and the pending notices its own read returns.
func (f *fixture) unsentTo(originator string) (int64, string) {
	f.t.Helper()
	seq, err := f.s.NewestUnsent(f.ctx, originator)
	if err != nil {
		f.t.Fatal(err)
	}
	n, err := f.s.Notices(f.ctx, originator, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return seq, kinds(n)
}

// runningCanceled cancels a running task as by and ends its turn with stop
// evidence.
func (f *fixture) runningCanceled(key, by string) Task {
	f.t.Helper()
	tk := f.delegate(key, "work")
	ses := f.session(tk)
	a := f.start(ses)
	if got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: by, TaskID: tk.ID, Reason: "stop"}); err != nil || got.State != Working {
		f.t.Fatalf("cancel = %+v %v", got, err)
	}
	f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: f.turnOf(a)})
	return f.state(tk.ID, Canceled)
}

// A cancel the originator asked for that completed later starts no push:
// its notice is recorded, and the originator's own read and the task read
// still return it.
func TestOwnCancelStartsNoPush(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.runningCanceled("k1", "orig")
	if seq, pending := f.unsentTo("orig"); seq != 0 || pending != "canceled " {
		t.Fatalf("unsent %d, pending %s", seq, pending)
	}
	if ids, err := f.s.PushCandidates(f.ctx, []string{"orig"}); err != nil || len(ids) != 0 {
		t.Fatalf("push candidates = %v %v", ids, err)
	}
	if got, _ := f.s.Get(f.ctx, tk.ID); got.State != Canceled {
		t.Fatalf("task = %+v", got)
	}
}

// An owner's cancel of the originator's task still pushes.
func TestOwnerCancelStillPushes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.runningCanceled("k1", "")
	if seq, pending := f.unsentTo("orig"); seq == 0 || pending != "canceled " {
		t.Fatalf("unsent %d, pending %s", seq, pending)
	}
}

// A cancel that did not go as asked still pushes: a report that landed
// first, an uncertain turn and the owner's resolution of it.
func TestFailedCancelStillPushes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	won := f.delegate("k1", "work")
	ses := f.session(won)
	a := f.start(ses)
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: won.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	f.report(ses, a, "succeeded", false)
	f.state(won.ID, Completed)
	if seq, pending := f.unsentTo("orig"); seq == 0 || pending != "result " {
		t.Fatalf("report first: unsent %d, pending %s", seq, pending)
	}
	if _, err := f.s.Notices(f.ctx, "orig", Refs([]string{f.notices()[0].ID})); err != nil {
		t.Fatal(err)
	}
	g := newFixture(t)
	lost := g.delegate("k2", "work")
	ses = g.session(lost)
	b := g.start(ses)
	if _, err := g.s.Cancel(g.ctx, CancelRequest{Originator: "orig", TaskID: lost.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	g.observe(ses, Observation{Kind: ObsRecovery, Turn: g.turnOf(b), Verdict: PhaseUncertain})
	if seq, pending := g.unsentTo("orig"); seq == 0 || pending != "uncertain " {
		t.Fatalf("uncertain: unsent %d, pending %s", seq, pending)
	}
	if _, err := g.s.Resolve(g.ctx, lost.ID, 0, "owner checked", false); err != nil {
		t.Fatal(err)
	}
	g.observe(ses, Observation{Kind: ObsResolved, Turn: g.turnOf(b)})
	g.state(lost.ID, Canceled)
	if seq, pending := g.unsentTo("orig"); seq == 0 || pending != "canceled " {
		t.Fatalf("resolved: unsent %d, pending %s", seq, pending)
	}
}

// A route that did not ask for the cancel is told: a claim after the
// request moves the task to a holder that gets the notice pushed.
func TestClaimedCancelPushesToTheNewHolder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Claim(f.ctx, "holder", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: f.turnOf(a)})
	f.state(tk.ID, Canceled)
	if seq, pending := f.unsentTo("holder"); seq == 0 || pending != "canceled " {
		t.Fatalf("unsent %d, pending %s", seq, pending)
	}
}

// A peer's decline that confirms the originator's own cancel starts no
// push; one that confirms the owner's cancel does.
func TestPeerCancelConfirmedQuietly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		by    string
		quiet bool
	}{{"claude:lead", true}, {"", false}} {
		p := newPeerFixture(t)
		d := p.delegate("d", "decline me")
		p.show("turn-1", p.assigned()...)
		if _, err := p.s.Cancel(p.ctx, CancelRequest{Originator: c.by, TaskID: d.ID, Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		if _, applied, err := p.s.PeerDecline(p.ctx, []string{p.p1}, d.ID, d.AttemptID, "stopping as asked"); err != nil || !applied {
			t.Fatal(applied, err)
		}
		p.state(d.ID, Canceled)
		seq, err := p.s.NewestUnsent(p.ctx, "claude:lead")
		if err != nil || (seq == 0) != c.quiet || kinds(p.leadNotices()) != "canceled " {
			t.Fatalf("by %q: unsent %d %v, pending %s", c.by, seq, err, kinds(p.leadNotices()))
		}
	}
}

func (f *fixture) closed(contextID string) bool {
	f.t.Helper()
	c, err := f.s.Context(f.ctx, contextID)
	if err != nil {
		f.t.Fatal(err)
	}
	return c.Closed
}

// A cancel with close that completes later closes its context in the
// transaction that ends the task, records it, and starts no push. A
// repeat with close while the task stops adds the close; an exact repeat
// after the end returns the task.
func TestOwnCancelWithCloseClosesLater(t *testing.T) {
	t.Parallel()
	for _, repeat := range []bool{false, true} {
		f := newFixture(t)
		tk := f.delegate("k1", "work")
		ses := f.session(tk)
		a := f.start(ses)
		if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop", Close: !repeat}); err != nil {
			t.Fatal(err)
		}
		if repeat {
			if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop", Close: true}); err != nil {
				t.Fatal(err)
			}
		}
		if f.closed(tk.ContextID) {
			t.Fatal("closed before the cancel completed")
		}
		f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: f.turnOf(a)})
		f.state(tk.ID, Canceled)
		if !f.closed(tk.ContextID) {
			t.Fatalf("repeat %v: the context is open", repeat)
		}
		f.events(tk.ID, eventCancelClosed, "the context "+tk.ContextID+" was closed with the cancel")
		if seq, pending := f.unsentTo("orig"); seq != 0 || pending != "canceled " {
			t.Fatalf("repeat %v: unsent %d, pending %s", repeat, seq, pending)
		}
		if got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop", Close: true}); err != nil || got.State != Canceled {
			t.Fatalf("exact repeat = %+v %v", got, err)
		}
	}
}

// A close that cannot run (another task in the context is open) is not
// what was asked: the context stays open, the task records it, and the
// canceled notice says so and pushes.
func TestCancelCloseThatCannotRunPushes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	next := f.delegate("k2", "more", func(d *Delegate) { d.ContextID = tk.ContextID })
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop", Close: true}); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: f.turnOf(a)})
	f.state(tk.ID, Canceled)
	if f.closed(tk.ContextID) {
		t.Fatal("closed with another task open")
	}
	f.events(tk.ID, eventCancelKept, "the context "+tk.ContextID+" stayed open: waits")
	seq, _ := f.unsentTo("orig")
	n := f.notices()
	if seq == 0 || len(n) != 1 || n[0].Kind != NoticeCanceled || n[0].Detail != CloseWaits.Next() {
		t.Fatalf("unsent %d, notices %+v", seq, n)
	}
	if got := f.get(next.ID); Terminal(got.State) {
		t.Fatalf("the other task = %+v", got)
	}
}

// A cancel with close that did not end the task canceled closes nothing:
// a report that landed first, an uncertain turn.
func TestFailedCancelClosesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	won := f.delegate("k1", "work")
	ses := f.session(won)
	a := f.start(ses)
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: won.ID, Reason: "stop", Close: true}); err != nil {
		t.Fatal(err)
	}
	f.report(ses, a, "succeeded", false)
	f.state(won.ID, Completed)
	if f.closed(won.ContextID) {
		t.Fatal("a report first closed the context")
	}
	g := newFixture(t)
	lost := g.delegate("k2", "work")
	ses = g.session(lost)
	b := g.start(ses)
	if _, err := g.s.Cancel(g.ctx, CancelRequest{Originator: "orig", TaskID: lost.ID, Reason: "stop", Close: true}); err != nil {
		t.Fatal(err)
	}
	g.observe(ses, Observation{Kind: ObsRecovery, Turn: g.turnOf(b), Verdict: PhaseUncertain})
	if g.closed(lost.ContextID) {
		t.Fatal("an uncertain turn closed the context")
	}
	if _, err := g.s.Resolve(g.ctx, lost.ID, 0, "owner checked", false); err != nil {
		t.Fatal(err)
	}
	g.observe(ses, Observation{Kind: ObsResolved, Turn: g.turnOf(b)})
	g.state(lost.ID, Canceled)
	if g.closed(lost.ContextID) {
		t.Fatal("the owner's resolution closed the context")
	}
}
