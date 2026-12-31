package task

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func (f *fixture) message(taskID, key, text, mode string) Message {
	f.t.Helper()
	m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: taskID, Key: key, Text: text, WhenBusy: mode})
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

func (f *fixture) messageByID(id string) Message {
	f.t.Helper()
	m, err := f.s.MessageByID(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// A steer binds to the task's own running attempt and waits for its host's
// answer: no next turn carries it meanwhile, and only an answer for that
// attempt settles it. Steered: sent with that attempt. Queued: the next turn
// takes it. A repeated answer changes nothing.
func TestSteerBindsToTheRunningAttempt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	f.steering(ses)
	before := f.message(tk.ID, "early", "before any turn", "")
	if before.Delivery != DeliveryQueue || before.DeliveryNote != firstTurnNote {
		t.Fatalf("before the turn = %+v", before)
	}
	a := f.start(ses)
	if a.Text != "brief: work + message: before any turn" {
		t.Fatalf("first turn = %+v", a)
	}
	m := f.message(tk.ID, "s1", "steer one", "")
	if m.Delivery != DeliverySteer || m.Steer != SteerPending || m.SteerAttempt != a.ID || m.State != "queued" {
		t.Fatalf("steer = %+v", m)
	}
	c, err := f.s.Controls(f.ctx, ses)
	if err != nil || len(c.Steers) != 1 || c.Steers[0].Message.ID != m.ID || c.Steers[0].Attempt != a.ID {
		t.Fatalf("controls = %+v %v", c.Steers, err)
	}
	follow := f.message(tk.ID, "f1", "follow up", FollowUp)
	// The turn ends before the host answered: the next turn takes the
	// followUp, never the steer in flight.
	f.idle(ses, a)
	b := f.start(ses)
	if b == nil || b.Text != "message: follow up" || f.messageByID(m.ID).State != "queued" {
		t.Fatalf("next turn = %+v", b)
	}
	// An answer for another attempt (stale) changes nothing.
	f.observe(ses, Observation{Kind: ObsSteer, AttemptID: b.ID, Steer: &ObservedSteer{MessageID: m.ID, Outcome: SteerSteered}})
	if got := f.messageByID(m.ID); got.Steer != SteerPending {
		t.Fatalf("a stale answer settled the steer: %+v", got)
	}
	f.observe(ses, Observation{Kind: ObsSteer, AttemptID: a.ID, Steer: &ObservedSteer{MessageID: m.ID, Outcome: SteerQueued, Reason: "the turn ended first"}})
	got := f.messageByID(m.ID)
	if got.Steer != SteerQueued || got.Delivery != DeliveryQueue || got.State != "queued" || !strings.Contains(got.DeliveryNote, "the turn ended first") {
		t.Fatalf("fell back = %+v", got)
	}
	// A steer into the running turn b is sent with b, once.
	s2 := f.message(tk.ID, "s2", "steer two", Steer)
	f.observe(ses, Observation{Kind: ObsSteer, AttemptID: b.ID, Steer: &ObservedSteer{MessageID: s2.ID, Outcome: SteerSteered}})
	f.observe(ses, Observation{Kind: ObsSteer, AttemptID: b.ID, Steer: &ObservedSteer{MessageID: s2.ID, Outcome: SteerQueued}})
	if got := f.messageByID(s2.ID); got.State != "sent" || got.AttemptID != b.ID || got.Steer != SteerSteered {
		t.Fatalf("steered = %+v", got)
	}
	f.idle(ses, b)
	next := f.start(ses)
	if next == nil || next.Text != "message: steer one" || f.messageByID(m.ID).AttemptID != next.ID {
		t.Fatalf("the fallen back steer = %+v", next)
	}
	f.events(tk.ID, "message.steer.steered", s2.ID)
	if follow.Delivery != DeliveryQueue {
		t.Fatal(follow)
	}
}

// An interrupt or cancel asked of the running turn, a turn that is not
// the task's own, or an adapter known not to steer: the message is queued,
// saying why. An unknown outcome is sent with the attempt and never again.
func TestSteerFallsBackToQueue(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	f.steering(ses)
	a := f.start(ses)
	f.message(tk.ID, "i", "stop", Interrupt)
	if m := f.message(tk.ID, "s", "steer", ""); m.Delivery != DeliveryQueue || m.DeliveryNote != noTurnNote {
		t.Fatalf("steer after an interrupt = %+v", m)
	}
	other := f.delegate("k2", "other", func(d *Delegate) { d.ContextID, d.Profile, d.Cwd = tk.ContextID, "", "" })
	if m := f.message(other.ID, "o", "to the other task", ""); m.Delivery != DeliveryQueue || m.DeliveryNote != firstTurnNote {
		t.Fatalf("steer to another task's turn = %+v", m)
	}

	g := newFixture(t)
	tk = g.delegate("k1", "work")
	ses = g.session(tk) // its adapter does not steer
	g.start(ses)
	if m := g.message(tk.ID, "s", "steer", Steer); m.Delivery != DeliveryQueue || m.DeliveryNote != unsupportedNote {
		t.Fatalf("unsupported = %+v", m)
	}
	// A running attempt whose capabilities were never imported (a ledger from
	// before the initialize answer was journaled) queues, saying they are not
	// known.
	u := newFixture(t)
	tk = u.delegate("k1", "work")
	c, err := u.s.Context(u.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.s.SetIncarnation(u.ctx, c.SessionID, "inc_fixture"); err != nil {
		t.Fatal(err)
	}
	u.start(c.SessionID)
	if m := u.message(tk.ID, "s", "steer", Steer); m.Delivery != DeliveryQueue || m.DeliveryNote != unknownCapsNote {
		t.Fatalf("unknown capabilities = %+v", m)
	}
	h := newFixture(t)
	tk = h.delegate("k1", "work")
	ses = h.session(tk)
	h.steering(ses)
	a = h.start(ses)
	m := h.message(tk.ID, "s", "maybe", "")
	h.observe(ses, Observation{Kind: ObsSteer, AttemptID: a.ID, Steer: &ObservedSteer{MessageID: m.ID, Outcome: SteerUnknown, Reason: "the host restarted"}})
	if got := h.messageByID(m.ID); got.State != "sent" || got.AttemptID != a.ID || !strings.Contains(got.DeliveryNote, "not sent again") {
		t.Fatalf("unknown = %+v", got)
	}
}

func TestTaskEndWithASteerInFlight(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	f.steering(ses)
	a := f.start(ses)
	m := f.message(tk.ID, "s", "steer", "")
	f.report(ses, a, "succeeded", false)
	f.state(tk.ID, Completed)
	if got := f.messageByID(m.ID); got.State != "queued" || got.Steer != SteerPending {
		t.Fatalf("the end dropped a steer in flight: %+v", got)
	}
	if strings.Contains(kinds(f.notices()), NoticeDropped) {
		t.Fatal("dropped before the host answered")
	}
	f.observe(ses, Observation{Kind: ObsSteer, AttemptID: a.ID, Steer: &ObservedSteer{MessageID: m.ID, Outcome: SteerQueued, Reason: "the turn ended first"}})
	if got := f.messageByID(m.ID); got.State != "dropped" || !strings.Contains(kinds(f.notices()), NoticeDropped) {
		t.Fatalf("after the answer = %+v, notices %s", got, kinds(f.notices()))
	}
}

// Steering per profile and per provider is what the adapter of their last
// session advertised: unknown before any session reported capabilities.
func TestSteeringFromTheLastSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	check := func(profile, provider, want string) {
		t.Helper()
		if got, err := f.s.Steering(f.ctx, profile, provider); err != nil || got != want {
			t.Fatalf("steering(%q, %q) = %s %v, want %s", profile, provider, got, err, want)
		}
	}
	check("fake", "", SteeringUnknown)
	check("", "claude", SteeringUnknown)
	tk := f.delegate("k1", "work", func(d *Delegate) { d.Provider = "claude" })
	ses := f.session(tk)
	check("fake", "", SteeringUnsupported)
	check("", "claude", SteeringUnsupported)
	f.steering(ses)
	check("fake", "", SteeringSupported)
	check("", "claude", SteeringSupported)
	check("", "codex", SteeringUnknown)
}

func TestPeerSteerChecksTheObservedAttempt(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	p.show("turn-1", p.assigned()...)
	cur := p.state(tk.ID, Working)
	msg := func(key string, peer *PeerDelivery) Message {
		t.Helper()
		m, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: tk.ID, Key: key, Text: "x " + key, Peer: peer})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	stale := msg("stale", &PeerDelivery{Mode: DeliverySteer, TurnID: "turn-1", AttemptID: "att_other"})
	if stale.Delivery != DeliveryQueue || !strings.Contains(stale.DeliveryNote, "current attempt changed") || stale.AttemptID == cur.AttemptID {
		t.Fatalf("stale observation = %+v", stale)
	}
	now := p.state(tk.ID, Working)
	p.show("turn-2", p.assigned()...)
	other := msg("other", &PeerDelivery{Mode: DeliverySteer, TurnID: "turn-9", AttemptID: now.AttemptID})
	if other.Delivery != DeliveryQueue || !strings.Contains(other.DeliveryNote, "has not received attempt "+now.AttemptID) {
		t.Fatalf("another turn = %+v", other)
	}
}

func TestQueuedNoteFollowsThePendingTurn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	f.steering(ses)
	if _, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil { // pending, not acknowledged
		t.Fatal(err)
	}
	modes := []string{"", Steer, Interrupt, FollowUp}
	for i, mode := range modes {
		want := waitingTurnNote
		if mode == "" || mode == Steer {
			want = waitingSteerNote // steered into that turn
		}
		if m := f.message(tk.ID, fmt.Sprint("p", i), "while pending "+mode, mode); m.Delivery != DeliveryQueue || m.DeliveryNote != want {
			t.Fatalf("%q with a pending turn = %+v", mode, m)
		}
	}
	// The pending turn goes first; the steers go into it once it runs, the
	// others start the one after it.
	a := f.start(ses)
	if a == nil || a.Text != "brief: work" {
		t.Fatalf("first turn = %+v", a)
	}
	f.idle(ses, a)
	b := f.start(ses)
	if b == nil || b.Text != "message: while pending interrupt | while pending followUp" {
		t.Fatalf("second turn = %+v", b)
	}
	f.idle(ses, b)
	for i, mode := range modes {
		if m := f.message(tk.ID, fmt.Sprint("n", i), "none pending "+mode, mode); m.Delivery != DeliveryQueue || m.DeliveryNote != noTurnNote {
			t.Fatalf("%q with no turn = %+v", mode, m)
		}
	}
	if c := f.start(ses); c == nil || !strings.HasPrefix(c.Text, "message: none pending") {
		t.Fatalf("next turn = %+v", c)
	}
}

// Here a reviewer that waits for its workspace.
func TestMessagesBeforeTheFirstTurnGoWithTheBrief(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	lead := func(d *Delegate) { d.Originator = "claude:lead" }
	worker := f.delegate("w", "work", withWorktree, lead)
	if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	ws := f.session(worker)
	a := f.start(ws)
	review := f.delegate("r", "review", lead, func(d *Delegate) { joining(worker.Workspace)(d); d.Start = StartWorkspaceIdle })
	rs := f.session(review)
	f.steering(rs)
	f.observe(ws, Observation{Kind: ObsSend, AttemptID: a.ID, Send: &ObservedSend{SendID: "s1", To: f.executor(review.ContextID), Text: "from the worker"}})
	m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: review.ID, Key: "m", Text: "from the originator", WhenBusy: FollowUp})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := f.s.Messages(f.ctx, review.ID)
	if len(ms) != 2 || ms[0].Sender == "" || ms[0].DeliveryNote != firstTurnNote || ms[1].ID != m.ID || m.DeliveryNote != firstTurnNote {
		t.Fatalf("messages = %+v", ms)
	}
	if f.start(rs) != nil {
		t.Fatal("the reviewer started while the worker runs")
	}
	f.report(ws, a, "succeeded", false)
	f.observe(ws, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	b := f.start(rs)
	if b == nil || b.Text != "brief: review + message: from the worker | from the originator" || b.MessageID != "" {
		t.Fatalf("first turn = %+v", b)
	}
	f.report(rs, b, "succeeded", false)
	f.state(review.ID, Completed)
	ms, _ = f.s.Messages(f.ctx, review.ID)
	for _, x := range ms {
		if x.State != "sent" || x.AttemptID != b.ID {
			t.Fatalf("messages = %+v", ms)
		}
	}
	n, _ := f.s.Notices(f.ctx, "claude:lead", nil)
	for _, x := range n {
		if x.Kind == NoticeDropped || x.Kind == NoticeSibling {
			t.Fatalf("notice = %+v", x)
		}
	}
	events, err := f.s.Events(f.ctx, review.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == "attempt.created" && e.Detail != "brief, messages "+ms[0].ID+", "+ms[1].ID {
			t.Fatalf("event = %+v", e)
		}
	}
}

func TestSteerWhileTheFirstTurnWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	f.steering(ses)
	pending, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || pending == nil {
		t.Fatal(pending, err)
	}
	m := f.message(tk.ID, "s", "one more item", Steer)
	if m.Delivery != DeliveryQueue || m.Steer != "" || m.DeliveryNote != waitingSteerNote {
		t.Fatalf("while pending = %+v", m)
	}
	if c, _ := f.s.Controls(f.ctx, ses); len(c.Steers) != 0 {
		t.Fatalf("a steer went to the host before its turn ran: %+v", c.Steers)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: pending.ID, Turn: 1})
	got := f.messageByID(m.ID)
	if got.Delivery != DeliverySteer || got.Steer != SteerPending || got.SteerAttempt != pending.ID || got.State != "queued" {
		t.Fatalf("after the turn started = %+v", got)
	}
	if c, _ := f.s.Controls(f.ctx, ses); len(c.Steers) != 1 || c.Steers[0].Message.ID != m.ID {
		t.Fatalf("controls = %+v", c.Steers)
	}
	// The executor reports in that turn: the steer in flight is not dropped,
	// and the host's answer settles it.
	f.report(ses, pending, "succeeded", false)
	f.state(tk.ID, Completed)
	if strings.Contains(kinds(f.notices()), NoticeDropped) {
		t.Fatal("dropped before the host answered")
	}
	f.observe(ses, Observation{Kind: ObsSteer, AttemptID: pending.ID, Steer: &ObservedSteer{MessageID: m.ID, Outcome: SteerSteered}})
	if got := f.messageByID(m.ID); got.State != "sent" || got.AttemptID != pending.ID {
		t.Fatalf("steered = %+v", got)
	}

	// Without steering the message keeps waiting for the next turn.
	g := newFixture(t)
	tk2 := g.delegate("k2", "work")
	ses2 := g.session(tk2)
	p2, err := g.s.NextAttempt(g.ctx, ses2, compose)
	if err != nil || p2 == nil {
		t.Fatal(p2, err)
	}
	if m2 := g.message(tk2.ID, "s", "later", Steer); m2.DeliveryNote != waitingTurnNote {
		t.Fatalf("unsupported, while pending = %+v", m2)
	}
	// Capabilities that turn out unsupported once the turn runs: queued.
	h := newFixture(t)
	tk3 := h.delegate("k3", "work")
	c3, _ := h.s.Context(h.ctx, tk3.ContextID)
	if _, err := h.s.SetIncarnation(h.ctx, c3.SessionID, "inc_fixture"); err != nil {
		t.Fatal(err)
	}
	p3, err := h.s.NextAttempt(h.ctx, c3.SessionID, compose)
	if err != nil || p3 == nil {
		t.Fatal(p3, err)
	}
	m3 := h.message(tk3.ID, "s", "later", Steer)
	if m3.DeliveryNote != waitingSteerNote {
		t.Fatalf("unknown capabilities, while pending = %+v", m3)
	}
	h.observe(c3.SessionID, Observation{Kind: ObsCapabilities, Capabilities: []byte(`{"protocolVersion":1}`)},
		Observation{Kind: ObsPrompt, AttemptID: p3.ID, Turn: 1})
	if got := h.messageByID(m3.ID); got.Steer != "" || got.SteerAttempt != "" || got.DeliveryNote != unsupportedNote || got.State != "queued" {
		t.Fatalf("unsupported once running = %+v", got)
	}
	h.idle(c3.SessionID, p3)
	if next := h.start(c3.SessionID); next == nil || next.Text != "message: later" {
		t.Fatalf("next turn = %+v", next)
	}
}

// A refusal from Cuejack steered into the sender's turn whose steer settles
// unknown is never sent again, so the originator gets one
// sibling notice that its delivery is unconfirmed: settled while the task
// runs, or after it ended. One that comes back queued after the end is
// dropped and told like any unread refusal.
func TestUnconfirmedRefusalTellsTheOriginator(t *testing.T) {
	t.Parallel()
	for _, after := range []bool{false, true} {
		f := newFixture(t)
		f.peer("lead")
		tk := f.delegate("a", "work", func(d *Delegate) { d.Originator = "claude:lead" })
		f.executor(tk.ContextID)
		ses := f.session(tk)
		f.steering(ses)
		a := f.start(ses)
		f.observe(ses, Observation{Kind: ObsSend, AttemptID: a.ID, At: Stamp(time.Now()), Send: &ObservedSend{SendID: "s", To: "nobody-000000", Text: "x"}})
		ms := must2(f.s.Messages(f.ctx, tk.ID))
		if len(ms) != 1 || !ms[0].FromCuejack || ms[0].Steer != SteerPending {
			t.Fatal(ms)
		}
		if after {
			f.report(ses, a, "succeeded", false)
			f.state(tk.ID, Completed)
		}
		unknown := Observation{Kind: ObsSteer, AttemptID: a.ID, Steer: &ObservedSteer{MessageID: ms[0].ID, Outcome: SteerUnknown, Reason: "no answer"}}
		f.observe(ses, unknown)
		f.observe(ses, unknown)
		if !after {
			f.report(ses, a, "succeeded", false)
		}
		var told []string
		for _, n := range must2(f.s.Notices(f.ctx, "claude:lead", nil)) {
			if n.Kind == NoticeSibling {
				told = append(told, n.Detail)
			}
		}
		if len(told) != 1 || !strings.HasPrefix(told[0], "Cuejack does not know whether the executor of task "+tk.ID+" got a refusal (no answer); delivery is unconfirmed") ||
			!strings.HasSuffix(told[0], ms[0].Text) {
			t.Fatalf("after end %v: notices = %q", after, told)
		}
		if got := f.messageByID(ms[0].ID); got.State != "sent" || got.Steer != SteerUnknown {
			t.Fatalf("after end %v: message = %+v", after, got)
		}
	}
}
