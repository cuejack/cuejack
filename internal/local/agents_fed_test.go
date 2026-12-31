package local

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestFederationRemoteAgents(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	r := runOf(t, a, b)
	onb := r.b.agent()
	if _, err := onb.RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:s1", Waiter: "w1", Cwd: r.proj}); err != nil {
		t.Fatal(err)
	}
	ring := json.RawMessage(`{"state":"working","turnId":"t1","running":true,"prompt":"go","steps":[{"tool":"Bash","result":"ok"}],"name":"api work","at":"2026-10-14T04:00:00Z"}`)
	if _, err := onb.ObserveAgent(ctx, service.ObserveRequest{Originator: "claude:s1", Waiter: "w1", Seq: 1, Activity: ring}); err != nil {
		t.Fatal(err)
	}
	// A live Mod answers report requests. Without it each successful read
	// spends the report timeout before it can read the stored activity.
	modCtx, stopMod := context.WithCancel(ctx)
	modDone := make(chan error, 1)
	go func() {
		for seq := int64(2); ; seq++ {
			p, err := onb.Poll(modCtx, service.WaiterRequest{Originator: "claude:s1", Waiter: "w1"}, time.Minute)
			if err != nil {
				if modCtx.Err() != nil {
					err = nil
				}
				modDone <- err
				return
			}
			if !p.Report {
				continue
			}
			if _, err := onb.ObserveAgent(modCtx, service.ObserveRequest{Originator: "claude:s1", Waiter: "w1", Seq: seq, Activity: ring}); err != nil {
				if modCtx.Err() != nil {
					err = nil
				}
				modDone <- err
				return
			}
		}
	}()
	stopReports := sync.OnceFunc(func() {
		stopMod()
		if err := <-modDone; err != nil {
			t.Error("synthetic Mod:", err)
		}
	})
	defer stopReports()
	onB, err := r.b.owner().Agents(ctx, service.AgentsRequest{Scope: service.ScopeMachine})
	if err != nil || len(onB.Agents) != 1 {
		t.Fatal(onB, err)
	}
	handle := onB.Agents[0].Handle + "@b"
	ona := r.a.agent()
	in := service.AgentsRequest{Originator: "me", Scope: service.ScopeAll}
	// Wait for the name and the status together: one snapshot of B can carry
	// the name a concurrent pass recorded beside a status its own roster read
	// took before the report.
	var line service.AgentView
	eventually(t, "b's working session on a", func() bool {
		all, err := ona.Agents(ctx, in)
		if err != nil || len(all.Agents) != 1 {
			return false
		}
		line = all.Agents[0]
		return line.Name == "api work" && line.Status == task.StatusWorking
	})
	if line.Handle != handle || line.Machine != "b" || line.Kind != task.KindSession || line.Harness != "claude" || line.Cwd != r.proj ||
		line.Status != task.StatusWorking || line.NativeKey != "" {
		t.Fatalf("line: %+v", line)
	}
	if m, err := ona.Agents(ctx, service.AgentsRequest{Originator: "me", Scope: service.ScopeMachine}); err != nil || len(m.Agents) != 0 ||
		!strings.Contains(strings.Join(m.NotCovered, " "), "1 sessions on paired machines; scope all lists them.") {
		t.Fatal(m, err)
	}
	for _, name := range []string{handle, "api work", onB.Agents[0].Handle} {
		d, err := ona.Agent(ctx, service.AgentRequest{Agent: name, AgentsRequest: service.AgentsRequest{Originator: "me", Scope: service.ScopeMachine}})
		if err != nil || d.Handle != handle || d.Machine != "b" || d.Reachable == nil || !*d.Reachable || d.Activity == nil ||
			d.Activity.Prompt != "go" || len(d.Activity.Steps) != 1 || d.NativeKey != "" {
			t.Fatalf("read %s: %+v %v", name, d, err)
		}
	}
	read := func() service.AgentDetail {
		t.Helper()
		d, err := ona.Agent(ctx, service.AgentRequest{Agent: handle, AgentsRequest: in})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// A answers past its bounds again: lines are cut on A too.
	r.a.faults.setRewrite(federation.AgentPath, func(body []byte) []byte {
		var d map[string]any
		if json.Unmarshal(body, &d) != nil {
			return body
		}
		steps := make([]string, 40)
		for i := range steps {
			steps[i] = strings.Repeat("s", 1000)
		}
		d["activity"] = map[string]any{"source": "claude", "prompt": strings.Repeat("p", 4000), "steps": steps}
		out, _ := json.Marshal(d)
		return out
	})
	d := read()
	if d.Reachable == nil || !*d.Reachable || len(d.Activity.Steps) != federation.MaxAgentLines-2 || len(d.Activity.Prompt) > federation.MaxAgentLine ||
		len(d.Activity.Steps[0]) > federation.MaxAgentLine {
		t.Fatalf("unbounded answer: %+v", d.Activity)
	}
	// An answer above the 64 KiB limit is no answer.
	r.a.faults.setRewrite(federation.AgentPath, func(body []byte) []byte {
		return append(bytes.TrimSuffix(bytes.TrimSpace(body), []byte("}")), []byte(`,"x":"`+strings.Repeat("x", federation.MaxAgentAnswer)+`"}`)...)
	})
	if d := read(); d.Reachable == nil || *d.Reachable || d.Handle != handle || d.Activity != nil {
		t.Fatalf("an oversized answer was read: %+v", d)
	}
	r.a.faults.setRewrite("", nil)
	// B stops: the read gives the line, and the line turns unverifiable.
	stopReports()
	r.b.halt()
	if d := read(); d.Reachable == nil || *d.Reachable || d.Handle != handle {
		t.Fatalf("offline read: %+v", d)
	}
	eventually(t, "an unverifiable line", func() bool {
		all, err := ona.Agents(ctx, in)
		return err == nil && len(all.Agents) == 1 && all.Agents[0].Status == task.StatusUnverifiable &&
			strings.HasPrefix(all.Agents[0].Why, "Machine b is unreachable since ") && strings.HasSuffix(all.Agents[0].Why, "It may still run.")
	})
}

// A pairing removed while A reads one of B's sessions gives no detail of that
// read, nor the view's line.
func TestFederationRemoteReadAfterRemove(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	r := runOf(t, a, b)
	if _, err := b.agent().RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:s1", Waiter: "w1", Cwd: r.proj}); err != nil {
		t.Fatal(err)
	}
	ring := json.RawMessage(`{"state":"working","turnId":"t1","running":true,"prompt":"private current activity","steps":[],"name":"api work"}`)
	if _, err := b.agent().ObserveAgent(ctx, service.ObserveRequest{Originator: "claude:s1", Waiter: "w1", Seq: 1, Activity: ring}); err != nil {
		t.Fatal(err)
	}
	in := service.AgentsRequest{Originator: "me", Scope: service.ScopeAll}
	var handle string
	eventually(t, "the session on a", func() bool {
		l, err := a.agent().Agents(ctx, in)
		if err == nil && len(l.Agents) == 1 {
			handle = l.Agents[0].Handle
		}
		return handle != ""
	})
	a.faults.setRewrite(federation.AgentPath, func(body []byte) []byte {
		if _, err := a.owner().RemoveMachine(ctx, r.m.PairingID); err != nil {
			t.Error(err)
		}
		return body
	})
	d, err := a.agent().Agent(ctx, service.AgentRequest{Agent: handle, AgentsRequest: in})
	if service.CodeOf(err) != service.PermissionDenied || d.Activity != nil {
		t.Fatalf("a removed pairing's read: %+v %v", d, err)
	}
}

// A in quarantine reads B's status for its owner, but its agents see no
// session of B.
func TestFederationQuarantineHidesRemoteSessions(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	r := runOf(t, a, b)
	a.halt()
	if _, err := DeclareRestore(ctx, a.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := b.agent().RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:after", Waiter: "w1", Cwd: r.proj}); err != nil {
		t.Fatal(err)
	}
	// A session that ran a turn is listed.
	if _, err := b.agent().ObserveAgent(ctx, service.ObserveRequest{Originator: "claude:after", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"state":"idle","turnId":"t0"}`)}); err != nil {
		t.Fatal(err)
	}
	a.start()
	eventually(t, "the owner's view in quarantine", func() bool {
		st, err := a.owner().Status(ctx, service.StatusRequest{})
		if err != nil {
			return false
		}
		for _, m := range st.Machines {
			if m.View != nil {
				for _, repo := range m.View.Repositories {
					for _, w := range repo.Workspaces {
						if len(w.Agents) > 0 {
							return true
						}
					}
				}
			}
		}
		return false
	})
	if a.list().Identity.RestoredAt == "" {
		t.Fatal("not in quarantine")
	}
	if l, err := a.agent().Agents(ctx, service.AgentsRequest{Scope: service.ScopeAll, Originator: "me"}); err != nil || len(l.Agents) != 0 {
		t.Fatalf("quarantined listing: %+v %v", l, err)
	}
}
