package task

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// An owner's handoff: the owner asserts that session To continues session
// From. It is the binding a verified continuation writes (bindSession),
// with the owner's word as the evidence: From retires, To serves From's
// role, so the role's tasks, notices, schedules, handle and name follow
// without a row moved. As with a native continuation, From may still run:
// the role's waiter moves to To in the same transaction, so From's next
// poll is superseded and its later release releases nothing of To's.

// Handoff refusal reasons.
const (
	// HandoffRetired: From already continued in another session.
	HandoffRetired = "retired"
	// HandoffBound: To already serves a role other than its own, or retired.
	HandoffBound = "bound"
	// HandoffOwnRecords: a record refers to To's key or handle; roles never
	// merge.
	HandoffOwnRecords = "own-records"
	// HandoffUnregistered: To has no delivery record, or From's role no
	// roster entry.
	HandoffUnregistered = "unregistered"
	// HandoffEnded: To's waiter was released: the new session has ended.
	HandoffEnded = "ended"
	// HandoffSameLoad: From's and To's waiters are one (one harness process
	// that changed sessions, a /clear): a late poll of From could not be
	// told from To's.
	HandoffSameLoad = "same-load"
	// HandoffBusy: a peer task handed to From has not ended (Other names
	// the task).
	HandoffBusy = "busy"
	// HandoffKeyReused: the key names a different handoff request.
	HandoffKeyReused = "key-reused"
)

// HandoffRefused is a handoff the ledger refuses, with what it found. It
// is ErrConflict.
type HandoffRefused struct {
	Reason string
	// Role is From's role; Other is the session or role the reason names:
	// From's successor (retired) or the role To serves (bound).
	Role, Other string
}

func (e *HandoffRefused) Error() string { return "handoff refused: " + e.Reason }
func (e *HandoffRefused) Unwrap() error { return ErrConflict }

// HandoffResult is a recorded handoff: From retired with its successor To,
// which serves Role.
type HandoffResult struct {
	From, To, Role string
}

// HandoffByKey returns the handoff recorded under key; found is false for
// none. A recorded request other than request is HandoffKeyReused.
func (s *Store) HandoffByKey(ctx context.Context, key, request string) (_ HandoffResult, found bool, _ error) {
	if !short(key) || request == "" {
		return HandoffResult{}, false, ErrInvalid
	}
	return handoffByKey(ctx, s.db, key, request)
}

func handoffByKey(ctx context.Context, q querier, key, request string) (HandoffResult, bool, error) {
	var r HandoffResult
	var recorded string
	err := q.QueryRowContext(ctx, `SELECT session,successor,role,handoff_request FROM session_roles WHERE handoff_key=?`, key).
		Scan(&r.From, &r.To, &r.Role, &recorded)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return HandoffResult{}, false, nil
	case err != nil:
		return HandoffResult{}, false, err
	case recorded != request:
		return HandoffResult{}, false, &HandoffRefused{Reason: HandoffKeyReused, Role: r.Role, Other: r.From}
	}
	return r, true, nil
}

// Handoff retires the session key from and binds the session key to to
// from's role, in one transaction, and records key and request with it. An
// exact repeat (the same key and request) returns the recorded result
// before any check. To must be a registered, unreleased session that is
// its own role, whose waiter is not the role's, and that no record refers
// to (handoffRefs). The role's waiter becomes To's waiter and the role's
// roster entry takes To's address, cwd and launcher (registerWaiter);
// To's own registration rows are deleted, so its waiter's next poll under
// its own key is ErrNotFound and it registers again under the role.
func (s *Store) Handoff(ctx context.Context, from, to, key, request string) (HandoffResult, error) {
	if !short(from) || !short(to) || !short(key) || request == "" || len(request) > 1024 {
		return HandoffResult{}, ErrInvalid
	}
	var out HandoffResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		// The recorded answer comes before any check of the sessions: after
		// the handoff the request's refs can resolve to one session.
		if r, found, err := handoffByKey(ctx, tx, key, request); err != nil || found {
			out = r
			return err
		}
		if from == to {
			return ErrInvalid
		}
		fb, err := sessionRole(ctx, tx, from)
		if err != nil {
			return err
		}
		role := fb.Role
		if fb.State == SessionRetired {
			return &HandoffRefused{Reason: HandoffRetired, Role: role, Other: fb.Successor}
		}
		tb, err := sessionRole(ctx, tx, to)
		if err != nil {
			return err
		}
		if tb.State != "" {
			return &HandoffRefused{Reason: HandoffBound, Role: role, Other: tb.Role}
		}
		var entries int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agents WHERE originator=? AND kind=?`, role, KindSession).Scan(&entries); err != nil {
			return err
		}
		if entries == 0 {
			return &HandoffRefused{Reason: HandoffUnregistered, Role: role, Other: from}
		}
		own, err := originatorByID(ctx, tx, to)
		if errors.Is(err, ErrNotFound) {
			return &HandoffRefused{Reason: HandoffUnregistered, Role: role, Other: to}
		}
		if err != nil {
			return err
		}
		if own.Waiter == "" || own.ReleasedAt != "" {
			return &HandoffRefused{Reason: HandoffEnded, Role: role, Other: to}
		}
		ro, err := originatorByID(ctx, tx, role)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && ro.Waiter == own.Waiter {
			return &HandoffRefused{Reason: HandoffSameLoad, Role: role, Other: to}
		}
		// A peer assignment handed to From whose task has not ended may
		// still bind a turn of From's or settle by From's turns, which the
		// role's reports would carry from To after the handoff. Busy in any
		// such state (pending, running, unknown, waiting for the owner); one
		// never handed moves to To. An older attempt of a terminal task is
		// not counted: an accepted residual.
		var busy string
		err = tx.QueryRowContext(ctx, `SELECT t.id FROM notices n JOIN tasks t ON t.id=n.task_id
WHERE n.originator=? AND n.kind='assigned' AND n.handed_at IS NOT NULL
AND t.state NOT IN ('completed','failed','canceled','rejected') ORDER BY n.sequence LIMIT 1`, role).Scan(&busy)
		switch {
		case err == nil:
			return &HandoffRefused{Reason: HandoffBusy, Role: role, Other: busy}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		found, err := referred(ctx, tx, to)
		if err != nil {
			return err
		}
		if found {
			return &HandoffRefused{Reason: HandoffOwnRecords, Role: role, Other: to}
		}
		agent, err := ownRegistration(ctx, tx, to, role)
		if err != nil {
			return err
		}
		if err := bindSession(ctx, tx, from, role, to, key, request); err != nil {
			return err
		}
		if _, err := s.registerWaiter(ctx, tx, role, own.Waiter, agent); err != nil {
			return err
		}
		for _, r := range handoffRegistration {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+r.table+` WHERE `+r.column+`=?`, to); err != nil {
				return err
			}
		}
		out = HandoffResult{From: from, To: to, Role: role}
		return nil
	})
	return out, err
}

// ownRegistration is To's current roster entry as a registration of To's
// native session under role, nil when To has none.
func ownRegistration(ctx context.Context, tx *sql.Tx, to, role string) (*AgentRegistration, error) {
	a, err := currentAgent(ctx, tx, to)
	if err != nil || a == nil || a.Kind != KindSession {
		return nil, err
	}
	launcher := a.Launcher
	return &AgentRegistration{Harness: a.Harness, Surface: a.Surface, NativeKey: a.NativeKey, Originator: role,
		Cwd: a.Cwd, Repository: a.Repository, Address: a.Address, Launcher: &launcher}, nil
}

// A ledger column that can name a session's role key or its roster handle.
type handoffRef struct{ table, column string }

// handoffRefs are the columns whose rows are a session's own work or
// messages: a handoff to a session that any of them names (by its key or
// one of its handles) is refused, since roles never merge.
// TestHandoffRefsCoverTheSchema fails for a column of this kind that no
// list here names.
var handoffRefs = []handoffRef{
	{"tasks", "originator"}, {"tasks", "route"}, {"tasks", "cancel_by"},
	{"contexts", "originator"}, {"contexts", "route"}, {"contexts", "assignee"},
	{"messages", "originator"}, {"messages", "sender"},
	{"peer_messages", "sender"}, {"peer_messages", "recipient"},
	{"schedules", "route"}, {"schedules", "key_owner"}, {"schedules", "set_by"}, {"schedules", "handle"},
	{"notices", "originator"}, {"digests", "originator"},
	{"owner_inputs", "originator"}, {"owner_inputs", "recipient"},
	{"owner_stops", "originator"}, {"owner_stops", "recipient"},
	{"table_seats", "handle"},
	{"remote_contexts", "originator"}, {"forwards", "originator"},
	{"channel_subscriptions", "originator"},
	{"workspaces", "created_by"},
}

// handoffRegistration are the columns that hold a session's registration
// and its observations as its own role: a handoff deletes the rows of To's
// key, since a bound session has none (its turns and offers go under the
// role after it registers again).
var handoffRegistration = []handoffRef{
	{"session_turns", "originator"}, {"offers", "originator"}, {"agents", "originator"}, {"originators", "id"},
}

// referredSQL asks whether a handoffRefs column names ?1 (a key) or one
// of the handles of ?1's roster entries. Keys and handles never collide
// (mintHandle), so each column is compared with both.
var referredSQL = func() string {
	parts := make([]string, 0, len(handoffRefs))
	for _, r := range handoffRefs {
		parts = append(parts, `EXISTS(SELECT 1 FROM `+r.table+` WHERE `+r.column+` IN (SELECT ?1 UNION ALL SELECT handle FROM agents WHERE originator=?1))`)
	}
	return `SELECT ` + strings.Join(parts, "\nOR ")
}()

// referred reports whether a handoffRefs column names the session key id
// or its handles.
func referred(ctx context.Context, q querier, id string) (bool, error) {
	var found bool
	err := q.QueryRowContext(ctx, referredSQL, id).Scan(&found)
	return found, err
}

// SessionsNamed returns the handles of the harness session entries whose
// recorded name is name, other than the entries of the session key exclude,
// newest first, at most limit: a direct lookup over every entry, not a
// roster page.
func (s *Store) SessionsNamed(ctx context.Context, name, exclude string, limit int) ([]string, error) {
	if !short(name) || limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.handle FROM agents a WHERE a.kind=? AND a.originator IS NOT NULL AND a.originator<>? AND `+agentNameSQL("a")+`=?
ORDER BY a.rowid DESC LIMIT ?`, KindSession, exclude, name, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
