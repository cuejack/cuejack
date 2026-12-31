package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestOldNameWriteAfterReloadIsDropped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := reloadClaude{during: new(func())}
	reg, err := newRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	register := func(w string) {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "claude:s1", Waiter: w, Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	report := func(w, name string) {
		activity, _ := json.Marshal(map[string]any{"state": "working", "name": name, "nameSource": "user"})
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "claude:s1", Waiter: w, Seq: 1, Activity: activity}); err != nil {
			t.Fatal(err)
		}
	}
	request := AgentsRequest{Scope: ScopeMachine}
	register("w1")
	report("w1", "Old title")
	var handle string
	*p.during = func() {
		register("w2")
		report("w2", "New title")
		// Let the fresh w2 roster write its title before the old w1 read resumes.
		list, err := svc.Agents(ctx, Owner, request)
		if err != nil || len(list.Agents) != 1 || list.Agents[0].Name != "New title" {
			t.Fatalf("fresh w2: %+v %v", list, err)
		}
		handle = list.Agents[0].Handle
	}
	if _, err := svc.Agents(ctx, Owner, request); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentByHandle(ctx, handle)
	if err != nil {
		t.Fatal(err)
	}
	if a.Waiter != "w2" || a.Generation != "w2" {
		t.Fatal(a)
	}
	if a.Name.Name != "New title" {
		t.Fatalf("old w1 observation overwrote current w2 title: stored=%q current-report=%s", a.Name, a.Observation)
	}
}
