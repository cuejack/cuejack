package menubar

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// pullSessions is a pull plugin like Claude's: a session whose current
// waiter sent no report has no state.
type pullSessions struct{}

func (pullSessions) Name() string                       { return "pull" }
func (pullSessions) Kind() harness.Kind                 { return harness.Pull }
func (pullSessions) CheckAddress(json.RawMessage) error { return errors.New("no address") }
func (pullSessions) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		out[t.Native] = harness.Observation{Status: task.StatusUnverifiable, Why: "no report"}
	}
	return out
}

// An unverifiable session with an uncertain peer task (the peer may have
// shown it but cannot prove it), two days later.
func TestUncertainPeerTaskKeepsTheSessionOut(t *testing.T) {
	ctx := context.Background()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg, err := harness.NewRegistry(pullSessions{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(plugins, nil), reg)
	for _, native := range []string{"lead", "p1"} {
		if _, err := svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: "pull:" + native, Waiter: "w" + native, Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Agents(ctx, service.Owner, service.AgentsRequest{Scope: service.ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	peer := ""
	for _, a := range list.Agents {
		if a.NativeKey == "p1" {
			peer = a.Handle
		}
	}
	tk, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "pull:lead", To: peer, Brief: "review it"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, service.Agent, service.WaiterRequest{Originator: "pull:p1", Waiter: "wp1"}, 0)
	if err != nil || len(p.Notices) != 1 {
		t.Fatal(p, err)
	}
	if _, err := svc.PeerUnknown(ctx, service.Agent, service.PeerUnknownRequest{Originator: "pull:p1", Waiter: "wp1", Notices: []string{p.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	session := func(st service.Status) (service.StatusAgent, bool) {
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					if a.Handle == peer {
						return a, true
					}
				}
			}
		}
		return service.StatusAgent{}, false
	}
	a, ok := session(st)
	if !ok || a.Status != task.StatusUnverifiable || a.OpenTasks != 1 || a.LastSeen == "" {
		t.Fatalf("want the peer unverifiable, with open work and lastSeen: %+v", a)
	}
	for r := range st.Repositories {
		for w := range st.Repositories[r].Workspaces {
			for i := range st.Repositories[r].Workspaces[w].Agents {
				st.Repositories[r].Workspaces[w].Agents[i].DaySilent = true
			}
		}
	}
	found := false
	for _, r := range shapeAt(plugins, st, time.Now()).Presentation.Repositories {
		for _, w := range r.Workspaces {
			for _, ap := range w.Agents {
				if ap.Handle == peer {
					found = true
					if ap.Folded || !ap.Unheard.Sign || !ap.NeedsYou {
						t.Fatalf("the session of uncertain task %s must need the owner and not fold: %+v", tk.ID, ap)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("the peer session is not shown")
	}
}
