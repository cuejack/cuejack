package service

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Whatever comes for a session just before or just after its hide, the status
// gives the session with it: the screens then show the row.
func TestHiddenSessionKeepsWhatComesForIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		come func(*Service, map[string]string) error
		says func(StatusAgent) bool
	}{
		"task": {func(s *Service, h map[string]string) error {
			_, err := s.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:boss", To: h["quiet"], Brief: "review it"})
			return err
		}, func(a StatusAgent) bool { return a.OpenTasks == 1 }},
		"message": {func(s *Service, h map[string]string) error {
			_, err := s.Send(ctx, Agent, SendRequest{Originator: "pull:boss", To: h["quiet"], Text: "hello"})
			return err
		}, func(a StatusAgent) bool { return a.WaitingMessages == 1 }},
		"prompt": {func(s *Service, _ map[string]string) error {
			return s.prompts.add("pull:quiet", harness.Prompt{ID: "p", Title: "Run ls?"}, true, false)
		}, func(a StatusAgent) bool { return a.Status == task.StatusWaitingOnUser }},
	} {
		for _, first := range []string{"hide first", name + " first"} {
			t.Run(name+"/"+first, func(t *testing.T) {
				t.Parallel()
				names := &sync.Map{}
				svc, _ := openRoster(t, pullFake{names: names})
				h := peers(t, svc, names, map[string]string{"quiet": "Quiet", "boss": "Boss"})
				steps := []func() error{
					func() error { return svc.HideSessions(ctx, Owner, HideSessionsRequest{Agents: []string{h["quiet"]}}) },
					func() error { return tc.come(svc, h) },
				}
				if first != "hide first" {
					slices.Reverse(steps)
				}
				for _, step := range steps {
					if err := step(); err != nil {
						t.Fatal(err)
					}
				}
				st, err := svc.Status(ctx, Owner, StatusRequest{})
				rows, _ := statusAgents(st)
				if a := rows[h["quiet"]]; err != nil || !a.Hidden || !tc.says(a) {
					t.Fatalf("%+v %v", a, err)
				}
			})
		}
	}
}

// To agents a hidden session is an ordinary one: it is listed with no word of
// the hide, and a send to it is delivered, which its poll then takes as a
// contact that ends the hide.
func TestHiddenSessionIsOrdinaryToAgents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"quiet": "Quiet", "boss": "Boss"})
	list := func() []AgentView {
		t.Helper()
		l, err := svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeMachine, Originator: "pull:boss"})
		if err != nil {
			t.Fatal(err)
		}
		return l.Agents
	}
	hide := HideSessionsRequest{Agents: []string{h["quiet"]}}
	before := list()
	for _, role := range []Role{Agent, 0} {
		if err := svc.HideSessions(ctx, role, hide); CodeOf(err) != PermissionDenied {
			t.Fatal(role, err)
		}
	}
	if err := svc.HideSessions(ctx, Owner, HideSessionsRequest{Agents: []string{h["quiet"], "none"}}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if err := svc.HideSessions(ctx, Owner, HideSessionsRequest{}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	if err := svc.HideSessions(ctx, Owner, hide); err != nil {
		t.Fatal(err)
	}
	after := list()
	if len(before) != 2 || len(after) != 2 {
		t.Fatal(before, after)
	}
	for _, a := range after {
		if a.Hidden || a.ForgotAt != "" || a.ForgetReason != "" || a.Status != before[slices.IndexFunc(before, func(b AgentView) bool { return b.Handle == a.Handle })].Status {
			t.Fatalf("%+v", a)
		}
	}
	if d, err := svc.Agent(ctx, Owner, AgentRequest{Agent: h["quiet"]}); err != nil || !d.Hidden || d.ForgetReason != "Hidden by the owner." {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:boss", To: h["quiet"], Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:quiet", Waiter: "wquiet"}, 0)
	if err != nil || len(got.Notices) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if d, err := svc.Agent(ctx, Owner, AgentRequest{Agent: h["quiet"]}); err != nil || d.Hidden {
		t.Fatalf("%+v %v", d, err)
	}
}
