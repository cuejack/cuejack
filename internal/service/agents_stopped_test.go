package service

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// Another live seed keeps the same home enumerable after the old row expires.
// A stored thread in that home is not evidence that its app resumed it.
func TestStoppedEnumerationExpiry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	address := json.RawMessage(`{"home":"fixture"}`)
	p := loaderFake{pushFake: pushFake{hosted: map[string][]string{string(address): {"seed", "new"}}}}
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	st, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := newRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(st, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ended task.Agent
	for _, native := range []string{"ended", "seed"} {
		if _, err := st.RegisterWaiter(ctx, "load:"+native, "w-"+native, &task.AgentRegistration{
			Harness: "load", Surface: "cli", NativeKey: native, Address: address, Cwd: "/", Repository: "/",
		}); err != nil {
			t.Fatal(err)
		}
		if native == "ended" {
			rows, err := st.AgentsOf(ctx, "load:ended")
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			ended = rows[0]
		}
	}
	if _, err := st.ReleaseWaiter(ctx, "load:ended", "w-ended"); err != nil {
		t.Fatal(err)
	}
	for _, age := range []time.Duration{23 * time.Hour, 25 * time.Hour} {
		end := task.Stamp(time.Now().Add(-age))
		if _, err := db.Exec(`UPDATE originators SET released_at=? WHERE id='load:ended'`, end); err != nil {
			t.Fatal(err)
		}
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
		if err != nil {
			t.Fatal(err)
		}
		byOrigin := map[string]AgentView{}
		for _, a := range list.Agents {
			stored, err := st.AgentByHandle(ctx, a.Handle)
			if err != nil {
				t.Fatal(err)
			}
			byOrigin[stored.Originator] = a
		}
		a, shown := byOrigin["load:ended"]
		wantShown := age < 24*time.Hour
		if shown != wantShown || (shown && a.Status != task.StatusStopped) {
			t.Fatalf("age=%v: ended=%+v shown=%v", age, a, shown)
		}
		if _, ok := byOrigin["load:new"]; !ok {
			t.Fatal("discovery must still register new identities")
		}
		status, shown := statusSessions(t, svc)[ended.Handle]
		if shown != wantShown || (shown && status.Status != task.StatusStopped) {
			t.Fatalf("age=%v: status=%+v shown=%v", age, status, shown)
		}
		stored, err := st.AgentByHandle(ctx, ended.Handle)
		if err != nil || stored.State != task.AgentGone || stored.ReleasedAt != end {
			t.Fatal("enumeration changed end evidence", stored, err)
		}
	}
	sender, err := svc.Join(ctx, Agent, JoinRequest{Client: "fixture", Surface: "generic", Connection: "sender", Key: "sender"})
	if err != nil {
		t.Fatal(err)
	}
	from, err := st.AgentByHandle(ctx, sender.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := svc.Send(ctx, Agent, SendRequest{Originator: from.Originator, To: ended.Handle, Text: "Do not queue this", Delivery: task.DeliveryQueue, Key: "new-send"}); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "Nothing was queued") {
		t.Fatal(receipt, err)
	}
	// A real registration, unlike discovery, restores the same handle.
	if _, err := st.RegisterWaiter(ctx, "load:ended", "resumed", &task.AgentRegistration{Harness: "load", Surface: "cli", NativeKey: "ended", Address: address, Cwd: "/", Repository: "/"}); err != nil {
		t.Fatal(err)
	}
	revived, err := st.AgentByHandle(ctx, ended.Handle)
	if err != nil || revived.State != task.AgentActive || revived.ReleasedAt != "" {
		t.Fatal(revived, err)
	}
	if _, ok := statusSessions(t, svc)[ended.Handle]; !ok {
		t.Fatal("resume did not restore the row")
	}
}
