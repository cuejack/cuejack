package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// nativeFake is a pull plugin that also reads the session's own process
// (as the Claude plugin does): it answers what native holds and keeps the
// targets it was given.
type nativeFake struct {
	pullFake
	mu     *sync.Mutex
	native map[string]harness.Observation
	seen   *[]harness.Target
	during *func()
}

func (p nativeFake) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	out := p.pullFake.Observe(ctx, pass, targets, activity)
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.seen = append(*p.seen, targets...)
	for _, t := range targets {
		if o, ok := p.native[t.Native]; ok {
			out[t.Native] = o
		}
	}
	if f := *p.during; f != nil {
		*p.during = nil
		f()
	}
	return out
}

func TestNativeEndEvidenceEndsTheSession(t *testing.T) {
	t.Parallel()
	var seen []harness.Target
	p := nativeFake{pullFake: pullFake{names: &sync.Map{}}, mu: &sync.Mutex{}, native: map[string]harness.Observation{}, seen: &seen, during: new(func())}
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg, err := newRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	machine := AgentsRequest{Scope: ScopeMachine}
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	// A live sighting is recorded and passed back at the next read.
	p.native["s1"] = harness.Observation{Status: task.StatusIdle, Sighting: json.RawMessage(`{"pid":7}`)}
	if list, _ := svc.Agents(ctx, Owner, machine); list.Agents[0].Status != task.StatusIdle {
		t.Fatal(list)
	}
	if list, _ := svc.Agents(ctx, Owner, machine); len(list.Agents) != 1 || string(seen[len(seen)-1].Sighting) != `{"pid":7}` {
		t.Fatal("the sighting is not passed back", list, seen)
	}
	// A silent waiter: only the plugin's own observation gives a status;
	// without one it is unverifiable with the waiter's reason.
	old := task.Stamp(time.Now().Add(-2 * time.Minute))
	if _, err := db.Exec(`UPDATE originators SET seen_at=? WHERE id='pull:s1'`, old); err != nil {
		t.Fatal(err)
	}
	p.native["s1"] = harness.Observation{Status: task.StatusWaitingOnUser, Why: "It waits for the user."}
	if list, _ := svc.Agents(ctx, Owner, machine); list.Agents[0].Status != task.StatusWaitingOnUser || !seen[len(seen)-1].Silent {
		t.Fatal(list)
	}
	delete(p.native, "s1")
	if list, _ := svc.Agents(ctx, Owner, machine); list.Agents[0].Status != task.StatusUnverifiable ||
		!strings.Contains(list.Agents[0].Why, "has not polled since") {
		t.Fatal(list)
	}
	// End evidence while a newer load registers: the newer one is not
	// released, and its registration cleared the old sighting.
	p.native["s1"] = harness.Observation{Status: task.StatusUnverifiable, Ended: true, Why: "Its process ended."}
	*p.during = func() {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: "/"}); err != nil {
			t.Error(err)
		}
	}
	list, _ := svc.Agents(ctx, Owner, machine)
	h := list.Agents[0].Handle
	if a := list.Agents[0]; a.Status != task.StatusUnverifiable {
		t.Fatal("a newer load was ended", a)
	}
	if a, _ := store.AgentByHandle(ctx, h); a.State != task.AgentActive || a.Sighting != nil || a.Waiter != "w2" {
		t.Fatal(a)
	}
	// End evidence under the current waiter: the session.end path.
	if list, _ := svc.Agents(ctx, Owner, machine); len(list.Agents) != 1 || list.Agents[0].Status != task.StatusStopped || list.Agents[0].Why != StoppedReason {
		t.Fatal("an ended session must stay stopped", list)
	}
	gone, _ := svc.Agent(ctx, Owner, AgentRequest{Agent: h})
	if gone.Status != task.StatusStopped || strings.Contains(gone.Why, MayStillRun) {
		t.Fatal(gone)
	}
	if l, err := svc.Liveness(ctx, Agent, "pull:s1"); err != nil || l.Live {
		t.Fatal("the waiter of an ended session is live")
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows, places := statusAgents(st)
	if rows[h].Status != task.StatusStopped || places[h].Path != "/" {
		t.Fatal(rows, places)
	}
	// Expiry is based on persisted end evidence, never lastSeen or activity.
	if _, err := db.Exec(`UPDATE originators SET released_at=? WHERE id='pull:s1'`, task.Stamp(time.Now().Add(-25*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if list, err := svc.Agents(ctx, Owner, machine); err != nil || len(list.Agents) != 0 {
		t.Fatal(list, err)
	}
	st, err = svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ = statusAgents(st)
	if _, ok := rows[h]; ok {
		t.Fatal("expired stopped row", rows)
	}
	// A resume registers again and revives the same handle.
	delete(p.native, "s1")
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w3", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.Agents(ctx, Owner, machine); len(list.Agents) != 1 || list.Agents[0].Handle != h {
		t.Fatal(list)
	}
}
