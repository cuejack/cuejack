package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

type reloadClaude struct {
	claude.Plugin
	during *func()
}

func (p reloadClaude) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	out := p.Plugin.Observe(ctx, pass, targets, activity)
	if f := *p.during; f != nil {
		*p.during = nil
		f()
	}
	return out
}

func TestOldSightingNotStoredAfterReload(t *testing.T) {
	t.Parallel()
	var seen []harness.Target
	p := nativeFake{pullFake: pullFake{names: &sync.Map{}}, mu: &sync.Mutex{}, native: map[string]harness.Observation{}, seen: &seen, during: new(func())}
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := newRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	ctx := context.Background()
	register := func(w string) {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: w, Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	register("w1")
	p.native["s1"] = harness.Observation{Status: task.StatusWorking, Sighting: json.RawMessage(`{"pid":123,"procStart":"old process"}`)}
	*p.during = func() { register("w2") }
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 {
		t.Fatal(list, err)
	}
	a, err := store.AgentByHandle(ctx, list.Agents[0].Handle)
	if err != nil {
		t.Fatal(err)
	}
	if a.Waiter != "w2" {
		t.Fatal(a)
	}
	if len(a.Sighting) > 0 {
		t.Fatalf("old w1 sighting persisted under current w2: %s", a.Sighting)
	}
}
