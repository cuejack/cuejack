package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// This uses the real bridge, Unix task-read route and service policy. There
// is no host or adapter: reads do not use a host journal or run an agent.
func TestExecutorTaskOverAgentSocket(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	stop := startDaemon(t, dir)
	owner := local.NewClient(dir, service.Owner)
	t.Cleanup(owner.Close)
	ctx := context.Background()
	cwd := t.TempDir()
	no := false
	worker, err := owner.Delegate(ctx, service.DelegateRequest{Originator: "orig", Key: "worker", Profile: "fake", Brief: "worker brief", Cwd: cwd, Worktree: &no})
	if err != nil {
		t.Fatal(err)
	}
	long := "far brief " + strings.Repeat("\u4e2d<", 60<<10)
	far, err := owner.Delegate(ctx, service.DelegateRequest{Originator: "orig", Key: "far", Profile: "fake", Brief: long, Cwd: t.TempDir(), Worktree: &no})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := owner.Delegate(ctx, service.DelegateRequest{Originator: "orig", Key: "reader", Profile: "fake", Brief: "reader brief", Cwd: cwd, Workspace: worker.Workspace.ID, ReferenceTaskIDs: []string{worker.ID, far.ID}})
	if err != nil {
		t.Fatal(err)
	}
	store := ledger(t, dir)
	c, err := store.Context(ctx, reader.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Message(ctx, worker.ID, service.MessageRequest{Originator: "orig", Key: "input", Text: "worker input"}); err != nil {
		t.Fatal(err)
	}
	wc, err := store.Context(ctx, worker.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, wc.SessionID, "inc_worker"); err != nil {
		t.Fatal(err)
	}
	a, err := store.NextAttempt(ctx, wc.SessionID, func(task.Framing) string { return "worker brief" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if err := store.Import(ctx, wc.SessionID, 0, 4, []task.Observation{
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsActivity, Turn: 1, Line: "worker activity"},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "worker report"}},
		{Kind: task.ObsTurnEnd, Turn: 1},
	}); err != nil {
		t.Fatal(err)
	}
	// referenceTaskIds still attaches the report to the reader's brief.
	next, err := store.NextAttempt(ctx, c.SessionID, func(f task.Framing) string {
		raw, _ := json.Marshal(f)
		return string(raw)
	})
	if err != nil || next == nil || !strings.Contains(next.Text, "worker report") {
		t.Fatalf("reference report: %+v %v", next, err)
	}
	p := bridge(t, filepath.Join(dir, "hosts", c.SessionID, "host.sock"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	args := map[string]any{"taskId": worker.ID}
	out := use(t, p, "task", args, nil)
	d := ok(t, out)
	if d["state"] != task.Completed || d["brief"] != nil || !strings.Contains(out.Text, "worker report") || !strings.Contains(out.Text, "worker input") || !strings.Contains(out.Text, "worker activity") || d["originator"] != nil {
		t.Fatalf("task view: %s", out.Text)
	}
	// With brief the read gives it whole: a reference's (also in another
	// workspace), one of its workspace's that it does not reference, and its
	// own. A large brief (240 KiB) is not cut.
	sibling, err := owner.Delegate(ctx, service.DelegateRequest{Originator: "orig", Key: "sibling", Profile: "fake", Brief: "sibling brief", Cwd: cwd, Workspace: worker.Workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{worker.ID: "worker brief", far.ID: long, sibling.ID: "sibling brief", reader.ID: "reader brief"} {
		d := ok(t, use(t, p, "task", map[string]any{"taskId": id, "brief": true}, nil))
		if d["brief"] != want || d["briefBytes"] != float64(len(want)) {
			t.Fatalf("brief of %s: %.80v (%v bytes)", id, d["brief"], d["briefBytes"])
		}
	}
	// Control names are not bridge tools. Control or scope fields cannot be
	// smuggled into a task read, either.
	for _, name := range []string{"accept", "cancel", "delegate"} {
		var result any
		err := p.Call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &result)
		var rpc *acp.RPCError
		if !errors.As(err, &rpc) || rpc.Code != -32602 {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, field := range []string{"originator", "executorIncarnation", "cancel", "accept", "text"} {
		fails(t, use(t, p, "task", map[string]any{"taskId": worker.ID, field: "other"}, nil), service.InvalidArgument)
	}
	fails(t, use(t, p, "task", map[string]any{}, nil), service.InvalidArgument)
	fails(t, use(t, p, "task", map[string]any{"taskId": worker.ID, "activity": 201}, nil), service.InvalidArgument)
	outside, err := owner.Delegate(ctx, service.DelegateRequest{Originator: "orig", Key: "outside", Profile: "fake", Brief: "outside brief", Cwd: t.TempDir(), Worktree: &no})
	if err != nil {
		t.Fatal(err)
	}
	for _, brief := range []bool{false, true} {
		denied := use(t, p, "task", map[string]any{"taskId": outside.ID, "brief": brief}, nil)
		fails(t, denied, service.PermissionDenied)
		if !strings.Contains(denied.Text, "your originator can add it to referenceTaskIds or forward it") || strings.Contains(denied.Text, "outside brief") {
			t.Fatalf("guidance: %s", denied.Text)
		}
	}
	// Reading never accepts the report or changes the task.
	d2, err := owner.Task(ctx, worker.ID, service.TaskQuery{})
	if err != nil || d2.Report == nil || d2.Report.AcceptedAt != "" || d2.State != task.Completed {
		t.Fatalf("changed task: %+v %v", d2, err)
	}
	// The scope is the holder too, not only the workspace: a claim of the
	// referenced worker alone by another originator denies the read, though
	// the worker stays in the reader's workspace; once both have the same new
	// holder, the read works again. The reference lead says this scope.
	if _, err := store.Claim(ctx, "other", []string{worker.ID}); err != nil {
		t.Fatal(err)
	}
	fails(t, use(t, p, "task", args, nil), service.PermissionDenied)
	if _, err := store.Claim(ctx, "other", []string{reader.ID}); err != nil {
		t.Fatal(err)
	}
	ok(t, use(t, p, "task", args, nil))
	stop()
	fails(t, use(t, p, "task", args, nil), service.Unavailable)
}
