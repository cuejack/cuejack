package service

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Role binding. Every stored originator is a role. Two directions, each with
// one mechanism:
//
//   - session -> role: only at the identity entries: ResolveCaller at the MCP
//     call entry, a binder's liveness read, the MCP turn hook and a prompt
//     hook's open, and a waiter's registration (resolved in the
//     registration's or the link's own transaction);
//   - role -> native session: nativeOf only;
//   - an originator named as it is: CheckCaller.
//
// Consumers of provenance resolve nothing: they see the role.

// continuedRefusal starts the refusal of a retired session; the Claude
// Mod knows a refusal by it (CONTINUED_REFUSAL in its logic.js).
const continuedRefusal = "This conversation continued in session "

// nativeOf is the one accessor from a role to the native session that serves it
// now. A failed read gives no plugin, so a caller refuses or skips; it never
// uses another session's id.
func (s *Service) nativeOf(ctx context.Context, role string) (harness.Attached, string, bool) {
	p, ok := s.plugins.For(role)
	if !ok {
		return nil, "", false
	}
	native, err := s.store.NativeOf(ctx, role)
	if err != nil {
		return nil, "", false
	}
	return p, native, true
}

// ResolveCaller resolves a caller's session key to the role it serves, at an
// identity entry. An entry passes a caller's session key, never a role it
// already resolved: a role id is also its first session's key.
func (s *Service) ResolveCaller(ctx context.Context, session string) (string, error) {
	p, ok := s.plugins.For(session)
	if _, links := p.(harness.Continuations); !ok || !links {
		return session, nil
	}
	b, err := s.store.SessionRole(ctx, session)
	switch {
	case err != nil:
		return "", translate(err, messages{invalid: "the originator must be 1 to 256 bytes"})
	case b.State == task.SessionRetired:
		return "", s.retired(ctx, session)
	}
	return b.Role, nil
}

// CheckCaller is the identity-entry rule for an originator that a caller names
// as it is.
func (s *Service) CheckCaller(ctx context.Context, originator string) error {
	if err := s.notAHandle(ctx, originator); err != nil {
		return err
	}
	p, ok := s.plugins.For(originator)
	if !ok {
		return nil
	}
	_, err := s.store.OriginatorByID(ctx, originator)
	if !errors.Is(err, task.ErrNotFound) {
		return translate(err, messages{invalid: "the originator must be 1 to 256 bytes"})
	}
	if b, err := s.store.SessionRole(ctx, originator); err == nil && b.Role != originator {
		return fail(InvalidArgument, quote(originator)+" is a "+p.Name()+" session that serves the role "+quote(b.Role)+"; name that role")
	}
	return fail(InvalidArgument, quote(originator)+" is a "+p.Name()+" session id; it can be used only after that session registered")
}

// Caller is the session that a CLI command acts for: the role it serves, with its
// roster entry's handle and name. The zero Caller is a session that Cuejack does
// not know.
type Caller struct {
	Originator string `json:"originator"`
	Handle     string `json:"handle,omitempty"`
	Name       string `json:"name,omitempty"`
}

// Caller resolves the session key that the environment of a command's shell
// names. A shell can outlive its session: one that was released or ended is
// refused, since nothing says that the command is still its.
func (s *Service) Caller(ctx context.Context, role Role, session string) (Caller, error) {
	if err := require(role, Agent, "resolving a session"); err != nil {
		return Caller{}, err
	}
	who, err := s.ResolveCaller(ctx, session)
	if err != nil {
		return Caller{}, err
	}
	o, err := s.store.OriginatorByID(ctx, who)
	if errors.Is(err, task.ErrNotFound) {
		return Caller{}, nil
	} else if err != nil {
		return Caller{}, translate(err, messages{})
	}
	a, err := s.store.CurrentAgent(ctx, who)
	if err != nil {
		return Caller{}, translate(err, messages{})
	}
	// A thread that its harness lists again is active before it binds again,
	// with its old release.
	if a == nil && o.ReleasedAt != "" || a != nil && a.State != task.AgentActive {
		return Caller{}, fail(Conflict, "The session of this shell, "+quote(session)+", ended; give --owner or --originator.")
	}
	if a == nil {
		return Caller{Originator: who}, nil
	}
	return Caller{Originator: who, Handle: a.Handle, Name: a.Name.Name}, nil
}

// notAHandle refuses a roster handle named as an originator. A session's
// originator is what its roster entry records (its role, or joined:<handle> for
// a joined session), never the handle itself, so a bare handle would be a new
// originator that no session reads. A value the ledger already knows as an
// originator is accepted: it has its own work, which an exact retry must still
// reach.
func (s *Service) notAHandle(ctx context.Context, originator string) error {
	a, err := s.store.AgentByHandle(ctx, originator)
	switch {
	case errors.Is(err, task.ErrNotFound):
		return nil
	case err != nil:
		return translate(err, messages{})
	case a.Originator == originator:
		return nil
	}
	if known, err := s.store.KnownOriginator(ctx, originator); err != nil || known {
		return translate(err, messages{})
	}
	if a.Originator == "" {
		return fail(InvalidArgument, quote(originator)+" is a handle, not an originator")
	}
	return fail(InvalidArgument, quote(originator)+" is a handle, not an originator. Its originator is "+quote(a.Originator)+": give that")
}

// retired is the refusal of a session that continued in another one,
// pointing to the session that serves its role now.
func (s *Service) retired(ctx context.Context, session string) error {
	b, err := s.store.SessionRole(ctx, session)
	if err != nil {
		return translate(err, messages{})
	}
	_, native, ok := s.nativeOf(ctx, b.Role)
	if !ok {
		native = harness.SessionNative(b.Successor)
	}
	return fail(PermissionDenied, continuedRefusal+native+". Work there. Cuejack tools do not work in this session.")
}

// linkWaiter links a registering session to the role of the session it
// continues, only at its first registration. ok is false when it did not link,
// and the caller registers the session as its own role.
func (s *Service) linkWaiter(ctx context.Context, p harness.Attached, session string, in WaiterRequest, agent *task.AgentRegistration) (task.Originator, string, bool, error) {
	c, can := p.(harness.Continuations)
	if !can || (len(agent.Address) == 0 && agent.Cwd == "") {
		return task.Originator{}, "", false, nil
	}
	if known, err := s.store.HasRecord(ctx, session); err != nil || known {
		return task.Originator{}, "", false, translate(err, waiterMessages)
	}
	child := harness.Target{Originator: session, Native: agent.NativeKey, Address: agent.Address, Cwd: agent.Cwd, StateDir: s.setup.StateDir}
	parent, found, err := c.ContinuedFrom(ctx, child)
	if err != nil || !found {
		return task.Originator{}, "", false, nil
	}
	o, role, err := s.store.LinkWaiter(ctx, p.Name()+":"+parent, session, in.Waiter, *agent)
	switch {
	case errors.Is(err, task.ErrConflict), errors.Is(err, task.ErrInvalid):
		return task.Originator{}, "", false, nil
	case err != nil:
		return task.Originator{}, "", false, translate(err, waiterMessages)
	}
	return o, role, true, nil
}
