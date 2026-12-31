package service

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// Two requests under one receipt key arrive together: the second passed its
// receipt check before the first committed.
func TestReceiptRepeatInTransaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, err := s.CreateInvitation(ctx, "mini", task.TokenHash("cjs_x"), task.Scopes{Projects: []string{root}}, at, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	g, _, err := s.Pair(ctx, task.PairRequest{SecretHash: task.TokenHash("cjs_x"), PairingID: "pai_mini1", MachineID: "mch_" + strings.Repeat("a", 32),
		Fingerprint: task.TokenHash("key")}, at)
	if err != nil {
		t.Fatal(err)
	}
	h, err := svc.FederationHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	no := false
	in := federation.Delegate{Key: "fwd_" + strings.Repeat("1", 32), Profile: "fake", Cwd: root, Brief: "one", Worktree: &no}
	first, err := svc.LinkDelegate(ctx, wireMachineGrant(g), h.Epoch, in)
	if err != nil {
		t.Fatal(err)
	}
	// The other request, past its receipt check: the same delegation as
	// resolved, another wire request.
	other := in
	other.Title = "other"
	rin := task.ReceiptIn{Grant: g.ID, Key: in.Key, Digest: digestOf(other), Epoch: h.Epoch}
	_, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: task.LinkOriginator(g.ID), Key: in.Key, Profile: "fake", Cwd: root, Brief: "one",
		Worktree: &no, receipt: &rin})
	if CodeOf(err) != Conflict {
		t.Fatalf("other request under the key: %v (first %s)", err, first.Task.TaskID)
	}
}

func TestLinkDelegateBuildsNoLocalAnswer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := open(t)
	var built atomic.Int64
	svc.answerBuilt = func() { built.Add(1) }
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, err := s.CreateInvitation(ctx, "mini", task.TokenHash("cjs_x"), task.Scopes{Projects: []string{root}}, at, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	g, _, err := s.Pair(ctx, task.PairRequest{SecretHash: task.TokenHash("cjs_x"), PairingID: "pai_mini1", MachineID: "mch_" + strings.Repeat("a", 32),
		Fingerprint: task.TokenHash("key")}, at)
	if err != nil {
		t.Fatal(err)
	}
	h, err := svc.FederationHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	no := false
	in := federation.Delegate{Key: "fwd_" + strings.Repeat("1", 32), Profile: "fake", Cwd: root, Brief: "one", Worktree: &no}
	r, err := svc.LinkDelegate(ctx, wireMachineGrant(g), h.Epoch, in)
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != task.ReceiptCommitted || r.Task == nil || r.Task.TaskID == "" || r.Task.Version == 0 || len(r.Task.Detail) == 0 {
		t.Fatalf("receipt: %+v", r)
	}
	if n := built.Load(); n != 0 {
		t.Fatalf("a machine's delegate built %d local answers", n)
	}
	// The repeat answers from the receipt, and builds none either.
	if again, err := svc.LinkDelegate(ctx, wireMachineGrant(g), h.Epoch, in); err != nil || again.Task == nil || again.Task.TaskID != r.Task.TaskID {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	if n := built.Load(); n != 0 {
		t.Fatalf("a repeat built %d local answers", n)
	}
	local, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: task.LinkOriginator(g.ID), Key: "local", Profile: "fake", Cwd: root,
		Brief: "two", Worktree: &no})
	if err != nil {
		t.Fatal(err)
	}
	if n := built.Load(); n != 1 || local.ContextID == "" {
		t.Fatalf("an ordinary delegate built %d answers: %+v", n, local)
	}
}
