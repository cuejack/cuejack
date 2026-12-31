package task

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// peerFixture has a delegating session (lead) and a peer session (p1),
// both Claude sessions with live waiters.
type peerFixture struct {
	*fixture
	lead, p1 string
	seq      int64
}

func newPeerFixture(t *testing.T) *peerFixture {
	f := newFixture(t)
	return &peerFixture{fixture: f, lead: f.peer("lead"), p1: f.peer("p1")}
}

func (p *peerFixture) delegate(key, brief string) Task {
	p.t.Helper()
	tk, _, err := p.s.Delegate(p.ctx, Delegate{Originator: "claude:lead", Key: key, Brief: brief, To: "p1-name", Assignee: p.p1})
	if err != nil {
		p.t.Fatal(err)
	}
	return tk
}

// assigned reads the peer's pending assigned notices, as its waiter's poll
// hands them over.
func (p *peerFixture) assigned() []Notice {
	p.t.Helper()
	list, err := p.s.ReadNotices(p.ctx, "claude:p1", nil, ReadOptions{})
	if err != nil {
		p.t.Fatal(err)
	}
	var out []Notice
	for _, n := range list {
		if n.Kind == NoticeAssigned {
			out = append(out, n)
		}
	}
	return out
}

// show acknowledges notices as the peer's Mod does after it showed them in
// turn.
func (p *peerFixture) show(turn string, ns ...Notice) {
	p.t.Helper()
	refs := make([]NoticeRef, len(ns))
	for i, n := range ns {
		refs[i] = NoticeRef{ID: n.ID, TurnID: turn}
	}
	if err := p.s.Ack(p.ctx, "claude:p1", refs); err != nil {
		p.t.Fatal(err)
	}
}

// turn reports the peer's main-loop turn, as its Mod does.
func (p *peerFixture) turn(id string, running bool) {
	p.t.Helper()
	p.seq++
	raw, _ := json.Marshal(map[string]any{"turnId": id, "running": running})
	if _, _, err := p.s.ObserveSession(p.ctx, "claude:p1", "wtr_p1", p.seq, raw, false); err != nil {
		p.t.Fatal(err)
	}
}

func (p *peerFixture) report(tk Task, attempt, outcome string) (Task, bool) {
	p.t.Helper()
	got, dup, _, err := p.s.PeerReport(p.ctx, []string{p.p1}, tk.ID, attempt, ObservedReport{Outcome: outcome, Summary: "did " + attempt})
	if err != nil {
		p.t.Fatal(err)
	}
	return got, dup
}

func (p *peerFixture) leadNotices() []Notice {
	p.t.Helper()
	n, err := p.s.Notices(p.ctx, "claude:lead", nil)
	if err != nil {
		p.t.Fatal(err)
	}
	return n
}

// A peer task: delegated with its first attempt, delivered by the peer's
// stream as an assigned notice naming the delegator, working once the
// receipt binds it to the turn that shows it; the bound turn ending with
// no report waits as no-report, and a later report still completes it.
func TestPeerTaskLifecycle(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k1", "review the branch\nline two")
	if tk.State != Submitted || tk.Assignee != p.p1 || tk.AttemptID == "" {
		t.Fatal(tk)
	}
	if len(p.leadNotices()) != 0 {
		t.Fatal("the delegator is told nothing yet")
	}
	a := p.assigned()
	if len(a) != 1 || a[0].TaskID != tk.ID || a[0].AttemptID != tk.AttemptID || a[0].Text != "review the branch\nline two" || a[0].From != p.lead {
		t.Fatalf("%+v", a)
	}
	p.show("turn-1", a[0])
	got := p.state(tk.ID, Working)
	att, _ := attemptByID(p.ctx, p.s.db, got.AttemptID)
	if att.Delivery != PeerDelivered || att.TurnID != "turn-1" || att.Phase != PhaseRunning {
		t.Fatal(att)
	}
	p.turn("turn-1", true) // still running: nothing changes
	p.state(tk.ID, Working)
	p.turn("turn-1", false)
	p.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if n := p.leadNotices(); kinds(n) != "idle " {
		t.Fatal(kinds(n))
	}
	if done, _ := p.report(tk, tk.AttemptID, "succeeded"); done.State != Completed {
		t.Fatal(done)
	}
	if _, dup := p.report(tk, tk.AttemptID, "succeeded"); !dup {
		t.Fatal("a repeated report is the original")
	}
	if kinds(p.leadNotices()) != "result " {
		t.Fatal(kinds(p.leadNotices()))
	}
	// Only the assignee may report.
	if _, _, _, err := p.s.PeerReport(p.ctx, []string{p.lead}, tk.ID, tk.AttemptID, ObservedReport{Outcome: "failed", Summary: "x"}); err != ErrNotFound {
		t.Fatal(err)
	}
}

// Two peer tasks shown in one turn and a human turn after it do not cross:
// each report names its task and attempt, the human turn only proves the
// bound turn ended, and a report for one task never touches the other.
func TestTwoPeerTasksAndAHumanTurnDoNotCross(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	a := p.delegate("a", "task a")
	b := p.delegate("b", "task b")
	p.show("turn-1", p.assigned()...)
	p.turn("turn-1", true)
	p.report(a, a.AttemptID, "succeeded")
	if _, _, _, err := p.s.PeerReport(p.ctx, []string{p.p1}, b.ID, a.AttemptID, ObservedReport{Outcome: "failed", Summary: "x"}); err != ErrNotFound {
		t.Fatal("another task's attempt", err)
	}
	p.state(b.ID, Working)
	p.turn("turn-2", true) // the human typed: turn-1 has ended
	p.state(a.ID, Completed)
	p.state(b.ID, InputRequired+"/"+ReasonNoReport)
	p.turn("turn-2", false) // the human's turn ends: no task is bound to it
	if n := p.leadNotices(); kinds(n) != "result idle " {
		t.Fatal(kinds(n))
	}
	p.report(b, b.AttemptID, "failed")
	p.state(b.ID, Failed)
	p.state(a.ID, Completed)
}

// A late report: after no-report, a follow-up is a new attempt; a report
// for the old attempt is kept as an update and changes nothing.
func TestPeerLateReport(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	p.show("turn-1", p.assigned()...)
	p.turn("turn-1", false)
	m, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: tk.ID, Key: "m", Text: "go on"})
	if err != nil || m.State != "sent" {
		t.Fatal(m, err)
	}
	cur := p.state(tk.ID, Working)
	if cur.AttemptID == tk.AttemptID {
		t.Fatal("a new attempt")
	}
	next := p.assigned()
	if len(next) != 1 || next[0].AttemptID != cur.AttemptID || next[0].Text != "go on" {
		t.Fatal(next)
	}
	if late, _ := p.report(tk, tk.AttemptID, "succeeded"); late.State != Working {
		t.Fatal(late)
	}
	if !strings.Contains(kinds(p.leadNotices()), NoticeUpdate) {
		t.Fatal(kinds(p.leadNotices()))
	}
	// A message is refused once the task ended, and interrupt is not a peer
	// mode (steer is taken as followUp, with a note).
	if _, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: tk.ID, Key: "s", Text: "x", WhenBusy: Interrupt}); err != ErrPeerMode {
		t.Fatal(err)
	}
}

// Cancel is a request once the peer was handed the task: the peer is told,
// a report that lands first wins, and a decline confirms the cancel. Before
// anyone was handed it, cancel withdraws it at once.
func TestPeerCancelAndDecline(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	// Never handed: canceled at once, its notice withdrawn.
	early := p.delegate("e", "early")
	if got, err := p.s.Cancel(p.ctx, CancelRequest{Originator: "claude:lead", TaskID: early.ID, Reason: "not needed"}); err != nil || got.State != Canceled || got.CancelBasis != BasisConfirmed {
		t.Fatal(got, err)
	}
	if len(p.assigned()) != 0 {
		t.Fatal("withdrawn")
	}
	// Report racing cancel: the report wins.
	race := p.delegate("r", "race")
	p.show("turn-1", p.assigned()...)
	if got, err := p.s.Cancel(p.ctx, CancelRequest{Originator: "claude:lead", TaskID: race.ID, Reason: "stop please"}); err != nil || got.State != Working || !got.CancelRequested {
		t.Fatal(got, err)
	}
	all, _ := p.s.Notices(p.ctx, "claude:p1", nil)
	if len(all) != 1 || all[0].Kind != NoticeCancelling || !strings.Contains(all[0].Detail, "(reason: stop please)") || all[0].From != p.lead {
		t.Fatalf("%+v", all)
	}
	p.report(race, race.AttemptID, "succeeded")
	p.state(race.ID, Completed)
	// A decline under cancelRequested confirms the cancel.
	d := p.delegate("d", "decline me")
	p.show("turn-2", p.assigned()...)
	p.s.Cancel(p.ctx, CancelRequest{Originator: "claude:lead", TaskID: d.ID, Reason: "stop"})
	got, applied, err := p.s.PeerDecline(p.ctx, []string{p.p1}, d.ID, d.AttemptID, "stopping as asked")
	if err != nil || !applied || got.State != Canceled || got.CancelBasis != BasisConfirmed {
		t.Fatal(got, applied, err)
	}
	// A decline without a cancel request rejects; a repeat is recorded only.
	x := p.delegate("x", "not mine")
	p.show("turn-3", p.assigned()...)
	got, applied, err = p.s.PeerDecline(p.ctx, []string{p.p1}, x.ID, x.AttemptID, "outside my scope")
	if err != nil || !applied || got.State != Rejected {
		t.Fatal(got, applied, err)
	}
	if _, applied, _ := p.s.PeerDecline(p.ctx, []string{p.p1}, x.ID, x.AttemptID, "again"); applied {
		t.Fatal("a decline after the end changes nothing")
	}
	var declined *Notice
	for _, n := range p.leadNotices() {
		if n.Kind == NoticeDeclined {
			declined = &n
		}
	}
	if declined == nil || declined.Detail != "outside my scope" || declined.TaskID != x.ID {
		t.Fatal(kinds(p.leadNotices()))
	}
}

// An administrative close cancels with basis closed-without-stop-evidence,
// never saying the work stopped; a peer that was handed the task is told.
func TestPeerClose(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	p.show("turn-1", p.assigned()...)
	if _, err := p.s.CloseContext(p.ctx, "claude:lead", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	got := p.state(tk.ID, Canceled)
	if got.CancelBasis != BasisClosed {
		t.Fatal(got)
	}
	all, _ := p.s.Notices(p.ctx, "claude:p1", nil)
	if len(all) != 1 || all[0].Kind != NoticeCancelling || !strings.Contains(all[0].Detail, "closed") {
		t.Fatal(all)
	}
	// A late report after the close is recorded and changes nothing.
	if late, _ := p.report(tk, tk.AttemptID, "succeeded"); late.State != Canceled {
		t.Fatal(late)
	}
}

// Recovery: a push send with an unknown outcome makes the attempt unknown.
// Without a receipt the task waits for the owner and the attempt is never
// sent again; a receipt that shows later is its evidence; the owner's
// confirmation that it never arrived lets it be sent again.
func TestPeerUnknownDeliveryIsNeverResent(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	dg, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	if err != nil || dg == nil {
		t.Fatal(dg, err)
	}
	if att, _ := attemptByID(p.ctx, p.s.db, tk.AttemptID); att.Delivery != PeerUnknown {
		t.Fatal("unknown from the send intent on", att.Delivery)
	}
	if err := p.s.DigestUnconfirmed(p.ctx, dg.ID, dg.Sequence); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, InputRequired+"/"+ReasonOwnerResolution)
	if !strings.Contains(kinds(p.leadNotices()), NoticeUncertain) {
		t.Fatal(kinds(p.leadNotices()))
	}
	if again, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{}); err != nil || again != nil {
		t.Fatal("never sent again", again, err)
	}
	// The owner confirms it never arrived: it may go again.
	if _, err := p.s.OwnerReleaseDigest(p.ctx, dg.ID, "the thread shows no such turn"); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, Submitted)
	next, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	if err != nil || next == nil {
		t.Fatal(next, err)
	}
	// Its receipt shows: delivered, bound, working.
	if _, _, err := p.s.DeliverDigest(p.ctx, "claude:p1", next.ID, "turn-9"); err != nil {
		t.Fatal(err)
	}
	got := p.state(tk.ID, Working)
	if att, _ := attemptByID(p.ctx, p.s.db, got.AttemptID); att.TurnID != "turn-9" || att.Delivery != PeerDelivered {
		t.Fatal(att)
	}

	// A late receipt after an unknown outcome is the evidence too.
	late := p.delegate("l", "late receipt")
	dg2, _ := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	p.s.DigestUnconfirmed(p.ctx, dg2.ID, dg2.Sequence)
	p.state(late.ID, InputRequired+"/"+ReasonOwnerResolution)
	p.s.DeliverDigest(p.ctx, "claude:p1", dg2.ID, "turn-10")
	p.state(late.ID, Working)

	// The Mod's report: a submit claim with no proof in the transcript.
	m := p.delegate("m", "mod unknown")
	n := p.assigned()
	if err := p.s.PeerUnknown(p.ctx, "claude:p1", []string{n[0].ID}); err != nil {
		t.Fatal(err)
	}
	p.state(m.ID, InputRequired+"/"+ReasonOwnerResolution)
	if len(p.assigned()) != 0 {
		t.Fatal("never shown again")
	}
}

// A peer that went away: its tasks keep their state and are never sent
// again; a follow-up and a new delegation to it are refused; the
// originator closes the task.
func TestPeerGone(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	p.show("turn-1", p.assigned()...)
	if _, err := p.s.ReleaseWaiter(p.ctx, "claude:p1", "wtr_p1"); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, Working)
	if _, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: tk.ID, Key: "m", Text: "more"}); err != ErrRecipientEnded {
		t.Fatal(err)
	}
	if _, _, err := p.s.Delegate(p.ctx, Delegate{Originator: "claude:lead", Key: "again", Brief: "x", To: "p1", Assignee: p.p1}); err != ErrRecipientEnded {
		t.Fatal(err)
	}
	if _, err := p.s.CloseContext(p.ctx, "claude:lead", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, Canceled)
}

// Refused targets and the retry of a lost reply: by key, and without one
// within the window by the request as written.
func TestPeerDelegateTargetsAndRetry(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	exec := p.delegate("seed", "x") // a peer task, so a context exists
	_ = exec
	tk := p.fixture.delegate("e", "executor work")
	var executor string
	p.s.db.QueryRow(`SELECT handle FROM agents WHERE kind='executor' AND native_key=?`, tk.ContextID).Scan(&executor)
	for _, c := range []struct {
		to   string
		want error
	}{{executor, ErrNotTarget}, {p.lead, ErrSelf}, {"nobody-000000", ErrNotFound}} {
		if _, _, err := p.s.Delegate(p.ctx, Delegate{Originator: "claude:lead", Key: "t" + c.to, Brief: "x", To: c.to, Assignee: c.to}); err != c.want {
			t.Errorf("%s: %v", c.to, err)
		}
	}
	first := p.delegate("k", "once")
	again := p.delegate("k", "once")
	if again.ID != first.ID {
		t.Fatal("same key")
	}
	in := Delegate{Originator: "claude:lead", Key: "key-a", Recent: time.Minute, Brief: "keyless", To: "p1-name", Assignee: p.p1}
	one, _, _ := p.s.Delegate(p.ctx, in)
	in.Key = "key-b"
	two, outcome, err := p.s.Delegate(p.ctx, in)
	if err != nil || outcome != DelegateFoundRecent || two.ID != one.ID {
		t.Fatal(two, outcome, err)
	}
	if n := p.assigned(); len(n) != 3 {
		t.Fatal("one attempt each", len(n))
	}
	// A claim of the task by another session moves the originator role,
	// never the peer's assigned notice.
	if _, err := p.s.Claim(p.ctx, "claude:other", []string{first.ID}); err != nil {
		t.Fatal(err)
	}
	if n := p.assigned(); len(n) != 3 {
		t.Fatal("the assigned notice stays with the peer", len(n))
	}
}

// A report retires the task's notices its peer has not read yet: a peer
// that reported from a notices read is never handed the ended task again.
func TestPeerReportRetiresUnreadNotices(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	n := p.assigned() // read, not acknowledged
	if len(n) != 1 {
		t.Fatal(n)
	}
	got, _, applied, err := p.s.PeerReport(p.ctx, []string{p.p1}, tk.ID, tk.AttemptID, ObservedReport{Outcome: "succeeded", Summary: "done"})
	if err != nil || !applied || got.State != Completed {
		t.Fatal(got, applied, err)
	}
	if len(p.assigned()) != 0 {
		t.Fatal("the ended task is not handed again")
	}
	// A late report after a close changes nothing and says so.
	c := p.delegate("c", "closed")
	p.show("turn-1", p.assigned()...)
	p.s.CloseContext(p.ctx, "claude:lead", c.ContextID)
	if got, _, applied, err := p.s.PeerReport(p.ctx, []string{p.p1}, c.ID, c.AttemptID, ObservedReport{Outcome: "succeeded", Summary: "x"}); err != nil ||
		applied || got.State != Canceled {
		t.Fatal(got, applied, err)
	}
}

// A crash between a push digest's send and its recorded outcome: the send
// intent already made the attempt unknown, so after a restart the receipt
// check that finds nothing holds the task for the owner. A digest whose
// transport answered waits for its receipt instead.
func TestPeerSendIntentSurvivesACrash(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.db")
	fresh.Copy(t, path)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, s: s, ctx: t.Context(), seq: map[string]int64{}}
	p := &peerFixture{fixture: f, lead: f.peer("lead"), p1: f.peer("p1")}
	tk := p.delegate("k", "work")
	answered := p.delegate("a", "answered")
	dg, err := s.BeginDigest(f.ctx, "claude:p1", "claude", DigestOptions{Fit: func([]Notice) int { return 1 }})
	if err != nil || dg == nil {
		t.Fatal(dg, err)
	}
	s.Close() // the daemon dies after the send, before its outcome
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f.s = s
	if att, _ := attemptByID(f.ctx, s.db, tk.AttemptID); att.Delivery != PeerUnknown {
		t.Fatal(att.Delivery)
	}
	if err := s.DigestUnconfirmed(f.ctx, dg.ID, dg.Sequence); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, InputRequired+"/"+ReasonOwnerResolution)
	// The transport answered the next one: no receipt yet is not unknown.
	dg2, _ := s.BeginDigest(f.ctx, "claude:p1", "claude", DigestOptions{})
	if err := s.DigestSent(f.ctx, dg2.ID, dg2.Sequence); err != nil {
		t.Fatal(err)
	}
	if err := s.DigestUnconfirmed(f.ctx, dg2.ID, dg2.Sequence); err != nil {
		t.Fatal(err)
	}
	p.state(answered.ID, Submitted)
}

// Binding and end evidence work in either order: the turn's end reported
// before the receipt binds it, or a newer turn reported before it, still
// ends the task's attempt with no-report once the ack binds the turn.
func TestPeerTurnEndBeforeTheAck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		before func(p *peerFixture)
	}{
		{"the turn ended", func(p *peerFixture) { p.turn("turn-1", true); p.turn("turn-1", false) }},
		{"a newer turn runs", func(p *peerFixture) { p.turn("turn-1", true); p.turn("turn-2", true) }},
		{"only its end was reported", func(p *peerFixture) { p.turn("turn-1", false) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPeerFixture(t)
			tk := p.delegate("k", "work")
			n := p.assigned()
			c.before(p)
			p.show("turn-1", n...)
			p.state(tk.ID, InputRequired+"/"+ReasonNoReport)
			if kinds(p.leadNotices()) != "idle " {
				t.Fatal(kinds(p.leadNotices()))
			}
		})
	}
	// The other order: bound first, then the end.
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	p.show("turn-1", p.assigned()...)
	p.turn("turn-1", true)
	p.state(tk.ID, Working)
	p.turn("turn-1", false)
	p.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	// A turn that was running when the ack came is not ended by it.
	q := newPeerFixture(t)
	tq := q.delegate("k", "work")
	n := q.assigned()
	q.turn("turn-1", true)
	q.show("turn-1", n...)
	q.state(tq.ID, Working)
}

// showWith acknowledges notices with the Mod's own word on the turn.
func (p *peerFixture) showWith(turn string, running bool, ns ...Notice) {
	p.t.Helper()
	refs := make([]NoticeRef, len(ns))
	for i, n := range ns {
		refs[i] = NoticeRef{ID: n.ID, TurnID: turn, TurnRunning: &running}
	}
	if err := p.s.Ack(p.ctx, "claude:p1", refs); err != nil {
		p.t.Fatal(err)
	}
}

// A late ack never leaves its task working for good. The ack is end
// evidence in itself: (a) the original turn's report was lost, a later
// human turn reported its own end, and the ack retry says the turn is not
// running; (b) with its row trimmed and no word from the Mod, the task
// waits and is never sent again (accepted residual) until a newer turn is
// reported; (c) an ack that says the turn is still running leaves it
// working until its end is reported. The rows stay bounded.
func TestPeerLateAckNeverLosesTheTurnEnd(t *testing.T) {
	t.Parallel()
	t.Run("lost report, then the ack", func(t *testing.T) {
		p := newPeerFixture(t)
		tk := p.delegate("k", "work")
		n := p.assigned()
		p.turn("turn-human", false) // turn-1's own reports never arrived
		p.showWith("turn-1", false, n...)
		p.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	})
	t.Run("trimmed end without the Mod's word waits", func(t *testing.T) {
		// The accepted residual: the turn's row was trimmed and the ack
		// carries no word (a Mod that reloaded). The task waits: it neither
		// ends nor is sent again.
		p := newPeerFixture(t)
		tk := p.delegate("k", "work")
		n := p.assigned()
		p.turn("turn-1", true)
		p.turn("turn-1", false)
		for i := range 150 {
			p.turn(fmt.Sprintf("turn-h%d", i), false)
		}
		p.show("turn-1", n...)
		got := p.state(tk.ID, Working)
		if att, _ := attemptByID(p.ctx, p.s.db, got.AttemptID); att.Delivery != PeerDelivered || att.TurnID != "turn-1" {
			t.Fatal(att)
		}
		if len(p.assigned()) != 0 {
			t.Fatal("never sent again")
		}
		if dg, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{}); err != nil || dg != nil {
			t.Fatal("no digest carries it again", dg, err)
		}
		// A later report of a newer running turn still ends it.
		p.turn("turn-new", true)
		p.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	})
	t.Run("an unacked task never holds the rows", func(t *testing.T) {
		p := newPeerFixture(t)
		p.delegate("k", "work")
		p.assigned() // handed, never acknowledged
		// Three times the 100 kept show the bound; each turn is a synced
		// transaction, and 2000 took 87 s under -race at load 30.
		for i := range 300 {
			p.turn(fmt.Sprintf("turn-%d", i), i%2 == 0)
		}
		var rows int
		p.s.db.QueryRow(`SELECT count(*) FROM session_turns WHERE originator='claude:p1'`).Scan(&rows)
		if rows > 100 {
			t.Fatal(rows)
		}
	})
	t.Run("running at the ack, ended later", func(t *testing.T) {
		p := newPeerFixture(t)
		tk := p.delegate("k", "work")
		p.showWith("turn-1", true, p.assigned()...)
		p.state(tk.ID, Working)
		p.turn("turn-1", false)
		p.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	})
}

func TestLateUnconfirmedKeepsToItsIncarnation(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("k", "work")
	old, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	if err != nil || old == nil {
		t.Fatal(old, err)
	}
	if err := p.s.ReleaseDigest(p.ctx, old.ID, old.Sequence); err != nil {
		t.Fatal(err)
	}
	again, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	if err != nil || again == nil || again.ID != old.ID || again.Sequence == old.Sequence {
		t.Fatal(again, err)
	}
	if err := p.s.DigestUnconfirmed(p.ctx, old.ID, old.Sequence); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, Submitted)
	if err := p.s.DigestUnconfirmed(p.ctx, again.ID, again.Sequence); err != nil {
		t.Fatal(err)
	}
	p.state(tk.ID, InputRequired+"/"+ReasonOwnerResolution)
}

func TestRejectedPeerLateReportIsNotTheTasks(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	tk := p.delegate("x", "not mine")
	p.show("turn-1", p.assigned()...)
	if got, applied, err := p.s.PeerDecline(p.ctx, []string{p.p1}, tk.ID, tk.AttemptID, "outside my scope"); err != nil || !applied || got.State != Rejected {
		t.Fatal(got, applied, err)
	}
	got, duplicate, applied, err := p.s.PeerReport(p.ctx, []string{p.p1}, tk.ID, tk.AttemptID, ObservedReport{Outcome: "succeeded", Summary: "late peer report"})
	if err != nil || duplicate || applied || got.State != Rejected || got.Result != nil {
		t.Fatal(got.State, got.Result, duplicate, applied, err)
	}
	_, _, acceptErr := p.s.Accept(p.ctx, "claude:lead", tk.ID)
	must(t, acceptErr, ErrConflict)
	if c, open, err := p.s.CloseIfSettled(p.ctx, "claude:lead", tk.ContextID); err != nil || !c.Closed || len(open) != 0 {
		t.Fatalf("a late report held the rejected task's context open: %v %v", open, err)
	}
}

// A verified continuation keeps the turn-end inference: the child's newer
// turn ends a turn bound before or after the link.
func TestPeerTurnEndAcrossAContinuation(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("bound before the link %t", before), func(t *testing.T) {
			p := newPeerFixture(t)
			var work Task
			start := func() {
				work = p.delegate("k", "peer work")
				p.show("first-turn", p.assigned()...)
				p.state(work.ID, Working)
			}
			if before {
				start()
				p.turn("first-turn", true)
			}
			if _, role, err := p.s.LinkWaiter(p.ctx, "claude:p1", "claude:p2", "wtr_p2", *claudeAgent("p2", "/w")); err != nil || role != "claude:p1" {
				t.Fatal(role, err)
			}
			if !before {
				start()
			}
			if _, _, err := p.s.ObserveSession(p.ctx, "claude:p1", "wtr_p2", 1, json.RawMessage(`{"turnId":"second-turn","running":true}`), true); err != nil {
				t.Fatal(err)
			}
			p.state(work.ID, InputRequired+"/"+ReasonNoReport)
		})
	}
}

// A newer running turn ends every older bound turn, also past the 100
// kept turn rows.
func TestPeerNewerTurnEndsPastTheTrim(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	var work []Task
	for i := 0; i < 101; i++ {
		key := fmt.Sprintf("turn-%03d", i)
		work = append(work, p.delegate(key, "work"))
		p.show(key, p.assigned()...)
		p.state(work[i].ID, Working)
	}
	p.turn("next-turn", true)
	for _, w := range work {
		p.state(w.ID, InputRequired+"/"+ReasonNoReport)
	}
}
