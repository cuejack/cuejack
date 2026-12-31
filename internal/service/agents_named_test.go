package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// With the real Claude plugin: a session that its user named before its first
// turn is in the lists, found by its name for a send, and in the view of a
// paired computer. An automatic name, and none, leave it out of all three.
func TestNamedSessionListedBeforeItsFirstTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg, err := newRegistry(reloadClaude{during: new(func())})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	observe := func(session string, seq int64, activity string) Observed {
		t.Helper()
		out, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "claude:" + session, Waiter: "w1", Seq: seq, Activity: json.RawMessage(activity)})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const named = `{"state":"idle","name":"api work","nameSource":"user"}`
	for session, activity := range map[string]string{
		"sender": `{"state":"working","turnId":"t1"}`,
		"named":  `{"state":"idle"}`,
		"spare":  `{"state":"idle"}`,
		"auto":   `{"state":"idle","name":"own title","nameSource":"auto"}`,
	} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "claude:" + session, Waiter: "w1", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
		observe(session, 1, activity)
	}
	check := func(want ...string) {
		t.Helper()
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
		if err != nil {
			t.Fatal(err)
		}
		view, err := svc.LinkView(ctx, MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Agents) != len(want) {
			t.Errorf("%d sessions are listed, want %v", len(list.Agents), want)
		}
		for _, session := range []string{"sender", "named", "spare", "auto"} {
			as, err := store.AgentsOf(ctx, "claude:"+session)
			if err != nil || len(as) != 1 {
				t.Fatal(as, err)
			}
			shown := strings.Contains(strings.Join(want, " "), session)
			if in := strings.Contains(string(view.Status), as[0].Handle); in != shown {
				t.Errorf("%s in a paired computer's view: %t, want %t", session, in, shown)
			}
		}
	}
	send := func(name string) error {
		_, err := svc.Send(ctx, Agent, SendRequest{Originator: "claude:sender", To: name, Text: "hello"})
		return err
	}
	check("sender")
	if out := observe("named", 2, named); !out.Recorded {
		t.Fatal(out)
	}
	check("sender", "named")
	if err := send("api work"); err != nil {
		t.Error("a send by the user's name:", err)
	}
	if err := send("own title"); CodeOf(err) != NotFound {
		t.Error("a send by an automatic name:", err)
	}
	// The exact repeat returns the recorded result; the mark stays when a
	// later report has no name.
	if out := observe("named", 2, named); !out.Recorded || out.Stale {
		t.Error("the exact repeat:", out)
	}
	observe("named", 3, `{"state":"idle","name":"new name","nameSource":"user"}`)
	check("sender", "named")
	if err := send("new name"); err != nil {
		t.Error("a send by the name of a rename:", err)
	}
	observe("named", 4, `{"state":"idle"}`)
	check("sender", "named")
}

// A name is no end evidence: a named session whose process left it, and whose
// transcript shows no end, keeps its row and its queued messages,
// also when its first turn is reported while the roster reads it.
func TestNamedSessionIsNotEndedWithoutItsTranscript(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"closed", "moved", "first turn during the read"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			f := newEndEvidenceFixture(t)
			report := func(seq int64, activity string) {
				if out, err := f.svc.Observe(f.ctx, Agent, ObserveRequest{Originator: "claude:s1", Waiter: "same-load", Seq: seq, Activity: json.RawMessage(activity)}); err != nil || !out.Recorded {
					t.Fatal(out, err)
				}
			}
			report(1, `{"state":"idle","name":"api work","nameSource":"user"}`)
			if _, err := f.svc.RegisterWaiter(f.ctx, Agent, WaiterRequest{Originator: "claude:sender", Waiter: "w1", Cwd: "/"}); err != nil {
				t.Fatal(err)
			}
			sent, err := f.svc.Send(f.ctx, Agent, SendRequest{Originator: "claude:sender", To: f.handle, Text: "hello", Delivery: task.DeliveryQueue})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(f.transcript); err != nil {
				t.Fatal(err)
			}
			var during func()
			switch c {
			case "closed":
				f.kill()
			case "first turn during the read":
				during = func() { report(2, `{"state":"working","turnId":"t1","name":"api work","nameSource":"user"}`) }
			}
			a := f.endPass(during)
			m, err := f.store.PeerMessageByID(f.ctx, sent.MessageID)
			if err != nil || a.State != task.AgentActive || a.ReleasedAt != "" || m.State != task.MessageQueued {
				t.Errorf("state %s, message %s, %v", a.State, m.State, err)
			}
		})
	}
}
