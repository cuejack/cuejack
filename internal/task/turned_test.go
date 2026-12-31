package task

import (
	"context"
	"testing"
)

func TestUntriedSessionListedAfterTurn(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	listed := func(gone bool, handle string) bool {
		t.Helper()
		list, _, err := s.Agents(ctx, gone)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.Handle == handle {
				return true
			}
		}
		return false
	}
	r := AgentRegistration{Harness: "claude", NativeKey: "s1", Untried: true}
	a, err := s.RegisterAgent(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if a.Turned || !a.Untried() || listed(false, a.Handle) || listed(true, a.Handle) {
		t.Fatal("an untried session is not untried, or the roster read has it", a)
	}
	if hidden, err := s.UntriedAgents(ctx, false); err != nil || len(hidden) != 1 || hidden[0].Handle != a.Handle {
		t.Fatal("the untried read misses it", hidden, err)
	}
	// A session registered without Untried (other plugins) is listed.
	b, err := s.RegisterAgent(ctx, AgentRegistration{Harness: "claude", NativeKey: "s2"})
	if err != nil || !b.Turned || b.Untried() || !listed(false, b.Handle) {
		t.Fatal(b, err)
	}
	if changed, err := s.MarkTurned(ctx, "claude:s1"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if changed, err := s.MarkTurned(ctx, "claude:s1"); err != nil || changed {
		t.Fatal("a second mark changed an entry", changed, err)
	}
	if got, err := s.AgentByHandle(ctx, a.Handle); err != nil || got.Untried() || !listed(false, a.Handle) {
		t.Fatal("a turned session is still untried or not listed", got, err)
	}
	if hidden, err := s.UntriedAgents(ctx, true); err != nil || len(hidden) != 0 {
		t.Fatal(hidden, err)
	}
	// A later untried registration of the same session keeps the mark.
	if again, err := s.RegisterAgent(ctx, r); err != nil || again.Handle != a.Handle || !again.Turned {
		t.Fatal(again, err)
	}
}
