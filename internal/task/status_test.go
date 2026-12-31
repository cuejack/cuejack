package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

func TestStatusWaitingWorkOutsideWindow(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	old := f.delegate("old", "Synthetic peer task")
	other := f.fixture.delegate("unrelated", "Synthetic unrelated work")
	// Materialize a full newer page without workers, prompts or external state.
	_, err := f.s.exec(f.ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<500)
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
SELECT 'fixture-task-'||i,context_id,'unrelated','fixture-key-'||i,request_digest,profile,cwd,brief,'submitted',created_at,updated_at
FROM tasks,n WHERE id=?`, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	page, cut, err := f.s.StatusTasks(f.ctx, false)
	if err != nil || cut == 0 {
		t.Fatal(cut, err)
	}
	for _, tk := range page {
		if tk.ID == old.ID {
			t.Fatal("old task was not beyond the page")
		}
	}
	handles := []string{f.lead, f.p1}
	check := func(want bool) {
		t.Helper()
		got, err := f.s.StatusWaitingWork(f.ctx, handles)
		if err != nil || got[f.lead].Tasks > 0 != want || got[f.p1].Tasks > 0 != want {
			t.Fatal(got, err)
		}
	}
	check(true)
	// Claims do not erase the fact that this session originated the work.
	if _, err := f.s.exec(f.ctx, `UPDATE tasks SET route='claude:new-holder' WHERE id=?`, old.ID); err != nil {
		t.Fatal(err)
	}
	check(true)
	for _, state := range []string{Completed, Failed, Canceled, Rejected} {
		if _, err := f.s.exec(f.ctx, `UPDATE tasks SET state=? WHERE id=?`, state, old.ID); err != nil {
			t.Fatal(err)
		}
		check(false)
	}
	if _, err := f.s.StatusWaitingWork(f.ctx, make([]string, MaxRoster+1)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

// A snapshot's reads stay bounded with hundreds of ended tasks: every open
// and delivered task, and only the latest few others of each context, in a
// constant number of queries; closed contexts only on request.
func TestStatusReadsStayBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// 300 is the measured case (logged below). Under -race the same paths run
	// with 60: 300 took 29 s alone, a third of the package.
	ended := 300
	if testenv.Race {
		ended = 60
	}
	// done runs a task to a report and ends its turn, so the context's
	// next task can start.
	done := func(key string, edit ...func(*Delegate)) Task {
		tk := f.delegate(key, "brief "+key, edit...)
		session := f.session(tk)
		a := f.start(session)
		f.report(session, a, "succeeded", false)
		f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
		return tk
	}
	first := done("k0")
	same := func(d *Delegate) { d.ContextID = first.ContextID }
	ids := []string{first.ID}
	for i := 1; i < ended; i++ {
		ids = append(ids, done(fmt.Sprintf("k%d", i), same).ID)
	}
	// The ten oldest stay delivered; the rest are accepted. Each continuation
	// accepted the report before it, so the fixture takes the acceptance of
	// the ten oldest back.
	for _, id := range ids[10:] {
		if _, _, err := f.s.Accept(f.ctx, "orig", id); err != nil {
			t.Fatal(err)
		}
	}
	open := f.delegate("open", "Fix the parser\nwith details", same)
	if _, err := f.s.write(`UPDATE results SET accepted_at=NULL WHERE attempt_id IN (SELECT current_attempt FROM tasks WHERE id IN (SELECT value FROM json_each(?)))`,
		jsonList(ids[:10])); err != nil {
		t.Fatal(err)
	}
	running := f.start(f.session(open))
	other := done("other")
	if _, _, err := f.s.Accept(f.ctx, "orig", other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CloseContext(f.ctx, "orig", other.ContextID); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	tasks, more, err := f.s.StatusTasks(f.ctx, false)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	// Open first, then delivered, newest first; then the five newest
	// accepted: open and delivered tasks do not use up those five.
	if len(tasks) != 1+10+5 || more != 0 || tasks[0].ID != open.ID || tasks[0].State != Working || tasks[0].Brief != "Fix the parser\nwith details" {
		t.Fatalf("%d tasks, %d more: %+v", len(tasks), more, tasks[0])
	}
	for i, tk := range tasks[1:11] {
		if tk.ID != ids[9-i] || tk.State != Completed || tk.Accepted {
			t.Fatalf("delivered %d: %+v", i, tk)
		}
	}
	for i, tk := range tasks[11:] {
		if tk.ID != ids[ended-1-i] || !tk.Accepted {
			t.Fatalf("recent %d: %+v", i, tk)
		}
	}
	all, _, err := f.s.StatusTasks(f.ctx, true)
	// The closed context's accepted task is the newest ended one.
	if err != nil || len(all) != len(tasks)+1 || all[11].ID != other.ID {
		t.Fatal("a closed context's task with closed", len(all), err)
	}
	a, err := f.s.StatusAttention(f.ctx)
	if err != nil || a != (Attention{Delivered: 10}) {
		t.Fatal(a, err)
	}
	mark, err := f.s.StatusMark(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A streamed line alone does not move it; a turn end does.
	f.observe(f.session(open), Observation{Kind: ObsActivity, AttemptID: running.ID, Line: "message: still going"})
	if again, _ := f.s.StatusMark(f.ctx); again != mark {
		t.Fatal("an activity line moved the mark")
	}
	if tasks, _, _ := f.s.StatusTasks(f.ctx, false); tasks[0].Line != "message: still going" {
		t.Fatal("the latest line is not read", tasks[0])
	}
	f.observe(f.session(open), Observation{Kind: ObsTurnEnd, Turn: f.turnOf(running), StopReason: "end_turn"})
	if again, _ := f.s.StatusMark(f.ctx); again == mark {
		t.Fatal("the mark did not move on a journal import")
	}
	t.Logf("StatusTasks over %d tasks in one context: %d shown in %v", ended+2, len(tasks), took)
}

// The ledger keeps every closed context, so a snapshot's reads must not read
// their tasks: 3,000 closed contexts add to a read what a plain look at those
// contexts costs, times a few, not a look at 9,000 tasks. Each time is the
// best of 30, and the look is measured beside the reads, so a loaded machine
// slows both.
func TestStatusReadsSkipClosedContexts(t *testing.T) {
	f := newFixture(t)
	handle := f.peer("s1")
	done := f.finished("k1")
	if _, _, err := f.s.Accept(f.ctx, "orig", done.ID); err != nil {
		t.Fatal(err)
	}
	open := f.delegate("k2", "work")
	reads := map[string]func() error{
		"a plain look": func() error {
			var n int
			return f.s.db.QueryRowContext(f.ctx, `SELECT count(*) FROM contexts WHERE closed=0 AND kind<>''`).Scan(&n)
		},
		"StatusWaitingWork":    func() error { _, err := f.s.StatusWaitingWork(f.ctx, []string{handle}); return err },
		"StatusTasks":          func() error { _, _, err := f.s.StatusTasks(f.ctx, false); return err },
		"StatusAttention":      func() error { _, err := f.s.StatusAttention(f.ctx); return err },
		"StatusStoppedHolders": func() error { _, err := f.s.StatusStoppedHolders(f.ctx, false); return err },
		"StatusMark":           func() error { _, err := f.s.StatusMark(f.ctx); return err },
		"StatusSteps":          func() error { _, err := f.s.StatusSteps(f.ctx, []string{open.ContextID}); return err },
	}
	measure := func() map[string]time.Duration {
		best := map[string]time.Duration{}
		for range 30 {
			for name, read := range reads {
				start := time.Now()
				if err := read(); err != nil {
					t.Fatal(name, err)
				}
				if d := time.Since(start); best[name] == 0 || d < best[name] {
					best[name] = d
				}
			}
		}
		return best
	}
	small := measure()
	const closed = 3000
	for _, q := range []string{`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?1)
INSERT INTO contexts(id,originator,profile,provider,cwd,created_at,closed,closed_at)
SELECT 'ctx_old'||i,originator,profile,provider,cwd,created_at,1,created_at FROM contexts,n
WHERE id=(SELECT context_id FROM tasks WHERE id=?2)`, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?1), k(j) AS (VALUES(1),(2),(3))
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,current_attempt,created_at,updated_at)
SELECT 'task_old'||i||'_'||j,'ctx_old'||i,originator,'old'||i||'_'||j,request_digest,profile,cwd,brief,state,current_attempt,created_at,updated_at
FROM tasks,n,k WHERE id=?2`} {
		if _, err := f.s.write(q, closed, done.ID); err != nil {
			t.Fatal(err)
		}
	}
	large := measure()
	look := large["a plain look"]
	for name := range reads {
		added := large[name] - small[name]
		t.Logf("%s: %v, with %d closed contexts %v", name, small[name], closed, large[name])
		if added > 10*look {
			t.Errorf("%s: %d closed contexts add %v, a plain look at them takes %v: it reads their tasks", name, closed, added, look)
		}
	}
}

// A record that the host sends after its context closed stays on the task,
// and no session is said to have open work for it: the default task window
// leaves that task out too.
func TestWaitingWorkLeavesClosedContextsOut(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]Observation{
		"uncertain": {Kind: ObsRecovery, Verdict: PhaseUncertain},
		"approval":  {Kind: ObsApproval, Approval: &ObservedApproval{HostID: "h1"}},
		"question":  {Kind: ObsQuestion, Question: &ObservedQuestion{HostID: "q1", Mode: "form", Message: "m"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			handle := f.peer("s1")
			tk := f.delegate("k1", "work", func(d *Delegate) { d.Originator = "claude:s1" })
			session := f.session(tk)
			a := f.start(session)
			f.report(session, a, "succeeded", false)
			if _, _, err := f.s.Accept(f.ctx, "claude:s1", tk.ID); err != nil {
				t.Fatal(err)
			}
			// The turn still runs: the close asks only that the tasks ended.
			if c, err := f.s.CloseContext(f.ctx, "claude:s1", tk.ContextID); err != nil || !c.Closed {
				t.Fatal(c, err)
			}
			late.Turn = f.turnOf(a)
			f.observe(session, late)
			var waits bool
			if err := f.s.db.QueryRow(`SELECT `+taskWaits+` FROM tasks t WHERE t.id=?`, tk.ID).Scan(&waits); err != nil || !waits {
				t.Fatal("the late record is not one that waits", waits, err)
			}
			got, err := f.s.StatusWaitingWork(f.ctx, []string{handle})
			if err != nil || got[handle].Tasks != 0 {
				t.Fatal(got, err)
			}
			// Readable on the task all the same.
			switch name {
			case "uncertain":
				if x, err := attemptByID(f.ctx, f.s.db, a.ID); err != nil || x.Phase != PhaseUncertain {
					t.Fatal(x, err)
				}
			case "approval":
				if x, _, err := f.s.Approvals(f.ctx, "claude:s1", 0, false); err != nil || len(x) != 1 || x[0].TaskID != tk.ID {
					t.Fatal(x, err)
				}
			case "question":
				if x, _, err := f.s.Questions(f.ctx, "claude:s1", 0, false); err != nil || len(x) != 1 || x[0].TaskID != tk.ID {
					t.Fatal(x, err)
				}
			}
		})
	}
}

// The latest few are counted among the other tasks only: five accepted
// tasks and one open task are six shown. The cap counts every
// task it leaves out, open ones too.
func TestStatusRecentAreTheOthers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.finished("k0")
	same := func(d *Delegate) { d.ContextID = first.ContextID }
	ids := []string{first.ID}
	session := f.session(first)
	f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turns(session), StopReason: "end_turn"})
	for i := 1; i < 5; i++ {
		tk := f.delegate(fmt.Sprintf("k%d", i), "brief", same)
		a := f.start(session)
		f.report(session, a, "succeeded", false)
		f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
		ids = append(ids, tk.ID)
	}
	for _, id := range ids {
		if _, _, err := f.s.Accept(f.ctx, "orig", id); err != nil {
			t.Fatal(err)
		}
	}
	f.delegate("open", "brief", same)
	tasks, more, err := f.s.StatusTasks(f.ctx, false)
	if err != nil || len(tasks) != 6 || more != 0 || tasks[0].State != Submitted {
		t.Fatal(len(tasks), more, err)
	}
	for i := 0; i < MaxStatusTasks; i++ {
		f.delegate(fmt.Sprintf("o%d", i), "brief", same)
	}
	tasks, more, err = f.s.StatusTasks(f.ctx, false)
	if err != nil || len(tasks) != MaxStatusTasks || more != 501+5-MaxStatusTasks {
		t.Fatal(len(tasks), more, err)
	}
	for _, tk := range tasks {
		if tk.State != Submitted {
			t.Fatal("an ended task is shown before an open one", tk)
		}
	}
}

// A task on a paired machine is open from its request until that machine says
// it ended or the pairing ended, removed and revoked alike. Messages it did not
// read and inputs not given to it wait.
func TestWaitingWorkCountsTasksAndMessages(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"removed", "revoked"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			handle, other := f.peer("s1"), f.peer("s2")
			want := func(tasks, waiting int) {
				t.Helper()
				got, err := f.s.StatusWaitingWork(f.ctx, []string{handle})
				if err != nil || got[handle] != (WaitingWork{tasks, waiting}) {
					t.Fatalf("%+v %v, want %d %d", got, err, tasks, waiting)
				}
			}
			want(0, 0)
			f.send(SendIn{Sender: other, Recipient: handle, Key: "m1", Body: "hi"})
			want(0, 1)
			inputIn(t, f.s, handle, "i1", InputRecorded)
			want(0, 2)
			epoch := "hep_" + strings.Repeat("1", 32)
			if _, _, err := f.s.AddMachine(f.ctx, Machine{PairingID: "pai_one1", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:1",
				Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64)); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.MachinePaired(f.ctx, "pai_one1", "grant_1", epoch, Scopes{}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.s.CreateForward(f.ctx, "pai_one1", "claude:s1", "r1", "delegate", strings.Repeat("d", 64), time.Minute); err != nil {
				t.Fatal(err)
			}
			want(1, 2)
			if _, err := f.s.write(`UPDATE machines SET state=?`, end); err != nil {
				t.Fatal(err)
			}
			want(0, 2)
		})
	}
}

// Each task state counts by itself; an ended task counts while its current
// attempt is uncertain, and an earlier attempt never does.
func TestWaitingWorkCountsEachState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	handle := f.peer("s1")
	tk := f.delegate("k1", "work")
	f.start(f.session(tk))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.s.write(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE tasks SET originator='claude:s1',route=NULL WHERE id=?`, tk.ID)
	check := func(what string, want int) {
		t.Helper()
		got, err := f.s.StatusWaitingWork(f.ctx, []string{handle})
		if err != nil || got[handle].Tasks != want {
			t.Fatal(what, got, err)
		}
	}
	for _, c := range []struct {
		state, reason string
		ended         bool
	}{{Submitted, "", false}, {Working, "", false}, {InputRequired, ReasonNoReport, false},
		{Completed, "", true}, {Failed, "", true}, {Canceled, "", true}, {Rejected, "", true}} {
		exec(`UPDATE tasks SET state=?,reason=NULLIF(?,'') WHERE id=?`, c.state, c.reason, tk.ID)
		for _, phase := range []string{PhaseEnded, PhaseUncertain} {
			exec(`UPDATE attempts SET phase=? WHERE task_id=?`, phase, tk.ID)
			want := 1
			if c.ended && phase == PhaseEnded {
				want = 0
			}
			check(c.state+" "+phase, want)
		}
	}
	// The uncertain attempt is no longer the current one.
	exec(`UPDATE tasks SET current_attempt=NULL WHERE id=?`, tk.ID)
	check("earlier attempt", 0)
}
