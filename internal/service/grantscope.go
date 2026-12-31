package service

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/task"
)

// A connected agent's grant has the owner's agent powers, limited by its
// scope (service-grants.md; decisions "Scope, corrected", "Risky steps,
// final", "Use all my Macs default"): Risky steps (Ask me: approvals go to
// the owner and no mode skips them; Let its agents decide, the default:
// it answers its executors' approvals, no mode skips them; Never ask: no
// limit) and Use all my Macs (on by default). The scope is carried with
// the work, not checked at each entry: every context records the origin
// it was created under (task.Origin), a context made by an executor
// inherits its own context's origin, and a request to another machine
// carries the level, which that machine records and enforces. Three
// functions decide: admitMode (a context's mode), mayDecide (who answers
// an executor's approval) and reaches (other machines).

type executorKey struct{}

// WithExecutorSession marks ctx as a call from inside the executor session
// of host incarnation inc (mcp.Nested): its origin is its context's.
func WithExecutorSession(ctx context.Context, inc string) context.Context {
	return context.WithValue(ctx, executorKey{}, inc)
}

type originKey struct{}

// withOrigin marks ctx as a request another machine sent with an origin
// (federation intake): its new contexts record it.
func withOrigin(ctx context.Context, o task.Origin) context.Context {
	return context.WithValue(ctx, originKey{}, o)
}

var (
	onlyThisMac  = fail(PermissionDenied, "This agent's grant reaches only this computer. The owner can turn on Use all my Macs for it in Cuejack's Settings. Nothing was sent.")
	noHighMode   = fail(PermissionDenied, "This work comes from a connected agent whose Risky steps level does not allow modes that skip the owner's approvals. Use another mode, or ask the owner to set Risky steps to Never ask.")
	chainStopped = fail(PermissionDenied, "The grant of the connected agent that started this work was revoked. Its work takes no new turns or delegations.")
	unknownExec  = fail(PermissionDenied, "Cuejack does not know the executor session these calls come from, so it cannot apply its limits. Restart the session from Cuejack.")
)

// callerOrigin is the origin of a caller's new work: none for the owner;
// the carried one for another machine's request; the context's for an
// executor's own calls; the grant's for a connected agent's handle.
func (s *Service) callerOrigin(ctx context.Context, role Role, originator string) (task.Origin, error) {
	if role == Owner {
		return task.Origin{}, nil
	}
	if o, ok := ctx.Value(originKey{}).(task.Origin); ok {
		return o, nil
	}
	if inc, ok := ctx.Value(executorKey{}).(string); ok {
		id, err := s.store.ContextOfIncarnation(ctx, inc)
		if errors.Is(err, task.ErrNotFound) {
			return task.Origin{}, unknownExec
		} else if err != nil {
			return task.Origin{}, translate(err, messages{})
		}
		return s.contextOrigin(ctx, id)
	}
	o, err := s.store.OriginOf(ctx, originator)
	if errors.Is(err, task.ErrGrantRevoked) {
		return task.Origin{}, fail(PermissionDenied, grantRevoked)
	}
	return o, translate(err, messages{})
}

// contextOrigin is the origin of work in a context, with its scope now: a
// grant's read from the grant (a revoked grant stops its chain). On a
// request of another machine that carries a level, that level holds for
// the request unless the chain's root here holds a newer revision; the
// request's transaction records it on the root only when the request is
// accepted (task.ReceiptIn.Carried), so the context and its descendants
// follow the sending grant's scope. Without one (an older sender), the
// last level recorded holds.
func (s *Service) contextOrigin(ctx context.Context, contextID string) (task.Origin, error) {
	o, err := s.store.ContextOrigin(ctx, contextID)
	if errors.Is(err, task.ErrGrantRevoked) {
		return task.Origin{}, chainStopped
	}
	if err != nil {
		return task.Origin{}, translate(err, contextMessages)
	}
	if carried, ok := ctx.Value(originKey{}).(task.Origin); ok && o.Grant == "" && (o.Context == "" || carried.Revision >= o.Revision) {
		carried.Context = o.Context
		return carried, nil
	}
	return o, nil
}

// recorded is the origin a new context records: a grant or a root context
// by reference (their scope is read when used), else the level a request
// of another machine carried (the new context is its chain's root).
func recorded(o task.Origin) task.Origin {
	switch {
	case o.Grant != "":
		return task.Origin{Grant: o.Grant}
	case o.Context != "":
		return task.Origin{Context: o.Context}
	}
	return o
}

// admitMode is the one point that admits a context's mode: under Ask me
// and Let its agents decide no high-permission mode (one that skips the
// owner's approvals); Never ask and no origin have no limit. Every path
// that sets or changes a context's mode calls it: a new context, a
// continuation, an adjust's settings, a schedule's run and
// another machine's request.
func admitMode(o task.Origin, high bool) error {
	if high && (o.Risky == task.RiskyAsk || o.Risky == task.RiskyAgents) {
		return noHighMode
	}
	return nil
}

// reaches reports whether an origin may name another machine.
func reaches(o task.Origin) bool { return o.Risky == "" || o.AllMacs }

// allMacs reports whether the caller may reach the owner's paired
// machines.
func (s *Service) allMacs(ctx context.Context, role Role, originator string) (bool, error) {
	o, err := s.callerOrigin(ctx, role, originator)
	return reaches(o), err
}

// checkMachines refuses a request for another machine when the caller's
// origin reaches only this Mac.
func (s *Service) checkMachines(ctx context.Context, role Role, originator string) error {
	ok, err := s.allMacs(ctx, role, originator)
	if err == nil && !ok {
		err = onlyThisMac
	}
	return err
}

// mayDecide is the one point that decides who answers an executor's
// approval, from the origin of the approval's context (another machine's
// approval: the caller's): under Ask me only the owner, so an agent's
// pick is refused and the approval escalates to the owner; otherwise the
// agent rules apply. An escalation is always allowed.
func (s *Service) mayDecide(ctx context.Context, role Role, originator, id string, in DecideRequest) error {
	if role == Owner || in.Escalate {
		return nil
	}
	var o task.Origin
	var err error
	a, aerr := s.store.Approval(ctx, originator, id)
	switch {
	case aerr == nil:
		var t task.Task
		if t, err = s.store.Get(ctx, a.TaskID); err == nil {
			o, err = s.contextOrigin(ctx, t.ContextID)
		} else {
			err = translate(err, taskMessages)
		}
	case errors.Is(aerr, task.ErrNotFound):
		o, err = s.callerOrigin(ctx, role, originator)
	default:
		return translate(aerr, approvalMessages)
	}
	if err != nil || o.Risky != task.RiskyAsk {
		return err
	}
	if aerr == nil && a.State == "pending" && !a.Escalated {
		_, _ = s.store.Decide(ctx, task.Decision{ID: id, Originator: originator, Escalate: true,
			Reason: "Risky steps of the connected agent: Ask me. Only the owner decides."})
	}
	return fail(PermissionDenied, "Only the owner decides the approvals of this work (the connected agent's Risky steps: Ask me). The approval now waits for the owner.")
}
