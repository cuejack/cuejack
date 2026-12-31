package executor_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// sleepingExecutor delegates a task that ends without a report and waits
// until its executor sleeps; then the window becomes minutes units.
func sleepingExecutor(e *env, minutes int) service.Task {
	e.t.Helper()
	tk := e.delegate("hello")
	e.wait(tk, "no report", state("input-required/no-report"))
	e.eventually("the adapter asleep", func() bool {
		return count(e.hostDir(tk), host.RecAdapterSleep) == 1 && e.asleepInStatus(tk.ContextID)
	})
	e.setSleepAfter(minutes)
	return tk
}

func (e *env) setSleepAfter(minutes int) {
	e.t.Helper()
	s, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.UpdateSettings(e.ctx, service.Owner, service.SettingsPatch{Revision: &s.Revision, ExecutorSleepAfter: &minutes}); err != nil {
		e.t.Fatal(err)
	}
}

// readTask is the originator's read through the task tool: it asks for a
// pre-wake.
func (e *env) readTask(id string) service.TaskDetail {
	e.t.Helper()
	d, err := e.svc.Task(e.ctx, service.Agent, id, service.TaskQuery{Originator: "orig", Prewake: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) prewakes() map[string]host.PrewakeCount {
	e.t.Helper()
	st, err := e.svc.Status(e.ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		e.t.Fatal(err)
	}
	return st.Prewakes
}

func TestReadPrewakesAndSleepsAgain(t *testing.T) {
	e := sleepEnv(t, 2, "FAKE_ACP_RESUME=1")
	tk := sleepingExecutor(e, 100) // ten seconds
	dir := e.hostDir(tk)
	before := e.task(tk.ID)
	notices := noticeIDs(e.notices())
	read := time.Now()
	e.readTask(tk.ID)
	// It sleeps again five units (500 ms) later.
	e.eventually("the adapter pre-woken", func() bool {
		return count(dir, host.RecSettingsApplied) == 2 && count(dir, host.RecAdapterSleep) == 1 && !e.asleepInStatus(tk.ContextID)
	})
	if m := lastRecord(dir, host.RecAdapterPrewake); m != `{"signal":"read"}` {
		t.Fatalf("the pre-wake record: %s\n%s", m, e.dump(dir))
	}
	if e.prompts("hello") != 1 || count(dir, host.RecPromptIntent) != 1 {
		t.Fatalf("the pre-wake sent a prompt:\n%s", e.dump(dir))
	}
	e.eventually("asleep again", func() bool { return count(dir, host.RecAdapterSleep) == 2 })
	if d := time.Since(read); d > 5*time.Second {
		t.Fatalf("the pre-woken adapter slept again after %v, not after five units", d)
	}
	after := e.task(tk.ID)
	if after.State != before.State || after.Reason != before.Reason || !slices.Equal(after.Activity, before.Activity) {
		t.Fatalf("the task changed: %+v -> %+v", before, after)
	}
	for _, id := range noticeIDs(e.notices()) {
		if !slices.Contains(notices, id) {
			t.Fatalf("a notice came with the pre-wake: %s", kinds(e.notices()))
		}
	}
	e.eventually("the count", func() bool { return e.prewakes()[host.PrewakeRead] == host.PrewakeCount{Count: 1} })
}

func TestWorkDuringPrewakeUsesItsAdapter(t *testing.T) {
	e := sleepEnv(t, 2, "FAKE_ACP_RESUME=hold")
	tk := sleepingExecutor(e, 100)
	dir := e.hostDir(tk)
	e.readTask(tk.ID)
	e.eventually("the resume held", func() bool { _, err := os.Stat(filepath.Join(e.agent, "resume.wait")); return err == nil })
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:report"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(e.agent, "resume.release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "completed", state(task.Completed))
	if count(dir, host.RecAdapterStarted) != 2 || e.prompts("go on") != 1 {
		t.Fatalf("the work did not run once on the pre-woken adapter:\n%s", e.dump(dir))
	}
	e.eventually("the count", func() bool { return e.prewakes()[host.PrewakeRead] == host.PrewakeCount{Count: 1, Used: 1} })
}

func TestAwakeAndCodexExecutorsAreNotPrewoken(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			e := providerSleepEnv(t, 2, provider)
			if provider == "claude" {
				e.setSleepAfter(0)
			}
			tk := e.delegate("hello")
			e.wait(tk, "no report", state("input-required/no-report"))
			time.Sleep(500 * time.Millisecond) // past the window of two units
			e.readTask(tk.ID)
			time.Sleep(300 * time.Millisecond)
			dir := e.hostDir(tk)
			if count(dir, host.RecAdapterSleep) != 0 || count(dir, host.RecAdapterPrewake) != 0 || count(dir, host.RecAdapterStarted) != 1 {
				t.Fatalf("pre-woken:\n%s", e.dump(dir))
			}
			if p := e.prewakes(); len(p) != 0 {
				t.Fatalf("counts %v", p)
			}
		})
	}
}
