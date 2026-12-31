package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/cuejack/cuejack/internal/harness"
)

// Role binding. An originator id stored in any
// row is a role: the stable identity of an orchestration. A session key
// names one native session. Without a session_roles row a session is its
// own role. A verified continuation A -> B retires A and binds B to A's
// role; no stored provenance changes, only the role's binding state.

// Session binding states.
const (
	SessionBound   = "bound"
	SessionRetired = "retired"
)

// SessionBinding is the role a session key serves. State is "" for a session
// that is its own role; Successor names the session that continued a retired
// one.
type SessionBinding struct {
	Session   string
	Role      string
	State     string
	Successor string
	BoundAt   string
}

// ErrRetired refuses a registration of a session that continued in another
// one.
var ErrRetired = fmt.Errorf("the session continued in another session: %w", ErrConflict)

// SessionRole returns the binding of session; a session without one is its
// own role.
func (s *Store) SessionRole(ctx context.Context, session string) (SessionBinding, error) {
	if !short(session) {
		return SessionBinding{}, ErrInvalid
	}
	return sessionRole(ctx, s.db, session)
}

func sessionRole(ctx context.Context, q querier, session string) (SessionBinding, error) {
	b := SessionBinding{Session: session}
	err := q.QueryRowContext(ctx, `SELECT role,state,COALESCE(successor,''),bound_at FROM session_roles WHERE session=?`, session).
		Scan(&b.Role, &b.State, &b.Successor, &b.BoundAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionBinding{Session: session, Role: session}, nil
	}
	return b, err
}

// BoundSession returns the session that serves role now, "" when no
// continuation bound one (the role's own session serves it).
func (s *Store) BoundSession(ctx context.Context, role string) (string, error) {
	if !short(role) {
		return "", ErrInvalid
	}
	var session string
	err := s.queryRow(ctx, `SELECT session FROM session_roles WHERE role=? AND state='bound'`, role).Scan(&session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return session, err
}

// NativeOf is the one accessor from a role to the native session that serves
// it now.
func (s *Store) NativeOf(ctx context.Context, role string) (string, error) {
	bound, err := s.BoundSession(ctx, role)
	return nativeFrom(role, bound), err
}

// nativeFrom is a role's native id given its bound session ("" for none):
// the only place a role becomes a native id.
func nativeFrom(role, bound string) string {
	if bound == "" {
		bound = role
	}
	return harness.SessionNative(bound)
}

// RegisterSessionWaiter registers waiter for session under the role the
// session serves, resolved in the registration's own write transaction (else
// ErrRetired). agent names the session's own native key. It returns the record
// and the role.
func (s *Store) RegisterSessionWaiter(ctx context.Context, session, waiter string, agent *AgentRegistration) (Originator, string, error) {
	return s.registerSessionWaiter(ctx, session, waiter, agent, false)
}

// ReclaimSessionWaiter is RegisterSessionWaiter only while the role's
// waiter is waiter, released or none, checked in the same transaction;
// else ErrSuperseded and nothing changes. A load registers so after a
// not-found poll: a newer load that registered since keeps the session.
func (s *Store) ReclaimSessionWaiter(ctx context.Context, session, waiter string, agent *AgentRegistration) (Originator, string, error) {
	return s.registerSessionWaiter(ctx, session, waiter, agent, true)
}

func (s *Store) registerSessionWaiter(ctx context.Context, session, waiter string, agent *AgentRegistration, reclaim bool) (Originator, string, error) {
	if !short(session) || !short(waiter) || len(waiter) > 128 || (agent != nil && agent.Harness+":"+agent.NativeKey != session) {
		return Originator{}, "", ErrInvalid
	}
	var out Originator
	var role string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		b, err := sessionRole(ctx, tx, session)
		if err != nil {
			return err
		}
		if b.State == SessionRetired {
			return ErrRetired
		}
		role = b.Role
		if agent != nil {
			a := *agent
			a.Originator = role
			agent = &a
		}
		if reclaim {
			if err := heldByOther(ctx, tx, role, waiter); err != nil {
				return err
			}
		}
		if out, err = s.registerWaiter(ctx, tx, role, waiter, agent); err != nil {
			return err
		}
		return recordLoad(ctx, tx, session, waiter)
	})
	return out, role, err
}

// HasRecord reports whether the ledger has any record of session: a delivery
// record, a roster entry or a binding.
func (s *Store) HasRecord(ctx context.Context, session string) (bool, error) {
	return hasRecord(ctx, s.db, session)
}

func hasRecord(ctx context.Context, q querier, session string) (bool, error) {
	var found bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM originators WHERE id=?1)
OR EXISTS(SELECT 1 FROM agents WHERE originator=?1) OR EXISTS(SELECT 1 FROM session_roles WHERE session=?1)`, session).Scan(&found)
	return found, err
}

// LinkWaiter records a verified continuation parent -> child and registers
// waiter as the role's waiter for child, in one transaction. The native
// session that serves the role is the binding (BoundSession). agent names
// child's native session. A link that may not happen is ErrConflict and
// changes nothing.
func (s *Store) LinkWaiter(ctx context.Context, parent, child, waiter string, agent AgentRegistration) (Originator, string, error) {
	if !short(parent) || !short(child) || parent == child || !short(waiter) || len(waiter) > 128 || agent.Harness+":"+agent.NativeKey != child {
		return Originator{}, "", ErrInvalid
	}
	var out Originator
	var role string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if known, err := hasRecord(ctx, tx, child); err != nil || known {
			return errors.Join(err, ErrConflict)
		}
		pb, err := sessionRole(ctx, tx, parent)
		if err != nil {
			return err
		}
		if pb.State == SessionRetired {
			return ErrConflict
		}
		role = pb.Role
		agent.Originator = role
		var entries int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agents WHERE originator=? AND kind=?`, role, KindSession).Scan(&entries); err != nil || entries == 0 {
			return errors.Join(err, ErrConflict)
		}
		if err := bindSession(ctx, tx, parent, role, child, "", ""); err != nil {
			return err
		}
		if out, err = s.registerWaiter(ctx, tx, role, waiter, &agent); err != nil {
			return err
		}
		return recordLoad(ctx, tx, child, waiter)
	})
	return out, role, err
}

// bindSession retires parent and binds child to role: the one write of a
// binding, for a verified continuation (LinkWaiter, no key) and an owner's
// handoff (Handoff, with its key and request).
func bindSession(ctx context.Context, tx *sql.Tx, parent, role, child, key, request string) error {
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_roles(session,role,state,successor,bound_at,handoff_key,handoff_request) VALUES(?,?,'retired',?,?,?,?)
ON CONFLICT(session) DO UPDATE SET state='retired',successor=excluded.successor,handoff_key=excluded.handoff_key,handoff_request=excluded.handoff_request`,
		parent, role, child, at, nullable(key), nullable(request)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO session_roles(session,role,state,bound_at) VALUES(?,?,'bound',?)`, child, role, at)
	return err
}

// AgentBinding reads a roster entry and the native session that serves its
// role, in one ledger snapshot: a reader that pairs the native id with the
// entry's address never mixes two link states.
func (s *Store) AgentBinding(ctx context.Context, handle string) (a Agent, native string, err error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return Agent{}, "", err
	}
	defer tx.Rollback()
	if a, err = agentByHandle(ctx, tx, handle); err != nil {
		return Agent{}, "", err
	}
	if a.Originator != "" {
		var bound string
		err = tx.QueryRowContext(ctx, `SELECT session FROM session_roles WHERE role=? AND state='bound'`, a.Originator).Scan(&bound)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		if err != nil {
			return Agent{}, "", err
		}
		native = nativeFrom(a.Originator, bound)
	}
	return a, native, tx.Commit()
}
