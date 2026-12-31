package executor_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/worktree"
)

// commitSetup commits script as the repository's worktree setup script,
// with a .gitignore for what it makes.
func (e *env) commitSetup(script string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Join(e.work, ".cuejack"), 0o700); err != nil {
		e.t.Fatal(err)
	}
	for name, body := range map[string]string{".gitignore": "node_modules/\n", worktree.SetupFile: script} {
		if err := os.WriteFile(filepath.Join(e.work, name), []byte(body), 0o600); err != nil {
			e.t.Fatal(err)
		}
	}
	git(e.t, e.work, "add", ".gitignore", worktree.SetupFile)
	git(e.t, e.work, "commit", "-q", "-m", "setup")
}

// setupState waits until the task's workspace records a setup in one of
// the states.
func (e *env) setupState(tk service.Task, want ...string) *service.Workspace {
	e.t.Helper()
	d := e.wait(tk, "setup "+strings.Join(want, "|"), func(d service.TaskDetail) bool {
		if d.Workspace == nil {
			return false
		}
		for _, s := range want {
			if strings.HasPrefix(d.Workspace.Setup, s) {
				return true
			}
		}
		return false
	})
	return d.Workspace
}

// gone waits for the pid in file (pidIn), then until no process has it.
func gone(t *testing.T, file string) {
	t.Helper()
	pid := pidIn(t, file)
	for deadline := time.Now().Add(testenv.Scale(5 * time.Second)); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
	}
	t.Fatalf("process %d still runs", pid)
}

func TestWorktreeSetupFromMainCheckout(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(filepath.Join(e.work, ".cuejack"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		filepath.Join(".git", "info", "exclude"): worktree.SetupFile + "\nmarker\n",
		worktree.SetupFile:                       "echo ignored > marker\n",
	} {
		if err := os.WriteFile(filepath.Join(e.work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tk := e.delegate("fake:report setup")
	e.wait(tk, "completed", state(task.Completed))
	w := e.setupState(tk, "ok in ")
	if !strings.HasSuffix(w.Setup, "; from the main checkout") {
		t.Fatalf("setup = %q", w.Setup)
	}
	if b, err := os.ReadFile(filepath.Join(w.Path, "marker")); err != nil || string(b) != "ignored\n" {
		t.Fatalf("marker = %q %v", b, err)
	}
	if n := e.prompts("Worktree setup: the main checkout's " + worktree.SetupFile + " ran before this turn and succeeded in "); n != 1 {
		t.Fatalf("%d first prompts say the setup succeeded", n)
	}
}

// The main checkout also has an uncommitted edit of the script.
func TestWorktreeSetup(t *testing.T) {
	e := newEnv(t)
	e.commitSetup(`mkdir -p node_modules
pwd > node_modules/pwd
printf '%s\n' "$CUEJACK_SOURCE_CHECKOUT" "$CUEJACK_WORKTREE" "$CUEJACK_BRANCH" "$` + roleEnv + `" > node_modules/env
echo installed
`)
	if err := os.Mkdir(filepath.Join(e.work, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.work, "sub", "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, e.work, "add", "sub/f")
	git(t, e.work, "commit", "-q", "-m", "sub")
	// Only the commit's script runs.
	if err := os.WriteFile(filepath.Join(e.work, worktree.SetupFile), []byte("exit 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tk := e.delegate("fake:report setup", func(r *service.DelegateRequest) { r.Cwd = filepath.Join(e.work, "sub") })
	e.wait(tk, "completed", state(task.Completed))
	w := e.setupState(tk, "ok in ")
	real := func(p string) string {
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if b, err := os.ReadFile(filepath.Join(w.Path, "node_modules", "pwd")); err != nil || strings.TrimSpace(string(b)) != real(w.Path) {
		t.Fatalf("setup ran in %q %v, not the worktree root", b, err)
	}
	b, err := os.ReadFile(filepath.Join(w.Path, "node_modules", "env"))
	if want := strings.Join([]string{real(e.work), w.Path, w.Branch, "host"}, "\n") + "\n"; err != nil || string(b) != want {
		t.Fatalf("setup env = %q %v, want %q", b, err, want)
	}
	log := filepath.Join(e.root, "workspaces", w.ID, "setup.log")
	if b, err := os.ReadFile(log); err != nil || !strings.HasPrefix(string(b), "installed\n") || !strings.Contains(string(b), "exit status 0") {
		t.Fatalf("setup log = %q %v", b, err)
	}
	if n := e.prompts("Worktree setup: the committed " + worktree.SetupFile + " ran before this turn and succeeded in "); n != 1 {
		t.Fatalf("%d first prompts say the setup succeeded", n)
	}
	events, err := e.svc.Events(e.ctx, service.Owner, tk.ID, 0)
	if err != nil || !hasEvent(events, "worktree.setup") {
		t.Fatalf("events = %+v %v", events, err)
	}
	// A next task in the context is not told again.
	next := e.delegate("fake:report next", inContext(tk))
	e.wait(next, "completed", state(task.Completed))
	if n := e.prompts("Worktree setup:"); n != 1 {
		t.Fatalf("%d prompts mention the setup", n)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if got := e.worktreeState(tk, task.WorkspaceRemoved); !strings.Contains(got.Detail, "node_modules") {
		t.Fatalf("cleanup = %+v", got)
	}
}

func TestWorktreeSetupFailure(t *testing.T) {
	e := newEnv(t)
	e.commitSetup("echo first\necho broken dependency >&2\nexit 7\n")
	tk := e.delegate("fake:report after failed setup")
	e.wait(tk, "completed", state(task.Completed))
	w := e.setupState(tk, "failed: exit 7 after ")
	if !strings.HasSuffix(w.Setup, "; from the commit; log "+filepath.Join(e.root, "workspaces", w.ID, "setup.log")) {
		t.Fatalf("setup = %q", w.Setup)
	}
	for _, text := range []string{"Worktree setup: the committed " + worktree.SetupFile + " failed (exit 7) after ", "broken dependency",
		"run the committed " + worktree.SetupFile + " yourself in the worktree root."} {
		if e.prompts(text) != 1 {
			t.Fatalf("the first prompt lacks %q", text)
		}
	}
}

// Without a script the setup is none and the turn says nothing; nothing
// else is recorded for a worktree found instead of created.
func TestWorktreeSetupNone(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report no setup")
	e.wait(tk, "completed", state(task.Completed))
	if w := e.setupState(tk, task.SetupNone); w.Setup != task.SetupNone {
		t.Fatalf("setup = %q", w.Setup)
	}
	if e.prompts("Worktree setup:") != 0 {
		t.Fatal("a prompt mentions a setup that does not exist")
	}
}

// A setup over its time limit is killed with its whole process group.
func TestWorktreeSetupTimeout(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.setupTimeout = 300 * time.Millisecond
	e.daemon()
	child := filepath.Join(e.root, "child.pid")
	e.commitSetup("sleep 60 &\necho $! > " + child + "\nwait\n")
	tk := e.delegate("fake:report after timeout")
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, "timed out after ")
	gone(t, child)
	if e.prompts("was stopped at its time limit after ") != 1 {
		t.Fatal("the first prompt does not say the setup timed out")
	}
}

func TestWorktreeSetupCanceled(t *testing.T) {
	e := newEnv(t)
	child := filepath.Join(e.root, "child.pid")
	e.commitSetup("sleep 60 &\necho $! > " + child + "\nwait\n")
	tk := e.delegate("fake:report never")
	e.setupState(tk, task.SetupRunning)
	e.eventually("the setup's child started", func() bool { _, err := os.Stat(child); return err == nil })
	e.cancel(tk)
	e.wait(tk, "canceled", state(task.Canceled))
	w := e.setupState(tk, task.SetupStopped)
	if !strings.Contains(w.Setup, "canceled") {
		t.Fatalf("setup = %q", w.Setup)
	}
	gone(t, child)
}

// Contexts that share a pending workspace run its setup once: the others
// wait for it, and each first turn gets its outcome.
func TestWorktreeSetupSharedRunsOnce(t *testing.T) {
	e := newEnv(t)
	runs := filepath.Join(e.root, "runs")
	e.commitSetup("echo run >> " + runs + "\nsleep 0.5\n")
	created, err := e.svc.CreateWorkspace(e.ctx, service.Agent, service.WorkspaceCreateRequest{Originator: "orig", Name: "shared", Cwd: e.work})
	if err != nil {
		t.Fatal(err)
	}
	a := e.delegate("fake:report a", func(r *service.DelegateRequest) { r.Workspace = created.Workspace.ID })
	b := e.delegate("fake:report b", func(r *service.DelegateRequest) { r.Workspace = created.Workspace.ID })
	for _, tk := range []service.Task{a, b} {
		e.wait(tk, "completed", state(task.Completed))
	}
	e.setupState(a, "ok in ")
	if got, err := os.ReadFile(runs); err != nil || string(got) != "run\n" {
		t.Fatalf("runs = %q %v", got, err)
	}
	if n := e.prompts("ran before this turn and succeeded"); n != 2 {
		t.Fatalf("%d first prompts say the setup succeeded", n)
	}
}

// pidIn reads the pid a setup script wrote to file, waiting for it.
func pidIn(t *testing.T, file string) int {
	t.Helper()
	for deadline := time.Now().Add(testenv.Scale(10 * time.Second)); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(file)
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 {
			return pid
		}
	}
	t.Fatalf("no pid in %s", file)
	return 0
}

// eventIndex is the position of the first event of kind, -1 for none.
func eventIndex(events []service.Event, kind string) int {
	for i, ev := range events {
		if ev.Kind == kind {
			return i
		}
	}
	return -1
}

// waitFor is a setup script line that waits, at most 30 s, until file
// exists, so a test decides when the script goes on.
func waitFor(file string) string {
	return fmt.Sprintf("i=0; while [ ! -e %s ] && [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done\n", file)
}

func touch(t *testing.T, file string) {
	t.Helper()
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// delegateStopped delegates a task while no driver runs: the test's own
// ledger and service, closed again.
func (e *env) delegateStopped(brief string) service.Task {
	e.t.Helper()
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer store.Close()
	svc := service.New(store, host.ProfilesConfig(plugins, []host.Profile{e.prof}), nil)
	svc.SetWorktreeRoot(filepath.Join(e.root, "worktrees"))
	tk, err := svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: brief, Cwd: e.work})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

// setupFile is a file of the workspace's setup directory.
func (e *env) setupFile(tk service.Task, name string) string {
	e.t.Helper()
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer store.Close()
	w, err := store.Workspace(e.ctx, tk.ContextID)
	if err != nil || w == nil {
		e.t.Fatalf("workspace = %v %v", w, err)
	}
	return filepath.Join(e.root, "workspaces", w.ID, name)
}

// noTurn checks that the task has no attempt yet.
func (e *env) noTurn(tk service.Task) {
	e.t.Helper()
	time.Sleep(300 * time.Millisecond)
	if d := e.task(tk.ID); d.State != task.Submitted || len(d.Attempts) != 0 {
		e.t.Fatalf("a turn started before the setup's outcome: %s, %d attempts", d.State, len(d.Attempts))
	}
}

func TestWorktreeSetupSurvivesDaemonCrash(t *testing.T) {
	e := newEnv(t)
	runs, shell, goOn := filepath.Join(e.root, "runs"), filepath.Join(e.root, "shell.pid"), filepath.Join(e.root, "go")
	e.commitSetup(fmt.Sprintf("echo run >> %s\necho $$ > %s\n", runs, shell) + waitFor(goOn) + "echo finished\n")
	e.shutdown()
	tk := e.delegateStopped("fake:report after crash")
	// The daemon's driver in its own process, killed during the setup.
	driver := exec.Command(e.bin, e.root)
	driver.Env = append(os.Environ(), roleEnv+"=driver", testenv.EnvOwned+"="+e.owned)
	if err := driver.Start(); err != nil {
		t.Fatal(err)
	}
	pid := pidIn(t, shell)
	if err := driver.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	driver.Wait()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the setup stopped with the daemon: %v", err)
	}
	e.daemon()
	e.setupState(tk, task.SetupRunning)
	e.noTurn(tk)
	touch(t, goOn)
	e.wait(tk, "completed", state(task.Completed))
	w := e.setupState(tk, "ok in ")
	if b, err := os.ReadFile(filepath.Join(e.root, "workspaces", w.ID, "setup.log")); err != nil || !strings.Contains(string(b), "finished") {
		t.Fatalf("log = %q %v", b, err)
	}
	events, err := e.svc.Events(e.ctx, service.Owner, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if set, turn := eventIndex(events, "worktree.setup"), eventIndex(events, "attempt.created"); set < 0 || turn < 0 || set > turn {
		t.Fatalf("worktree.setup at %d, attempt.created at %d: %+v", set, turn, events)
	}
	if b, err := os.ReadFile(runs); err != nil || string(b) != "run\n" {
		t.Fatalf("runs = %q %v", b, err)
	}
	if e.prompts("ran before this turn and succeeded") != 1 {
		t.Fatal("the first prompt does not say the setup succeeded")
	}
}

func TestWorktreeSetupShutdownStartsNoHost(t *testing.T) {
	e := newEnv(t)
	runs, shell, goOn := filepath.Join(e.root, "runs"), filepath.Join(e.root, "shell.pid"), filepath.Join(e.root, "go")
	e.commitSetup(fmt.Sprintf("echo run >> %s\necho $$ > %s\n", runs, shell) + waitFor(goOn))
	tk := e.delegate("fake:report after shutdown")
	pid := pidIn(t, shell)
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	e.shutdown()
	dir := filepath.Join(e.root, "hosts", c.SessionID)
	if _, err := os.Stat(filepath.Join(dir, host.SpecFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a host spec was written after the stop: %v", err)
	}
	if running, _ := host.Running(dir); running {
		t.Fatal("a host started after the stop")
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the daemon stop stopped the setup: %v", err)
	}
	touch(t, goOn)
	e.daemon()
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, "ok in ")
	if b, err := os.ReadFile(runs); err != nil || string(b) != "run\n" {
		t.Fatalf("runs = %q %v", b, err)
	}
}

// The supervisor is killed while the script's group runs.
func TestWorktreeSetupSupervisorKilled(t *testing.T) {
	e := newEnv(t)
	runs, shell, goOn := filepath.Join(e.root, "runs"), filepath.Join(e.root, "shell.pid"), filepath.Join(e.root, "go")
	e.commitSetup(fmt.Sprintf("echo run >> %s\necho $$ > %s\n", runs, shell) + waitFor(goOn))
	tk := e.delegate("fake:report after the supervisor")
	pid := pidIn(t, shell)
	e.signal(pidIn(t, e.setupFile(tk, worktree.SetupLockFile)), syscall.SIGKILL)
	w := e.setupState(tk, task.SetupRunning+": its supervisor was stopped, and the script's process group "+strconv.Itoa(pid)+" still runs")
	e.noTurn(tk)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the script's group was signalled: %v", err)
	}
	touch(t, goOn)
	e.wait(tk, "completed", state(task.Completed))
	if got := e.setupState(tk, task.SetupInterrupted); !strings.Contains(got.Setup, "the script's process group has ended") {
		t.Fatalf("setup = %q (was %q)", got.Setup, w.Setup)
	}
	if b, err := os.ReadFile(runs); err != nil || string(b) != "run\n" {
		t.Fatalf("runs = %q %v", b, err)
	}
	if e.prompts("was stopped: the setup supervisor stopped") != 1 {
		t.Fatal("the first prompt does not say the setup was stopped")
	}
}

// A supervisor killed after the script's group ended: interrupted at once,
// never run again.
func TestWorktreeSetupSupervisorKilledGroupGone(t *testing.T) {
	e := newEnv(t)
	runs, shell, goOn := filepath.Join(e.root, "runs"), filepath.Join(e.root, "shell.pid"), filepath.Join(e.root, "go")
	e.commitSetup(fmt.Sprintf("echo run >> %s\necho $$ > %s\n", runs, shell) + waitFor(goOn))
	e.shutdown()
	tk := e.delegateStopped("fake:report after both")
	driver := exec.Command(e.bin, e.root)
	driver.Env = append(os.Environ(), roleEnv+"=driver", testenv.EnvOwned+"="+e.owned)
	if err := driver.Start(); err != nil {
		t.Fatal(err)
	}
	pid := pidIn(t, shell)
	driver.Process.Kill()
	driver.Wait()
	// The supervisor dies, then its script ends.
	e.signal(pidIn(t, e.setupFile(tk, worktree.SetupLockFile)), syscall.SIGKILL)
	touch(t, goOn)
	for deadline := time.Now().Add(testenv.Scale(5 * time.Second)); !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the script's group did not end")
		}
	}
	e.daemon()
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, task.SetupInterrupted)
	if b, err := os.ReadFile(runs); err != nil || string(b) != "run\n" {
		t.Fatalf("runs = %q %v", b, err)
	}
}

// The script closes its descriptors and leaves a child in its group.
func TestWorktreeSetupGroupStoppedAtExit(t *testing.T) {
	e := newEnv(t)
	child := filepath.Join(e.root, "child.pid")
	e.commitSetup("exec 3>&- 4>&- 5>&- 9>&-\nsleep 60 </dev/null >/dev/null 2>&1 &\necho $! > " + child + "\n")
	tk := e.delegate("fake:report after leftovers")
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, "ok in ")
	gone(t, child)
}

// workspaceNow reads the task's workspace from the ledger while no driver
// runs.
func (e *env) workspaceNow(tk service.Task) task.Workspace {
	e.t.Helper()
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer store.Close()
	w, err := store.Workspace(e.ctx, tk.ContextID)
	if err != nil || w == nil {
		e.t.Fatalf("workspace = %v %v", w, err)
	}
	return *w
}

// shutdownWithin stops the driver, failing when it takes longer than d.
func (e *env) shutdownWithin(d time.Duration) {
	e.t.Helper()
	done := make(chan struct{})
	go func() { e.shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(testenv.Scale(d)):
		e.t.Fatalf("the driver did not stop within %s", d)
	}
}

func TestWorktreeSetupStopBeforeReady(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	e := newEnv(t, setupHoldEnv+"="+hold)
	runs := filepath.Join(e.root, "runs")
	e.commitSetup("echo run >> " + runs + "\n")
	tk := e.delegate("fake:report after a late supervisor")
	pidIn(t, hold+".reached")
	e.shutdownWithin(5 * time.Second)
	w := e.workspaceNow(tk)
	if w.Setup.State != task.SetupRunning {
		t.Fatalf("setup = %+v", w.Setup)
	}
	touch(t, hold)
	result := filepath.Join(e.root, "workspaces", w.ID, worktree.SetupResultFile)
	e.eventually("the late supervisor's result", func() bool { _, err := os.Stat(result); return err == nil })
	e.daemon()
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, "ok in ")
	if b, err := os.ReadFile(runs); err != nil || string(b) != "run\n" {
		t.Fatalf("runs = %q %v", b, err)
	}
}

// The same stop, but the next driver checks before the supervisor starts:
// the check writes interrupted, the turn starts, and the late supervisor
// finds the result and runs nothing.
func TestWorktreeSetupCheckBeforeALateSupervisor(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	e := newEnv(t, setupHoldEnv+"="+hold)
	runs := filepath.Join(e.root, "runs")
	e.commitSetup("echo run >> " + runs + "\n")
	tk := e.delegate("fake:report before a late supervisor")
	pid := pidIn(t, hold+".reached")
	e.shutdownWithin(5 * time.Second)
	e.daemon()
	e.wait(tk, "completed", state(task.Completed))
	if w := e.setupState(tk, task.SetupInterrupted); !strings.Contains(w.Setup, "before the script started") {
		t.Fatalf("setup = %q", w.Setup)
	}
	touch(t, hold)
	for deadline := time.Now().Add(testenv.Scale(10 * time.Second)); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the late supervisor did not exit")
		}
	}
	if _, err := os.Stat(runs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the late supervisor ran the setup: %v", err)
	}
}

// The supervisor exits before ready.
func TestWorktreeSetupStartFailure(t *testing.T) {
	for _, n := range []int{10, 1800} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			e := newEnv(t, setupFailEnv+"="+strconv.Itoa(n))
			e.commitSetup("echo never\n")
			tk := e.delegate("fake:report after a failed start")
			e.wait(tk, "completed", state(task.Completed))
			w := e.setupState(tk, "failed: the setup supervisor did not start")
			rec, err := e.store.Workspace(e.ctx, tk.ContextID)
			if err != nil || len(rec.Setup.Detail) > task.SetupDetailMax || !strings.Contains(rec.Setup.Tail, strings.Repeat("x", min(n, 1000))) {
				t.Fatalf("setup = %q, record %+v %v", w.Setup, rec.Setup, err)
			}
			if e.prompts("did not start") != 1 {
				t.Fatal("the first prompt does not say the setup did not start")
			}
		})
	}
}

// The tests' cleanup, which an early failure runs too, stops the setup's
// script group: through its supervisor (SIGTERM), or, when the supervisor
// was killed first, through the recorded group.
func TestSetupCleanupStopsTheScriptGroup(t *testing.T) {
	for _, killFirst := range []bool{false, true} {
		t.Run(strconv.FormatBool(killFirst), func(t *testing.T) {
			e := newEnv(t)
			child := filepath.Join(t.TempDir(), "child.pid")
			e.commitSetup("sleep 60 &\necho $! > " + child + "\nwait\n")
			tk := e.delegate("fake:report never")
			pid := pidIn(t, child)
			if killFirst {
				e.signal(pidIn(t, e.setupFile(tk, worktree.SetupLockFile)), syscall.SIGKILL)
			}
			e.cleanup()
			for deadline := time.Now().Add(testenv.Scale(5 * time.Second)); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("the setup's child %d survived the cleanup", pid)
				}
			}
		})
	}
}

func TestWorktreeSetupReadyDeadline(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	e := newEnv(t, setupHoldEnv+"="+hold)
	e.shutdown()
	e.setupStartWait = 200 * time.Millisecond
	e.daemon()
	runs := filepath.Join(e.root, "runs")
	e.commitSetup("echo run >> " + runs + "\n")
	tk := e.delegate("fake:report after the deadline")
	pid := pidIn(t, hold+".reached")
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, task.SetupInterrupted)
	touch(t, hold)
	for deadline := time.Now().Add(testenv.Scale(10 * time.Second)); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the late supervisor did not exit")
		}
	}
	if _, err := os.Stat(runs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the late supervisor ran the setup: %v", err)
	}
}

// Cleanup never signals a group that setup.group names but the fixture
// cannot prove its own: with a result, the setup's
// supervisor ended its group and nothing is sent; without one, a group
// whose leader was not recorded as the test's is an error, not a signal.
// The victim stands for an unrelated group that reused the id.
func TestSetupCleanupSkipsAStaleGroup(t *testing.T) {
	e := newEnv(t)
	e.commitSetup("echo done\n")
	tk := e.delegate("fake:report setup done")
	e.wait(tk, "completed", state(task.Completed))
	e.setupState(tk, "ok in ")
	victim := exec.Command("sleep", "30")
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { victim.Process.Kill(); victim.Wait() }()
	groupFile, resultFile := e.setupFile(tk, worktree.SetupGroupFile), e.setupFile(tk, worktree.SetupResultFile)
	if err := os.WriteFile(groupFile, []byte(strconv.Itoa(victim.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.stopSetups(); err != nil {
		t.Fatalf("cleanup of a finished setup: %v", err)
	}
	if err := syscall.Kill(-victim.Process.Pid, 0); err != nil {
		t.Fatalf("cleanup signalled the group a finished setup named: %v", err)
	}
	result, err := os.ReadFile(resultFile)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(resultFile)
	if err := e.stopSetups(); err == nil || !strings.Contains(err.Error(), "cannot be proven the test's; it was not signalled") {
		t.Fatalf("cleanup of an unproven group = %v", err)
	}
	if err := syscall.Kill(-victim.Process.Pid, 0); err != nil {
		t.Fatalf("cleanup signalled an unproven group: %v", err)
	}
	// Back as it was, for the test's own cleanup.
	if err := os.WriteFile(resultFile, result, 0o600); err != nil {
		t.Fatal(err)
	}
}
