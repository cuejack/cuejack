package task

import (
	"errors"
	"testing"
)

// linkFixture registers session claude:a with its own waiter and roster
// entry, and delegates one task under it.
func linkFixture(t *testing.T) (*fixture, Task, Agent) {
	t.Helper()
	f := newFixture(t)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:a", "wa", claudeAgent("a", "/work")); err != nil {
		t.Fatal(err)
	}
	tk := f.delegate("k1", "b", func(d *Delegate) { d.Originator = "claude:a" })
	agents, err := f.s.AgentsOf(f.ctx, "claude:a")
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	return f, tk, agents[0]
}

func TestLinkWaiterBindsTheRole(t *testing.T) {
	t.Parallel()
	f, tk, before := linkFixture(t)
	o, role, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb", *claudeAgent("b", "/work"))
	if err != nil || role != "claude:a" || o.ID != "claude:a" || o.Waiter != "wb" {
		t.Fatal(o, role, err)
	}
	if b, err := f.s.SessionRole(f.ctx, "claude:b"); err != nil || b.Role != "claude:a" || b.State != SessionBound {
		t.Fatal(b, err)
	}
	if a, err := f.s.SessionRole(f.ctx, "claude:a"); err != nil || a.State != SessionRetired || a.Successor != "claude:b" || a.Role != "claude:a" {
		t.Fatal(a, err)
	}
	if b, err := f.s.BoundSession(f.ctx, "claude:a"); err != nil || b != "claude:b" {
		t.Fatal(b, err)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wa"), ErrSuperseded)
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wb"), nil)
	// The role keeps its entry and handle; the binding names B.
	after, err := f.s.AgentsOf(f.ctx, "claude:a")
	if err != nil || len(after) != 1 || after[0].Handle != before.Handle || after[0].NativeKey != before.NativeKey || after[0].State != AgentActive {
		t.Fatal(after, err)
	}
	if got := f.get(tk.ID); got.Originator != "claude:a" {
		t.Fatal(got.Originator)
	}
	// No row ever names the child as an originator.
	if _, err := f.s.OriginatorByID(f.ctx, "claude:b"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// The same link again is a conflict and changes nothing.
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb2", *claudeAgent("b", "/work")); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wb"), nil)
}

func TestLinkWaiterChain(t *testing.T) {
	t.Parallel()
	f, _, before := linkFixture(t)
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb", *claudeAgent("b", "/work")); err != nil {
		t.Fatal(err)
	}
	if _, role, err := f.s.LinkWaiter(f.ctx, "claude:b", "claude:c", "wc", *claudeAgent("c", "/work")); err != nil || role != "claude:a" {
		t.Fatal(role, err)
	}
	if b, _ := f.s.SessionRole(f.ctx, "claude:b"); b.State != SessionRetired || b.Successor != "claude:c" || b.Role != "claude:a" {
		t.Fatal(b)
	}
	if c, _ := f.s.SessionRole(f.ctx, "claude:c"); c.State != SessionBound || c.Role != "claude:a" {
		t.Fatal(c)
	}
	if bound, err := f.s.BoundSession(f.ctx, "claude:a"); err != nil || bound != "claude:c" {
		t.Fatal(bound, err)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wb"), ErrSuperseded)
	if after, _ := f.s.AgentsOf(f.ctx, "claude:a"); len(after) != 1 || after[0].Handle != before.Handle {
		t.Fatal(after)
	}
	// A retired parent cannot be continued again elsewhere.
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:d", "wd", *claudeAgent("d", "/work")); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

// A link races a first registration of the same session.
func TestLinkWaiterOnlyAtFirstRegistration(t *testing.T) {
	t.Parallel()
	f, _, _ := linkFixture(t)
	if known, err := f.s.HasRecord(f.ctx, "claude:b"); err != nil || known {
		t.Fatal(known, err)
	}
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:b", "wb", claudeAgent("b", "/work")); err != nil {
		t.Fatal(err)
	}
	if known, err := f.s.HasRecord(f.ctx, "claude:b"); err != nil || !known {
		t.Fatal(known, err)
	}
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb", *claudeAgent("b", "/work")); !errors.Is(err, ErrConflict) {
		t.Fatal("a registered session was linked", err)
	}
	if b, _ := f.s.SessionRole(f.ctx, "claude:b"); b.State != "" {
		t.Fatal(b)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wa"), nil)
	// Two first registrations of one session, one linking: one wins.
	for i := 0; i < 10; i++ {
		g, _, _ := linkFixture(t)
		start := make(chan struct{})
		plain, link := make(chan error, 1), make(chan error, 1)
		go func() {
			<-start
			_, _, err := g.s.RegisterSessionWaiter(g.ctx, "claude:c", "wc1", claudeAgent("c", "/work"))
			plain <- err
		}()
		go func() {
			<-start
			_, _, err := g.s.LinkWaiter(g.ctx, "claude:a", "claude:c", "wc2", *claudeAgent("c", "/work"))
			link <- err
		}()
		close(start)
		p, l := <-plain, <-link
		b, _ := g.s.SessionRole(g.ctx, "claude:c")
		switch {
		case p == nil && errors.Is(l, ErrConflict) && b.State == "":
		case p == nil && l == nil && b.State == SessionBound:
			// The link came first; the plain registration then registered
			// the bound session under the role.
		default:
			t.Fatalf("plain %v, link %v, binding %+v", p, l, b)
		}
	}
}

func TestRegisterSessionWaiterAfterRetirement(t *testing.T) {
	t.Parallel()
	f, _, _ := linkFixture(t)
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb", *claudeAgent("b", "/work")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.RegisterSessionWaiter(f.ctx, "claude:a", "wa2", claudeAgent("a", "/work")); !errors.Is(err, ErrRetired) {
		t.Fatal(err)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wb"), nil)
	if o, role, err := f.s.RegisterSessionWaiter(f.ctx, "claude:b", "wb3", claudeAgent("b", "/work")); err != nil || role != "claude:a" || o.Waiter != "wb3" {
		t.Fatal(o, role, err)
	}
	if agents, _ := f.s.AgentsOf(f.ctx, "claude:a"); len(agents) != 1 {
		t.Fatal("a bound registration added a second entry", agents)
	}
}

// A digest in flight when its transcript continued. A duplicate showing is
// possible and accepted.
func TestLinkKeepsInFlightNoticesPending(t *testing.T) {
	t.Parallel()
	f, tk, _ := linkFixture(t)
	session := f.session(tk)
	a := f.start(session)
	f.report(session, a, "succeeded", false)
	f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	before, err := f.s.ReadNotices(f.ctx, "claude:a", nil, ReadOptions{QueueOnly: true})
	if err != nil || len(before) == 0 {
		t.Fatal(before, err)
	}
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb", *claudeAgent("b", "/work")); err != nil {
		t.Fatal(err)
	}
	after, err := f.s.ReadNotices(f.ctx, "claude:a", nil, ReadOptions{QueueOnly: true})
	if err != nil || len(after) != len(before) {
		t.Fatal(after, err)
	}
	for i := range before {
		if after[i].ID != before[i].ID {
			t.Fatal(after[i], before[i])
		}
	}
}

// A load reclaims after a not-found poll, an earlier read: a load that
// registered since keeps the session, and the refused reclaim writes nothing.
func TestReclaimSessionWaiterKeepsANewerLoad(t *testing.T) {
	t.Parallel()
	f, _, _ := linkFixture(t)
	// None registered yet: a reclaim registers.
	if o, _, err := f.s.ReclaimSessionWaiter(f.ctx, "claude:x", "wa", claudeAgent("x", "/work")); err != nil || o.Waiter != "wa" {
		t.Fatal(o, err)
	}
	// Its own waiter, not released (a changed cwd): a reclaim registers.
	if _, _, err := f.s.ReclaimSessionWaiter(f.ctx, "claude:x", "wa", claudeAgent("x", "/other")); err != nil {
		t.Fatal(err)
	}
	// B takes the session and releases it; C registers before A's reclaim.
	if _, _, err := f.s.RegisterSessionWaiter(f.ctx, "claude:x", "wb", claudeAgent("x", "/work")); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.s.ReleaseWaiter(f.ctx, "claude:x", "wb"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	c, _, err := f.s.RegisterSessionWaiter(f.ctx, "claude:x", "wc", claudeAgent("x", "/work"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.ReclaimSessionWaiter(f.ctx, "claude:x", "wa", claudeAgent("x", "/work")); !errors.Is(err, ErrSuperseded) {
		t.Fatal(err)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:x", "wc"), nil)
	if o, _ := f.s.OriginatorByID(f.ctx, "claude:x"); o.Incarnation != c.Incarnation {
		t.Fatal("a refused reclaim wrote", o.Incarnation, c.Incarnation)
	}
	// C released: A's reclaim registers.
	if ok, err := f.s.ReleaseWaiter(f.ctx, "claude:x", "wc"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if o, _, err := f.s.ReclaimSessionWaiter(f.ctx, "claude:x", "wa", claudeAgent("x", "/work")); err != nil || o.Waiter != "wa" {
		t.Fatal(o, err)
	}
}
