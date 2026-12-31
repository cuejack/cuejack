package codex

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Steps never take a status read's budget: a status read of
// 14 working threads without a place, each placed by its own Observe in
// the same request, and an old thread Codex no longer has, keeps that
// thread dormant with Codex's own reason; steps get what is left.
func TestStepsNeverStarveAStatus(t *testing.T) {
	s := newAppServer(t, "working-00")
	ctx := context.Background()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := harness.NewRegistry(Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.Config{}, reg)
	address := target(s.home, "old-unloaded").Address
	ids := []string{}
	others := map[string]map[string]any{"old-unloaded": {"id": "old-unloaded", "status": map[string]any{"type": "notLoaded"}}}
	for i := 0; i < 14; i++ {
		id := fmt.Sprintf("working-%02d", i)
		ids = append(ids, id)
		others[id] = map[string]any{"id": id, "cwd": t.TempDir(), "status": map[string]any{"type": "active"}}
		if _, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: id, Address: address}); err != nil {
			t.Fatal(err)
		}
	}
	old, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "old-unloaded", Address: address})
	if err != nil {
		t.Fatal(err)
	}
	s.set(func(s *appServer) {
		s.status, s.loaded, s.others = "active", ids, others
		s.turn = map[string]any{"id": "turn-1", "status": "inProgress"}
		s.items = []any{map[string]any{"type": "commandExecution", "command": "make check"}}
	})
	st, err := svc.Status(ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	found, working, stepped := false, 0, 0
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				switch {
				case a.Handle == old.Handle:
					found = true
					if a.Status != task.StatusUnverifiable || !a.Dormant {
						t.Fatalf("the old thread lost its status read: %+v", a)
					}
				case a.Status == task.StatusWorking:
					working++
					if a.Step == "make check" {
						stepped++
					}
				}
			}
		}
	}
	if !found || working != 14 || stepped == 0 || stepped == 14 {
		t.Fatalf("found %v, %d working, %d with a step (the budget allows some, not all)", found, working, stepped)
	}
}

// A Codex step never shows more of a command than the activity step the
// same reader sees: a command whose marker sits just past
// the step line's bound shows it in neither, and the step with its label
// is a prefix of that line.
func TestCodexStepShowsNoMoreThanItsActivity(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	command := "echo " + strings.Repeat("x", 140) + "SECRET"
	s.set(func(s *appServer) {
		s.status, s.cwd = "active", t.TempDir()
		s.turn = map[string]any{"id": "turn-1", "status": "inProgress"}
		s.items = []any{map[string]any{"type": "commandExecution", "command": command}}
	})
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := harness.NewRegistry(Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.Config{}, reg)
	a, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "thr-1", Cwd: s.cwd, Repository: s.cwd,
		Address: target(s.home, "thr-1").Address})
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.Agent(ctx, service.Agent, service.AgentRequest{AgentsRequest: service.AgentsRequest{Originator: "codex:other", Scope: service.ScopeMachine}, Agent: a.Handle})
	if err != nil || d.Activity == nil || len(d.Activity.Steps) == 0 {
		t.Fatal(d, err)
	}
	line := d.Activity.Steps[len(d.Activity.Steps)-1]
	if d.Step == "" || strings.Contains(d.Step, "SECRET") || strings.Contains(line, "SECRET") || !strings.HasPrefix(line, "commandExecution "+d.Step) {
		t.Fatalf("step %q, activity %q", d.Step, line)
	}
}
