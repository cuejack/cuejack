package task

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
)

// stopped imports the host's stop evidence of a's turn.
func (f *fixture) stopped(session string, a *Attempt) {
	f.t.Helper()
	f.observe(session, Observation{Kind: ObsStopEvidence, Turn: f.turnOf(a)})
}

// turnEnded imports the end of a's turn, as after a report.
func (f *fixture) turnEnded(session string, a *Attempt) {
	f.t.Helper()
	f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
}

// publication is the parent's committed publication, nil for none.
func (f *fixture) publication(parent string) *Publication {
	f.t.Helper()
	return f.get(parent).Swarm.Publication
}

// outcomes lists the caller's notices of the parent as kind/fact.
func (f *fixture) outcomes(parent string) []string {
	f.t.Helper()
	var out []string
	for _, n := range f.notices() {
		if n.TaskID == parent {
			out = append(out, n.Kind)
		}
	}
	return out
}

// The parent works once a member runs, waits while a member's request
// waits on it, works again after the answer, and works while it ends.
func TestSwarmParentStates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	f.state(p.ID, Submitted)
	m := p.Swarm.Members
	ses := f.session(f.get(m[1].TaskID))
	a := f.start(ses)
	f.state(p.ID, Working)
	f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1",
		ToolCall: raw(map[string]string{"toolCallId": "c1"}), Options: raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})}})
	f.state(p.ID, InputRequired+"/"+ReasonApproval)
	ns := f.notices()
	if _, err := f.s.Decide(f.ctx, Decision{ID: ns[0].ApprovalID, Originator: "orig", Option: "allow", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	f.state(p.ID, Working)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which?", Request: raw(map[string]any{"mode": "form"})})
	f.state(p.ID, InputRequired+"/"+ReasonQuestion)
	// Once the finalizer reports, the ending swarm waits for no answer.
	fs := f.session(f.get(m[0].TaskID))
	f.report(fs, f.start(fs), "succeeded", false)
	f.state(p.ID, Working+"/")
}

// The finalizer's report ends the swarm's work: the other members' turns
// are canceled, and only after the stop evidence of every member (the
// finalizer's own turn end too) is the report published, with the
// parent's state, event and one notice.
func TestSwarmFinalizerReportEndsTheSwarm(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	m := p.Swarm.Members
	f.report(ses[0], att[0], "succeeded", false)
	for i := 1; i < 3; i++ {
		if got := f.get(m[i].TaskID); got.State != Working || !got.CancelRequested {
			t.Fatalf("member %s = %s cancel %v, want a cancel request", m[i].Name, got.State, got.CancelRequested)
		}
	}
	f.state(p.ID, Working)
	// No new member work while the swarm ends.
	f.bridgeSend(ses[1], att[1], "late", "modeler", "one more thing", false)
	if n := f.count(`SELECT count(*) FROM tasks WHERE context_id=?`, m[0].ContextID); n != 1 {
		t.Fatalf("an ending swarm started a finalizer task: %d tasks", n)
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: p.ID, Key: "m1", Text: "hi", WhenBusy: FollowUp}); !errors.Is(err, ErrTaskEnded) {
		t.Fatalf("message to an ending swarm: %v", err)
	}
	f.stopped(ses[1], att[1])
	f.stopped(ses[2], att[2])
	f.state(p.ID, Working) // the finalizer's turn still runs
	if f.publication(p.ID) != nil {
		t.Fatal("published before the finalizer's turn ended")
	}
	f.turnEnded(ses[0], att[0])
	got := f.state(p.ID, Completed)
	if pub := got.Swarm.Publication; pub == nil || pub.AttemptID != att[0].ID || pub.Outcome != "succeeded" || got.Result == nil ||
		got.Result.Summary != "did "+att[0].ID {
		t.Fatalf("publication = %+v, result %+v", got.Swarm.Publication, got.Result)
	}
	for i := 1; i < 3; i++ {
		f.state(m[i].TaskID, Canceled)
	}
	if got := f.outcomes(p.ID); strings.Join(got, ",") != NoticeResult {
		t.Fatalf("parent notices = %v", got)
	}
	if n := f.count(`SELECT count(*) FROM events WHERE task_id=? AND kind='swarm.published'`, p.ID); n != 1 {
		t.Fatalf("published events = %d", n)
	}
}

// A member's report (only Cuejack's failure of a turn its session did not
// take: a member's task_done is refused) and the finalizer's report, in
// both orders: the member's report stays its own; the parent publishes the
// finalizer's.
func TestSwarmFinalizerAndMemberReportBothOrders(t *testing.T) {
	t.Parallel()
	for _, memberFirst := range []bool{true, false} {
		f := newFixture(t)
		p, ses, att := f.runningSwarm(swarmIn("s1"))
		m := p.Swarm.Members
		f.idle(ses[2], att[2]) // a third member waits quietly: its cancel ends it at once
		if memberFirst {
			f.report(ses[1], att[1], "failed", false)
			f.turnEnded(ses[1], att[1])
			f.report(ses[0], att[0], "succeeded", false)
		} else {
			f.report(ses[0], att[0], "succeeded", false)
			f.report(ses[1], att[1], "failed", false) // before its stop evidence
			f.turnEnded(ses[1], att[1])
		}
		f.turnEnded(ses[0], att[0])
		got := f.state(p.ID, Completed)
		if got.Swarm.Publication.AttemptID != att[0].ID {
			t.Fatalf("memberFirst %v: published %+v", memberFirst, got.Swarm.Publication)
		}
		f.state(m[1].TaskID, Failed)
		if got := f.outcomes(p.ID); strings.Join(got, ",") != NoticeResult {
			t.Fatalf("memberFirst %v: notices %v", memberFirst, got)
		}
	}
}

// The finalizer's report and the caller's cancel, in both orders: a report
// recorded before the finalizer's stop evidence is the outcome, as for any
// task; a cancel whose finalizer stops without a report ends the parent
// canceled. One outcome notice each.
func TestSwarmFinalizerReportAndCancelBothOrders(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		run        func(f *fixture, p Task, ses []string, att []*Attempt)
		state, ntc string
	}{
		{"report then cancel", func(f *fixture, p Task, ses []string, att []*Attempt) {
			f.report(ses[0], att[0], "succeeded", false)
			if got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: p.ID, Reason: "stop"}); err != nil || got.State != Working || !got.CancelRequested {
				f.t.Fatalf("cancel = %+v %v", got, err)
			}
			f.turnEnded(ses[0], att[0])
		}, Completed, NoticeResult},
		{"cancel then report", func(f *fixture, p Task, ses []string, att []*Attempt) {
			if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: p.ID, Reason: "stop"}); err != nil {
				f.t.Fatal(err)
			}
			if got := f.get(f.get(p.ID).Swarm.Members[0].TaskID); !got.CancelRequested {
				f.t.Fatal("the finalizer has no cancel request")
			}
			f.report(ses[0], att[0], "succeeded", false)
			f.turnEnded(ses[0], att[0])
		}, Completed, NoticeResult},
		{"cancel, no report", func(f *fixture, p Task, ses []string, att []*Attempt) {
			if _, err := f.s.Cancel(f.ctx, CancelRequest{TaskID: p.ID, Reason: "owner stops it"}); err != nil {
				f.t.Fatal(err)
			}
			f.stopped(ses[0], att[0])
		}, Canceled, NoticeCanceled},
	}
	for _, c := range cases {
		f := newFixture(t)
		p, ses, att := f.runningSwarm(swarmIn("s1"))
		c.run(f, p, ses, att)
		f.state(p.ID, Working)
		f.stopped(ses[1], att[1])
		f.stopped(ses[2], att[2])
		f.state(p.ID, c.state)
		if got := f.outcomes(p.ID); strings.Join(got, ",") != c.ntc {
			t.Fatalf("%s: notices %v", c.name, got)
		}
		// A repeat of the cancel returns the ended parent, or is a conflict
		// after another outcome, as for any task.
		_, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: p.ID, Reason: "stop"})
		if (c.state == Canceled) != (err == nil) {
			t.Fatalf("%s: repeat cancel %v", c.name, err)
		}
	}
}

// A cancel of a swarm none of whose members started ends it at once.
func TestSwarmCancelBeforeAnyStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: p.ID, Reason: "stop"})
	if err != nil || got.State != Canceled {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	for _, m := range p.Swarm.Members {
		f.state(m.TaskID, Canceled)
	}
	if got := f.outcomes(p.ID); strings.Join(got, ",") != NoticeCanceled {
		t.Fatalf("notices %v", got)
	}
}

// A member uncertain after a restart keeps the parent unpublished until
// the owner resolves it, in both orders with the finalizer's report:
// nothing re-runs.
func TestSwarmMemberUncertainThenOwnerResolution(t *testing.T) {
	t.Parallel()
	for _, resolveFirst := range []bool{true, false} {
		f := newFixture(t)
		p, ses, att := f.runningSwarm(swarmIn("s1"))
		m := p.Swarm.Members
		f.idle(ses[2], att[2])
		f.observe(ses[1], Observation{Kind: ObsRecovery, Turn: f.turnOf(att[1]), Verdict: PhaseUncertain})
		f.state(m[1].TaskID, InputRequired+"/"+ReasonOwnerResolution)
		resolve := func() {
			if _, err := f.s.Resolve(f.ctx, m[1].TaskID, 0, "the owner checked", false); err != nil {
				t.Fatal(err)
			}
			f.observe(ses[1], Observation{Kind: ObsResolved, Turn: f.turnOf(att[1])})
		}
		if resolveFirst {
			resolve()
			f.state(m[1].TaskID, InputRequired+"/"+ReasonNoReport)
		}
		f.report(ses[0], att[0], "succeeded", false)
		f.turnEnded(ses[0], att[0])
		if !resolveFirst {
			f.state(p.ID, Working)
			if f.publication(p.ID) != nil {
				t.Fatal("published while a member is uncertain")
			}
			resolve()
		}
		f.state(m[1].TaskID, Canceled)
		f.state(p.ID, Completed)
		if n := f.count(`SELECT count(*) FROM attempts WHERE task_id=?`, m[1].TaskID); n != 1 {
			t.Fatalf("resolveFirst %v: the uncertain member ran again: %d attempts", resolveFirst, n)
		}
	}
}

// The finalizer's failure fails the parent: with its failed report, or,
// when it ends without one (uncertain, canceled by the owner and
// resolved), with what is known and no result. No member replaces it.
func TestSwarmFinalizerFailureFailsTheParent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	f.report(ses[0], att[0], "failed", false)
	f.turnEnded(ses[0], att[0])
	f.stopped(ses[1], att[1])
	f.stopped(ses[2], att[2])
	got := f.state(p.ID, Failed)
	if got.Swarm.Publication.AttemptID != att[0].ID || got.Result == nil || got.Result.Outcome != "failed" {
		t.Fatalf("publication = %+v", got.Swarm.Publication)
	}

	f = newFixture(t)
	p, ses, att = f.runningSwarm(swarmIn("s2"))
	m := p.Swarm.Members
	f.report(ses[1], att[1], "succeeded", false)
	f.turnEnded(ses[1], att[1])
	f.observe(ses[0], Observation{Kind: ObsRecovery, Turn: f.turnOf(att[0]), Verdict: PhaseUncertain})
	if _, err := f.s.Cancel(f.ctx, CancelRequest{TaskID: m[0].TaskID, Reason: "the owner gives up"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Resolve(f.ctx, m[0].TaskID, 0, "gone", false); err != nil {
		t.Fatal(err)
	}
	f.observe(ses[0], Observation{Kind: ObsResolved, Turn: f.turnOf(att[0])})
	f.state(m[0].TaskID, Canceled)
	f.state(p.ID, Working) // integrator-2 still runs
	f.stopped(ses[2], att[2])
	got = f.state(p.ID, Failed)
	told := false
	for _, n := range f.notices() {
		if n.TaskID == p.ID && n.Kind == NoticeResult {
			told = n.Outcome == "failed" && strings.Contains(n.Detail, "without a report")
		}
	}
	if !told {
		t.Fatalf("a failed swarm's notice does not say failed: %+v", f.notices())
	}
	pub := got.Swarm.Publication
	if pub == nil || pub.AttemptID != "" || got.Result != nil || !strings.Contains(pub.Detail, "modeler") ||
		!strings.Contains(pub.Detail, "canceled") || !strings.Contains(pub.Detail, "integrator-1 completed") {
		t.Fatalf("publication = %+v, result %+v", pub, got.Result)
	}
	if got := f.outcomes(p.ID); strings.Join(got, ",") != NoticeResult {
		t.Fatalf("notices %v", got)
	}
}

// A member that fails or hits a limit: Cuejack tells the finalizer once;
// the swarm goes on.
func TestSwarmMemberFailureTellsTheFinalizer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	m := p.Swarm.Members
	f.report(ses[1], att[1], "failed", false)
	f.limitEnd(ses[2], att[2], time.Now(), ObservedLimit{Provider: "fake", Model: "m1", Kind: LimitUsage, Scope: ScopeAccount,
		ResetsAt: "2099-01-01T00:00:00Z", Source: "errorKind"})
	got := f.queuedTo(m[0].TaskID)
	if len(got) != 2 || !strings.HasPrefix(got[0], "cuejack: ") || !strings.Contains(got[0], "integrator-1") || !strings.Contains(got[0], "failed") ||
		!strings.Contains(got[1], "integrator-2") || !strings.Contains(got[1], "limit") {
		t.Fatalf("finalizer got %v", got)
	}
	f.turnEnded(ses[1], att[1]) // another write of the member: told once
	if got := f.queuedTo(m[0].TaskID); len(got) != 2 {
		t.Fatalf("finalizer told again: %v", got)
	}
	f.state(p.ID, Working)
	if n := f.count(`SELECT count(*) FROM notices`); n != 0 {
		t.Fatalf("notices = %d, want none", n)
	}
}

// A stalled swarm waits on the caller: when no member turn runs, no
// message to a member is queued, no request waits and the finalizer has
// not reported, the parent is input-required with reason no-report and
// one idle notice that names the finalizer, once per stall. A caller's
// message to the parent or a member's next turn makes it work again and
// supersedes the notice; the next stall gets its own notice.
func TestSwarmStalledWaitsOnTheCaller(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	stalled := func(want int) {
		t.Helper()
		f.state(p.ID, InputRequired+"/"+ReasonNoReport)
		ns := f.notices()
		if len(ns) != 1 || ns[0].Kind != NoticeIdle || ns[0].TaskID != p.ID || ns[0].AttemptID != "" ||
			!strings.Contains(ns[0].Detail, "The finalizer modeler has not reported") {
			t.Fatalf("notices = %+v", ns)
		}
		if n := f.count(`SELECT count(*) FROM notices WHERE task_id=? AND kind=?`, p.ID, NoticeIdle); n != want {
			t.Fatalf("idle notices of the parent = %d, want %d", n, want)
		}
	}
	working := func() {
		t.Helper()
		f.state(p.ID, Working+"/")
		if ns := f.notices(); len(ns) != 0 {
			t.Fatalf("notices while it works = %s", kinds(ns))
		}
	}
	f.idle(ses[1], att[1])
	f.idle(ses[2], att[2])
	working() // the finalizer's turn runs
	// The finalizer sends, then its turn ends: the queued message holds.
	f.bridgeSend(ses[0], att[0], "go", "integrator-1", "your part, please", false)
	f.idle(ses[0], att[0])
	working()
	// The member's turn takes it and ends: no work is left.
	a1 := f.start(ses[1])
	working()
	f.idle(ses[1], a1)
	stalled(1)
	// Another write to the swarm adds no second notice.
	if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return settleSwarm(f.ctx, tx, p.ID) }); err != nil {
		t.Fatal(err)
	}
	stalled(1)
	// The caller's message goes to the finalizer and clears the stall.
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: p.ID, Key: "m1", Text: "go on", WhenBusy: FollowUp}); err != nil {
		t.Fatal(err)
	}
	working()
	a0 := f.start(ses[0])
	f.idle(ses[0], a0)
	stalled(2)
	// A message to a member, then its turn: the parent works again.
	f.bridgeSend(ses[0], a0, "again", "integrator-2", "check it", false)
	working()
	if a := f.start(ses[2]); a == nil {
		t.Fatal("the member did not run again")
	}
	working()
}

// stalledSwarm runs every member's first turn to an idle end: the swarm
// stalls with one pending idle notice on the parent.
func (f *fixture) stalledSwarm() (Task, []string, []*Attempt) {
	f.t.Helper()
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	for i := range ses {
		f.idle(ses[i], att[i])
	}
	f.state(p.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(p.ID); len(d) != 1 {
		f.t.Fatalf("idle notices = %q", d)
	}
	return p, ses, att
}

// A member's own background cycle ends a stall without a new attempt;
// when the cycle ends idle the swarm stalls again and the caller gets a
// new idle notice for that entry.
func TestSwarmStallAgainAfterOwnCycle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, _ := f.stalledSwarm()
	f.observe(ses[1], wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now())}))
	f.state(p.ID, Working+"/")
	if d := f.idleDetails(p.ID); len(d) != 0 {
		t.Fatalf("idle notices while the cycle runs = %q", d)
	}
	f.observe(ses[1], wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(time.Second))}))
	f.state(p.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(p.ID); len(d) != 1 || !strings.Contains(d[0], "The finalizer modeler has not reported") {
		t.Fatalf("idle notices after the cycle = %q", d)
	}
	if n := f.count(`SELECT count(*) FROM notices WHERE task_id=? AND kind=?`, p.ID, NoticeIdle); n != 2 {
		t.Fatalf("idle notices of the parent = %d, want 2", n)
	}
}

// A member's question the caller escalated to the owner still waits: its
// turn ended, but the swarm is not stalled until the owner answers.
func TestSwarmEscalatedRequestIsNoStall(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	f.ask(ses[1], att[1], ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?", Request: raw(map[string]any{"mode": "form"})})
	ns := f.notices()
	if len(ns) != 1 || ns[0].QuestionID == "" {
		t.Fatalf("notices = %+v", ns)
	}
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{Originator: "orig", ID: ns[0].QuestionID, Escalate: true, Reason: "owner decides"}); err != nil {
		t.Fatal(err)
	}
	for i := range ses {
		f.idle(ses[i], att[i])
	}
	if got := f.get(p.ID); got.Reason == ReasonNoReport {
		t.Fatalf("stalled while the owner's question waits: %s/%s", got.State, got.Reason)
	}
	if d := f.idleDetails(p.ID); len(d) != 0 {
		t.Fatalf("idle notices = %q", d)
	}
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{Owner: true, ID: ns[0].QuestionID, Action: "decline", Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	f.state(p.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(p.ID); len(d) != 1 {
		t.Fatalf("idle notices after the answer = %q", d)
	}
}

// A stalled swarm that ends, by the caller's cancel or by a late report
// of the finalizer, leaves no unread stall notice beside its outcome.
func TestSwarmStallEndsWithTheSwarm(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"cancel", "late report"} {
		f := newFixture(t)
		p, ses, att := f.stalledSwarm()
		want := Canceled
		if how == "cancel" {
			if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: p.ID, Reason: "stop"}); err != nil {
				t.Fatal(err)
			}
		} else {
			f.report(ses[0], att[0], "succeeded", true)
			want = Completed
		}
		f.state(p.ID, want)
		if d := f.idleDetails(p.ID); len(d) != 0 {
			t.Fatalf("%s: idle notices beside the outcome = %q", how, d)
		}
	}
}

// The caller's message on the parent goes to the finalizer; the
// finalizer's ask shows on the parent and is open until the caller
// messages the parent.
func TestSwarmCallerAndFinalizerTalk(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	lead := f.peer("lead")
	in := swarmIn("s1")
	in.Originator = "claude:lead"
	p, ses, att := f.runningSwarm(in)
	m := p.Swarm.Members
	f.bridgeSend(ses[0], att[0], "ask-1", "", "Which color?", true)
	ns, err := f.s.Notices(f.ctx, "claude:lead", nil)
	if err != nil || len(ns) != 1 || ns[0].Message == nil {
		t.Fatalf("notices = %+v %v", ns, err)
	}
	ask := ns[0].Message
	if ask.AskTask != p.ID || ask.To != lead || ask.FromTask != p.ID || ask.FromContext != p.ContextID || ask.Body != "Which color?" {
		t.Fatalf("ask = %+v", ask)
	}
	if open, err := openAsks(f.ctx, f.s.db, []string{p.ID}); err != nil || open[p.ID] == "" {
		t.Fatalf("open asks = %v %v", open, err)
	}
	msg, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: p.ID, Key: "m1", Text: "red", WhenBusy: FollowUp})
	if err != nil || msg.TaskID != p.ID {
		t.Fatalf("message = %+v %v", msg, err)
	}
	if got := f.queuedTo(m[0].TaskID); len(got) != 1 || got[0] != ": red" {
		t.Fatalf("finalizer got %v", got)
	}
	if open, _ := openAsks(f.ctx, f.s.db, []string{p.ID}); open[p.ID] != "" {
		t.Fatal("the ask stays open after the caller's message")
	}
	// An exact repeat returns the original.
	again, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: p.ID, Key: "m1", Text: "red", WhenBusy: FollowUp})
	if err != nil || again.ID != msg.ID || again.TaskID != p.ID {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	// The same key and text sent to the finalizer's own task: no replay
	// names the member task; it is not the caller's.
	for _, find := range []bool{true, false} {
		in := MessageIn{Originator: "claude:lead", TaskID: m[0].TaskID, Key: "m1", Text: "red", WhenBusy: FollowUp}
		var err error
		if find {
			_, _, err = f.s.FindMessage(f.ctx, in)
		} else {
			_, _, err = f.s.Message(f.ctx, in)
		}
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("a direct replay to the member (find %v): %v", find, err)
		}
	}
	// Another agent does not reach the finalizer.
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: p.ID, Key: "m3", Text: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another agent's message: %v", err)
	}
	// After the end, a repeat still returns the original.
	f.report(ses[0], att[0], "succeeded", false)
	if again, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: p.ID, Key: "m1", Text: "red", WhenBusy: FollowUp}); err != nil || again.ID != msg.ID {
		t.Fatalf("repeat after the end = %+v %v", again, err)
	}
}

// The parent's acceptance consumes its publication once and closes the
// members' contexts; a follow-up that references the parent reads the
// publication and accepts it once.
func TestSwarmAcceptAndFollowUp(t *testing.T) {
	t.Parallel()
	for _, followUp := range []bool{false, true} {
		f := newFixture(t)
		p, ses, att := f.runningSwarm(swarmIn("s1"))
		m := p.Swarm.Members
		f.report(ses[0], att[0], "succeeded", false)
		f.turnEnded(ses[0], att[0])
		f.stopped(ses[1], att[1])
		f.stopped(ses[2], att[2])
		f.state(p.ID, Completed)
		if followUp {
			next := f.delegate("next", "go on", func(d *Delegate) { d.ReferenceTaskIDs = []string{p.ID} })
			if len(next.Accepted) != 1 || next.Accepted[0] != p.ID {
				t.Fatalf("follow-up accepted %v", next.Accepted)
			}
			_, fr := f.startFramed(f.session(next))
			if len(fr.References) != 1 || fr.References[0].Result == nil || fr.References[0].Result.AttemptID != att[0].ID {
				t.Fatalf("references = %+v", fr.References)
			}
		} else {
			got, already, err := f.s.AcceptTask(f.ctx, AcceptIn{Originator: "orig", TaskID: p.ID})
			if err != nil || already || got.Result == nil || got.Result.AcceptedAt == "" {
				t.Fatalf("accept = %+v %v %v", got, already, err)
			}
		}
		if _, already, err := f.s.AcceptTask(f.ctx, AcceptIn{Originator: "orig", TaskID: p.ID}); err != nil || !already {
			t.Fatalf("second accept: %v %v", already, err)
		}
		if n := f.count(`SELECT count(*) FROM events WHERE task_id=? AND kind='result.accepted'`, p.ID); n != 1 {
			t.Fatalf("acceptances = %d", n)
		}
		for _, mm := range m {
			if !f.closed(mm.ContextID) {
				t.Fatalf("member %s's context is open", mm.Name)
			}
		}
		if f.closed(p.ContextID) {
			t.Fatal("the acceptance closed the parent's context")
		}
	}
}

// Closing a canceled parent's context closes its members' contexts.
func TestSwarmParentCloseClosesMembers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: p.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CloseContext(f.ctx, "orig", p.ContextID); err != nil {
		t.Fatal(err)
	}
	for _, m := range p.Swarm.Members {
		if !f.closed(m.ContextID) {
			t.Fatalf("member %s's context is open", m.Name)
		}
	}
}

// A swarm is one delegation: the delegated work counts its parent, not
// its members; each member turn counts once, under the parent, for the
// parent's read and the caller's.
func TestSwarmUsageIsOneDelegation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	for i := range ses {
		f.observe(ses[i], Observation{Kind: ObsTurnEnd, Turn: f.turnOf(att[i]), StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))})
	}
	var got []DelegatedTask
	sel := UsageSelection{Since: "2000-01-01T00:00:00.000000000Z", Until: "2999-01-01T00:00:00.000000000Z"}
	sel.Delegation = &DelegationSelection{Hours: UsageSpan{Since: sel.Since, Until: sel.Until},
		Task: func(d DelegatedTask) error { got = append(got, d); return nil }, Span: func(AttemptSpan) error { return nil }}
	if _, err := f.s.ReadUsage(f.ctx, sel, func(UsageRecord) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].State != Working {
		t.Fatalf("delegated tasks = %+v, want the parent only", got)
	}
	for _, s := range []UsageSelection{{TaskID: p.ID}, {Holder: "orig"}, {TaskID: p.ID, Holder: "orig"}} {
		turns, _ := f.readUsage(s)
		if len(turns) != 3 {
			t.Fatalf("%+v: turns = %d, want each member turn once", s, len(turns))
		}
	}
	if turns, _ := f.readUsage(UsageSelection{TaskID: p.Swarm.Members[1].TaskID}); len(turns) != 1 {
		t.Fatalf("a member's own turns = %d", len(turns))
	}
	// The caller's records name the parent, never a member task or
	// attempt; the owner's keep the member's.
	for _, s := range []UsageSelection{{Holder: "orig"}, {TaskID: p.ID, Holder: "orig"}} {
		turns, _ := f.readUsage(s)
		for _, r := range turns {
			if r.TaskID != p.ID || r.AttemptID != "" {
				t.Fatalf("%+v: caller's record = %+v", s, r)
			}
		}
	}
	if turns, _ := f.readUsage(UsageSelection{TaskID: p.ID}); turns[0].TaskID == p.ID || turns[0].AttemptID == "" {
		t.Fatalf("owner's record = %+v", turns[0])
	}
}

// A member session's own background cycle holds the swarm's end and the
// workspace, whatever its task's state: a member that reports while its
// cycle runs (the finalizer, or another member) keeps the parent
// unpublished and an outside workspaceIdle task waiting until the cycle's
// confirmed end.
func TestSwarmBackgroundCycleHoldsTheEnd(t *testing.T) {
	t.Parallel()
	for _, reporter := range []int{0, 1} {
		f := newFixture(t)
		in := swarmIn("s1")
		in.Worktree = emptyWorktree("level-1", "")
		p, ses, att := f.runningSwarm(in)
		// The reporter's turn ends idle while its session holds a wake; it
		// then runs its own cycle and reports from it.
		at := time.Now().UTC()
		r := ses[reporter]
		f.observe(r, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at)}),
			wakesObs(ObservedWakes{Wakes: []Wake{shellWake(at, 0, false)}, Cycle: CycleRunning, CycleAt: rfc(at)}))
		f.idle(r, att[reporter])
		f.observe(r, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at.Add(time.Second))}))
		f.report(r, att[reporter], "succeeded", true)
		for i := range ses {
			if i == reporter {
				continue
			}
			if i == 0 {
				f.report(ses[0], att[0], "succeeded", false)
				f.turnEnded(ses[0], att[0])
			} else {
				f.idle(ses[i], att[i])
			}
		}
		c, err := f.s.Context(f.ctx, p.ContextID)
		if err != nil || c.Workspace == nil {
			t.Fatal(c, err)
		}
		outside := f.delegate("out", "review", func(d *Delegate) { d.Join = c.Workspace.ID; d.Workspace = c.Workspace.ID; d.Start = StartWorkspaceIdle })
		if f.publication(p.ID) != nil {
			t.Fatalf("reporter %d: published while a member's cycle runs", reporter)
		}
		if got := f.get(outside.ID); got.Waiting == "" || f.start(f.session(got)) != nil {
			t.Fatalf("reporter %d: the outside task started while a member's cycle runs: %+v", reporter, got.Waiting)
		}
		f.observe(r, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(at.Add(2 * time.Second))}))
		f.state(p.ID, Completed)
		if got := f.get(outside.ID); got.Waiting != "" {
			t.Fatalf("reporter %d: the outside task still waits: %s", reporter, got.Waiting)
		}
	}
}

// The branch views read a parent's verdict from its publication: the
// public governing report, in the caller's scope; a member's report is no
// round of its own.
func TestSwarmBranchReportsReadThePublication(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := swarmIn("s1")
	in.Worktree = emptyWorktree("level-1", "")
	p, ses, att := f.runningSwarm(in)
	f.observe(ses[1], Observation{Kind: ObsReport, AttemptID: att[1].ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "part",
		Outputs: outputs.Typed{Verdict: "GO", Head: strings.Repeat("a", 40)}}})
	f.idle(ses[2], att[2])
	f.observe(ses[0], Observation{Kind: ObsReport, AttemptID: att[0].ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "review",
		Outputs: outputs.Typed{Verdict: "NOGO", Head: strings.Repeat("a", 40), Findings: []outputs.Finding{{ID: "B1", Severity: "P1", Location: "x.go:1", Scenario: "s"}}}}})
	f.turnEnded(ses[0], att[0])
	f.turnEnded(ses[1], att[1])
	f.state(p.ID, Completed)
	c, err := f.s.Context(f.ctx, p.ContextID)
	if err != nil || c.Workspace == nil {
		t.Fatal(c, err)
	}
	got, rounds, _, err := f.s.BranchReports(f.ctx, "orig", c.Workspace.ID, "", 10)
	if err != nil || rounds != 1 || len(got) != 1 || got[0].ContextID != p.ContextID || got[0].Latest == nil || got[0].Latest.Verdict != "NOGO" ||
		len(got[0].Latest.Findings) != 1 {
		t.Fatalf("branch reports = %+v rounds %d %v", got, rounds, err)
	}
	if v, err := f.s.SwarmViews(f.ctx, []string{p.ID}); err != nil || v[p.ID].Publication.Verdict != "NOGO" {
		t.Fatalf("the publication's verdict: %+v %v", v[p.ID], err)
	}
}

// A swarm's references reach every member's first brief, read with the
// parent's holder; the caller's follow-up accepts them once.
func TestSwarmReferencesReachEveryMember(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	done := f.delegate("done", "earlier work")
	ds := f.session(done)
	da := f.start(ds)
	f.report(ds, da, "succeeded", false)
	in := swarmIn("s1")
	in.ReferenceTaskIDs = []string{done.ID}
	p := f.swarm(in)
	if len(p.Accepted) != 1 || p.Accepted[0] != done.ID {
		t.Fatalf("accepted = %v", p.Accepted)
	}
	for _, m := range p.Swarm.Members {
		_, fr := f.startFramed(f.session(f.get(m.TaskID)))
		if len(fr.References) != 1 || fr.References[0].TaskID != done.ID || fr.References[0].Result == nil || fr.References[0].Result.AttemptID != da.ID {
			t.Fatalf("member %s's references = %+v", m.Name, fr.References)
		}
	}
}

// Each member's limit is its own fact, told to the finalizer once, though
// the provider's limit row keeps only the newest attempt's.
func TestSwarmEachMemberLimitIsTold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	l := ObservedLimit{Provider: "fake", Model: "m1", Kind: LimitUsage, Scope: ScopeAccount, ResetsAt: "2099-01-01T00:00:00Z", Source: "errorKind"}
	// The newer attempt's limit first, then the older one's.
	f.limitEnd(ses[2], att[2], time.Now(), l)
	f.limitEnd(ses[1], att[1], time.Now(), l)
	got := f.queuedTo(p.Swarm.Members[0].TaskID)
	if len(got) != 2 || !strings.Contains(got[0], "integrator-2") || !strings.Contains(got[1], "integrator-1") {
		t.Fatalf("finalizer got %v", got)
	}
	f.turnEnded(ses[2], att[2])
	if got := f.queuedTo(p.Swarm.Members[0].TaskID); len(got) != 2 {
		t.Fatalf("told again: %v", got)
	}
}
