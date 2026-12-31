package executor_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// An executor waiting on its own background work is still working
// (task-background.md): the end-to-end rules with the fake adapter's
// background directives (host-wakes.md).

// newProviderEnv is an env whose profile is the given provider's, so its
// hosts read the session's background work through that plugin.
func newProviderEnv(t *testing.T, provider string) *env {
	e := newEnv(t)
	e.shutdown()
	e.prof.Provider = provider
	if provider != "" {
		e.prof.Path = "/bin/echo" // never run: the fake adapter stands in
	}
	e.daemon()
	return e
}

func waiting(d service.TaskDetail) bool {
	return d.State == task.Working && d.Background != nil && len(d.Attempts) > 0 && d.Attempts[len(d.Attempts)-1].Idle
}

func (e *env) noticesOf(tk service.Task, kind string) []service.Notice {
	var out []service.Notice
	for _, n := range e.notices() {
		if n.TaskID == tk.ID && n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}

func (e *env) cycle() {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func TestWakeKeepsTaskWorking(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:wake-task=monitor:600000 fake:wakeup=600")
	d := e.wait(tk, "the wait", waiting)
	if !strings.HasPrefix(d.Waiting, "Waiting for its own background work: monitor 'fake monitor 0' since ") ||
		!strings.Contains(d.Waiting, ", ends by ") || !strings.Contains(d.Waiting, "; wakeup 'fake wakeup' due ") {
		t.Fatalf("waiting = %q", d.Waiting)
	}
	b := d.Background
	if len(b.Wakes) != 2 || b.Wakes[0].Kind != "monitor" || b.Wakes[0].Due == "" || b.Wakes[1].Kind != "wakeup" || b.Since != b.Wakes[0].Since ||
		b.RunningSince != "" || d.ReasonDetail != "" {
		t.Fatalf("background = %+v %q", b, d.ReasonDetail)
	}
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 0 {
		t.Fatalf("idle notices = %+v", n)
	}
	st, err := e.svc.Status(e.ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var shown *service.StatusTask
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, ag := range w.Agents {
				for i, x := range ag.Tasks {
					if x.TaskID == tk.ID && ag.Status == task.StatusWorking {
						shown = &ag.Tasks[i]
					}
				}
			}
		}
	}
	if shown == nil || shown.Waiting != d.Waiting || shown.Background == nil || len(shown.Background.Wakes) != 2 {
		t.Fatalf("snapshot task = %+v", shown)
	}
	page, err := e.svc.Tasks(e.ctx, service.Agent, service.TasksQuery{Originator: "orig", View: service.ViewBranches})
	if err != nil {
		t.Fatal(err)
	}
	var branch *service.BranchTask
	for _, b := range page.Branches {
		for i, x := range b.Tasks {
			if x.TaskID == tk.ID {
				branch = &b.Tasks[i]
			}
		}
	}
	if branch == nil || branch.Waiting != d.Waiting || branch.State != task.Working {
		t.Fatalf("branch task = %+v", branch)
	}
	list, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == task.KindExecutor && a.NativeKey == tk.ContextID {
			if st, why := a.ExecutorStatus(); st != task.StatusWorking || why == "" {
				t.Fatalf("executor status = %s %q", st, why)
			}
		}
	}
	c, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "stop waiting"})
	if err != nil || c.State != task.Canceled {
		t.Fatalf("cancel = %+v %v", c, err)
	}
}

// Rules 2 and 3: the session wakes by itself and reports in the cycle it
// started: the task completes with one result notice and no idle notice.
func TestSelfStartedCycleReports(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:wake-task=shell:600000 fake:cycle fake:cycle-report")
	e.wait(tk, "the wait", waiting)
	e.cycle()
	d := e.wait(tk, "the report", state(task.Completed))
	if d.Report == nil || !strings.Contains(d.Report.Summary, "cycle the session started by itself") {
		t.Fatalf("report = %+v", d.Report)
	}
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 0 {
		t.Fatalf("idle notices = %+v", n)
	}
	if n := e.noticesOf(tk, task.NoticeResult); len(n) != 1 {
		t.Fatalf("result notices = %+v", n)
	}
}

func TestSelfStartedCycleEndsWithoutReport(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:wake-task=shell:600000 fake:cycle")
	e.wait(tk, "the wait", waiting)
	e.cycle()
	d := e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	if d.Background != nil || d.Waiting != "" {
		t.Fatalf("view = %+v %q", d.Background, d.Waiting)
	}
	want := "The turn it started on its own ended without a report. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 1 || n[0].Detail != want {
		t.Fatalf("idle notices = %+v", n)
	}
}

func TestDeclaredWaitPassed(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.prof.Provider, e.prof.Path = "claude", "/bin/sh"
	e.waitGrace = 300 * time.Millisecond
	e.daemon()
	tk := e.delegate("fake:wake-task=monitor:700")
	d := e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	n := e.noticesOf(tk, task.NoticeIdle)
	if len(n) != 1 || !strings.HasPrefix(n[0].Detail, "The declared wait ended (monitor 'fake monitor 0' due ") ||
		!strings.HasSuffix(n[0].Detail, ") and no turn started. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task.") {
		t.Fatalf("idle notices = %+v (%s/%s)", n, d.State, d.Reason)
	}
}

// The ledger refuses the notice of an ended wait for a while; nothing else
// happens to the session, so only the driver's own retry gives it.
func TestAFailedWaitExpiryIsTriedAgain(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.prof.Provider, e.prof.Path = "claude", "/bin/sh"
	e.waitGrace = 300 * time.Millisecond
	e.daemon()
	dsn, err := ledgerdb.DSN(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER no_idle BEFORE INSERT ON notices WHEN NEW.kind='idle' BEGIN SELECT RAISE(ABORT,'no idle now'); END`); err != nil {
		t.Fatal(err)
	}
	tk := e.delegate("fake:wake-task=monitor:700")
	e.eventually("the refused notice", func() bool { return strings.Contains(e.logged.String(), "no idle now") })
	if _, err := db.Exec(`DROP TRIGGER no_idle`); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
}

// Section 4: a background process with no wake record is no-report, as
// before: a process is activity, not intent.
func TestProcessWithoutWakeIsNoReport(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:background")
	d := e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	if d.Background != nil || !strings.Contains(d.ReasonDetail, "1 background process still runs") {
		t.Fatalf("view = %+v %q", d.Background, d.ReasonDetail)
	}
}

func TestReportNoticeNamesProcesses(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:background-report")
	e.wait(tk, "the report", state(task.Completed))
	// The count follows the report as its own record; a read hands the
	// notice, so the test reads only after that record is in the ledger.
	e.eventually("the report's processes imported", func() bool {
		var seq int64
		for _, r := range records(e.hostDir(tk)) {
			if r.Type == host.RecReportProcesses {
				seq = r.Seq
			}
		}
		c, err := e.store.Context(e.ctx, tk.ContextID)
		if err != nil || seq == 0 {
			return false
		}
		s, err := e.store.Session(e.ctx, c.SessionID)
		return err == nil && s.JournalCursor >= seq
	})
	want := "1 background process still runs; it stops when the context closes."
	if n := e.noticesOf(tk, task.NoticeResult); len(n) != 1 || n[0].Detail != want {
		t.Fatalf("result notices = %+v", n)
	}
	pid := pidIn(t, filepath.Join(e.agent, "background.pid"))
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(tk)
	e.eventually("the background job stopped", func() bool { return syscall.Kill(pid, 0) != nil })
	plain := e.delegate("fake:report")
	e.wait(plain, "the report", state(task.Completed))
	if n := e.noticesOf(plain, task.NoticeResult); len(n) != 1 || n[0].Detail != "" {
		t.Fatalf("plain result notices = %+v", n)
	}
}

// Codex gives the edges; its turn end holds no wake.
func TestNoReportResumesOnRunning(t *testing.T) {
	e := newProviderEnv(t, "codex")
	tk := e.delegate("fake:codex-status")
	e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 1 {
		t.Fatalf("idle notices = %+v", n)
	}
	e.cycle()
	// The cycle superseded the unread idle notice; its own end gives one.
	want := "The turn it started on its own ended without a report. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	e.eventually("the self-started cycle's end", func() bool {
		n := e.noticesOf(tk, task.NoticeIdle)
		return e.task(tk.ID).Reason == task.ReasonNoReport && len(n) == 1 && n[0].Detail == want
	})
	events, err := e.store.Events(e.ctx, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var cycles int
	for _, ev := range events {
		if ev.Kind == "attempt.cycle.running" {
			cycles++
		}
	}
	if cycles != 1 {
		t.Fatalf("cycle events = %d", cycles)
	}
}

// A daemon restart keeps the wait: the wakes are in the ledger, and the
// host, which outlives the daemon, keeps journaling.
func TestWakesSurviveDaemonRestart(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:wake-task=agent:0 fake:cycle fake:cycle-report")
	before := e.wait(tk, "the wait", waiting)
	e.shutdown()
	e.daemon()
	d := e.task(tk.ID)
	if !waiting(d) || d.Waiting != before.Waiting || d.Background.Wakes[0].Kind != "agent" || d.Background.Wakes[0].Due != "" {
		t.Fatalf("after restart = %s %q %+v", d.State, d.Waiting, d.Background)
	}
	time.Sleep(200 * time.Millisecond) // a few driver passes: an open wait does not end by itself
	if d := e.task(tk.ID); !waiting(d) {
		t.Fatalf("open wait ended: %s/%s", d.State, d.Reason)
	}
	e.cycle()
	e.wait(tk, "the report", state(task.Completed))
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 0 {
		t.Fatalf("idle notices = %+v", n)
	}
}

func TestWaitingTaskTakesMessages(t *testing.T) {
	e := newProviderEnv(t, "claude")
	tk := e.delegate("fake:wake-task=shell:600000")
	e.wait(tk, "the wait", waiting)
	next := e.delegate("next task\nfake:report", func(d *service.DelegateRequest) { d.ContextID = tk.ContextID; d.Profile = "" })
	time.Sleep(200 * time.Millisecond) // a few driver passes
	if d := e.task(next.ID); d.State != task.Submitted {
		t.Fatalf("next task = %s", d.State)
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:report"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "the report", state(task.Completed))
	e.wait(next, "the next task's report", state(task.Completed))
}

func TestReportBeforeSlowListing(t *testing.T) {
	psDir, err := os.MkdirTemp("/tmp", "cj-ps-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(psDir) })
	// Only the first listing after the report call is slow, as the
	// reviewer's probe paused it: it returns once the host journaled the
	// stop evidence (or the test's state is gone), so a report journaled
	// after its listing would lose to the stop. The stop's own listing is
	// not slow.
	stub := "#!/bin/sh\nif rm \"$CJ_SLOW_PS\" 2>/dev/null; then\n" +
		"  while [ -d \"$CJ_HOSTS\" ] && ! cat \"$CJ_HOSTS\"/*/" + host.JournalFile + " 2>/dev/null | grep -q '\"type\":\"" + host.RecStopEvidence + "\"'; do sleep 0.05; done\n" +
		"fi\nexec /bin/ps \"$@\"\n"
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	e.shutdown()
	e.hostEnv = []string{"PATH=" + psDir + ":/usr/bin:/bin", "CJ_SLOW_PS=" + filepath.Join(e.agent, "ps.slow"), "CJ_HOSTS=" + filepath.Join(e.root, "hosts")}
	// The drain window must close while that listing is paused, and the
	// host ends a listing after 10 s (psTimeout), so the window is a time,
	// not a step bound: 5 s, far above the late report's own path (a
	// bridge process start, which under load took longer than 300 ms).
	e.drainMillis = 5000
	e.daemon()
	tk := e.delegate("fake:force-cancel fake:late=50 fake:ps-pause-at-report")
	e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if d.Report == nil || d.Report.Summary != "late report after forced cancel" {
		t.Fatalf("report = %+v", d.Report)
	}
}

func TestCancelStopsTheCycle(t *testing.T) {
	for _, tc := range []struct{ name, brief string }{
		{"permit", "fake:wake-task=shell:600000 fake:cycle fake:cycle-permit"},
		{"hang", "fake:wake-task=shell:600000 fake:cycle fake:cycle-hang"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newProviderEnv(t, "claude")
			tk := e.delegate(tc.brief)
			e.wait(tk, "the wait", waiting)
			e.cycle()
			e.wait(tk, "the cycle", func(d service.TaskDetail) bool {
				if tc.name == "permit" {
					return d.Reason == task.ReasonApproval
				}
				return d.Background != nil && d.Background.RunningSince != ""
			})
			if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "stop"}); err != nil {
				t.Fatal(err)
			}
			e.wait(tk, "canceled", state(task.Canceled))
			// The session goes on: the next task runs, on a new adapter
			// when the watchdog stopped the old one.
			next := e.delegate("next\nfake:report", inContext(tk))
			e.wait(next, "the next task's report", state(task.Completed))
		})
	}
}
