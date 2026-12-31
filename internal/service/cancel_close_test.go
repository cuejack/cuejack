package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// runningTurn starts tk's first attempt in its session with a prompt at
// turn: a turn that runs.
func runningTurn(t *testing.T, s *task.Store, tk Task, from int64, turn int) (task.Context, *task.Attempt) {
	t.Helper()
	ctx := context.Background()
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_cancel_close"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || a == nil || a.TaskID != tk.ID {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, from, from+1, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: turn}}); err != nil {
		t.Fatal(err)
	}
	return c, a
}

// A deferred close checks what close checks: an accepted earlier task
// whose question waits for the owner keeps the context open.
func TestDeferredCloseKeepsAnOwnerQuestion(t *testing.T) {
	ctx := context.Background()
	svc, s := open(t)
	first := delegate(t, svc, "me", "first")
	c, a := runningTurn(t, s, first, 0, 1)
	obs := []task.Observation{
		{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?", OutsideTurn: true}},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"},
	}
	if err := s.Import(ctx, c.SessionID, 1, 4, obs); err != nil {
		t.Fatal(err)
	}
	qs, _, err := s.Questions(ctx, "me", 0, false)
	if err != nil || len(qs) != 1 {
		t.Fatal(qs, err)
	}
	q, err := s.AnswerQuestion(ctx, task.Answer{Originator: "me", ID: qs[0].ID, Escalate: true, Reason: "owner decides"})
	if err != nil || !q.Escalated {
		t.Fatal(q, err)
	}
	if _, err := svc.Accept(ctx, Agent, first.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	last, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "last", ContextID: c.ID, Brief: "more"})
	if err != nil {
		t.Fatal(err)
	}
	runningTurn(t, s, last, 4, 2)
	in := CancelRequest{Originator: "me", Reason: "stop", Close: true}
	out, err := svc.Cancel(ctx, Agent, last.ID, in)
	if err != nil || out.State != task.Working || out.Closing == nil || out.Closing.Context.Closed {
		t.Fatal(out.State, out.Closing, err)
	}
	if err := s.Import(ctx, c.SessionID, 5, 6, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 2}}); err != nil {
		t.Fatal(err)
	}
	if last, err := s.Get(ctx, last.ID); err != nil || last.State != task.Canceled {
		t.Fatal(last.State, err)
	}
	if after, err := s.Context(ctx, c.ID); err != nil || after.Closed {
		t.Errorf("closed=%t with an unanswered owner question, err=%v", after.Closed, err)
	}
	if _, err := s.AnswerQuestion(ctx, task.Answer{Owner: true, ID: q.ID, Action: "decline", Reason: "owner decision"}); err != nil {
		t.Errorf("answer failed (session closed=%t): %v", errors.Is(err, task.ErrSessionClosed), err)
	}
}

// An exact repeat of a cancel with close returns the close recorded when
// the cancel completed, never a close with later facts.
func TestRepeatedCancelReturnsTheRecordedClose(t *testing.T) {
	ctx := context.Background()
	svc, s := open(t)
	first := delegate(t, svc, "me", "first")
	c, _ := runningTurn(t, s, first, 0, 1)
	second, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "last", ContextID: c.ID, Brief: "more"})
	if err != nil {
		t.Fatal(err)
	}
	in := CancelRequest{Originator: "me", Reason: "stop", Close: true}
	if out, err := svc.Cancel(ctx, Agent, first.ID, in); err != nil || out.Closing == nil || out.Closing.Context.Closed {
		t.Fatal(out.Closing, err)
	}
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "me"})
	if err != nil || len(n.Notices) != 1 || !strings.Contains(n.Notices[0].Detail, "was not closed") {
		t.Fatalf("no recorded kept close: %+v %v", n.Notices, err)
	}
	if _, err := svc.Cancel(ctx, Agent, second.ID, CancelRequest{Originator: "me", Reason: "drop second"}); err != nil {
		t.Fatal(err)
	}
	out, err := svc.Cancel(ctx, Agent, first.ID, in)
	if err != nil || out.Closing == nil || out.Closing.Context.Closed || out.Closing.Kept != string(task.CloseWaits) {
		t.Fatalf("exact repeat closed a context the recorded close kept: %+v %v", out.Closing, err)
	}
	// A new close request (another reason) is checked now.
	out, err = svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "me", Reason: "close it now", Close: true})
	if err != nil || out.Closing == nil || !out.Closing.Context.Closed || out.Closing.Kept != "" {
		t.Fatalf("a new close request = %+v %v", out.Closing, err)
	}
}

// A quiet canceled notice goes by no push, poll or turn hook; the
// session's own notices read returns it and an ack settles it.
func TestQuietCanceledOnlyByTheSessionsRead(t *testing.T) {
	ctx := context.Background()
	svc, s := open(t)
	tk := delegate(t, svc, "stub:me", "task")
	c, _ := runningTurn(t, s, tk, 0, 1)
	waiter := WaiterRequest{Originator: "stub:me", Waiter: "review", Cwd: "/"}
	if _, err := svc.RegisterWaiter(ctx, Agent, waiter); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "stub:me", Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	if d, err := s.BeginDigest(ctx, "stub:me", "stub", task.DigestOptions{}); err != nil || d != nil {
		t.Errorf("automatic push: %+v %v", d, err)
	}
	if p, err := svc.Poll(ctx, Agent, waiter, 0); err != nil || len(p.Notices) != 0 {
		t.Errorf("automatic poll: %+v %v", p.Notices, err)
	}
	if d, err := s.HandDigest(ctx, "stub:me", "stub", "turn-1", task.DigestOptions{}); err != nil || d != nil {
		t.Errorf("turn hook: %+v %v", d, err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "stub:me"})
	if err != nil || len(n.Notices) != 1 || n.Notices[0].Kind != task.NoticeCanceled {
		t.Fatalf("explicit notice read: %+v %v", n.Notices, err)
	}
	if n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "stub:me", Ack: []string{n.Notices[0].ID}}); err != nil || len(n.Notices) != 0 {
		t.Fatalf("acked notice: %+v %v", n.Notices, err)
	}
}

// A close kept only by another session's task says so.
func TestKeptCloseNamesTheOtherHolder(t *testing.T) {
	ctx := context.Background()
	svc, s := open(t)
	first := delegate(t, svc, "me", "first")
	if out, err := svc.Cancel(ctx, Agent, first.ID, CancelRequest{Originator: "me", Reason: "drop first"}); err != nil || out.State != task.Canceled {
		t.Fatal(out.State, err)
	}
	last, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "last", ContextID: first.ContextID, Brief: "more"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := runningTurn(t, s, last, 0, 1)
	if _, err := svc.Cancel(ctx, Agent, last.ID, CancelRequest{Originator: "me", Reason: "stop", Close: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "fork", TaskIDs: []string{first.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "me"})
	if err != nil || len(n.Notices) != 1 || n.Notices[0].Kind != task.NoticeCanceled {
		t.Fatal(n.Notices, err)
	}
	if !strings.Contains(n.Notices[0].Detail, "another session") {
		t.Fatalf("the only reason to keep the context is another holder: %s", n.Notices[0].Detail)
	}
}
