package executor_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// withCodex makes the service's codex provider the fake agent, with the
// test binary as its codex `path`: its `app-server` is the scripted stub
// (codextest), and its CODEX_HOME the profile's own.
func withCodex(t *testing.T, e *env) string {
	t.Helper()
	home := filepath.Join(e.root, "codex-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"providers":{"codex":{"adapter":{"command":["` + e.bin + `"],"env":{"` + roleEnv + `":"agent","FAKE_ACP_STATE":"` + e.agent +
		`","CODEX_HOME":"` + home + `"}},"path":"` + e.bin + `","modes":["default","plan"]}},"profiles":[]}`
	file := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(plugins, file)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = map[string]harness.Catalog{"codex": {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}}}}
	e.shutdown()
	e.config = &cfg
	e.daemon()
	return home
}

func codexTask(in *service.DelegateRequest) { in.Profile, in.Provider = "", "codex" }

// codexDeletes are the thread/delete calls the stub got.
func (e *env) codexDeletes() []struct {
	ThreadID, CodexHome string
	Args                []string
} {
	var out []struct {
		ThreadID, CodexHome string
		Args                []string
	}
	b, _ := os.ReadFile(filepath.Join(e.agent, "codex-deletes.log"))
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var v struct {
			ThreadID, CodexHome string
			Args                []string
		}
		if json.Unmarshal([]byte(line), &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

// The fake adapter advertises session/delete.
func TestCodexDeletesThroughItsAppServer(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_DELETE=1")
	home := withCodex(t, e)
	tk := e.delegate("hello", codexTask)
	dir := e.hostDir(tk)
	e.idleThenClose(tk, nil)
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupDeleted {
		t.Fatalf("harness session = %+v", h)
	}
	calls := e.codexDeletes()
	if len(calls) != 1 || calls[0].CodexHome != home || calls[0].Args[len(calls[0].Args)-1] != "app-server" || e.deletes() != "" {
		t.Fatalf("thread/delete calls %+v, ACP deletes %q", calls, e.deletes())
	}
	if exists(filepath.Join(e.agent, calls[0].ThreadID+".json")) {
		t.Fatal("the thread is still there")
	}
	e.waitRetired(tk)
	if exists(dir) {
		t.Fatal("the deleted session kept its host directory")
	}
}

// Only the Codex that never answers gets a short bound: the bound covers
// the fake Codex's start, so the others wait under the default one.
func TestCodexDeleteOutcomes(t *testing.T) {
	for _, c := range []struct {
		name, env string
		before    func(e *env, thread string)
		cleanup   string
		detail    string
		// deleteMillis, when set, bounds the delete.
		deleteMillis int
	}{
		{"error", "FAKE_CODEX_DELETE=error", nil, task.CleanupKept, host.KeptHarnessError + ": Codex thread/delete failed (-32603)", 0},
		{"timeout", "FAKE_CODEX_DELETE=hang", nil, task.CleanupKept, host.KeptTimeout, 1500},
		{"archived", "", func(e *env, thread string) {
			if err := os.MkdirAll(filepath.Join(e.agent, "archived"), 0o700); err != nil {
				e.t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(e.agent, thread+".json"), filepath.Join(e.agent, "archived", thread+".json")); err != nil {
				e.t.Fatal(err)
			}
		}, task.CleanupDeleted, "", 0},
		{"not found", "", func(e *env, thread string) {
			if err := os.Remove(filepath.Join(e.agent, thread+".json")); err != nil {
				e.t.Fatal(err)
			}
		}, task.CleanupDeleted, codex.NoSuchThread, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.env)
			e.deleteMillis = c.deleteMillis
			withCodex(t, e)
			tk := e.delegate("hello", codexTask)
			var thread string
			e.idleThenClose(tk, func() {
				facts, _ := host.Inspect(e.hostDir(tk))
				thread = facts.SessionID
				if c.before != nil {
					c.before(e, thread)
				}
			})
			if h := e.cleanupOf(tk); h.Cleanup != c.cleanup || h.Detail != c.detail {
				t.Fatalf("harness session = %+v", h)
			}
			// The close returned at once and said the delete was pending;
			// the background queue tried twice when it did not delete.
			if dir := e.hostDir(tk); c.cleanup == task.CleanupKept {
				var reasons []string
				for _, r := range records(dir) {
					if r.Type == host.RecSessionKept {
						var v host.SessionCleanup
						_ = json.Unmarshal(r.Data, &v)
						reasons = append(reasons, v.Reason)
					}
				}
				if len(reasons) != 3 || reasons[0] != host.KeptDeferred {
					t.Fatalf("kept records %q", reasons)
				}
			}
			if c.name == "archived" && exists(filepath.Join(e.agent, "archived", thread+".json")) {
				t.Fatal("the archived thread is still there")
			}
		})
	}
}

// The context closes while no adapter runs (its host restarted).
func TestBackgroundDeleteAfterANoAdapterClose(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_DELETE=1")
	tk := e.delegate("fake:report please")
	e.wait(tk, "completed", state(task.Completed))
	dir := e.hostDir(tk)
	facts, _ := host.Inspect(dir)
	if _, err := e.svc.Accept(e.ctx, service.Agent, tk.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "turn ended", func(d service.TaskDetail) bool { return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded })
	// The host dies while no driver runs, so none starts it again before
	// the close; the next one finds no adapter.
	h, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.shutdown()
	e.signal(h.PID, syscall.SIGKILL)
	for deadline := time.Now().Add(testenv.Scale(10 * time.Second)); ; time.Sleep(20 * time.Millisecond) {
		if running, _ := host.Running(dir); !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the killed host still holds its lock")
		}
	}
	e.daemon()
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupDeleted {
		t.Fatalf("harness session = %+v", h)
	}
	if !strings.Contains(e.deletes(), facts.SessionID) {
		t.Fatalf("deletes = %q", e.deletes())
	}
	e.waitRetired(tk)
	if exists(dir) {
		t.Fatal("the deleted session kept its host directory")
	}
	if n := count(dir, host.RecSessionKept); n != 0 {
		t.Fatalf("records after removal: %d", n)
	}
}

func TestPurgeRefusesWhatTheListWouldNotOffer(t *testing.T) {
	e := newEnv(t) // the adapter has no session/delete at close
	yes := true
	kept, _ := e.closeDone(func(in *service.DelegateRequest) { in.KeepSession = &yes })
	old, _ := e.closeDone()
	e.waitRetired(kept)
	e.waitRetired(old)
	e.setKeep(old.ContextID, "NULL")
	e.hostEnv = append(e.hostEnv, "FAKE_ACP_DELETE=1")
	e.shutdown()
	e.daemon()
	keptID, oldID := e.sessionOf(kept), e.sessionOf(old)
	for _, id := range []string{keptID, oldID} {
		if _, err := e.svc.PurgeOne(e.ctx, service.Owner, id, service.PurgeRequest{ConfirmStopped: true}); service.CodeOf(err) != service.Conflict || !strings.Contains(err.Error(), "keeps its harness session") {
			t.Fatalf("purge of %s: %v", id, err)
		}
	}
	if e.deletes() != "" {
		t.Fatal("a refused purge deleted")
	}
}

// A purge whose delete-only host journaled the delete before the daemon
// stopped is finished by the next daemon: the driver imports the record
// and removes the directory; a retired session whose journal records the
// delete is reconciled by a purge without a second delete.
func TestInterruptedPurgeIsReconciled(t *testing.T) {
	e := newEnv(t)
	tk, dir := e.closeDone()
	other, otherDir := e.closeDone()
	e.waitRetired(tk)
	e.waitRetired(other)
	tkSession, otherSession := e.sessionOf(tk), e.sessionOf(other)
	e.shutdown()
	// What a purge does before its daemon dies: the session's retirement
	// cleared, then the delete-only host journals the delete.
	store := e.openStore()
	if err := store.Unretire(e.ctx, tkSession); err != nil {
		t.Fatal(err)
	}
	store.Close()
	e.deleteOnly(dir, "FAKE_ACP_DELETE=1")
	e.deleteOnly(otherDir, "FAKE_ACP_DELETE=1") // its session stays retired
	e.daemon()
	e.wait(tk, "imported after the restart", func(d service.TaskDetail) bool {
		return d.HarnessSession != nil && d.HarnessSession.Cleanup == task.CleanupDeleted
	})
	e.waitRetired(tk)
	if exists(dir) {
		t.Fatal("the deleted session kept its host directory")
	}
	before := strings.Count(e.deletes(), "\n")
	got, err := e.svc.PurgeOne(e.ctx, service.Owner, otherSession, service.PurgeRequest{})
	if err != nil || got.Cleanup != task.CleanupDeleted || !got.Reconcile || exists(otherDir) {
		t.Fatalf("reconcile = %+v %v", got, err)
	}
	if n := strings.Count(e.deletes(), "\n"); n != before {
		t.Fatalf("the reconcile deleted again: %d deletes, was %d", n, before)
	}
}

// A purge whose caller leaves stops its delete-only host with SIGTERM, which
// stops and reaps the adapter it started.
func TestCanceledPurgeStopsItsAdapter(t *testing.T) {
	e := newEnv(t)
	tk, dir := e.closeDone()
	e.waitRetired(tk)
	e.hostEnv = append(e.hostEnv, "FAKE_ACP_DELETE=1", "FAKE_ACP_BLOCK_INIT=1")
	e.shutdown()
	e.daemon()
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() {
		_, err := e.purger.Purge(ctx, e.sessionOf(tk), false)
		done <- err
	}()
	wait := filepath.Join(e.agent, "init.wait")
	deadline := time.Now().Add(20 * time.Second)
	for !exists(wait) {
		if time.Now().After(deadline) {
			t.Fatal("the delete-only adapter never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	pid := 0
	for _, r := range records(dir) {
		if r.Type == host.RecAdapterStarted {
			var v struct{ PID int }
			_ = json.Unmarshal(r.Data, &v)
			pid = v.PID
		}
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a canceled purge reported success")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the canceled purge did not end")
	}
	if pid == 0 || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("the delete-only adapter %d outlived its host", pid)
	}
	if s, _ := e.store.Session(e.ctx, e.sessionOf(tk)); !s.Retired || s.CleanupDetail != host.KeptStopped {
		t.Fatalf("session = %+v", s)
	}
}

// idleThenClose waits for the task's turn to end without a report (a Codex
// executor here has no bridge to report through), runs before, and cancels
// the task with its context's close.
func (e *env) idleThenClose(tk service.Task, before func()) {
	e.t.Helper()
	e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.State == task.InputRequired })
	if before != nil {
		before()
	}
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "done", Close: true}); err != nil {
		e.t.Fatal(err)
	}
}

func TestPendingDeleteIsRequeuedAtStart(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_DELETE=1")
	// A context that keeps its session closes without a try.
	yes := true
	tk, dir := e.closeDone(func(in *service.DelegateRequest) { in.KeepSession = &yes })
	e.waitRetired(tk)
	e.shutdown()
	// As a daemon that stopped before its queue ran leaves a context that
	// asked for deletion: the close's pending record imported, no try yet.
	e.setKeep(tk.ContextID, "0")
	e.appendRecord(dir, host.RecSessionKept, host.SessionCleanup{Reason: host.KeptDeferred})
	e.setCleanup(tk.ContextID, task.CleanupPending, host.KeptDeferred)
	e.daemon()
	e.wait(tk, "deleted after the restart", func(d service.TaskDetail) bool {
		return d.HarnessSession != nil && d.HarnessSession.Cleanup == task.CleanupDeleted
	})
	e.waitRetired(tk)
	if exists(dir) {
		t.Fatal("the deleted session kept its host directory")
	}
}

// lastCleanup is the journal's latest cleanup record and the count of the
// automatic tries that ended (host.SessionCleanup.AutoTry).
func lastCleanup(dir string) (last host.SessionCleanup, tries int) {
	for _, r := range records(dir) {
		if r.Type != host.RecSessionDeleted && r.Type != host.RecSessionKept {
			continue
		}
		last = host.SessionCleanup{}
		_ = json.Unmarshal(r.Data, &last)
		if last.AutoTry() {
			tries++
		}
	}
	return last, tries
}

// cleanupRow reads the cleanup state and try count of a context's session
// from the ledger file.
func (e *env) cleanupRow(contextID string) (state string, tries int) {
	e.t.Helper()
	db, err := testenv.OpenLedger(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT cleanup,cleanup_tries FROM sessions WHERE context_id=?`, contextID).Scan(&state, &tries); err != nil {
		e.t.Fatal(err)
	}
	return state, tries
}

// appendRecord appends a record to a journal no host holds.
func (e *env) appendRecord(dir, typ string, data any) {
	e.t.Helper()
	raw, _ := json.Marshal(data)
	b, _ := json.Marshal(host.Record{Seq: int64(len(records(dir)) + 1), At: time.Now().UTC().Format(time.RFC3339Nano), Type: typ, Data: raw})
	f, err := os.OpenFile(filepath.Join(dir, host.JournalFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		e.t.Fatal(err)
	}
}

// withoutEnv drops the host environment's variable name.
func (e *env) withoutEnv(name string) {
	var out []string
	for _, kv := range e.hostEnv {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	e.hostEnv = out
}

// waitCodexDeletes waits until the stub has had n thread/delete calls.
func (e *env) waitCodexDeletes(n int) {
	e.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); len(e.codexDeletes()) < n; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatalf("thread/delete calls %d, want %d", len(e.codexDeletes()), n)
		}
	}
}

// A daemon stop during an automatic thread/delete interrupts it
// (KeptInterrupted, not counted as a try); the next daemon tries again from
// the journal and deletes.
func TestRestartDuringAnAutomaticDelete(t *testing.T) {
	e := newEnv(t, "FAKE_CODEX_DELETE=hang")
	withCodex(t, e)
	tk := e.delegate("hello", codexTask)
	dir := e.hostDir(tk)
	e.idleThenClose(tk, nil)
	e.waitCodexDeletes(1)
	e.shutdown()
	if last, tries := lastCleanup(dir); last.Reason != host.KeptInterrupted || !last.Auto || tries != 0 {
		t.Fatalf("after the stop: %+v, %d tries", last, tries)
	}
	e.withoutEnv("FAKE_CODEX_DELETE")
	e.daemon()
	e.wait(tk, "deleted after the restart", func(d service.TaskDetail) bool {
		return d.HarnessSession != nil && d.HarnessSession.Cleanup == task.CleanupDeleted
	})
	e.waitRetired(tk)
	if exists(dir) || len(e.codexDeletes()) != 2 {
		t.Fatalf("directory left %v, thread/delete calls %d", exists(dir), len(e.codexDeletes()))
	}
}

// A first failed automatic try survives a restart: after it, the second
// try runs (the one a stop interrupted does not count), and no third.
func TestRestartAfterAFailedAutomaticTry(t *testing.T) {
	e := newEnv(t, "FAKE_CODEX_DELETE=error-then-hang")
	withCodex(t, e)
	tk := e.delegate("hello", codexTask)
	dir := e.hostDir(tk)
	e.idleThenClose(tk, nil)
	e.waitCodexDeletes(2) // the first failed, the second hangs
	e.shutdown()
	if last, tries := lastCleanup(dir); last.Reason != host.KeptInterrupted || tries != 1 {
		t.Fatalf("after the stop: %+v, %d tries", last, tries)
	}
	if state, tries := e.cleanupRow(tk.ContextID); state != task.CleanupPending || tries != 1 {
		t.Fatalf("ledger after the stop: %q, %d tries", state, tries)
	}
	e.withoutEnv("FAKE_CODEX_DELETE")
	e.hostEnv = append(e.hostEnv, "FAKE_CODEX_DELETE=error")
	e.daemon()
	e.waitCodexDeletes(3)
	e.wait(tk, "kept after the second try", func(d service.TaskDetail) bool {
		_, tries := lastCleanup(dir)
		return tries == 2 && d.HarnessSession != nil && d.HarnessSession.Cleanup == task.CleanupKept &&
			strings.HasPrefix(d.HarnessSession.Detail, host.KeptHarnessError)
	})
	time.Sleep(time.Second) // passes come every 50 ms: a third try would show
	if n := len(e.codexDeletes()); n != 3 {
		t.Fatalf("thread/delete calls %d, want 3", n)
	}
	if !exists(dir) {
		t.Fatal("the kept session lost its host directory")
	}
}

// A queued automatic try whose session the owner purged meanwhile (the
// owner's canceled purge, KeptStopped, is now its latest outcome) is
// dropped when its slot frees: the fresh facts decide at dispatch.
func TestQueuedAutomaticDeleteYieldsToTheOwner(t *testing.T) {
	e := newEnv(t, "FAKE_CODEX_DELETE=barrier")
	withCodex(t, e)
	var tasks []service.Task
	for i, brief := range []string{"hello one", "hello two", "hello three"} {
		tk := e.delegate(brief, codexTask)
		e.idleThenClose(tk, nil)
		tasks = append(tasks, tk)
		if i == 1 {
			e.waitCodexDeletes(2) // both slots held at the barrier
		}
	}
	third := tasks[2]
	e.waitRetired(third)
	dir := e.hostDir(third)
	facts, _ := host.Inspect(dir)
	calls := func() int {
		n := 0
		for _, c := range e.codexDeletes() {
			if c.ThreadID == facts.SessionID {
				n++
			}
		}
		return n
	}
	if calls() != 0 {
		t.Fatal("the third ran while both slots were held")
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.PurgeOne(ctx, service.Owner, e.sessionOf(third), service.PurgeRequest{})
		done <- err
	}()
	for deadline := time.Now().Add(30 * time.Second); calls() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the owner's purge never reached thread/delete")
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a canceled purge reported success")
	}
	if last, _ := lastCleanup(dir); last.Reason != host.KeptStopped || last.Auto {
		t.Fatalf("after the owner's cancel: %+v", last)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "codex-release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks[:2] {
		e.wait(tk, "deleted", func(d service.TaskDetail) bool {
			return d.HarnessSession != nil && d.HarnessSession.Cleanup == task.CleanupDeleted
		})
	}
	// A fresh driver pass: a new session wakes the loop, whose retries
	// back off up to 5 s.
	e.delegate("hello four", codexTask)
	time.Sleep(time.Second)
	if n := calls(); n != 1 {
		t.Fatalf("thread/delete calls for the third: %d, want only the owner's", n)
	}
	d := e.task(third.ID)
	if d.HarnessSession == nil || d.HarnessSession.Cleanup != task.CleanupKept || d.HarnessSession.Detail != host.KeptStopped || !exists(dir) {
		t.Fatalf("third = %+v, directory %v", d.HarnessSession, exists(dir))
	}
}

// deleteOnly runs the delete-only host on dir, as a purge does.
func (e *env) deleteOnly(dir string, extra ...string) {
	e.t.Helper()
	cmd := exec.Command(e.bin, "__host", "--dir", dir, "--delete")
	cmd.Env = append(append(append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned), e.hostEnv...), extra...)
	if out, err := cmd.CombinedOutput(); err != nil {
		e.t.Fatalf("delete-only host: %v %s", err, out)
	}
}

func TestPurgeSizesWithEachSessionsProfile(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_UUID=1")
	homeA := withCodex(t, e)
	homeB := filepath.Join(e.root, "codex-home-b")
	if err := os.MkdirAll(homeB, 0o700); err != nil {
		t.Fatal(err)
	}
	adapter := `{"command":["` + e.bin + `"],"env":{"` + roleEnv + `":"agent","FAKE_ACP_STATE":"` + e.agent + `"`
	body := `{"providers":{"codex":{"adapter":` + adapter + `,"CODEX_HOME":"` + homeA + `"}},"path":"` + e.bin + `","modes":["default","plan"]}},` +
		`"profiles":[{"name":"cx-b","purpose":"p","provider":"codex","adapter":` + adapter + `,"CODEX_HOME":"` + homeB + `"}}}]}`
	file := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(plugins, file)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = e.config.Seeds
	e.shutdown()
	e.config = &cfg
	e.daemon()
	yes := true
	keep := func(in *service.DelegateRequest) { in.KeepSession = &yes }
	a := e.delegate("hello", codexTask, keep)
	b := e.delegate("hello", func(in *service.DelegateRequest) { in.Profile, in.Provider = "cx-b", "" }, keep)
	for _, tk := range []service.Task{a, b} {
		e.idleThenClose(tk, nil)
		e.cleanupOf(tk)
		e.waitRetired(tk)
		e.setKeep(tk.ContextID, "0")
	}
	list, err := e.svc.PurgeCandidates(e.ctx, service.Owner, service.PurgeRequest{})
	if err != nil || len(list.Sessions) != 2 {
		t.Fatalf("candidates = %+v %v", list, err)
	}
	size := map[string]int{a.ContextID: 7, b.ContextID: 11}
	home := map[string]string{a.ContextID: homeA, b.ContextID: homeB}
	for _, s := range list.Sessions {
		p := filepath.Join(home[s.ContextID], "sessions", "rollout-2026-11-19T10-00-00-"+s.HarnessSession+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size[s.ContextID]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list, err = e.svc.PurgeCandidates(e.ctx, service.Owner, service.PurgeRequest{})
	if err != nil || len(list.Sessions) != 2 {
		t.Fatalf("candidates = %+v %v", list, err)
	}
	for _, s := range list.Sessions {
		if s.Bytes != int64(size[s.ContextID]) {
			t.Fatalf("session of %s measured %d bytes, want %d", s.ContextID, s.Bytes, size[s.ContextID])
		}
	}
}
