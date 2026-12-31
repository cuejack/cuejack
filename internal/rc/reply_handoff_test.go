package rc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
)

// A row shows the words of the conversation that serves it now: a handoff
// brings the other one's own, and /clear starts with none.
func TestAReplyStaysWithItsConversation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, want string }{{"handoff", "ONLY-B"}, {"live handoff", "ONLY-B"}, {"clear", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRigWith(t, rigOptions{plugins: plugins})
			p, _ := r.device("phone")
			dir := t.TempDir()
			load := func(id, waiter string) (role, handle string) {
				l, err := r.svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: "claude:" + id, Waiter: waiter, Cwd: dir})
				if err != nil {
					t.Fatal(err)
				}
				a, err := r.st.AgentsOf(ctx, l.Originator)
				if err != nil || len(a) != 1 {
					t.Fatal(a, err)
				}
				return l.Originator, a[0].Handle
			}
			report := func(role, waiter string, seq int64, raw string) {
				if o, err := r.svc.Observe(ctx, service.Agent, service.ObserveRequest{Originator: role, Waiter: waiter, Seq: seq, Activity: json.RawMessage(raw)}); err != nil || !o.Recorded {
					t.Fatal(o, err)
				}
			}
			line := func(handle string) string {
				var v rc.View
				if err := json.Unmarshal(p.call("status.read", ``).Body, &v); err != nil {
					t.Fatal(err)
				}
				for _, repo := range v.Repos {
					for _, w := range repo.Workspaces {
						for _, a := range w.Agents {
							if a.Handle == handle && a.Reply != nil {
								return a.Reply.Line
							}
						}
					}
				}
				return ""
			}
			role, handle := load("alpha", "wa")
			report(role, "wa", 1, `{"state":"idle","turnId":"ta","text":"ONLY-A","at":"2026-12-25T13:00:00Z"}`)
			if got := line(handle); got != "ONLY-A" {
				t.Fatal(got)
			}
			if tc.name != "live handoff" {
				if _, err := r.svc.ReleaseWaiter(ctx, service.Agent, service.WaiterRequest{Originator: role, Waiter: "wa"}); err != nil {
					t.Fatal(err)
				}
			}
			next, waiter := "beta", "wb"
			if tc.name == "clear" {
				waiter = "wa"
			}
			to, other := load(next, waiter)
			if tc.name != "clear" {
				report(to, waiter, 1, `{"state":"idle","turnId":"tb","text":"ONLY-B"}`)
				if _, err := r.svc.Handoff(ctx, service.Owner, service.HandoffRequest{From: handle, To: other, Key: "k"}); err != nil {
					t.Fatal(err)
				}
				to, other = load(next, waiter)
				if to != role || other != handle {
					t.Fatal("the row did not pass on", to, other)
				}
			}
			report(to, waiter, 2, `{"state":"working","turnId":"tb2","running":true}`)
			if got := line(other); got != tc.want {
				t.Fatalf("the row says %q, want %q", got, tc.want)
			}
		})
	}
}
