package service

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/task"
)

var approvalMessages = messages{invalid: "approval id and cursor must be valid", notFound: "approval not found for this originator"}

// Approvals lists the caller's approvals awaiting a decision, or all of them,
// a page at a time.
func (s *Service) Approvals(ctx context.Context, role Role, who, cursor string, all bool) (ApprovalPage, error) {
	if err := require(role, Agent, "reading approvals"); err != nil {
		return ApprovalPage{}, err
	}
	who, err := originator(role, who)
	if err != nil {
		return ApprovalPage{}, err
	}
	after, err := decodeCursor(approvalCursor, cursor)
	if err != nil {
		return ApprovalPage{}, err
	}
	list, more, err := s.store.Approvals(ctx, who, after, all)
	out := ApprovalPage{Approvals: make([]Approval, 0, len(list))}
	for _, a := range list {
		out.Approvals = append(out.Approvals, wireApproval(a, role))
	}
	if more {
		out.NextCursor = encodeCursor(approvalCursor, list[len(list)-1].Sequence)
	}
	return out, translate(err, approvalMessages)
}

// Approval reads one approval with the executor's request verbatim.
func (s *Service) Approval(ctx context.Context, role Role, who, id string) (Approval, error) {
	if err := require(role, Agent, "reading an approval"); err != nil {
		return Approval{}, err
	}
	who, err := originator(role, who)
	if err != nil {
		return Approval{}, err
	}
	out, err := s.store.Approval(ctx, who, id)
	return wireApproval(out, role), translate(err, approvalMessages)
}

// Decide records a review: an offered option, or an escalation to the owner.
// The owner role alone makes a decision human; there is no request field for
// it. An escalated request accepts only the owner's decision, and an agent
// picks only one-time options.
func (s *Service) Decide(ctx context.Context, role Role, id string, in DecideRequest) (Approval, error) {
	m := messages{
		invalid:  "decide needs exactly one of an offered option or escalate (agents only); " + longReason,
		notFound: "approval not found for this originator",
		conflict: "the approval already has a different decision or escalation, or it is no longer pending",
		denied:   "the approval was escalated; only the owner socket can decide it",
	}
	if err := require(role, Agent, "deciding an approval"); err != nil {
		return Approval{}, err
	}
	in.Reason = reasonOf(in.Reason)
	owner := role == Owner
	if !owner && in.Originator == "" {
		return Approval{}, fail(InvalidArgument, "originator is required for an agent's review; human decisions use the owner socket")
	}
	if owner {
		in.Originator = ""
	} else if err := s.mayDecide(ctx, role, in.Originator, id, in); err != nil {
		return Approval{}, err
	}
	out, err := s.store.Decide(ctx, task.Decision{ID: id, Originator: in.Originator, Owner: owner, Option: in.Option, Escalate: in.Escalate, Reason: in.Reason,
		DeviceID: in.DeviceID})
	if errors.Is(err, task.ErrNotFound) {
		if e := s.remoteRequest(ctx, in.Originator, id); e != nil {
			return Approval{}, e
		}
	}
	if errors.Is(err, task.ErrOwnerOnly) && in.DeviceID != "" {
		return Approval{}, fail(PermissionDenied, "Option "+quote(in.Option)+" is not a one-time option. Decide it on the Mac.")
	}
	if errors.Is(err, task.ErrOwnerOnly) {
		return Approval{}, fail(PermissionDenied, "option "+quote(in.Option)+" is owner-only: it is not a one-time option (kind allow_once or reject_once), "+
			"so it may persist a rule or grant beyond this request. Pick a one-time option, or escalate to the owner if this one is needed")
	}
	return wireApproval(out, role), translate(err, m)
}
