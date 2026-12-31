package executor_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// sleepEnv is a daemon whose sleep setting counts in units of 100 ms, with
// the window set to minutes units (0 is off).
// Its profile is Claude's: only a harness that announces its own work as
// wakes sleeps.
func sleepEnv(t *testing.T, minutes int, hostEnv ...string) *env {
	return providerSleepEnv(t, minutes, "claude", hostEnv...)
}

func providerSleepEnv(t *testing.T, minutes int, provider string, hostEnv ...string) *env {
	e := newEnv(t, hostEnv...)
	e.shutdown()
	e.sleepUnit = 100 * time.Millisecond
	e.prof.Provider = provider
	if provider != "" {
		e.prof.Path = "/bin/echo" // never run: the fake adapter stands in
	}
	e.daemon()
	s, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateSettings(e.ctx, service.Owner, service.SettingsPatch{Revision: &s.Revision, ExecutorSleepAfter: &minutes}); err != nil {
		t.Fatal(err)
	}
	return e
}

// asleepInStatus reports whether the status shows the context's executor
// asleep.
func (e *env) asleepInStatus(contextID string) bool {
	return e.statusRow(contextID).Asleep
}

// statusRow is the context's executor row in the owner's status.
func (e *env) statusRow(contextID string) service.StatusAgent {
	e.t.Helper()
	st, err := e.svc.Status(e.ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.ContextID == contextID {
					return a
				}
			}
		}
	}
	return service.StatusAgent{}
}

// awakeIs reports whether the driver, the owner's status and the agents
// read all give the context's idle executor the reason want.
func (e *env) awakeIs(contextID string, want host.AwakeReason) bool {
	e.t.Helper()
	if r := e.sleepers.Awake(contextID); r == nil || *r != want {
		return false
	}
	if r := e.statusRow(contextID); r.Status != task.StatusIdle || r.Awake == nil || *r.Awake != want {
		return false
	}
	list, err := e.svc.Agents(e.ctx, service.Agent, service.AgentsRequest{Originator: "orig", Scope: service.ScopeAll})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, a := range list.Agents {
		if a.Kind == task.KindExecutor && a.Awake != nil && *a.Awake == want {
			return true
		}
	}
	return false
}

func noticeIDs(ns []service.Notice) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.ID)
	}
	return out
}

// An idle executor with nothing owed sleeps after the window: its adapter
// stops, the status shows it asleep, and nothing else changes (no notice,
// the same task state and activity). A message to its task wakes it like
// one to an awake executor: the adapter resumes the session and the turn
// runs; the executor is no longer marked asleep once its prompt is admitted.
func TestIdleExecutorSleepsAndAMessageWakesIt(t *testing.T) {
	e := sleepEnv(t, 2, "FAKE_ACP_RESUME=1")
	tk := e.delegate("hello")
	before := e.wait(tk, "no report", state("input-required/no-report"))
	notices := noticeIDs(e.notices())
	dir := e.hostDir(tk)
	e.eventually("the adapter asleep", func() bool { return count(dir, host.RecAdapterSleep) == 1 && e.asleepInStatus(tk.ContextID) })
	after := e.task(tk.ID)
	if after.State != before.State || after.Reason != before.Reason || !slices.Equal(after.Activity, before.Activity) {
		t.Fatalf("the task changed by the sleep: %+v -> %+v", before, after)
	}
	for _, id := range noticeIDs(e.notices()) {
		if !slices.Contains(notices, id) {
			t.Fatalf("a notice came with the sleep: %s", kinds(e.notices()))
		}
	}
	// The woken turn is held until State/go, so the executor cannot sleep
	// again while it is checked.
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:report-on-go"}); err != nil {
		t.Fatal(err)
	}
	// The driver clears the mark when the host admits the prompt, before
	// it imports the turn: once the ledger knows the second attempt runs,
	// the mark is clear and the status shows the executor awake.
	e.eventually("the second attempt running", func() bool {
		a := e.task(tk.ID).Attempts
		return len(a) == 2 && a[1].Phase == task.PhaseRunning
	})
	if e.sleepers.Asleep(tk.ContextID) || e.asleepInStatus(tk.ContextID) {
		t.Fatal("the woken executor is still marked asleep while its turn runs")
	}
	if err := os.WriteFile(filepath.Join(e.agent, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "completed", state(task.Completed))
	if e.prompts("go on") != 1 || count(dir, host.RecAdapterStarted) != 2 {
		t.Fatalf("the message did not wake the adapter once:\n%s", e.dump(dir))
	}
	if m := lastRecord(dir, host.RecSessionLoaded); !strings.Contains(m, `"method":"session/resume"`) {
		t.Fatalf("the wake did not resume: %s", m)
	}
}

func TestClaudeExecutorSleepsWithoutANotice(t *testing.T) {
	e := providerSleepEnv(t, 2, "claude")
	tk := e.delegate("hello")
	before := e.wait(tk, "no report", state("input-required/no-report"))
	notices := noticeIDs(e.notices())
	dir := e.hostDir(tk)
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	e.eventually("the adapter asleep and the clear imported", func() bool {
		s, err := e.store.Session(e.ctx, c.SessionID)
		return err == nil && count(dir, host.RecAdapterSleep) == 1 && strings.Contains(lastRecord(dir, host.RecWakes), "the adapter exited") &&
			s.JournalCursor >= int64(len(records(dir)))
	})
	if d := e.task(tk.ID); d.State != before.State || d.Reason != before.Reason {
		t.Fatalf("the task changed by the sleep: %s/%s", d.State, d.Reason)
	}
	for _, id := range noticeIDs(e.notices()) {
		if !slices.Contains(notices, id) {
			t.Fatalf("a notice came with the sleep: %s", kinds(e.notices()))
		}
	}
}

// Work a Claude executor starts by itself while the sleep's session/close is
// held.
func TestSleepStoppedWorkIsTold(t *testing.T) {
	for _, c := range []struct{ name, brief string }{
		{"cycle", "fake:cycle fake:cycle-hang"},
		{"permission", "fake:cycle fake:cycle-permit fake:cycle-hang"},
		{"question", "fake:cycle fake:cycle-ask fake:cycle-hang"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := sleepEnv(t, 2, "FAKE_ACP_CLOSE=hold")
			tk := e.delegate(c.brief)
			e.wait(tk, "no report", state("input-required/no-report"))
			notices := noticeIDs(e.notices())
			dir := e.hostDir(tk)
			e.eventually("session/close held", func() bool { _, err := os.Stat(filepath.Join(e.agent, "close.wait")); return err == nil })
			if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			e.eventually("the cycle's work in the journal", func() bool {
				switch c.name {
				case "permission":
					return count(dir, host.RecApprovalRequested) == 1
				case "question":
					return count(dir, host.RecQuestionRequested) == 1
				}
				return strings.Contains(lastRecord(dir, host.RecWakes), `"running"`)
			})
			if err := os.WriteFile(filepath.Join(e.agent, "close.release"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			added := func() []service.Notice {
				var out []service.Notice
				for _, n := range e.notices() {
					if !slices.Contains(notices, n.ID) {
						out = append(out, n)
					}
				}
				return out
			}
			e.eventually("the line and the settled task", func() bool {
				d := e.task(tk.ID)
				return slices.Contains(d.Activity, host.SleepStoppedLine) && d.State == task.InputRequired && d.Reason == task.ReasonNoReport
			})
			time.Sleep(300 * time.Millisecond) // later imports add nothing
			got := added()
			if len(got) != 1 || got[0].Kind != task.NoticeInterrupted || !strings.Contains(got[0].Detail, "went to sleep and stopped work it had started on its own") ||
				!strings.Contains(got[0].Detail, "Executor fake-") || count(dir, host.RecSleepStoppedWork) != 1 {
				t.Fatalf("notices %+v\n%s", got, e.dump(dir))
			}
			if n := count(dir, host.RecAdapterStarted); n != 1 {
				t.Fatalf("the work ran again by itself: %d adapters", n)
			}
		})
	}
}

// The setting 0 turns sleep off: the adapter of an idle executor stays.
func TestSleepOff(t *testing.T) {
	e := sleepEnv(t, 0)
	tk := e.delegate("hello")
	e.wait(tk, "no report", state("input-required/no-report"))
	time.Sleep(time.Second) // ten units: five windows of the default
	if n := count(e.hostDir(tk), host.RecAdapterSleep); n != 0 || e.asleepInStatus(tk.ContextID) {
		t.Fatalf("the adapter slept %d times with the setting off", n)
	}
	// Off is the owner's choice: no reason shows.
	if r := e.sleepers.Awake(tk.ContextID); r != nil {
		t.Fatalf("awake with the setting off = %+v", r)
	}
}

// Work owed in the ledger keeps the adapter awake: a queued task for the
// context (here held by its disabled profile) waits for its turn.
func TestOwedWorkKeepsTheAdapter(t *testing.T) {
	e := sleepEnv(t, 1)
	// The second task is queued while the first still runs, so the window
	// never passes with nothing owed.
	tk := e.delegate("fake:report-on-go first")
	e.wait(tk, "working", state(task.Working))
	s, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateSettings(e.ctx, service.Owner, service.SettingsPatch{Revision: &s.Revision, Profiles: map[string]bool{"fake": false}}); err != nil {
		t.Fatal(err)
	}
	next := e.delegate("second", func(in *service.DelegateRequest) { in.ContextID = tk.ContextID })
	if err := os.WriteFile(filepath.Join(e.agent, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "completed", state(task.Completed))
	time.Sleep(time.Second) // ten windows
	if n := count(e.hostDir(tk), host.RecAdapterSleep); n != 0 {
		t.Fatalf("the adapter slept with a queued task:\n%s", e.dump(e.hostDir(tk)))
	}
	if d := e.task(next.ID); d.State != task.Submitted {
		t.Fatalf("the queued task is %s", d.State)
	}
	// Past the window, the driver keeps why.
	if r := e.sleepers.Awake(tk.ContextID); r == nil || *r != (host.AwakeReason{Kind: host.AwakeOwed}) {
		t.Fatalf("awake = %+v, want owed work", r)
	}
}

// A process left outside the adapter's group keeps the executor awake; a
// message then clears the reason, since a turn runs.
func TestBackgroundProcessShowsWhyAwake(t *testing.T) {
	e := sleepEnv(t, 2)
	tk := e.delegate("fake:background")
	e.wait(tk, "no report", state("input-required/no-report"))
	pid := waitPIDFile(t, filepath.Join(e.agent, "background.pid"))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	want := host.AwakeReason{Kind: host.AwakeBackground, Count: 1}
	e.eventually("the reason shown", func() bool { return e.awakeIs(tk.ContextID, want) })
	if n := count(e.hostDir(tk), host.RecAdapterSleep); n != 0 || syscall.Kill(pid, 0) != nil {
		t.Fatalf("the sleep stopped something: %d sleeps\n%s", n, e.dump(e.hostDir(tk)))
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:report-on-go"}); err != nil {
		t.Fatal(err)
	}
	e.eventually("the second attempt running", func() bool {
		a := e.task(tk.ID).Attempts
		return len(a) == 2 && a[1].Phase == task.PhaseRunning
	})
	if r := e.sleepers.Awake(tk.ContextID); r != nil {
		t.Fatalf("awake while a turn runs = %+v", r)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "completed", state(task.Completed))
}

// A process holds the adapter inside the window.
func TestNoReasonInsideTheWindow(t *testing.T) {
	e := sleepEnv(t, 100) // 10 s
	tk := e.delegate("fake:background")
	e.wait(tk, "no report", state("input-required/no-report"))
	pid := waitPIDFile(t, filepath.Join(e.agent, "background.pid"))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	time.Sleep(time.Second)
	if r := e.sleepers.Awake(tk.ContextID); r != nil || e.statusRow(tk.ContextID).Awake != nil {
		t.Fatalf("awake inside the window = %+v", r)
	}
}

func TestHarnessThatDoesNotSleepShowsWhy(t *testing.T) {
	c := providerSleepEnv(t, 2, "codex")
	ctk := c.delegate("hello")
	c.wait(ctk, "no report", state("input-required/no-report"))
	c.eventually("the harness reason", func() bool { return c.awakeIs(ctk.ContextID, host.AwakeReason{Kind: host.AwakeHarness}) })
}

// waitPIDFile waits up to 10 s for a pid file of the fake agent.
func waitPIDFile(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
			return pid
		}
	}
	t.Fatalf("no pid in %s", path)
	return 0
}

// A routine's task waits between its runs with nothing owed: the adapter
// sleeps, the task stays working without a notice, and the next run wakes
// it and runs in the same session.
func TestRoutineWaitSleepsAndItsNextRunWakes(t *testing.T) {
	e := sleepEnv(t, 2, "FAKE_ACP_RESUME=1")
	tk := e.delegate("check CI", func(in *service.DelegateRequest) {
		in.Title = "ci-watch"
		in.Routine = &service.RoutineRequest{Every: "1h", Zone: "UTC"}
	})
	dir := e.hostDir(tk)
	e.eventually("run 1 ended", func() bool { return count(dir, host.RecIdle) == 1 })
	notices := noticeIDs(e.notices())
	e.eventually("the adapter asleep", func() bool { return count(dir, host.RecAdapterSleep) == 1 && e.asleepInStatus(tk.ContextID) })
	if d := e.task(tk.ID); d.State != task.Working {
		t.Fatalf("the routine's task is %s/%s while it sleeps", d.State, d.Reason)
	}
	for _, id := range noticeIDs(e.notices()) {
		if !slices.Contains(notices, id) {
			t.Fatalf("a notice came with the sleep: %s", kinds(e.notices()))
		}
	}
	if _, err := e.svc.RunSchedule(e.ctx, service.Agent, "ci-watch", service.ScheduleRef{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.eventually("run 2 ended", func() bool { return count(dir, host.RecIdle) == 2 })
	if count(dir, host.RecAdapterStarted) != 2 || !strings.Contains(lastRecord(dir, host.RecSessionLoaded), `"method":"session/resume"`) {
		t.Fatalf("the run did not wake the adapter:\n%s", e.dump(dir))
	}
}

// lastRecord is the data of the journal's last record of typ, as text.
func lastRecord(dir, typ string) string {
	out := ""
	for _, r := range records(dir) {
		if r.Type == typ {
			out = string(r.Data)
		}
	}
	return out
}

// The dial fails, or the socket accepts and the hello fails; no work waits.
func TestUnobservedHostClearsTheReason(t *testing.T) {
	for _, dial := range []bool{false, true} {
		s, sl, cid := executor.HelloFailureCase(t, dial)
		svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{{Name: "fake"}}), nil)
		svc.SetSleepers(sl)
		list, err := svc.Agents(context.Background(), service.Agent, service.AgentsRequest{Originator: "orig", Scope: service.ScopeAll})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list.Agents {
			if a.Kind == task.KindExecutor && a.Awake != nil {
				t.Errorf("dial %v: agent row keeps %+v", dial, *a.Awake)
			}
		}
		st, err := svc.Status(context.Background(), service.Owner, service.StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					if a.ContextID == cid && a.Awake != nil {
						t.Errorf("dial %v: owner row keeps %+v", dial, *a.Awake)
					}
				}
			}
		}
		if r := sl.Awake(cid); r != nil {
			t.Fatalf("dial %v: the driver keeps %+v", dial, *r)
		}
	}
}

// A step that closes the session sends nothing after the close: the
// host exits after its answer, so a sleep check in the same step would
// meet its exit and log a failure for an expected end.
func TestCloseStepSendsNoSleep(t *testing.T) {
	e := sleepEnv(t, 2)
	tk := e.delegate("fake:background-report")
	e.wait(tk, "the report", state(task.Completed))
	pid := waitPIDFile(t, filepath.Join(e.agent, "background.pid"))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	// Each step past the window now asks the host to sleep, and the host
	// refuses for the background process.
	e.eventually("the reason shown", func() bool { return e.awakeIs(tk.ContextID, host.AwakeReason{Kind: host.AwakeBackground, Count: 1}) })
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(tk)
	// The session's driver reports a step's error before it reads the
	// session closed and ends: once it ended, every line it logs is in.
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	e.eventually("the session's driver ended", func() bool { return !e.spawned.running("session", c.SessionID) })
	if strings.Contains(e.logged.String(), "sleep:") {
		t.Fatalf("a sleep was sent after the close:\n%s", e.logged.String())
	}
}
