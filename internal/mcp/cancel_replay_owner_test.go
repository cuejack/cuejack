package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A replay of a close kept by another session's task, after the agent
// took that task back and closed the context, states no current facts.
func TestReplayDoesNotClaimCurrentOwnerOnly(t *testing.T) {
	ctx := context.Background()
	s := ledger(t, stateDir(t))
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), nil)
	first, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{
		Originator: "me", Key: "first", Profile: "fake", Brief: "first", Cwd: t.TempDir(), Worktree: new(bool),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(ctx, service.Agent, first.ID, service.CancelRequest{Originator: "me", Reason: "drop first"}); err != nil {
		t.Fatal(err)
	}
	last, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "me", Key: "last", ContextID: first.ContextID, Brief: "last"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, last.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_replay"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || a == nil || a.TaskID != last.ID {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	in := service.CancelRequest{Originator: "me", Reason: "stop", Close: true}
	if _, err := svc.Cancel(ctx, service.Agent, last.ID, in); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"fork", "me"} {
		if _, err := svc.Claim(ctx, service.Agent, service.ClaimRequest{Originator: actor, TaskIDs: []string{first.ID}}); err != nil {
			t.Fatal(err)
		}
		if actor == "fork" {
			if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	close, err := svc.Close(ctx, service.Agent, c.ID, service.OriginatorRequest{Originator: "me"})
	if err != nil || !close.Closed {
		t.Fatalf("the same agent should be able to close it now: %v, %v", close.Closed, err)
	}
	replay, err := svc.Cancel(ctx, service.Agent, last.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	got := cancellation(replay).Context
	advice, _ := got["next"].(string)
	if strings.Contains(advice, "another session holds") || strings.Contains(advice, "only the owner can close it now") ||
		got["recorded"] != true || got["kept"] != string(task.CloseOtherRoute) {
		t.Fatalf("the replay claims current ownership facts contradicted by the newly successful agent close: %+v", got)
	}
}
