package service

import (
	"context"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestLauncherRecordedAtRegistration(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}}, pushFake{seen: map[string]harness.Observation{}})
	launchers := map[int]string{4242: "Paseo"}
	asked := []int{}
	svc.findLauncher = func(_ context.Context, pid int) string {
		asked = append(asked, pid)
		return launchers[pid]
	}
	ctx := context.Background()
	register := func(pid int, waiter string) {
		t.Helper()
		if _, err := svc.RegisterWaiter(WithPeer(ctx, pid), Agent, WaiterRequest{Originator: "pull:s1", Waiter: waiter, Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(role Role) (string, string) {
		t.Helper()
		list, err := svc.Agents(ctx, role, AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list.Agents {
			if a.Harness != "pull" {
				continue
			}
			d, err := svc.Agent(ctx, role, AgentRequest{Agent: a.Handle, AgentsRequest: AgentsRequest{Originator: "pull:s1"}})
			if err != nil {
				t.Fatal(err)
			}
			return a.Launcher, d.Launcher
		}
		t.Fatal("no session listed", list)
		return "", ""
	}
	status := func() string {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					if a.Harness == "pull" {
						return a.Launcher
					}
				}
			}
		}
		t.Fatal("no session in the snapshot", st)
		return ""
	}

	register(4242, "w1")
	if l, d := shown(Owner); l != "Paseo" || d != "Paseo" || status() != "Paseo" {
		t.Fatalf("owner views: list %q, show %q, status %q", l, d, status())
	}
	if l, d := shown(Agent); l != "" || d != "" {
		t.Fatalf("agent socket views carry the launcher: %q %q", l, d)
	}
	// A call registration (a Codex thread's first call) does not touch it.
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := shown(Owner); l != "Paseo" {
		t.Fatalf("launcher after another registration = %q", l)
	}
	// A resume in a process whose launcher is unknown shows none, not
	// the older reading; one without a peer pid asks nothing.
	register(77, "w2")
	if l, _ := shown(Owner); l != "" {
		t.Fatalf("unknown reading kept %q", l)
	}
	register(4242, "w3")
	register(0, "w4")
	if l, _ := shown(Owner); l != "" || len(asked) != 3 {
		t.Fatalf("launcher %q, asked %v", l, asked)
	}
}
