package executor_test

import (
	"flag"
	"fmt"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// cpuTime is the CPU time this process used so far.
func cpuTime(t *testing.T) time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		t.Fatal(err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

var (
	idleSessions = flag.Int("idle-sessions", 0, "sessions TestMeasureIdleSessions measures (0 skips it)")
	idlePad      = flag.Int("idle-pad", 0, "closed sessions TestMeasureIdleSessions adds to the ledger first, two tasks each")
	idleBusy     = flag.Int("idle-busy", 0, "sessions beside the idle ones whose turns stream a tool call every 100 ms")
)

// TestMeasureIdleSessions measures, with -idle-sessions N, how often the
// driver steps N open sessions whose hosts still run, at the default
// interval, and the CPU time the driver's process uses meanwhile. Half of
// the sessions' tasks completed; the others' turns ended without a report
// (an ended idle attempt). -idle-pad M first adds M closed sessions with
// two finished tasks each, so the ledger has the shape of a used one.
func TestMeasureIdleSessions(t *testing.T) {
	n := *idleSessions
	if n == 0 {
		t.Skip("-idle-sessions is not set")
	}
	e := newEnv(t)
	e.shutdown()
	padLedger(t, filepath.Join(e.root, "tasks.db"), *idlePad)
	e.interval = 200 * time.Millisecond
	e.daemon()
	var tasks []service.Task
	for i := 0; i < n; i++ {
		brief := fmt.Sprintf("fake:report please (%d)", i)
		if i%2 == 1 {
			brief = fmt.Sprintf("just answer (%d)", i)
		}
		tasks = append(tasks, e.delegate(brief))
	}
	for i, tk := range tasks {
		if i%2 == 1 {
			e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
		} else {
			e.wait(tk, "completed", state(task.Completed))
		}
	}
	var idle []string
	for _, tk := range tasks {
		c, err := e.store.Context(e.ctx, tk.ContextID)
		if err != nil {
			t.Fatal(err)
		}
		idle = append(idle, c.SessionID)
	}
	for i := 0; i < *idleBusy; i++ {
		e.wait(e.delegate(fmt.Sprintf("fake:drip=100 (%d)", i)), "running", state(task.Working))
	}
	idleSteps := func() int {
		n := 0
		for _, id := range idle {
			n += e.steps.of(id)
		}
		return n
	}
	time.Sleep(2 * time.Second) // settle
	window := 30 * time.Second
	steps, own, cpu := e.steps.total(), idleSteps(), cpuTime(t)
	time.Sleep(window)
	steps, own, cpu = e.steps.total()-steps, idleSteps()-own, cpuTime(t)-cpu
	t.Logf("idle sessions' own steps: %d (%.2f per session per second); busy sessions: %d", own, float64(own)/float64(n)/window.Seconds(), *idleBusy)
	t.Logf("%d idle sessions, %d padded, over %s: %d steps, %.2f steps per session per second, CPU %.2f s per minute (%.1f %% of a core)",
		n, *idlePad, window, steps, float64(steps)/float64(n)/window.Seconds(), cpu.Seconds()/window.Minutes(), 100*cpu.Seconds()/window.Seconds())
}

// padLedger adds n closed contexts and sessions to the ledger at path, each
// with two completed tasks of about 2.5 KB and one ended attempt per task,
// one task in 25 with a second attempt, half of them turns that ended
// without a report (idle): the shape of a used ledger.
func padLedger(t *testing.T, path string, n int) {
	t.Helper()
	if n == 0 {
		return
	}
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const at = "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`WITH RECURSIVE i(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM i WHERE n<?1)
INSERT INTO contexts(id,originator,profile,cwd,closed,created_at,closed_at) SELECT 'ctx_pad'||n,'pad','fake','/pad',1,'` + at + `','` + at + `' FROM i`,
		`INSERT INTO sessions(id,context_id,profile,cwd,state,created_at,closed_at,retired_at) SELECT 'ses_pad'||substr(id,8),id,'fake','/pad','closed','` + at + `','` + at + `','` + at + `' FROM contexts WHERE id LIKE 'ctx_pad%'`,
		`INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
SELECT 'task_pad'||k||'_'||substr(c.id,8),c.id,'pad','pad'||k||'_'||c.id,'d','fake','/pad',hex(randomblob(1250)),'completed','` + at + `','` + at + `'
FROM contexts c, (SELECT 1 AS k UNION ALL SELECT 2) WHERE c.id LIKE 'ctx_pad%'`,
		`INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,phase,host_turn,idle,created_at,ended_at)
SELECT 'att_'||t.id||'_'||g,t.id,g,'ses_pad'||substr(t.context_id,8),'n_'||t.id||'_'||g,'turn','ended',
  t.sequence*2+g,t.sequence%2,'` + at + `','` + at + `'
FROM tasks t, (SELECT 0 AS g UNION ALL SELECT 1) WHERE t.originator='pad' AND (g=0 OR t.sequence%25=0)`,
		`UPDATE tasks SET current_attempt=(SELECT id FROM attempts a WHERE a.task_id=tasks.id ORDER BY sequence DESC LIMIT 1) WHERE originator='pad'`,
	} {
		if _, err := db.Exec(q, n); err != nil {
			t.Fatalf("pad: %v\n%s", err, q)
		}
	}
}

// quiet waits until the session waits after a step that left no ledger
// wake pending (a step's own writes wake it once more) and the ledger
// imported its host's journal to the head, then fails if it steps within
// a window of twenty intervals in which its host recorded nothing (a
// window in which the host did record something is a change: it waits
// again). The window opens only if no step started while the head and
// the cursor were read, and its steps are counted before the head is read
// again, so a step the journal caused has its record in that head.
func (e *env) quiet(sessionID, dir, what string) {
	e.t.Helper()
	deadline := time.Now().Add(stepLimit)
	for ; time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		n := e.steps.of(sessionID)
		if !e.steps.waiting(sessionID) {
			continue
		}
		h0, err := hello(dir)
		if err != nil {
			e.t.Fatal(err)
		}
		s, err := e.store.Session(e.ctx, sessionID)
		if err != nil {
			e.t.Fatal(err)
		}
		if s.JournalCursor != h0.Head {
			continue // a record is still to be imported
		}
		if e.steps.of(sessionID) != n || !e.steps.waiting(sessionID) {
			continue // a step started meanwhile
		}
		time.Sleep(time.Second) // twenty intervals of 50 ms
		m := e.steps.of(sessionID)
		h1, err := hello(dir)
		if err != nil {
			e.t.Fatal(err)
		}
		switch {
		case m == n:
			return
		case h1.Head == h0.Head:
			e.t.Fatalf("%s: the session stepped %d times without a change", what, m-n)
		}
	}
	e.t.Fatalf("%s: the session never became quiet", what)
}

func TestSessionStepsOnlyOnChange(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("just answer")
	d := e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	dir := e.hostDir(tk)
	e.quiet(c.SessionID, dir, "a turn that ended without a report")

	h, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	l, err := host.Dial(filepath.Join(dir, host.SocketFile))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var res host.ReportResult
	if err := l.Call(e.ctx, host.MethodReport, host.ReportParams{Incarnation: h.Incarnation,
		Report: host.Report{AttemptID: d.AttemptID, Outcome: "succeeded", Summary: "late report"}}, &res); err != nil || !res.Late {
		t.Fatalf("report = %+v %v", res, err)
	}
	if got := e.wait(tk, "completed", state(task.Completed)); got.Report == nil || got.Report.Summary != "late report" {
		t.Fatalf("report = %+v", got.Report)
	}
	e.quiet(c.SessionID, dir, "a completed task")

	next := e.delegate("fake:report next", func(in *service.DelegateRequest) { in.Profile, in.ContextID = "", tk.ContextID })
	e.wait(next, "completed", state(task.Completed))
	e.quiet(c.SessionID, dir, "a second completed task")
}
