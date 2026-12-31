package task

import (
	"strings"
	"testing"
	"time"
)

// The ledger's rules for an executor waiting on its own background work
// (task-background.md), with synthetic wakes records.

func wakesObs(w ObservedWakes) Observation { return Observation{Kind: ObsWakes, Wakes: &w} }

func shellWake(since time.Time, due time.Duration, ended bool) Wake {
	k := Wake{Kind: "shell", Label: "make test", Since: rfc(since), Ended: ended}
	if due > 0 {
		k.Due = rfc(since.Add(due))
	}
	return k
}

// waitingTask runs a task's first turn to an idle end while the session
// holds wakes: the prompt's running edge, the set, and its idle record.
func (f *fixture) waitingTask(key string, wakes ...Wake) (Task, string, *Attempt) {
	f.t.Helper()
	tk := f.delegate(key, "brief "+key)
	ses := f.session(tk)
	a := f.start(ses)
	at := time.Now().UTC()
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at)}),
		wakesObs(ObservedWakes{Wakes: wakes, Cycle: CycleRunning, CycleAt: rfc(at)}))
	f.idle(ses, a)
	return tk, ses, a
}

func (f *fixture) idleDetails(taskID string) []string {
	var out []string
	for _, n := range f.notices() {
		if n.TaskID == taskID && n.Kind == NoticeIdle {
			out = append(out, n.Detail)
		}
	}
	return out
}

// Rule 1: a turn end with wakes keeps the task working with its waiting
// line and no notice; the prompt's own trailing idle edge changes nothing.
func TestWaitHoldsTheTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	since := time.Now().UTC().Add(-time.Minute)
	tk, ses, _ := f.waitingTask("k", shellWake(since, 10*time.Minute, false), Wake{Kind: "wakeup", Label: "check CI", Since: rfc(since), Due: rfc(since.Add(20 * time.Minute))})
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, 10*time.Minute, false)}, Cycle: CycleIdle, CycleAt: rfc(time.Now())}))
	got := f.state(tk.ID, Working)
	want := "Waiting for its own background work: shell 'make test' since " + clock(rfc(since)) + ", ends by " + clock(rfc(since.Add(10*time.Minute))) + "."
	if got.Waiting != want || got.Background == nil || got.Background.Since != rfc(since) || got.Idle != nil {
		t.Fatalf("waiting = %q, background %+v", got.Waiting, got.Background)
	}
	if d := f.idleDetails(tk.ID); len(d) != 0 {
		t.Fatalf("idle notices = %q", d)
	}
}

// ".720248Z" sorts before ".72Z" as text although it is later.
func TestWaitSinceComparesTimes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	monitor := Wake{Kind: "monitor", Label: "CI", Since: "2026-10-22T10:00:37.72Z", Due: "2026-10-22T10:10:37.72Z"}
	wakeup := Wake{Kind: "wakeup", Label: "check", Since: "2026-10-22T10:00:37.720248Z", Due: "2026-10-22T10:10:37Z"}
	tk, ses, _ := f.waitingTask("k", monitor, wakeup)
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{monitor, wakeup}, Cycle: CycleIdle, CycleAt: rfc(time.Now())}))
	if got := f.state(tk.ID, Working); got.Background == nil || got.Background.Since != monitor.Since {
		t.Fatalf("background = %+v", got.Background)
	}
}

// Rule 4: an ended task stays an owed wake: the wait holds while the
// record lists it, across edges, and ends when the record empties.
func TestOwedNotificationHolds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	since := time.Now().UTC()
	tk, ses, _ := f.waitingTask("k", shellWake(since, 0, true))
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, 0, true)}, Cycle: CycleIdle, CycleAt: rfc(time.Now())}))
	if got := f.state(tk.ID, Working); !strings.Contains(got.Waiting, "shell 'make test' since "+clock(rfc(since))+", ended.") {
		t.Fatalf("waiting = %q", got.Waiting)
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(time.Second))}))
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != "The turn ended without a report. Its background work ended. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task." {
		t.Fatalf("idle notices = %q", d)
	}
}

// Rules 2 and 3: a running edge after the turn's end is a cycle the
// session started; its wakes ending inside it change nothing, and its idle
// without a report and with no wake left is no-report.
func TestSelfStartedCycle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	since := time.Now().UTC()
	tk, ses, _ := f.waitingTask("k", shellWake(since, 0, false))
	ran := since.Add(time.Second)
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, 0, true)}, Cycle: CycleRunning, CycleAt: rfc(ran)}),
		wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(ran)}))
	got := f.state(tk.ID, Working)
	if got.Waiting != "Running on its own since "+clock(rfc(ran))+"." || got.Background.RunningSince != Stamp(ran) {
		t.Fatalf("waiting = %q %+v", got.Waiting, got.Background)
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(ran.Add(time.Second))}))
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != "The turn it started on its own ended without a report. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task." {
		t.Fatalf("idle notices = %q", d)
	}
}

// Rule 2: a report in the cycle completes the task with its result.
func TestReportInSelfStartedCycle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, ses, a := f.waitingTask("k", shellWake(time.Now().UTC(), 0, false))
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(time.Second))}))
	f.report(ses, a, "succeeded", true)
	f.state(tk.ID, Completed)
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
	if got := f.state(tk.ID, Completed); got.Background != nil {
		t.Fatalf("background = %+v", got.Background)
	}
	if k := kinds(f.notices()); k != "result " {
		t.Fatalf("notices = %q", k)
	}
}

// Rule 7: a no-report task whose session starts a cycle works again, its
// unread idle notice superseded; a canceled one stays canceled.
func TestNoReportResumesOnRunning(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now())}))
	if got := f.state(tk.ID, Working); !strings.HasPrefix(got.Waiting, "Running on its own since ") {
		t.Fatalf("waiting = %q", got.Waiting)
	}
	if d := f.idleDetails(tk.ID); len(d) != 0 {
		t.Fatalf("idle notices = %q", d)
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(time.Second))}))
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
	f.state(tk.ID, Canceled)
}

// Edges while the turn runs are the prompt's: they change nothing.
func TestPromptEdgesAreNotCycles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now())}),
		wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(time.Second))}))
	f.state(tk.ID, Working)
	f.idle(ses, a)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != "" {
		t.Fatalf("idle notices = %q", d)
	}
	// The next prompt's edges are its own, though the last edge before its
	// intent was the previous prompt's idle.
	f.message(tk.ID, "m1", "again", FollowUp)
	b := f.start(ses)
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
	f.idle(ses, b)
	if got := f.state(tk.ID, InputRequired+"/"+ReasonNoReport); got.Background != nil {
		t.Fatalf("background = %+v", got.Background)
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(3 * time.Second))}))
}

func TestClearedWakesEndTheWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, ses, _ := f.waitingTask("k", shellWake(time.Now().UTC(), 0, false))
	f.observe(ses, wakesObs(ObservedWakes{Reason: "the adapter exited"}))
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	want := "The turn ended without a report. Its background work cannot wake it: the adapter exited. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != want {
		t.Fatalf("idle notices = %q", d)
	}
}

// Rule 5: the wait ends at the latest declared end plus the grace, with no
// cycle since; a wake without a declared end holds it (rule 6).
func TestDeclaredWaitPassed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	since := time.Now().UTC()
	tk, ses, _ := f.waitingTask("k", shellWake(since, time.Minute, false), Wake{Kind: "wakeup", Label: "poll", Since: rfc(since), Due: rfc(since.Add(3 * time.Minute))})
	deadline := since.Add(5 * time.Minute)
	next, err := f.s.ExpireWaits(f.ctx, ses, since.Add(4*time.Minute), 2*time.Minute)
	if err != nil || !next.Equal(deadline) {
		t.Fatalf("next = %v %v, want %v", next, err, deadline)
	}
	f.state(tk.ID, Working)
	if next, err := f.s.ExpireWaits(f.ctx, ses, deadline, 2*time.Minute); err != nil || !next.IsZero() {
		t.Fatalf("next = %v %v", next, err)
	}
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	want := "The declared wait ended (wakeup 'poll' due " + clock(rfc(since.Add(3*time.Minute))) + ") and no turn started. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != want {
		t.Fatalf("idle notices = %q", d)
	}

	open, oses, _ := f.waitingTask("open", shellWake(since, time.Minute, false), Wake{Kind: "agent", Label: "review", Since: rfc(since)})
	if next, err := f.s.ExpireWaits(f.ctx, oses, since.Add(time.Hour), 2*time.Minute); err != nil || !next.IsZero() {
		t.Fatalf("open wait: next = %v %v", next, err)
	}
	if got := f.state(open.ID, Working); got.Background == nil || got.Background.Since != rfc(since) {
		t.Fatalf("open wait = %+v", got.Background)
	}
}

// A cycle after the latest declared end moves the deadline to its end:
// the session acted since.
func TestCycleAfterTheDueMovesTheDeadline(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	since := time.Now().UTC().Add(-time.Hour)
	tk, ses, _ := f.waitingTask("k", shellWake(since, time.Minute, false))
	end := since.Add(10 * time.Minute)
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, time.Minute, false)}, Cycle: CycleRunning, CycleAt: rfc(end.Add(-time.Minute))}))
	if next, err := f.s.ExpireWaits(f.ctx, ses, time.Now(), 2*time.Minute); err != nil || !next.IsZero() {
		t.Fatalf("running: next = %v %v", next, err)
	}
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, time.Minute, false)}, Cycle: CycleIdle, CycleAt: rfc(end)}))
	f.state(tk.ID, Working)
	if next, err := f.s.ExpireWaits(f.ctx, ses, end.Add(time.Minute), 2*time.Minute); err != nil || !next.Equal(end.Add(2*time.Minute)) {
		t.Fatalf("next = %v %v", next, err)
	}
}

// Rule 8: a waiting task holds its session: another task of the context
// waits (and a reject message to it is busy), its own message starts its
// next turn ahead of the other's, and a cancel acts at once.
func TestWaitHoldsTheSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := f.delegate("other", "other brief")
	ses := f.session(other)
	f.idle(ses, f.start(ses))
	f.state(other.ID, InputRequired+"/"+ReasonNoReport)
	tk := f.delegate("k", "brief k", func(d *Delegate) { d.ContextID = other.ContextID })
	a := f.start(ses)
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}}))
	f.idle(ses, a)
	f.state(tk.ID, Working)
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
		t.Fatalf("next = %+v %v", a, err)
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: other.ID, Key: "m0", Text: "now", WhenBusy: Reject}); err == nil {
		t.Fatal("a reject message to a task behind a wait was accepted")
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: other.ID, Key: "m2", Text: "later", WhenBusy: FollowUp}); err != nil {
		t.Fatal(err)
	}
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
		t.Fatalf("next = %+v %v", a, err)
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m1", Text: "go on", WhenBusy: Reject}); err != nil {
		t.Fatal(err)
	}
	a, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || a == nil || a.TaskID != tk.ID || a.Text != "message: go on" {
		t.Fatalf("next = %+v %v", a, err)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: a.ID, Turn: f.turns(ses) + 1})
	f.idle(ses, a)
	f.state(tk.ID, Working) // the session still holds the wake
	if c, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "enough"}); err != nil || c.State != Canceled {
		t.Fatalf("cancel = %s %v", c.State, err)
	}
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a == nil || a.TaskID != other.ID || a.Text != "message: later" {
		t.Fatalf("next = %+v %v", a, err)
	}
}

func TestReportNamesProcesses(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	detail := func(taskID string) string {
		var d string
		if err := f.s.db.QueryRow(`SELECT detail FROM notices WHERE task_id=? AND kind IN ('result','update')`, taskID).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	if d := detail(tk.ID); d != "" {
		t.Fatalf("before the listing: %q", d)
	}
	f.observe(ses, Observation{Kind: ObsReportProcesses, AttemptID: a.ID, Background: 2})
	if d := detail(tk.ID); d != "2 background processes still run; they stop when the context closes." {
		t.Fatalf("result detail = %q", d)
	}

	up := f.delegate("u", "brief u")
	useq := f.session(up)
	b := f.start(useq)
	f.idle(useq, b)
	if _, err := f.s.Notices(f.ctx, "orig", nil); err != nil {
		t.Fatal(err)
	}
	ack(t, f, up.ID, NoticeIdle)
	f.report(useq, b, "succeeded", true)
	f.observe(useq, Observation{Kind: ObsReportProcesses, AttemptID: b.ID, Background: 1})
	if d := detail(up.ID); d != "1 background process still runs; it stops when the context closes." {
		t.Fatalf("update detail = %q", d)
	}

	seen := f.delegate("s", "brief s")
	sses := f.session(seen)
	c := f.start(sses)
	f.report(sses, c, "succeeded", false)
	ack(t, f, seen.ID, NoticeResult)
	f.observe(sses, Observation{Kind: ObsReportProcesses, AttemptID: c.ID, Background: 1})
	if d := detail(seen.ID); d != "" {
		t.Fatalf("acknowledged notice changed: %q", d)
	}

	sent := f.delegate("d", "brief d")
	dses := f.session(sent)
	g := f.start(dses)
	f.report(dses, g, "succeeded", false)
	at := now()
	for _, q := range []string{
		`INSERT INTO digests(id,originator,phase,created_at,updated_at) VALUES('dgt_1','orig','sending','` + at + `','` + at + `')`,
		`INSERT INTO digest_notices(digest_id,notice_id,route_version) SELECT 'dgt_1',id,1 FROM notices WHERE task_id='` + sent.ID + `'`,
	} {
		if _, err := f.s.write(q); err != nil {
			t.Fatal(q, err)
		}
	}
	f.observe(dses, Observation{Kind: ObsReportProcesses, AttemptID: g.ID, Background: 1})
	if d := detail(sent.ID); d != "" {
		t.Fatalf("a notice in a digest changed: %q", d)
	}
}

func ack(t *testing.T, f *fixture, taskID, kind string) {
	t.Helper()
	if _, err := f.s.write(`UPDATE notices SET acked_at=? WHERE task_id=? AND kind=?`, now(), taskID, kind); err != nil {
		t.Fatal(err)
	}
}

// heldByCycle runs a task to a wait whose cycle raised an input: the
// prompt's turn ends with a wake, the session starts a cycle, and the
// cycle asks a question or requests an approval.
func (f *fixture) heldByCycle(key, input string) (Task, string, *Attempt) {
	f.t.Helper()
	tk, ses, a := f.waitingTask(key, shellWake(time.Now().UTC(), 0, false))
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}, Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(time.Second))}))
	switch input {
	case "question":
		f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?"})
	case "approval":
		f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1",
			ToolCall: raw(map[string]string{"toolCallId": "c1"}), Options: raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})}})
	}
	f.state(tk.ID, InputRequired+"/"+input)
	return tk, ses, a
}

func TestCycleInputHoldsTheSession(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"question", "approval"} {
		t.Run(input, func(t *testing.T) {
			f := newFixture(t)
			tk, ses, _ := f.heldByCycle("k", input)
			other := f.delegate("other", "other", func(d *Delegate) { d.ContextID = tk.ContextID })
			if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
				t.Fatalf("next = %+v %v", a, err)
			}
			if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m1", Text: "own", WhenBusy: Reject}); err == nil {
				t.Fatal("a reject message to a task whose cycle runs was accepted")
			}
			if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m2", Text: "own", WhenBusy: FollowUp}); err != nil {
				t.Fatal(err)
			}
			if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
				t.Fatalf("next with its own message = %+v %v", a, err)
			}
			if got := f.get(other.ID); got.State != Submitted {
				t.Fatalf("other = %s", got.State)
			}
			if got := f.get(tk.ID); got.Background == nil || got.Background.RunningSince == "" {
				t.Fatalf("background = %+v", got.Background)
			}
		})
	}
}

func TestBackgroundHoldsTheWorkspace(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"", "question"} {
		t.Run("hold"+input, func(t *testing.T) {
			f := newFixture(t)
			worker := f.delegate("w", "work", withWorktree)
			if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
				t.Fatal(err)
			}
			ws := f.session(worker)
			a := f.start(ws)
			f.observe(ws, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}}))
			f.idle(ws, a)
			if input != "" {
				f.observe(ws, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}, Cycle: CycleRunning, CycleAt: rfc(time.Now())}))
				f.ask(ws, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Q"})
				f.state(worker.ID, InputRequired+"/"+ReasonQuestion)
			}
			review := f.delegate("r", "review", func(d *Delegate) { joining(worker.Workspace)(d); d.Start = StartWorkspaceIdle })
			rs := f.session(review)
			if n := f.start(rs); n != nil {
				t.Fatal("the workspace was not held")
			}
			if w := f.get(review.ID).Waiting; !strings.Contains(w, worker.ID+" waits for its own background work") {
				t.Fatalf("waiting = %q", w)
			}
			f.observe(ws, wakesObs(ObservedWakes{Reason: "the adapter exited"}))
			if input != "" {
				f.ask(ws, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "cancel", By: "cancel"})
			}
			f.state(worker.ID, InputRequired+"/"+ReasonNoReport)
			if n := f.start(rs); n == nil {
				t.Fatal("the workspace was not released")
			}
		})
	}
}

func TestCycleInputCanCancel(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"question", "approval"} {
		t.Run(input, func(t *testing.T) {
			f := newFixture(t)
			tk, ses, a := f.heldByCycle("k", input)
			c, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop"})
			if err != nil || !c.CancelRequested || Terminal(c.State) {
				t.Fatalf("cancel = %s %v %v", c.State, c.CancelRequested, err)
			}
			ctl, err := f.s.Controls(f.ctx, ses)
			if err != nil || ctl.Cancel == nil || ctl.Cancel.ID != a.ID {
				t.Fatalf("controls cancel = %+v %v", ctl.Cancel, err)
			}
			// The host cancels the input, then the cycle ends.
			if input == "approval" {
				f.observe(ses, Observation{Kind: ObsApprovalDecided, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1", Outcome: "cancelled", By: "cancel"}})
			} else {
				f.ask(ses, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "cancel", By: "cancel"})
			}
			f.state(tk.ID, Working)
			f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}, Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
			f.state(tk.ID, Canceled)
			if ctl, err := f.s.Controls(f.ctx, ses); err != nil || ctl.Cancel != nil {
				t.Fatalf("controls cancel after = %+v %v", ctl.Cancel, err)
			}
		})
	}
	// The cycle ended before the cancel, its question still open: answering
	// the question settles the cancel inside it, once.
	{
		f := newFixture(t)
		tk, ses, _ := f.heldByCycle("k", "question")
		f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}, Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
		if c, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop"}); err != nil || c.State != Canceled {
			t.Fatalf("cancel = %s %v", c.State, err)
		}
		events, err := f.s.Events(f.ctx, tk.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range events {
			if e.Kind == "task.canceled" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("task.canceled events = %d", n)
		}
	}
	// The adapter's exit ends the cycle too.
	f := newFixture(t)
	tk, ses, a := f.heldByCycle("k", "approval")
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, wakesObs(ObservedWakes{Reason: "the adapter exited"}),
		Observation{Kind: ObsApprovalLost, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1"}})
	f.state(tk.ID, Canceled)
}

// The prompt's idle edge, then a running edge, then the prompt's turn end.
func TestEarlyCycleHoldsTheSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	at := time.Now().UTC()
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at)}),
		wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(at.Add(time.Second))}),
		wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at.Add(2 * time.Second))}))
	f.idle(ses, a)
	got := f.state(tk.ID, Working)
	if got.Background == nil || got.Background.RunningSince != Stamp(at.Add(2*time.Second)) {
		t.Fatalf("background = %+v", got.Background)
	}
	next := f.delegate("next", "next", func(d *Delegate) { d.ContextID = tk.ContextID })
	if n := f.start(ses); n != nil {
		t.Fatal("a task started while the cycle ran")
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(at.Add(3 * time.Second))}))
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if n := f.start(ses); n == nil || n.TaskID != next.ID {
		t.Fatalf("next = %+v", n)
	}
}

// A question of a cycle the session started holds the task; the cycle's
// end is still recorded, so after the answer, with no wake left, the task
// is no-report, never working without a bound.
func TestQuestionInACycle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, ses, a := f.waitingTask("k", shellWake(time.Now().UTC(), 0, false))
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(time.Second))}))
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "url", Message: "Sign in", URL: "https://example.com/login"})
	f.state(tk.ID, InputRequired+"/"+ReasonQuestion)
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
	f.state(tk.ID, InputRequired+"/"+ReasonQuestion)
	f.ask(ses, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "cancel", By: "cancel"})
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != "The turn it started on its own ended without a report. Its background work ended. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task." {
		t.Fatalf("idle notices = %q", d)
	}
}

// A cycle starts after a message's attempt is reserved and before its prompt
// is admitted.
func TestPromptDuringACycleHoldsOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	f.idle(ses, f.start(ses))
	f.message(tk.ID, "m1", "go on", FollowUp)
	next, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || next == nil {
		t.Fatal(next, err)
	}
	at := time.Now().UTC()
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at)}))
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: next.ID, Turn: f.turns(ses) + 1})
	f.idle(ses, next)
	got := f.state(tk.ID, Working)
	if got.Background == nil || got.Background.RunningSince != Stamp(at) {
		t.Fatalf("background = %+v", got.Background)
	}
	other := f.delegate("other", "other", func(d *Delegate) { d.ContextID = tk.ContextID })
	if n := f.start(ses); n != nil {
		t.Fatal("a task started while the cycle ran")
	}
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(at.Add(time.Second))}))
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if n := f.start(ses); n == nil || n.TaskID != other.ID {
		t.Fatalf("next = %+v", n)
	}
}

func TestReadNoticeKeepsItsDetail(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	ns, err := f.s.Notices(f.ctx, "orig", nil)
	if err != nil || len(ns) != 1 {
		t.Fatal(ns, err)
	}
	f.observe(ses, Observation{Kind: ObsReportProcesses, AttemptID: a.ID, Background: 2})
	again, err := f.s.Notices(f.ctx, "orig", nil)
	if err != nil || len(again) != 1 || again[0].ID != ns[0].ID || again[0].Detail != ns[0].Detail {
		t.Fatalf("a handed notice changed: %+v -> %+v (%v)", ns, again, err)
	}
}

func TestInputHoldInTheSnapshot(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"question", "approval"} {
		t.Run(input, func(t *testing.T) {
			f := newFixture(t)
			tk, _, _ := f.heldByCycle("k", input)
			if f.get(tk.ID).Background == nil {
				t.Fatal("the task view has no hold")
			}
			tasks, _, err := f.s.StatusTasks(f.ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range tasks {
				if x.ID == tk.ID {
					if x.Background == nil || !strings.HasPrefix(x.Waiting, "Running on its own since ") {
						t.Fatalf("snapshot row = %+v", x)
					}
					return
				}
			}
			t.Fatal("the held task is not in the snapshot")
		})
	}
}

// A record of no listed wake but some left out.
func TestOmittedWakesKeepTheWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, ses, _ := f.waitingTask("k", shellWake(time.Now().UTC(), 0, false))
	f.observe(ses, wakesObs(ObservedWakes{Omitted: 2}))
	got := f.state(tk.ID, Working)
	if got.Background == nil || got.Background.Omitted != 2 || !strings.HasSuffix(got.Waiting, "Waiting for its own background work: 2 not listed, their end unknown.") {
		t.Fatalf("view = %+v %q", got.Background, got.Waiting)
	}
	if d := f.idleDetails(tk.ID); len(d) != 0 {
		t.Fatalf("idle notices = %q", d)
	}
}
