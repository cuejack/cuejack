package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// The purge listing carries the kept sessions whose journal cannot
// confirm them, each with why, beside the candidates.
func TestPurgeListShowsUnconfirmed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, err := os.MkdirTemp("/tmp", "cj-pl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s, err := task.Open(filepath.Join(root, "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "o", Key: "k", Profile: "fake", Cwd: "/w", Brief: "b",
		Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	spec, err := host.NewSpec(c.SessionID, "/w", host.Profile{Name: "fake", Purpose: "fixture", Adapter: host.AdapterCommand{Command: []string{"/synthetic/never-run"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, spec.Incarnation); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Prepare(plugins, root, spec); err != nil {
		t.Fatal(err)
	}
	// Kept and retired after its imports saw the harness session, with no
	// journal file left in its host directory.
	if err := s.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsConfig, HarnessSession: true}, {Kind: task.ObsClosed},
		{Kind: task.ObsCleanup, Cleanup: task.CleanupKept, Error: host.KeptHarnessError}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Retire(ctx, c.SessionID); err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.Config{}, nil)
	svc.SetPurger(executor.NewPurger(s, executor.Options{Root: root, Plugins: plugins}))
	list, err := svc.PurgeCandidates(ctx, Owner, PurgeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 0 || len(list.Unconfirmed) != 1 || list.Unconfirmed[0].SessionID != c.SessionID ||
		list.Unconfirmed[0].Evidence != "the journal is missing" || list.Unconfirmed[0].Cleanup != task.CleanupKept {
		t.Fatalf("list = %+v", list)
	}
}
