package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestTaskViewHarnessSessionOnlyWithDetail(t *testing.T) {
	t.Parallel()
	keep := false
	d := service.TaskDetail{Task: service.Task{ID: "tsk_1", HarnessSession: &service.HarnessSession{Keep: &keep, Cleanup: "kept", Detail: "no adapter was running"}}}
	compact, _ := json.Marshal(detail(d, false, false, false))
	full, _ := json.Marshal(detail(d, false, true, false))
	if strings.Contains(string(compact), "harnessSession") || !strings.Contains(string(full), `"harnessSession":{"keep":false,"cleanup":"kept","detail":"no adapter was running"}`) {
		t.Fatalf("compact %s\nfull %s", compact, full)
	}
}

func TestClosedContextHarnessSession(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	for _, c := range []struct {
		h    *service.HarnessSession
		want any
	}{
		{&service.HarnessSession{Keep: &no, Cleanup: "deleted"}, nil},
		{&service.HarnessSession{Keep: &no, Cleanup: task.CleanupPending, Detail: host.KeptDeferred}, nil},
		{&service.HarnessSession{Keep: &no, Cleanup: "kept", Detail: host.KeptNoSession}, nil},
		{&service.HarnessSession{Keep: &yes, Cleanup: "kept", Detail: "not asked: the context keeps its session"}, nil},
		{&service.HarnessSession{Keep: &no, Cleanup: "kept", Detail: host.KeptTimeout}, "kept: " + host.KeptTimeout},
		{&service.HarnessSession{Keep: &yes}, nil},
		{&service.HarnessSession{Keep: &no}, nil},
		{nil, nil},
	} {
		if got := closed(service.Context{ID: "ctx_1", Closed: true, HarnessSession: c.h})["harnessSession"]; got != c.want {
			t.Errorf("%+v: harnessSession = %v, want %v", c.h, got, c.want)
		}
	}
	if got := closed(service.Context{ID: "ctx_1", HarnessSession: &service.HarnessSession{Keep: &no}}); got["harnessSession"] != nil {
		t.Errorf("open context = %v", got)
	}
}

// closedContextLine closes the delegated task's context through the service,
// as accept and cancel with close do, and returns its harnessSession line.
func closedContextLine(t *testing.T, svc *service.Service, contextID string) string {
	t.Helper()
	out, err := svc.Close(context.Background(), service.Agent, contextID, service.OriginatorRequest{Originator: "o"})
	if err != nil {
		t.Fatal(err)
	}
	line, _ := closed(out)["harnessSession"].(string)
	return line
}

func cleanupLedger(t *testing.T) (*task.Store, task.Task, task.Context) {
	t.Helper()
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "o", Key: "k", Profile: "p", Brief: "b", Cwd: "/w",
		Snapshot: &task.Snapshot{KeepSession: false, Config: json.RawMessage(`{"name":"p"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	return s, tk, c
}

// A context whose host never ran is never pending, also after the driver's
// retirement.
func TestNeverStartedCloseIsNotPending(t *testing.T) {
	t.Parallel()
	for _, incarnation := range []bool{false, true} {
		ctx := context.Background()
		s, tk, c := cleanupLedger(t)
		if incarnation {
			if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Cancel(ctx, task.CancelRequest{Originator: "o", TaskID: tk.ID, Reason: "done"}); err != nil {
			t.Fatal(err)
		}
		svc := service.New(s, host.Config{}, nil)
		first := closedContextLine(t, svc, c.ID)
		// The real driver retires the closed session; no host can start
		// (the binary does not exist).
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			executor.Run(runCtx, s, executor.Options{Root: t.TempDir(), Plugins: plugins, Binary: "/nonexistent-cuejack-binary", Interval: 5 * time.Millisecond})
		}()
		deadline := time.Now().Add(20 * time.Second)
		for {
			if ses, _ := s.Session(ctx, c.SessionID); ses.Retired {
				break
			}
			if time.Now().After(deadline) {
				cancel()
				testenv.Await(t, "the driver's Run", 90*time.Second, done, "cuejack/internal/executor.")
				t.Fatalf("incarnation %v: the session was not retired", incarnation)
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		testenv.Await(t, "the driver's Run", 90*time.Second, done, "cuejack/internal/executor.")
		// With an incarnation but no host spec the driver claims nothing of
		// the harness session: a missing file is no proof.
		want := "" // nothing stays
		if incarnation {
			want = "kept: " + task.NoHostSpec
		}
		if got := closedContextLine(t, svc, c.ID); got != want || (!incarnation && first != want) {
			t.Fatalf("incarnation %v: first close %q, after retirement %q", incarnation, first, got)
		}
	}
	if task.NoHarnessSession != host.KeptNoSession {
		t.Fatalf("the ledger's text %q is not the host's %q", task.NoHarnessSession, host.KeptNoSession)
	}
}

// While the harness deletes the session after close (host.KeptDeferred), a
// repeated close says the delete is pending, not kept; the later record
// decides.
func TestDeferredCloseIsPending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, tk, c := cleanupLedger(t)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(ctx, task.CancelRequest{Originator: "o", TaskID: tk.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	svc := service.New(s, host.Config{}, nil)
	const pending = "" // not said to be kept
	if got := closedContextLine(t, svc, c.ID); got != pending {
		t.Fatalf("first close: %q", got)
	}
	if err := s.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsClosed},
		{Kind: task.ObsCleanup, Cleanup: task.CleanupPending, Error: host.KeptDeferred}}); err != nil {
		t.Fatal(err)
	}
	if got := closedContextLine(t, svc, c.ID); got != pending {
		t.Fatalf("repeated close while the delete waits: %q", got)
	}
	// An automatic try that failed leaves a retry due: still pending,
	// whatever its detail says.
	if err := s.Import(ctx, c.SessionID, 2, 3, []task.Observation{{Kind: task.ObsCleanup, Cleanup: task.CleanupPending, AutoTry: true,
		Error: host.KeptHarnessError + ": exit 1"}}); err != nil {
		t.Fatal(err)
	}
	if got := closedContextLine(t, svc, c.ID); got != pending {
		t.Fatalf("while the retry is due: %q", got)
	}
	if err := s.Import(ctx, c.SessionID, 3, 4, []task.Observation{{Kind: task.ObsCleanup, Cleanup: task.CleanupDeleted}}); err != nil {
		t.Fatal(err)
	}
	if got := closedContextLine(t, svc, c.ID); got != "" {
		t.Fatalf("after the delete: %q", got)
	}
}
