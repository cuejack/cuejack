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
)

// gatedFake is a pull plugin whose sessions are listed only after a turn
// (harness.TurnGate): a report with a turn id shows a turn.
type gatedFake struct{ pullFake }

func (gatedFake) Turned(raw json.RawMessage) (bool, harness.Reply) {
	var r struct{ TurnID, Text string }
	if json.Unmarshal(raw, &r) != nil || r.Text == "" {
		return r.TurnID != "", harness.Reply{}
	}
	return r.TurnID != "", harness.Reply{ID: r.TurnID, Text: r.Text}
}

var _ harness.TurnGate = gatedFake{}

func TestUntriedSessionHiddenUntilItsFirstTurn(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg, err := newRegistry(gatedFake{pullFake{names: &sync.Map{}}})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	ctx := context.Background()
	machine := AgentsRequest{Scope: ScopeMachine}
	shown := func(originator string) (inList, inStatus bool) {
		t.Helper()
		list, err := svc.Agents(ctx, Owner, machine)
		if err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := statusAgents(st)
		as, _ := store.AgentsOf(ctx, originator)
		if len(as) != 1 {
			t.Fatal(as)
		}
		for _, a := range list.Agents {
			inList = inList || a.Handle == as[0].Handle
		}
		_, inStatus = rows[as[0].Handle]
		return inList, inStatus
	}
	for _, s := range []string{"pull:s1", "pull:s2"} {
		if l, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: s, Waiter: "w1", Cwd: "/"}); err != nil || !l.Live {
			t.Fatal(l, err)
		}
		if l, s := shown(s); l || s {
			t.Fatal("an untried session is listed", l, s)
		}
	}
	gone, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine, Gone: true})
	if err != nil || len(gone.Agents) != 2 || !gone.Agents[0].Untried {
		t.Fatal("a gone listing does not show the untried sessions", gone, err)
	}
	// A report from the session's start shows no turn; one with a turn does.
	report := func(seq int64, activity string) {
		t.Helper()
		if out, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: "w1", Seq: seq, Activity: json.RawMessage(activity)}); err != nil || !out.Recorded {
			t.Fatal(out, err)
		}
	}
	report(1, `{"state":"idle"}`)
	if l, s := shown("pull:s1"); l || s {
		t.Fatal("a report without a turn listed the session")
	}
	report(2, `{"state":"working","turnId":"t1"}`)
	if l, s := shown("pull:s1"); !l || !s {
		t.Fatal("a session that ran a turn is not listed", l, s)
	}
	// A bound Cuejack call before any report lists the session too.
	if _, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "pull:s2", Era: EraModern, CalledAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if l, s := shown("pull:s2"); !l || !s {
		t.Fatal("a session that called Cuejack is not listed", l, s)
	}
	// A new load (a Mod reload, a resume) keeps it listed.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if l, s := shown("pull:s1"); !l || !s {
		t.Fatal("a new load hid a listed session", l, s)
	}
}

// gatedNative is nativeFake as a TurnGate.
type gatedNative struct{ nativeFake }

func (gatedNative) Turned(raw json.RawMessage) (bool, harness.Reply) {
	return gatedFake{}.Turned(raw)
}

// Seen in a real run: every roster pass observes an untried session
// although no list shows it.
func TestUntriedSessionIsSightedAndEnded(t *testing.T) {
	t.Parallel()
	var seen []harness.Target
	p := gatedNative{nativeFake{pullFake: pullFake{names: &sync.Map{}}, mu: &sync.Mutex{}, native: map[string]harness.Observation{}, seen: &seen, during: new(func())}}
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
	ctx := context.Background()
	for _, s := range []string{"pull:spare", "pull:raced", "pull:worked", "pull:alive"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: s, Waiter: "w1", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
		p.native[strings.TrimPrefix(s, "pull:")] = harness.Observation{Status: task.StatusIdle, Sighting: json.RawMessage(`{"pid":7}`)}
	}
	if list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil || len(list.Agents) != 0 {
		t.Fatal("an untried session is listed", list, err)
	}
	row := func(originator string) task.Agent {
		t.Helper()
		as, err := store.AgentsOf(ctx, originator)
		if err != nil || len(as) != 1 {
			t.Fatal(as, err)
		}
		return as[0]
	}
	if a := row("pull:spare"); string(a.Sighting) != `{"pid":7}` {
		t.Fatal("the list's roster pass did not sight the untried session", a)
	}
	// worked ran a turn; alive's process lives (a /clear moved it: no
	// ProcessGone); raced's first report commits during the pass.
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:worked", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"state":"idle","turnId":"t1"}`)}); err != nil {
		t.Fatal(err)
	}
	gone := harness.Observation{Status: task.StatusUnverifiable, ProcessGone: true, Why: "Its process is gone, but its transcript does not show how the conversation ended."}
	for _, s := range []string{"spare", "raced", "worked"} {
		p.native[s] = gone
	}
	p.native["alive"] = harness.Observation{Status: task.StatusUnverifiable, Why: "It moved to another session."}
	*p.during = func() {
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:raced", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"state":"working","turnId":"first"}`)}); err != nil {
			t.Error(err)
		}
	}
	if _, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
	if a := row("pull:spare"); a.State != task.AgentGone {
		t.Error("a gone process did not end the untried session", a)
	}
	for _, s := range []string{"pull:raced", "pull:worked", "pull:alive"} {
		if a := row(s); a.State != task.AgentActive || a.ReleasedAt != "" {
			t.Errorf("%s was ended: %+v", s, a)
		}
	}
	// A registration since the observation (Claude Code started the spare
	// again) is not released by an older pass: revived, still hidden.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:spare", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if a := row("pull:spare"); a.State != task.AgentActive || !a.Untried() {
		t.Fatal(a)
	}
}
