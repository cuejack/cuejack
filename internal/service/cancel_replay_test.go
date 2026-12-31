package service

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// keptCloseFixture is a context whose first task's cancel with close
// recorded waits (a second task was open), and whose second task is then
// canceled: the context is settled now.
func keptCloseFixture(t *testing.T) (*Service, *task.Store, Task, Task) {
	t.Helper()
	return keptCloseWith(t, "stop")
}

// keptCloseWith is keptCloseFixture with reason as the first cancel's.
func keptCloseWith(t *testing.T, reason string) (*Service, *task.Store, Task, Task) {
	t.Helper()
	ctx := context.Background()
	svc, s := open(t)
	first := delegate(t, svc, "me", "first")
	c, err := s.Context(ctx, first.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_kept_close"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	second, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "last", ContextID: c.ID, Brief: "more"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "me", Reason: reason, Close: true}); err != nil || out.Closing == nil || out.Closing.Context.Closed {
		t.Fatal(out.Closing, err)
	}
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(ctx, Agent, second.ID, CancelRequest{Originator: "me", Reason: "drop second"}); err != nil {
		t.Fatal(err)
	}
	return svc, s, first, second
}

// An exact repeat answers from the record: a later new close does not
// change it.
func TestKeptReplayAfterNewClose(t *testing.T) {
	ctx := context.Background()
	svc, _, first, _ := keptCloseFixture(t)
	in := CancelRequest{Originator: "me", Reason: "stop", Close: true}
	out, err := svc.Cancel(ctx, Agent, first.ID, in)
	if err != nil || out.Closing == nil || out.Closing.Context.Closed || out.Closing.Kept != "waits" {
		t.Fatalf("expected original kept outcome: %+v %v", out.Closing, err)
	}
	if out, err := svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "me", Reason: "new close", Close: true}); err != nil || out.Closing == nil || !out.Closing.Context.Closed {
		t.Fatalf("new close did not close: %+v %v", out.Closing, err)
	}
	out, err = svc.Cancel(ctx, Agent, first.ID, in)
	if err != nil || out.Closing == nil || out.Closing.Context.Closed || out.Closing.Kept != "waits" {
		t.Fatalf("original replay changed: closed=%v kept=%q err=%v", out.Closing != nil && out.Closing.Context.Closed, out.Closing.Kept, err)
	}
}

// Another requester's cancel with close, with the same reason, is a new
// request, not a repeat.
func TestOtherCallerCanCloseWithSameReason(t *testing.T) {
	ctx := context.Background()
	svc, s, first, second := keptCloseFixture(t)
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "fork", TaskIDs: []string{first.ID, second.ID}}); err != nil {
		t.Fatal(err)
	}
	out, err := svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "fork", Reason: "stop", Close: true})
	if err != nil || out.Closing == nil || !out.Closing.Context.Closed {
		t.Errorf("new holder's close treated as a repeat: %+v %v", out.Closing, err)
	}
	if c, err := s.Context(ctx, first.ContextID); err != nil || !c.Closed {
		t.Errorf("context closed=%v err=%v", c.Closed, err)
	}
}

// A close kept only by a later task says so, and its repeat returns
// not-last.
func TestKeptCloseNamesLaterTask(t *testing.T) {
	ctx := context.Background()
	svc, s := open(t)
	first := delegate(t, svc, "me", "first")
	c, _ := runningTurn(t, s, first, 0, 1)
	second, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "last", ContextID: c.ID, Brief: "more"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(ctx, Agent, second.ID, CancelRequest{Originator: "me", Reason: "drop second"}); err != nil {
		t.Fatal(err)
	}
	in := CancelRequest{Originator: "me", Reason: "stop", Close: true}
	if _, err := svc.Cancel(ctx, Agent, first.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "me"})
	if err != nil || len(n.Notices) != 1 || !strings.Contains(n.Notices[0].Detail, "a later task") {
		t.Fatalf("expected later-task notice: %+v %v", n.Notices, err)
	}
	out, err := svc.Cancel(ctx, Agent, first.ID, in)
	if err != nil || out.Closing == nil || out.Closing.Context.Closed || out.Closing.Kept != "not-last" {
		t.Fatalf("expected recorded not-last: %+v %v", out.Closing, err)
	}
}

// A repeat may leave its reason out: it is answered from the record, not as
// a new close.
func TestRepeatWithoutAReasonIsNoNewClose(t *testing.T) {
	ctx := context.Background()
	svc, s, first, _ := keptCloseFixture(t)
	out, err := svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "me", Close: true})
	if err != nil || out.Closing == nil || !out.Closing.Recorded || out.Closing.Context.Closed || out.Closing.Kept != "waits" {
		t.Fatalf("repeat without a reason = %+v %v", out.Closing, err)
	}
	if c, err := s.Context(ctx, first.ContextID); err != nil || c.Closed {
		t.Fatalf("context closed=%v err=%v", c.Closed, err)
	}
}

// Only a blank reason is absent; another one counts with its spaces.
func TestReasonsAreComparedAsWritten(t *testing.T) {
	ctx := context.Background()
	const padded = " stop "
	svc, _, first, _ := keptCloseWith(t, padded)
	cancel := func(reason string) *ContextClose {
		t.Helper()
		out, err := svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "me", Reason: reason, Close: true})
		if err != nil || out.Closing == nil {
			t.Fatal(out.Closing, err)
		}
		return out.Closing
	}
	for _, repeat := range []string{padded, " \n"} {
		if c := cancel(repeat); !c.Recorded || c.Context.Closed {
			t.Fatalf("cancel %q = %+v", repeat, c)
		}
	}
	if c := cancel("stop"); c.Recorded || !c.Context.Closed {
		t.Fatalf("another reason = %+v", c)
	}

	svc, s := open(t)
	approval := askApproval(t, s, delegate(t, svc, "me", "approval"))
	asking := delegate(t, svc, "me", "question")
	c, _ := runningTurn(t, s, asking, 0, 1)
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsQuestion, Turn: 1,
		Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?"}}}); err != nil {
		t.Fatal(err)
	}
	qs, _, err := s.Questions(ctx, "me", 0, false)
	if err != nil || len(qs) != 1 {
		t.Fatal(qs, err)
	}
	for _, step := range []struct {
		reason string
		same   bool
	}{{padded, true}, {padded, true}, {" \n", true}, {"stop", false}} {
		a, err := svc.Decide(ctx, Agent, approval, DecideRequest{Originator: "me", Option: "allow", Reason: step.reason})
		if step.same && (err != nil || a.Reason != padded) || !step.same && CodeOf(err) != Conflict {
			t.Fatalf("decide %q = %q %v", step.reason, a.Reason, err)
		}
		q, err := svc.Answer(ctx, Agent, qs[0].ID, AnswerRequest{Originator: "me", Decline: true, Reason: step.reason})
		if step.same && (err != nil || q.Reason != padded) || !step.same && CodeOf(err) != Conflict {
			t.Fatalf("answer %q = %q %v", step.reason, q.Reason, err)
		}
	}
}
