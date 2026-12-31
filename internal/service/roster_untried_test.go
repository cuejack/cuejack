package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness/claude"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/task"
)

// 500 untried sessions never push a turned session out of the list, the
// status tree, a read by name or a peer name lookup.
func TestUntriedRowsCannotCutVisibleRoster(t *testing.T) {
	ctx := context.Background()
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
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:visible", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:visible", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"state":"working","turnId":"t1"}`)}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.AgentsOf(ctx, "pull:visible")
	if err != nil || len(rows) != 1 || rows[0].Untried() {
		t.Fatal(rows, err)
	}
	handle := rows[0].Handle
	if err := store.SetAgentName(ctx, handle, "same-name", task.NameOwner); err != nil {
		t.Fatal(err)
	}
	svc.reportWait = 0
	check := func(n int) {
		t.Helper()
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
		if err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		statusRows, _ := statusAgents(st)
		_, statusHas := statusRows[handle]
		listHas := len(list.Agents) == 1 && list.Agents[0].Handle == handle
		t.Logf("untried=%d agents=%d visibleInList=%t visibleInStatus=%t", n, len(list.Agents), listHas, statusHas)
		detail, detailErr := svc.Agent(ctx, Owner, AgentRequest{AgentsRequest: AgentsRequest{Scope: ScopeMachine}, Agent: "same-name"})
		peer, peerErr := svc.target(ctx, Owner, "", "same-name")
		t.Logf("detail=%q (%v), peer=%q (%v)", detail.Handle, detailErr, peer.agent.Handle, peerErr)
		if !listHas || !statusHas || detail.Handle != handle || peer.agent.Handle != handle {
			t.Errorf("only the hidden registrations made the turned session disappear")
		}
	}
	for i := 1; i <= task.MaxRoster; i++ {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: fmt.Sprintf("pull:spare-%d", i), Waiter: "w1", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			spare, err := store.AgentsOf(ctx, "pull:spare-1")
			if err != nil || len(spare) != 1 {
				t.Fatal(spare, err)
			}
			if err := store.SetAgentName(ctx, spare[0].Handle, "same-name", task.NameOwner); err != nil {
				t.Fatal(err)
			}
			check(i)
		}
		if i == task.MaxRoster-1 || i == task.MaxRoster {
			check(i)
		}
	}
}

// An exact repeat of a report recorded without its mark (by an older daemon)
// makes the mark and returns the recorded result.
func TestTurnMarkCommitsWithItsReport(t *testing.T) {
	ctx := context.Background()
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
	for _, s := range []string{"pull:s1", "pull:s2"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: s, Waiter: "w1", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	execute := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	untried := func(originator string) (bool, int64) {
		t.Helper()
		rows, err := store.AgentsOf(ctx, originator)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		return rows[0].Untried(), rows[0].ReportSeq
	}
	execute(`CREATE TRIGGER fail_mark BEFORE UPDATE OF turned ON agents WHEN NEW.turned=1 BEGIN SELECT RAISE(ABORT,'synthetic interrupted turn mark'); END`)
	in := ObserveRequest{Originator: "pull:s1", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"state":"working","turnId":"t1"}`)}
	if _, err := svc.Observe(ctx, Agent, in); err == nil {
		t.Fatal("injected failure did not fire")
	}
	execute(`DROP TRIGGER fail_mark`)
	if hidden, seq := untried("pull:s1"); !hidden || seq != 0 {
		t.Fatal("a failed mark kept its report", hidden, seq)
	}
	if out, err := svc.Observe(ctx, Agent, in); err != nil || !out.Recorded {
		t.Fatal(out, err)
	}
	if hidden, seq := untried("pull:s1"); hidden || seq != 1 {
		t.Fatal("the retry did not record both", hidden, seq)
	}
	// A report recorded without its mark: the exact repeat repairs it.
	in.Originator = "pull:s2"
	if _, _, err := store.ObserveSession(ctx, "pull:s2", "w1", 1, in.Activity, false); err != nil {
		t.Fatal(err)
	}
	if out, err := svc.Observe(ctx, Agent, in); err != nil || !out.Recorded || out.Stale {
		t.Fatal("an exact repeat did not return the recorded result", out, err)
	}
	if hidden, _ := untried("pull:s2"); hidden {
		t.Error("the exact repeat left a recorded turn hidden")
	}
	// The same seq with another body is still stale.
	in.Activity = json.RawMessage(`{"state":"idle","turnId":"t2"}`)
	if out, err := svc.Observe(ctx, Agent, in); err != nil || !out.Stale {
		t.Fatal(out, err)
	}
}

// With the real Claude observer, an untried session whose process lives (it
// moved to another session id) is never ended, whether or not its first
// report commits during the pass.
func TestUntriedLiveSessionIsNotEnded(t *testing.T) {
	for _, report := range []bool{false, true} {
		t.Run(fmt.Sprintf("report during the pass %t", report), func(t *testing.T) {
			f := newEndEvidenceFixture(t)
			f.write("s2")
			var old claude.Address
			if err := json.Unmarshal(f.address, &old); err != nil {
				t.Fatal(err)
			}
			addr, _ := json.Marshal(claude.Address{TranscriptPath: filepath.Join(filepath.Dir(old.TranscriptPath), "s2.jsonl")})
			in := WaiterRequest{Originator: "claude:s2", Waiter: "w2", Cwd: "/", Address: addr}
			if _, err := f.svc.RegisterWaiter(f.ctx, Agent, in); err != nil {
				t.Fatal(err)
			}
			read := func() task.Agent {
				t.Helper()
				as, err := f.store.AgentsOf(f.ctx, in.Originator)
				if err != nil || len(as) != 1 {
					t.Fatal(as, err)
				}
				return as[0]
			}
			if _, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil {
				t.Fatal(err)
			}
			if before := read(); len(before.Sighting) == 0 || before.Turned || before.State != task.AgentActive {
				t.Fatal(before)
			}
			f.write("s3") // /clear: the same live process holds another id
			if report {
				*f.p.during = func() {
					out, err := f.svc.Observe(f.ctx, Agent, ObserveRequest{Originator: in.Originator, Waiter: in.Waiter, Seq: 1, Activity: json.RawMessage(`{"state":"working","turnId":"first"}`)})
					if err != nil || !out.Recorded {
						t.Error(out, err)
					}
				}
			}
			if _, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil {
				t.Fatal(err)
			}
			if after := read(); after.ReleasedAt != "" || after.State != task.AgentActive {
				t.Errorf("a live session was ended: %+v", after)
			}
		})
	}
}
