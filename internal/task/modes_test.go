package task

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A message with whenBusy interrupt ends the task's running turn through the
// host, as a cancel of that attempt only: after stop evidence the attempt is
// interrupted, the task is not canceled and tells nothing, and the message
// is the next attempt. Nothing is re-executed.
func TestInterruptEndsTheTurnAndRunsTheMessage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "i", Text: "stop and do this", WhenBusy: Interrupt})
	if err != nil || m.State != "queued" || m.WhenBusy != Interrupt {
		t.Fatal(m, err)
	}
	c, _ := f.s.Controls(f.ctx, ses)
	if c.Cancel == nil || c.Cancel.ID != a.ID || !c.Cancel.InterruptRequested {
		t.Fatalf("controls = %+v", c)
	}
	turn := f.turnOf(a)
	f.observe(ses, Observation{Kind: ObsCancel, Turn: turn}, Observation{Kind: ObsTurnEnd, Turn: turn, StopReason: "cancelled"})
	if next, _ := f.s.NextAttempt(f.ctx, ses, compose); next != nil {
		t.Fatal("the session ran on before stop evidence")
	}
	f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: turn})
	if got, _ := attemptByID(f.ctx, f.s.db, a.ID); got.Phase != PhaseInterrupted {
		t.Fatal(got.Phase)
	}
	if got := f.state(tk.ID, Working); got.CancelRequested {
		t.Fatal(got)
	}
	if n := f.notices(); len(n) != 0 {
		t.Fatal("the originator asked for this; nothing to tell", kinds(n))
	}
	next, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || next == nil || next.MessageID != m.ID || !strings.Contains(next.Text, "stop and do this") {
		t.Fatal(next, err)
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Cancel != nil {
		t.Fatal("the new turn is not interrupted", c.Cancel)
	}
}

// An interrupt's message always runs in the next turn: that turn takes
// every queued message of the task, oldest first (an older sibling's
// followUp too), and binds each of them to its attempt. Messages over
// MaxTurnText wait for the turn after it, interrupt messages chosen first
// and the rest kept in order.
func TestInterruptMessageRunsInTheNextTurn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	sa, sb := f.session(a), f.session(b)
	att := f.start(sa)
	bt := f.start(sb)
	f.observe(sa, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "s1", To: f.executor(b.ContextID), Text: "sibling"}})
	msg := func(key, text, mode string) Message {
		m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: b.ID, Key: key, Text: text, WhenBusy: mode})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	msg("f1", "first", "")
	stop := msg("i", "stop and do this", Interrupt)
	msg("f2", "later", "")
	turn := f.turnOf(bt)
	f.observe(sb, Observation{Kind: ObsCancel, Turn: turn}, Observation{Kind: ObsTurnEnd, Turn: turn, StopReason: "cancelled"},
		Observation{Kind: ObsStopEvidence, Turn: turn})
	var frame Framing
	next, err := f.s.NextAttempt(f.ctx, sb, func(fr Framing) string { frame = fr; return compose(fr) })
	if err != nil || next == nil || next.Text != "message: sibling | first | stop and do this | later" || len(frame.Messages) != 4 ||
		frame.Messages[0].Sender == "" || next.MessageID != frame.Messages[0].ID {
		t.Fatal(next, err)
	}
	ms, _ := f.s.Messages(f.ctx, b.ID)
	for _, m := range ms {
		if m.State != "sent" || m.AttemptID != next.ID {
			t.Fatalf("message = %+v", m)
		}
	}
	f.events(b.ID, "attempt.created", "brief", "messages "+ms[0].ID+", "+ms[1].ID+", "+stop.ID+", "+ms[3].ID)

	// Over the bound: the interrupt first, then the oldest that fit.
	big := strings.Repeat("x", 200<<10)
	f.observe(sb, Observation{Kind: ObsPrompt, AttemptID: next.ID, Turn: f.turns(sb) + 1})
	g1, _, g3 := msg("g1", big+"1", ""), msg("g2", big+"2", ""), msg("g3", big+"3", "")
	f.idle(sb, next)
	c := f.start(sb)
	if c == nil || c.MessageID != g1.ID || !strings.HasSuffix(c.Text, "2") || strings.Contains(c.Text, "3") {
		t.Fatal("the first of three over the bound", c)
	}
	msg("g4", big+"4", Interrupt)
	f.idle(sb, c)
	d := f.start(sb)
	if d == nil || d.MessageID != g3.ID || !strings.HasSuffix(d.Text, "4") {
		t.Fatal("the interrupt and the oldest", d)
	}
}

// A stale interrupt never reaches a newer turn: when the turn ended before
// the control was relayed, the message runs as a followUp, and the next
// turn is never cancelled. A task whose turn has not started takes the
// message as a followUp too.
func TestStaleInterruptNeverHitsANewerTurn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "i", Text: "redirect", WhenBusy: Interrupt}); err != nil {
		t.Fatal(err)
	}
	// The turn ends on its own before the driver relays the interrupt.
	f.idle(ses, a)
	if c, _ := f.s.Controls(f.ctx, ses); c.Cancel != nil {
		t.Fatal("an ended turn is not interrupted", c.Cancel)
	}
	next := f.start(ses)
	if next == nil || !strings.Contains(next.Text, "redirect") {
		t.Fatal(next)
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Cancel != nil {
		t.Fatal("the newer turn was interrupted", c.Cancel)
	}
	if got, _ := attemptByID(f.ctx, f.s.db, a.ID); got.Phase != PhaseEnded {
		t.Fatal(got.Phase)
	}
	// A task that has not started: the message waits as a followUp.
	waiting := f.delegate("k2", "later")
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: waiting.ID, Key: "w", Text: "x", WhenBusy: Interrupt}); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Cancel != nil {
		t.Fatal(c.Cancel)
	}
}

func (f *fixture) executor(contextID string) string {
	f.t.Helper()
	var h string
	if err := f.s.db.QueryRow(`SELECT handle FROM agents WHERE kind='executor' AND native_key=?`, contextID).Scan(&h); err != nil {
		f.t.Fatal(err)
	}
	return h
}

// An executor's send binds at import, its linearization point: to a sibling
// executor of the same originator it is a followUp to the task that sibling
// governs, naming its sender; to the originator's handle it is a peer
// message. Anything else, or a sibling with no task that has not ended, is
// refused with a sibling notice to the sending task's originator, and the
// journal page still applies. The framing names the siblings.
func TestSiblingSendBindsAtImport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	lead := f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	other := f.delegate("c", "not a sibling")
	ha, hb, hc := f.executor(a.ContextID), f.executor(b.ContextID), f.executor(other.ContextID)
	ses := f.session(a)
	var frame Framing
	att, err := f.s.NextAttempt(f.ctx, ses, func(fr Framing) string { frame = fr; return compose(fr) })
	if err != nil || att == nil {
		t.Fatal(att, err)
	}
	if len(frame.Siblings) != 1 || frame.Siblings[0].Handle != hb || frame.Siblings[0].State != Submitted || frame.Siblings[0].Title != "" ||
		frame.MoreSiblings != 0 || frame.Originator != lead {
		t.Fatalf("framing = %+v", frame)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: att.ID, Turn: 1})
	send := func(id, to, text string) {
		f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: id, To: to, Text: text}})
	}
	send("s1", hb, "line one\nline two")
	got, _ := f.s.Messages(f.ctx, b.ID)
	if len(got) != 1 || got[0].Sender != ha || got[0].Text != "line one\nline two" || got[0].WhenBusy != Steer ||
		got[0].Delivery != DeliveryQueue || got[0].State != "queued" {
		t.Fatalf("sibling message = %+v", got)
	}
	// An ask takes the steer path; a send while the task runs is a queue
	// message instead (TestExecutorAskAndTell).
	f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "s2", Text: "to the originator", Ask: true}})
	n, _ := f.s.Notices(f.ctx, "claude:lead", nil)
	if len(n) != 1 || n[0].Kind != NoticeMessage || n[0].Message.From != ha || n[0].Message.Body != "to the originator" ||
		n[0].Message.FromTask != a.ID || n[0].Message.FromContext != a.ContextID {
		t.Fatal(kinds(n), n)
	}
	// It is a steer nobody observed yet.
	if m := n[0].Message; m.Delivery != DeliverySteer || m.Mode != DeliveryQueue || m.Control != ControlResolving {
		t.Fatalf("unresolved send = %+v", m)
	}
	if q, _ := f.s.ReadNotices(f.ctx, "claude:lead", nil, ReadOptions{QueueOnly: true}); len(q) != 0 {
		t.Fatalf("a queue read took an unresolved steer: %v", q)
	}
	if list, err := f.s.UnresolvedSends(f.ctx); err != nil || len(list) != 1 || list[0].ID != n[0].Message.ID {
		t.Fatal(list, err)
	}
	if ok, err := f.s.ResolveSend(f.ctx, n[0].Message.ID, DeliveryQueue, "", "no turn runs"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := f.s.ResolveSend(f.ctx, n[0].Message.ID, DeliverySteer, "turn-1", ""); ok || err != nil {
		t.Fatal("resolved twice", ok, err)
	}
	if q, _ := f.s.ReadNotices(f.ctx, "claude:lead", nil, ReadOptions{QueueOnly: true}); len(q) != 1 || q[0].Message.DeliveryNote != "no turn runs" {
		t.Fatalf("the resolved send = %v", q)
	}
	// Refusals: not a sibling, an unknown handle, a sibling whose task ended.
	send("s3", hc, "x")
	send("s4", "nobody-000000", "x")
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: b.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	send("s5", hb, "too late")
	// Each refusal is a message from Cuejack to the sending task, naming
	// the target, the reason and the text's start; the originator gets no
	// notice for it.
	mine2, _ := f.s.Messages(f.ctx, a.ID)
	if len(mine2) != 3 {
		t.Fatalf("refusals = %+v", mine2)
	}
	for i, want := range []string{"to " + hc + ": the agent is not a sibling executor", "to nobody-000000: no agent has this handle",
		"to " + hb + ": the sibling has no task that has not ended"} {
		m := mine2[i]
		if !m.FromCuejack || m.Sender != "" || m.State != "queued" || m.WhenBusy != Steer ||
			!strings.HasPrefix(m.Text, "Cuejack did not deliver your message "+want) {
			t.Fatalf("refusal %d = %+v", i, m)
		}
	}
	if !strings.HasSuffix(mine2[2].Text, "Its text begins: too late") {
		t.Fatal(mine2[2].Text)
	}
	n, _ = f.s.Notices(f.ctx, "claude:lead", nil)
	var why []string
	for _, x := range n {
		if x.Kind == NoticeSibling {
			if x.TaskID != a.ID || !strings.Contains(x.Detail, "Executor "+ha) {
				t.Fatal(x)
			}
			why = append(why, x.Detail)
		}
	}
	// The cancel of b dropped s1's message, and its sender is told.
	if len(why) != 1 || !strings.Contains(why[0], "ended (canceled)") {
		t.Fatalf("refusals = %q", why)
	}
	// The same journal page applied once: a repeat of a send id adds nothing.
	send("s1", hb, "line one\nline two")
	send("s3", hc, "x")
	if got, _ := f.s.Messages(f.ctx, b.ID); len(got) != 1 {
		t.Fatal(got)
	}
	if again, _ := f.s.Notices(f.ctx, "claude:lead", nil); len(again) != len(n) {
		t.Fatal(kinds(again))
	}
	if got, _ := f.s.Messages(f.ctx, a.ID); len(got) != 3 {
		t.Fatal(got)
	}
	// The sending task ends before its executor read the refusals: each
	// reaches the originator as a sibling notice instead.
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: 1, StopReason: "end_turn"})
	f.observe(ses, Observation{Kind: ObsIdle, AttemptID: att.ID, Turn: 1})
	if c, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: a.ID, Reason: "done"}); err != nil || c.State != Canceled {
		t.Fatal(c, err)
	}
	n, _ = f.s.Notices(f.ctx, "claude:lead", nil)
	why = nil
	for _, x := range n {
		if x.Kind == NoticeSibling && strings.Contains(x.Detail, "did not read a refusal") {
			if x.TaskID != a.ID || !strings.HasPrefix(x.Detail, "The executor of task "+a.ID+" did not read a refusal before the task ended (canceled): Cuejack did not deliver your message to ") {
				t.Fatal(x)
			}
			why = append(why, x.Detail)
		}
	}
	if len(why) != 3 {
		t.Fatalf("dropped refusals = %q", why)
	}
}

// Sibling sends count hops on one thread per pair of handles, in either
// direction: from hop 10 the message carries its hop for the
// wrap-up note, and a long exchange goes on with no limit.
func TestSiblingLoopGuard(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	ha, hb := f.executor(a.ContextID), f.executor(b.ContextID)
	sa, sb := f.session(a), f.session(b)
	atA, atB := f.start(sa), f.start(sb)
	n := 0
	send := func(from string, att *Attempt, to string) {
		n++
		f.observe(from, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: fmt.Sprint("s", n), To: to, Text: fmt.Sprint("ping ", n)}})
	}
	const total = 60
	for range total / 2 {
		send(sa, atA, hb)
		send(sb, atB, ha)
	}
	all := append(must2(f.s.Messages(f.ctx, b.ID)), must2(f.s.Messages(f.ctx, a.ID))...)
	if len(all) != total {
		t.Fatal(len(all))
	}
	thread := all[0].Thread
	hops := map[int64]bool{}
	for _, m := range all {
		if m.Thread != thread || m.Sender == "" {
			t.Fatal("one thread for the pair", m)
		}
		hops[m.Hop] = true
	}
	if len(hops) != total || !hops[HopNote] || !hops[total] {
		t.Fatal(hops)
	}
	notices, _ := f.s.Notices(f.ctx, "claude:lead", nil)
	for _, n := range notices {
		if n.Kind == NoticeSibling {
			t.Fatal("a send was refused", n)
		}
	}
}

func must2[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A retry after a lost reply carries a new send id (the bridge mints one per
// call); at import the whole request (sending session, target, text) within
// the keyless window finds the original: nothing new is stored, no hop is
// counted, and a refused send is not told twice. Past the window, the same
// text is new.
func TestSiblingRetryStoresNothingNew(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	hb := f.executor(b.ContextID)
	sa := f.session(a)
	att := f.start(sa)
	t0 := time.Now().UTC()
	sendAt := func(at time.Time, id, to, text string) {
		f.observe(sa, Observation{Kind: ObsSend, AttemptID: att.ID, At: at.Format(time.RFC3339Nano), Send: &ObservedSend{SendID: id, To: to, Text: text}})
	}
	send := func(id, to, text string) { sendAt(t0, id, to, text) }
	send("s1", hb, "same text")
	send("s2", hb, "same text") // the model's retry after a lost reply
	got := must2(f.s.Messages(f.ctx, b.ID))
	if len(got) != 1 || got[0].Hop != 1 {
		t.Fatal(got)
	}
	var hops int64
	if err := f.s.db.QueryRow(`SELECT hops FROM threads WHERE id=?`, got[0].Thread).Scan(&hops); err != nil || hops != 1 {
		t.Fatal(hops, err)
	}
	send("s3", hb, "other text")
	if got := must2(f.s.Messages(f.ctx, b.ID)); len(got) != 2 {
		t.Fatal(got)
	}
	// A refused send and its retry: one refusal to the sending task.
	send("s4", "nobody-000000", "lost")
	send("s5", "nobody-000000", "lost")
	if got := must2(f.s.Messages(f.ctx, a.ID)); len(got) != 1 || !got[0].FromCuejack {
		t.Fatal(got)
	}
	// Sent past the window, the same text is a new message.
	sendAt(t0.Add(SiblingWindow+time.Minute), "s6", hb, "same text")
	if got := must2(f.s.Messages(f.ctx, b.ID)); len(got) != 3 || got[2].Hop != 3 {
		t.Fatal(got)
	}
}

// The window compares when the host journaled the sends, never when the
// daemon imported them: two sends 15 minutes apart, imported back to back
// in a recovery backlog, are two messages; a retry sent a minute after the
// original, imported late after the daemon was down, is stored once.
func TestSiblingWindowUsesSendTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	hb := f.executor(b.ContextID)
	sa := f.session(a)
	att := f.start(sa)
	at := func(t time.Time, id, text string) Observation {
		return Observation{Kind: ObsSend, AttemptID: att.ID, At: t.UTC().Format(time.RFC3339Nano), Send: &ObservedSend{SendID: id, To: hb, Text: text}}
	}
	old := time.Now().Add(-2 * time.Hour)
	// A backlog: both records in one page, imported at once.
	f.observe(sa, at(old, "s1", "status?"), at(old.Add(15*time.Minute), "s2", "status?"))
	if got := must2(f.s.Messages(f.ctx, b.ID)); len(got) != 2 || got[1].Hop != 2 {
		t.Fatal("15 minutes apart are two sends", got)
	}
	// A retry a minute after its original, both imported long after.
	f.observe(sa, at(old.Add(time.Hour), "s3", "retry me"))
	f.observe(sa, at(old.Add(time.Hour+time.Minute), "s4", "retry me"))
	if got := must2(f.s.Messages(f.ctx, b.ID)); len(got) != 3 {
		t.Fatal("a retry within the window is stored once", got)
	}
}

// A send record without a valid journal time takes no part in the window:
// two untimed sends of the same text are two messages, each with its hop,
// and each leaves a sibling.untimed event. No time is made up for them.
func TestUntimedSiblingSendsAreNeverMerged(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	hb := f.executor(b.ContextID)
	sa := f.session(a)
	att := f.start(sa)
	from := f.seq[sa]
	obs := []Observation{
		{Seq: from + 1, Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "s1", To: hb, Text: "same"}},
		{Seq: from + 2, Kind: ObsSend, AttemptID: att.ID, At: "not a time", Send: &ObservedSend{SendID: "s2", To: hb, Text: "same"}},
	}
	if err := f.s.Import(f.ctx, sa, from, from+2, obs); err != nil {
		t.Fatal("an untimed record never stalls the journal", err)
	}
	f.seq[sa] = from + 2
	// A timed send of the same text does not merge with them either.
	f.observe(sa, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "s3", To: hb, Text: "same"}})
	got := must2(f.s.Messages(f.ctx, b.ID))
	if len(got) != 3 || got[0].Hop != 1 || got[1].Hop != 2 || got[2].Hop != 3 {
		t.Fatal(got)
	}
	var untimed int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM events WHERE kind='sibling.untimed' AND task_id=?`, a.ID).Scan(&untimed); err != nil || untimed != 2 {
		t.Fatal(untimed, err)
	}
	var stored int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM sibling_sends WHERE sent_at IS NULL`).Scan(&stored); err != nil || stored != 2 {
		t.Fatal("no time is made up", stored, err)
	}
}

// The framing lists only siblings that govern a task that has not ended,
// with its state and brief, at most MaxSiblings, and counts the rest.
func TestSiblingListOnlyActiveWork(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	done := f.delegate("done", "finished work", mine)
	f.executor(done.ContextID)
	if c, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: done.ID, Reason: "done"}); err != nil || c.State != Canceled {
		t.Fatal(c.State, err)
	}
	var handles []string
	for i := 0; i < MaxSiblings+2; i++ {
		b := f.delegate(fmt.Sprintf("b%d", i), fmt.Sprintf("work b%d\nmore", i), mine, func(d *Delegate) { d.Title = fmt.Sprintf("B %d", i) })
		handles = append(handles, f.executor(b.ContextID))
	}
	f.executor(a.ContextID)
	var frame Framing
	if att, err := f.s.NextAttempt(f.ctx, f.session(a), func(fr Framing) string { frame = fr; return compose(fr) }); err != nil || att == nil {
		t.Fatal(att, err)
	}
	if len(frame.Siblings) != MaxSiblings || frame.MoreSiblings != 2 || frame.Siblings[0].Handle != handles[0] ||
		frame.Siblings[0].Title != "B 0" || frame.Siblings[0].State != Submitted {
		t.Fatalf("framing = %+v more %d", frame.Siblings, frame.MoreSiblings)
	}
}

// The import refuses a send whose attempt no longer may send: its task
// ended or has a cancel request, or the attempt is not the task's current
// one (a cancel of an idle task reaches the ledger only). The
// refusal is a sibling notice and an event; the page still applies.
func TestSiblingSendFromIneligibleAttemptIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	lead := f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	hb := f.executor(b.ContextID)
	f.executor(a.ContextID)
	ses := f.session(a)
	att, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || att == nil {
		t.Fatal(att, err)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: att.ID, Turn: 1})
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: 1, StopReason: "end_turn"})
	f.observe(ses, Observation{Kind: ObsIdle, AttemptID: att.ID, Turn: 1})
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: a.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	for i, to := range []string{hb, lead} {
		f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: fmt.Sprintf("s%d", i), To: to, Text: "woke up"}})
	}
	if got, _ := f.s.Messages(f.ctx, b.ID); len(got) != 0 {
		t.Fatalf("sibling message = %+v", got)
	}
	n, _ := f.s.Notices(f.ctx, "claude:lead", nil)
	var why []string
	for _, x := range n {
		switch x.Kind {
		case NoticeMessage:
			t.Fatalf("delivered to the originator: %+v", x)
		case NoticeSibling:
			why = append(why, x.Detail)
		}
	}
	if len(why) != 2 || !strings.Contains(why[0], "the sending task is canceled") || !strings.Contains(why[1], "the sending task is canceled") {
		t.Fatalf("refusals = %q", why)
	}
	events, err := f.s.Events(f.ctx, a.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, e := range events {
		if e.Kind == "sibling.refused" {
			refused++
		}
	}
	if refused != 2 {
		t.Fatalf("refused events = %d", refused)
	}
	if why := senderIneligible(Working, "att_new", false, att.ID); !strings.Contains(why, "no longer governs its task") {
		t.Fatal(why)
	}
	if why := senderIneligible(Working, att.ID, true, att.ID); why != "the sending task has a cancel request" {
		t.Fatal(why)
	}
	if why := senderIneligible(InputRequired, att.ID, false, att.ID); why != "" {
		t.Fatal(why)
	}
}

// first/src and second/src stay apart. Without the workspace, a kill by
// pattern was reported to the wrong agent.
func TestSiblingNamesItsWorkspace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	tree := func(name, title string) func(*Delegate) {
		return func(in *Delegate) {
			in.Worktree = &WorkspacePlan{Title: title, Root: "/state/worktrees", Dir: "work", Name: name, Repo: "/work", Base: "main",
				BaseRef: "refs/heads/main", Commit: commit}
		}
	}
	off := false
	a := f.delegate("a", "work a", mine, tree("reader", "Reader"))
	b := f.delegate("b", "work b", mine, tree("todo-dir", "Todo dir"))
	c := f.delegate("c", "secret brief words", mine, tree("secret-brief-words", ""))
	dir := func(name, path string) func(*Delegate) {
		return func(in *Delegate) {
			in.WorktreeOption = &off
			in.Worktree = &WorkspacePlan{Kind: DirectoryKind, Name: name, Directory: path, Repo: "/work"}
		}
	}
	d := f.delegate("d", "work d", mine, dir("alpha", "/work/first/src"))
	g := f.delegate("g", "work g", mine, dir("beta", "/work/second/src"))
	e := f.delegate("e", "work e", mine, joining(a.Workspace))
	for _, x := range []Task{b, c, d, g, e} {
		f.executor(x.ContextID)
	}
	f.executor(a.ContextID)
	var frame Framing
	if att, err := f.s.NextAttempt(f.ctx, f.session(a), func(fr Framing) string { frame = fr; return compose(fr) }); err != nil || att == nil {
		t.Fatal(att, err)
	}
	type where struct {
		ws, dir string
		same    bool
	}
	want := []where{{"todo-dir", "/state/worktrees/work/todo-dir", false}, {"", "", false},
		{"", "/work/first/src", false}, {"", "/work/second/src", false}, {"", "", true}}
	if len(frame.Siblings) != len(want) {
		t.Fatalf("siblings = %+v", frame.Siblings)
	}
	for i, s := range frame.Siblings {
		if (where{s.Workspace, s.Dir, s.SameWorkspace}) != want[i] {
			t.Fatalf("sibling %d = %+v, want %+v", i, s, want[i])
		}
	}
}

// 1,000 acknowledged messages, 1,000 refused steers to another machine (their
// control stays resolving: that machine decides) and one resolving message,
// analyzed; the plan is the production query's.
func TestUnresolvedSendsReadOnlyTheResolvingIndex(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.write(`INSERT INTO threads(id,created_at,updated_at) VALUES('thr_plan','T','T');
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<1000)
INSERT INTO peer_messages(id,request_key,sender,to_text,recipient,thread_id,body,delivery,hop,state,created_at,updated_at,mode,control)
SELECT 'msg_acked_'||x,'a'||x,'a','b','b','thr_plan','body','steer',1,'acked','T','T','queue','' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<1000)
INSERT INTO peer_messages(id,request_key,sender,to_text,recipient,thread_id,body,delivery,hop,state,created_at,updated_at,mode,control,remote,machine,remote_handle)
SELECT 'msg_refused_'||x,'r'||x,'a','b@m','b@m','thr_plan','body','steer',1,'refused','T','T','queue','resolving','to','m','b' FROM n;
INSERT INTO peer_messages(id,request_key,sender,to_text,recipient,thread_id,body,delivery,hop,state,created_at,updated_at,mode,control)
VALUES('msg_plan_open','open','a','b','b','thr_plan','body','steer',1,'queued','T','T','queue','resolving');
ANALYZE;`); err != nil {
		t.Fatal(err)
	}
	if list, err := f.s.UnresolvedSends(f.ctx); err != nil || len(list) != 1 || list[0].ID != "msg_plan_open" {
		t.Fatal(list, err)
	}
	q := &capturedQuery{DB: f.s.writes, query: unresolvedSends}
	plan := q.plan(t)
	if first, _, _ := strings.Cut(plan, "\n"); first != "SCAN m USING INDEX peer_messages_resolving" {
		t.Fatalf("the resolver's read does not read only the resolving index:\n%s", plan)
	}
	var entries int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM peer_messages INDEXED BY peer_messages_resolving
WHERE state='queued' AND mode='queue' AND control='resolving' AND remote IS NOT 'to'`).Scan(&entries); err != nil || entries != 1 {
		t.Fatal(entries, err)
	}
	// The index is the resolver's own filter, without the alias.
	var index string
	if err := f.s.db.QueryRow("SELECT sql FROM sqlite_master WHERE name='peer_messages_resolving'").Scan(&index); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strings.Fields(index), " "), "WHERE "+strings.ReplaceAll(unresolved, "m.", "")) {
		t.Fatalf("the index has other rows than the resolver reads:\n%s\n%s", index, unresolved)
	}
}
