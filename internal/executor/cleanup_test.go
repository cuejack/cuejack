package executor_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// closeDone runs a reported task to its end and closes its context. Each
// call delegates new work (a key of its own).
func (e *env) closeDone(edit ...func(*service.DelegateRequest)) (service.Task, string) {
	e.t.Helper()
	e.closes++
	key := func(in *service.DelegateRequest) { in.Key = fmt.Sprintf("close-%d", e.closes) }
	tk := e.delegate("fake:report please", append([]func(*service.DelegateRequest){key}, edit...)...)
	e.wait(tk, "completed", state(task.Completed))
	dir := e.hostDir(tk)
	if facts, err := host.Inspect(dir); err != nil || facts.SessionID == "" {
		e.t.Fatalf("journal = %+v %v", facts, err)
	}
	if _, err := e.svc.Accept(e.ctx, service.Agent, tk.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		e.t.Fatal(err)
	}
	e.waitClosed(tk)
	e.cleanupOf(tk)
	return tk, dir
}

// cleanupOf waits until the context's harness session outcome is no longer
// pending: deleted, kept as asked, or kept once the queue's tries are used
// up.
func (e *env) cleanupOf(tk service.Task) service.HarnessSession {
	e.t.Helper()
	d := e.wait(tk, "settled harness session outcome", func(d service.TaskDetail) bool {
		return d.HarnessSession != nil && d.HarnessSession.Outcome() != task.CleanupPending
	})
	return *d.HarnessSession
}

// waitRetired waits until the closed session's host directory is retired.
func (e *env) waitRetired(tk service.Task) task.Session {
	e.t.Helper()
	var s task.Session
	e.wait(tk, "retired", func(service.TaskDetail) bool {
		c, _ := e.store.Context(e.ctx, tk.ContextID)
		s, _ = e.store.Session(e.ctx, c.SessionID)
		return s.Retired
	})
	return s
}

func (e *env) deletes() string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "deletes.log"))
	return string(b)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// The fake adapter writes a session file at exit, as Claude Code writes its
// transcript.
func TestCloseDeletesTheHarnessSession(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_DELETE=1", "FAKE_ACP_EXIT_WRITE=1")
	tk := e.delegate("fake:report please")
	e.wait(tk, "completed", state(task.Completed))
	dir := e.hostDir(tk)
	facts, err := host.Inspect(dir)
	if err != nil || facts.SessionID == "" {
		t.Fatalf("journal = %+v %v", facts, err)
	}
	harnessID := facts.SessionID
	if _, err := e.svc.Accept(e.ctx, service.Agent, tk.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(tk)
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupDeleted || h.Keep == nil || *h.Keep {
		t.Fatalf("harness session = %+v", h)
	}
	if !strings.Contains(e.deletes(), harnessID) {
		t.Fatalf("the adapter was not asked to delete %s: %q", harnessID, e.deletes())
	}
	if exists(filepath.Join(e.agent, harnessID+".json")) {
		t.Fatal("the session's file is back after the delete")
	}
	s := e.waitRetired(tk)
	if exists(dir) {
		t.Fatal("the deleted session's host directory is still there")
	}
	if s.Cleanup != task.CleanupDeleted {
		t.Fatalf("session = %+v", s)
	}
}

func TestKeptWhenTheContextKeepsIt(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_DELETE=1")
	yes := true
	tk, dir := e.closeDone(func(in *service.DelegateRequest) { in.KeepSession = &yes })
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupKept || h.Detail != host.KeptNotAsked {
		t.Fatalf("harness session = %+v", h)
	}
	e.waitRetired(tk)
	if !exists(dir) || e.deletes() != "" {
		t.Fatalf("the kept session lost its directory or was deleted: %q", e.deletes())
	}
	settings, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateSettings(e.ctx, service.Owner, service.SettingsPatch{Revision: &settings.Revision, KeepExecutorSessions: &yes}); err != nil {
		t.Fatal(err)
	}
	tk, dir = e.closeDone()
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupKept || h.Keep == nil || !*h.Keep {
		t.Fatalf("harness session = %+v", h)
	}
	e.waitRetired(tk)
	if !exists(dir) || e.deletes() != "" {
		t.Fatalf("the owner's setting did not keep the session: %q", e.deletes())
	}
	// The call overrides the owner's setting.
	no := false
	tk, _ = e.closeDone(func(in *service.DelegateRequest) { in.KeepSession = &no })
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupDeleted {
		t.Fatalf("harness session = %+v", h)
	}
}

// An adapter without session/delete, a failing delete and one that never
// answers keep the session with the reason, and its host directory, after
// the background queue's two tries. Only the adapter that never answers
// gets a short bound: the others wait for the fake's answer under the
// default bound, which a slow fake under load does not pass.
func TestKeptWhenTheAdapterCannotDelete(t *testing.T) {
	for _, c := range []struct {
		name, env, reason string
		deleteMillis      int
	}{
		{"not supported", "", host.KeptNotSupported, 0},
		{"error", "FAKE_ACP_DELETE=error", host.KeptError + ": rpc error -32603", 0},
		{"timeout", "FAKE_ACP_DELETE=hang", host.KeptTimeout, 300},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.env)
			e.deleteMillis = c.deleteMillis
			e.shutdown()
			e.daemon()
			tk, dir := e.closeDone()
			if h := e.cleanupOf(tk); h.Cleanup != task.CleanupKept || h.Detail != c.reason {
				t.Fatalf("harness session = %+v", h)
			}
			e.waitRetired(tk)
			if !exists(dir) || count(dir, host.RecSessionKept) != 3 {
				t.Fatal("the kept session lost its host directory or its record")
			}
		})
	}
}

func TestPurgeThroughTheDeleteOnlyHost(t *testing.T) {
	e := newEnv(t) // the adapter has no session/delete at close
	tk, dir := e.closeDone()
	old, oldDir := e.closeDone()
	gone, goneDir := e.closeDone()
	for _, x := range []service.Task{tk, old, gone} {
		e.waitRetired(x)
	}
	// A context from before the choice records none.
	e.setKeep(old.ContextID, "NULL")
	if err := os.RemoveAll(goneDir); err != nil {
		t.Fatal(err)
	}
	ids := func(list []executor.PurgeSession) string {
		var out []string
		for _, s := range list {
			out = append(out, s.ContextID)
		}
		return strings.Join(out, ",")
	}
	list, err := e.svc.PurgeCandidates(e.ctx, service.Owner, service.PurgeRequest{})
	if err != nil || ids(list.Sessions) != tk.ContextID || len(list.Providers) != 1 || list.Providers[0].Count != 1 || list.Providers[0].Unknown != 1 {
		t.Fatalf("candidates = %+v %v", list, err)
	}
	if _, err := e.svc.PurgeCandidates(e.ctx, service.Agent, service.PurgeRequest{}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("an agent listed the candidates: %v", err)
	}
	// Listing changes nothing.
	if e.deletes() != "" || !exists(dir) || !exists(oldDir) {
		t.Fatal("a dry run deleted something")
	}
	goneSession := e.sessionOf(gone)
	if _, err := e.svc.PurgeOne(e.ctx, service.Owner, goneSession, service.PurgeRequest{}); service.CodeOf(err) != service.Conflict {
		t.Fatalf("a session without a host directory was purged: %v", err)
	}
	// The adapter supports session/delete now.
	e.hostEnv = append(e.hostEnv, "FAKE_ACP_DELETE=1")
	e.shutdown()
	e.daemon()
	harnessID := list.Sessions[0].HarnessSession
	got, err := e.svc.PurgeOne(e.ctx, service.Owner, list.Sessions[0].SessionID, service.PurgeRequest{})
	if err != nil || got.Cleanup != task.CleanupDeleted {
		t.Fatalf("purge = %+v %v", got, err)
	}
	if !strings.Contains(e.deletes(), harnessID) || exists(dir) {
		t.Fatalf("the purge did not delete %s or left its host directory: %q", harnessID, e.deletes())
	}
	if s, _ := e.store.Session(e.ctx, list.Sessions[0].SessionID); s.Cleanup != task.CleanupDeleted {
		t.Fatalf("the ledger did not import the purge: %+v", s)
	}
	// The adapter ran in the host directory, not the session's cwd, which
	// the workspace cleanup may remove meanwhile.
	b, _ := os.ReadFile(filepath.Join(e.agent, "delete-cwd.log"))
	if got := strings.TrimSpace(string(b)); !strings.HasSuffix(got, filepath.Join("hosts", list.Sessions[0].SessionID)) {
		t.Fatalf("delete-only adapter cwd = %q", got)
	}
	// A deleted session is no candidate any more.
	if _, err := e.svc.PurgeOne(e.ctx, service.Owner, list.Sessions[0].SessionID, service.PurgeRequest{}); service.CodeOf(err) != service.Conflict {
		t.Fatalf("a deleted session was purged again: %v", err)
	}
	list, err = e.svc.PurgeCandidates(e.ctx, service.Owner, service.PurgeRequest{})
	if err != nil || len(list.Sessions) != 0 || !exists(oldDir) {
		t.Fatalf("candidates after = %+v %v", list, err)
	}
}

func (e *env) sessionOf(tk service.Task) string {
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		e.t.Fatal(err)
	}
	return c.SessionID
}

// setKeep sets a context's recorded choice in the ledger file, as a
// context from before the choice (NULL) has it.
func (e *env) setKeep(contextID, value string) {
	e.t.Helper()
	db, err := testenv.OpenLedger(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE contexts SET keep_session=`+value+` WHERE id=?`, contextID); err != nil {
		e.t.Fatal(err)
	}
}

// openStore opens the ledger while the daemon is stopped.
func (e *env) openStore() *task.Store {
	e.t.Helper()
	s, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// setCleanup sets the cleanup state and detail of a context's session in
// the ledger file.
func (e *env) setCleanup(contextID, state, detail string) {
	e.t.Helper()
	db, err := testenv.OpenLedger(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE sessions SET cleanup=?,cleanup_detail=? WHERE context_id=?`, state, detail, contextID); err != nil {
		e.t.Fatal(err)
	}
}

// A pass that comes while an automatic try's end is being decided (a
// 500 ms gap here) still sees the try queued: the try keeps its entry until
// the durable facts say whether its session waits, and a session queued
// again wakes the driver's loop. So a retry runs, and a settled session is
// tried no more.
func TestTheEndOfAnAutomaticTryLosesNothing(t *testing.T) {
	for _, c := range []struct{ name, env string }{{"retry", ""}, {"settled", "FAKE_ACP_DELETE=1"}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.env)
			e.afterTry = func(string) { time.Sleep(500 * time.Millisecond) }
			e.shutdown()
			e.daemon()
			tk, dir := e.closeDone() // settled: deleted, or kept after both tries
			h := e.cleanupOf(tk)
			if c.name == "retry" {
				if h.Cleanup != task.CleanupKept || h.Detail != host.KeptNotSupported || count(dir, host.RecSessionKept) != 3 {
					t.Fatalf("harness session = %+v, kept records %d", h, count(dir, host.RecSessionKept))
				}
				return
			}
			if h.Cleanup != task.CleanupDeleted {
				t.Fatalf("harness session = %+v", h)
			}
			time.Sleep(time.Second) // passes come every 50 ms: another try would show
			if n := strings.Count(e.deletes(), "\n"); n != 1 {
				t.Fatalf("deletes %d, want 1: %q", n, e.deletes())
			}
		})
	}
}

// The last adapter journaled a descendant with a start in an older
// Cuejack's form, whose pid an unrelated process now has.
func TestPurgeConfirmsUncomparableProcesses(t *testing.T) {
	e := newEnv(t) // the adapter has no session/delete at close
	tk, dir := e.closeDone()
	e.waitRetired(tk)
	e.hostEnv = append(e.hostEnv, "FAKE_ACP_DELETE=1")
	e.shutdown()
	e.daemon()
	group := 0
	for _, r := range records(dir) {
		if r.Type == host.RecAdapterStarted {
			var v struct {
				PGID int `json:"pgid"`
			}
			if err := json.Unmarshal(r.Data, &v); err != nil {
				t.Fatal(err)
			}
			group = v.PGID
		}
	}
	unrelated := exec.Command("/bin/sleep", "60")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unrelated.Process.Kill(); unrelated.Wait() })
	j, _, err := host.OpenJournal(filepath.Join(dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	old := host.Proc{PID: unrelated.Process.Pid, PGID: unrelated.Process.Pid, Start: "Tue Nov 3 00:00:00 2020"}
	_, err = j.Append(host.RecAdapterProcesses, 0, map[string]any{"adapterPid": group, "procs": []host.Proc{old}})
	if err == nil {
		err = j.Sync()
	}
	j.Close()
	if err != nil {
		t.Fatal(err)
	}
	session := e.sessionOf(tk)
	if _, err := e.svc.PurgeOne(e.ctx, service.Owner, session, service.PurgeRequest{}); err == nil || !strings.Contains(err.Error(), "confirmStopped") {
		t.Fatalf("purge without confirmation: %v", err)
	}
	got, err := e.svc.PurgeOne(e.ctx, service.Owner, session, service.PurgeRequest{ConfirmStopped: true})
	if err != nil || got.Cleanup != task.CleanupDeleted {
		t.Fatalf("confirmed purge = %+v %v", got, err)
	}
	if err := unrelated.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the unrelated process was signalled: %v", err)
	}
}
