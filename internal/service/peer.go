package service

import (
	"context"
	"errors"
	"strings"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// PeerReportRequest is a peer's report on one attempt of a task assigned to
// its session: the shape of an executor's task_done.
type PeerReportRequest struct {
	Originator string   `json:"originator"`
	TaskID     string   `json:"taskId"`
	AttemptID  string   `json:"attemptId"`
	Outcome    string   `json:"outcome"`
	Summary    string   `json:"summary"`
	Branch     string   `json:"branch,omitempty"`
	Commits    []string `json:"commits,omitempty"`
	Checks     []string `json:"checks,omitempty"`
	Questions  []string `json:"questions,omitempty"`
}

// PeerDeclineRequest is a peer's decline of one attempt of its task.
type PeerDeclineRequest struct {
	Originator string `json:"originator"`
	TaskID     string `json:"taskId"`
	AttemptID  string `json:"attemptId"`
	Reason     string `json:"reason"`
}

// PeerAnswer is the result of a report or a decline: the task as it is now,
// and whether the call changed it.
type PeerAnswer struct {
	TaskID string `json:"taskId"`
	State  string `json:"state"`
	// Recorded is false for a repeat (the original is kept); Applied is
	// false for a call that was recorded but changed nothing (an older
	// attempt, or a task that already ended).
	Recorded bool   `json:"recorded"`
	Applied  bool   `json:"applied"`
	Note     string `json:"note,omitempty"`
}

// PeerUnknownRequest is a pull driver's report that it may have shown
// assigned notices but cannot prove it.
type PeerUnknownRequest struct {
	Originator string   `json:"originator"`
	Waiter     string   `json:"waiter"`
	Notices    []string `json:"notices"`
}

// checkPeerDelegate refuses what a peer task does not take.
func checkPeerDelegate(in DelegateRequest) error {
	with := "to"
	if in.To == "" {
		with = "a peer context"
	}
	var causes []task.Cause
	for _, f := range []string{"profile", "provider", "model", "effort", "mode", "speed", "cwd", "worktree", "base", "name", "workspace", "start"} {
		if v, ok := in.given(f); ok {
			causes = append(causes, task.Cause{Field: f, Rule: task.RuleNotWith, Given: v, With: with})
		}
	}
	if len(causes) > 0 {
		return refused(causes)
	}
	if strings.TrimSpace(in.Brief) == "" {
		return fail(InvalidArgument, "Give brief: the task for the peer.")
	}
	if !task.CheckBody(in.Brief) {
		return fail(InvalidArgument, "A peer task's brief is at most 16 KiB of UTF-8 without control characters (tab and newline are allowed). "+
			"Write the rest to a file and name its path.")
	}
	return nil
}

// delegatePeer creates a task for a live peer session. to (in.To) resolves
// as a send's does, only for a new request: a retry was matched before
// (Existing and peerForward, on the request as written). A session of
// another machine gets it through a forward (delegatePeerRemote; key is
// the caller's, "" keyless). assignee is a continued peer context's
// handle.
func (s *Service) delegatePeer(ctx context.Context, role Role, in DelegateRequest, req task.Delegate, assignee, key string) (Task, error) {
	var to task.Agent
	if assignee == "" {
		t, err := s.target(ctx, role, in.Originator, in.To)
		if err != nil {
			return Task{}, err
		}
		if t.unseen {
			return Task{}, notAnswered(t.remote.machine)
		}
		if t.remote != nil {
			return s.delegatePeerRemote(ctx, in, key, req.Files, *t.remote)
		}
		to = t.agent
		assignee = to.Handle
	} else if a, err := s.store.AgentByHandle(ctx, assignee); err == nil {
		to = a
	}
	req.Assignee = assignee
	out, outcome, err := s.store.Delegate(ctx, req)
	if err != nil {
		return Task{}, peerError(err, to)
	}
	w := wireTask(out, role)
	w.Deduplicated = outcome == task.DelegateFoundRecent
	return w, nil
}

func peerError(err error, to task.Agent) error {
	who := agentLabel(to)
	switch {
	case errors.Is(err, task.ErrNotTarget):
		return fail(PermissionDenied, "Agent "+who+" is an executor. To give an executor work, delegate with a profile, "+
			"or send to its task.")
	case errors.Is(err, task.ErrRecipientEnded):
		return refuse(Conflict, "Agent "+who+" ended. Its tasks keep their state and are never sent again. "+
			"Close the task's context, or delegate to an agent that runs. To find one, use", delivery.Action{Tool: "agents"})
	case errors.Is(err, task.ErrSelf):
		return fail(InvalidArgument, "You cannot delegate a task to yourself.")
	}
	return translate(err, delegateMessages)
}

// handles are the roster handles of an originator's sessions.
func (s *Service) handles(ctx context.Context, originator string) ([]string, error) {
	if originator == "" {
		return nil, fail(InvalidArgument, "originator is required")
	}
	mine, err := s.store.AgentsOf(ctx, originator)
	if err != nil {
		return nil, translate(err, agentMessages)
	}
	out := []string{}
	for _, a := range mine {
		out = append(out, a.Handle)
	}
	return out, nil
}

// assignedTo reports whether the task is assigned to a session of originator.
func (s *Service) assignedTo(ctx context.Context, t task.Task, originator string) bool {
	if t.Assignee == "" {
		return false
	}
	a, err := s.store.AgentByHandle(ctx, t.Assignee)
	return err == nil && a.Originator == originator
}

var peerMessages = messages{
	invalid:  "Give taskId and attemptId from the task notice, outcome succeeded, failed or declined, and a summary up to 64 KiB (up to 4096 bytes for declined).",
	notFound: "No task assigned to your session has this taskId and attemptId. Copy both from the task notice; the tasks tool with assigned lists your tasks.",
}

// Report records a peer's report on one attempt of a task assigned to the
// caller's session (only its assignee may report); outcome declined is a
// Decline. The governing attempt's
// report ends the task completed or failed; another attempt's is kept and
// changes nothing. A repeat returns the task with recorded false.
func (s *Service) Report(ctx context.Context, role Role, in PeerReportRequest) (PeerAnswer, error) {
	if err := require(role, Agent, "reporting a task"); err != nil {
		return PeerAnswer{}, err
	}
	if in.Outcome == "declined" {
		// A decline is a report with outcome declined and the reason as
		// its summary, recorded as Decline records it.
		if in.Branch != "" || len(in.Commits) > 0 || len(in.Checks) > 0 || len(in.Questions) > 0 {
			return PeerAnswer{}, fail(InvalidArgument, "A decline takes only taskId, attemptId and the reason as summary.")
		}
		return s.Decline(ctx, role, PeerDeclineRequest{Originator: in.Originator, TaskID: in.TaskID, AttemptID: in.AttemptID, Reason: in.Summary})
	}
	handles, err := s.handles(ctx, in.Originator)
	if err != nil {
		return PeerAnswer{}, err
	}
	if in.Outcome != "succeeded" && in.Outcome != "failed" || strings.TrimSpace(in.Summary) == "" || len(in.Summary) > 64<<10 ||
		len(in.Commits) > 200 || len(in.Checks) > 200 || len(in.Questions) > 50 {
		return PeerAnswer{}, fail(InvalidArgument, peerMessages.invalid)
	}
	t, dup, applied, err := s.store.PeerReport(ctx, handles, in.TaskID, in.AttemptID, task.ObservedReport{Outcome: in.Outcome, Summary: in.Summary,
		Branch: in.Branch, Commits: in.Commits, Checks: in.Checks, Questions: in.Questions})
	if err != nil {
		return PeerAnswer{}, translate(err, peerMessages)
	}
	out := PeerAnswer{TaskID: t.ID, State: t.State, Recorded: !dup, Applied: applied}
	switch {
	case dup:
		out.Note = "A report for this attempt was already recorded; the original is kept."
	case !out.Applied:
		out.Note = "Recorded. The task did not change: this attempt no longer governs it, or it already ended."
	}
	return out, nil
}

// Decline records a peer's refusal of one attempt of its task: rejected, or
// canceled when a cancel was requested (the decline confirms it).
func (s *Service) Decline(ctx context.Context, role Role, in PeerDeclineRequest) (PeerAnswer, error) {
	if err := require(role, Agent, "declining a task"); err != nil {
		return PeerAnswer{}, err
	}
	handles, err := s.handles(ctx, in.Originator)
	if err != nil {
		return PeerAnswer{}, err
	}
	t, applied, err := s.store.PeerDecline(ctx, handles, in.TaskID, in.AttemptID, in.Reason)
	if err != nil {
		return PeerAnswer{}, translate(err, peerMessages)
	}
	out := PeerAnswer{TaskID: t.ID, State: t.State, Recorded: true, Applied: applied}
	if !applied {
		out.Note = "Recorded. The task did not change: this attempt no longer governs it, or it already ended."
	}
	return out, nil
}

// PeerUnknown records a pull driver's report that it may have shown the
// given assigned notices but cannot prove it: their tasks wait for the
// owner, and nothing is shown again. It needs the session's current waiter.
func (s *Service) PeerUnknown(ctx context.Context, role Role, in PeerUnknownRequest) (map[string]bool, error) {
	if err := require(role, Agent, "reporting a delivery"); err != nil {
		return nil, err
	}
	if _, err := s.pull(in.Originator); err != nil {
		return nil, err
	}
	if err := s.store.CheckWaiter(ctx, in.Originator, in.Waiter); err != nil {
		return nil, translate(err, waiterMessages)
	}
	if err := s.store.PeerUnknown(ctx, in.Originator, in.Notices); err != nil {
		return nil, translate(err, messages{invalid: "give 1 to 100 notice ids", notFound: "a notice is not an assigned notice of this session"})
	}
	return map[string]bool{"recorded": true}, nil
}
