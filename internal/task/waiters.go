package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// WaiterTimeout is how long a pull waiter stays live after its last poll. A
// waiter polls with waits of at most 20 s and, while it holds a digest for
// its session's turn to end, every 15 s. After a daemon restart its retries
// back off to at most 30 s. 90 s covers a wait, a backoff and slack.
const WaiterTimeout = 90 * time.Second

// ErrSuperseded rejects a poll from a waiter that a newer one replaced.
var ErrSuperseded = fmt.Errorf("a newer waiter registered for this originator: %w", ErrConflict)

// Live reports whether the originator's session has a pull waiter that
// registered, was not released and polled within WaiterTimeout of now.
func (o Originator) Live(now time.Time) bool {
	if o.Waiter == "" || o.ReleasedAt != "" {
		return false
	}
	seen, err := time.Parse(time.RFC3339Nano, o.SeenAt)
	return err == nil && now.Sub(seen) < WaiterTimeout
}

// RegisterWaiter makes waiter the originator's pull waiter, replacing any
// other (the newest load of a session's waiter wins), clears a release and
// marks it seen, counts a new incarnation and clears the session's
// sighting. With agent, the session's roster entry is registered in the
// same transaction (RegisterAgent), so its identity and liveness commit
// together.
func (s *Store) RegisterWaiter(ctx context.Context, originator, waiter string, agent *AgentRegistration) (Originator, error) {
	if !short(originator) || !short(waiter) || len(waiter) > 128 {
		return Originator{}, ErrInvalid
	}
	var out Originator
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.registerWaiter(ctx, tx, originator, waiter, agent)
		return err
	})
	return out, err
}

func (s *Store) registerWaiter(ctx context.Context, tx *sql.Tx, originator, waiter string, agent *AgentRegistration) (Originator, error) {
	if agent != nil {
		if err := agent.check(); err != nil || agent.originator() != originator {
			return Originator{}, ErrInvalid
		}
		if _, err := s.registerSession(ctx, tx, *agent); err != nil {
			return Originator{}, err
		}
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO originators(id,address,waiter,seen_at,created_at,updated_at) VALUES(?,'{}',?,?,?,?)
ON CONFLICT(id) DO UPDATE SET waiter=excluded.waiter,seen_at=excluded.seen_at,released_at=NULL,updated_at=excluded.updated_at,
  incarnation=originators.incarnation+1`,
		originator, waiter, at, at, at); err != nil {
		return Originator{}, err
	}
	// A new load may run in a new process: what a plugin saw of the
	// old one is no evidence for it.
	if _, err := tx.ExecContext(ctx, `UPDATE agents SET sighting='' WHERE originator=?`, originator); err != nil {
		return Originator{}, err
	}
	return originatorByID(ctx, tx, originator)
}

// heldByOther is ErrSuperseded when another waiter holds the originator:
// registered and not released.
func heldByOther(ctx context.Context, tx *sql.Tx, originator, waiter string) error {
	o, err := originatorByID(ctx, tx, originator)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	case o.Waiter != "" && o.Waiter != waiter && o.ReleasedAt == "":
		return ErrSuperseded
	}
	return nil
}

// TouchWaiter records that the waiter polled. It is ErrNotFound when the
// originator has no waiter or its session released it (register again), and
// ErrSuperseded when another waiter registered since.
func (s *Store) TouchWaiter(ctx context.Context, originator, waiter string) error {
	return s.touchWaiter(ctx, originator, waiter, nil)
}

// TouchRegistration is TouchWaiter fenced by one registration:
// a replaced registration's poll is ErrSuperseded and records nothing.
func (s *Store) TouchRegistration(ctx context.Context, originator string, at Observed) error {
	return s.touchWaiter(ctx, originator, at.Waiter, &at.Incarnation)
}

func (s *Store) touchWaiter(ctx context.Context, originator, waiter string, incarnation *int64) error {
	if !short(originator) || !short(waiter) {
		return ErrInvalid
	}
	return s.inTx(stream(ctx), func(tx *sql.Tx) error {
		o, err := originatorByID(ctx, tx, originator)
		switch {
		case err != nil:
			return err
		case o.Waiter == "" || o.ReleasedAt != "":
			return ErrNotFound
		case o.Waiter != waiter || (incarnation != nil && o.Incarnation != *incarnation):
			return ErrSuperseded
		}
		if _, err := tx.ExecContext(ctx, `UPDATE originators SET seen_at=? WHERE id=?`, now(), originator); err != nil {
			return err
		}
		return contactAgent(ctx, tx, originator)
	})
}

// CheckWaiter reports, without recording a poll, whether waiter still serves
// the originator: nil, ErrNotFound or ErrSuperseded as for TouchWaiter.
func (s *Store) CheckWaiter(ctx context.Context, originator, waiter string) error {
	return waiterServes(ctx, s.db, originator, waiter)
}

// waiterServes is CheckWaiter in q, so a transaction that hands notices or
// offers to a waiter checks it in the same transaction.
func waiterServes(ctx context.Context, q querier, originator, waiter string) error {
	o, err := originatorByID(ctx, q, originator)
	switch {
	case err != nil:
		return err
	case o.Waiter == "" || o.ReleasedAt != "":
		return ErrNotFound
	case o.Waiter != waiter:
		return ErrSuperseded
	}
	return nil
}

// ReleaseWaiter records that the originator's session ended for this waiter
// (a /clear or an exit): the originator is no longer live, and its roster
// entries are gone until a registration revives them (a resume). Peer
// messages it had not acknowledged become undeliverable, and their senders
// are told. A release by a waiter that was replaced changes nothing. It
// reports whether it released.
func (s *Store) ReleaseWaiter(ctx context.Context, originator, waiter string) (bool, error) {
	return s.release(ctx, originator, waiter, nil, "", 0)
}

// ReleaseObserved is ReleaseWaiter on end evidence from an observation: it
// releases only the registration observed (waiter and incarnation), so an
// observation made before a release and a registration again with the same
// waiter (one Mod load) changes nothing.
func (s *Store) ReleaseObserved(ctx context.Context, originator string, at Observed) (bool, error) {
	return s.release(ctx, originator, at.Waiter, &at.Incarnation, "", 0)
}

// ReleaseRead ends the session of the entry as it was read: ReleaseObserved, or
// for a session that has no waiter (it lives by its harness's list,
// AgentRegistration.Enumerated, or its plugin proved that it ended) the same. A registration without a waiter does not move the
// incarnation, so the read's newest registration (Agent.Registered) must also
// stand: an end that was read before a new registration changes nothing.
func (s *Store) ReleaseRead(ctx context.Context, a Agent) (bool, error) {
	if a.Waiter != "" {
		return s.ReleaseObserved(ctx, a.Originator, a.Observed())
	}
	return s.release(ctx, a.Originator, "", &a.Incarnation, "", a.Registered)
}

// ReleaseUntried is ReleaseObserved for a session that has run no turn,
// whose process sighted as sighting is gone: the same write
// releases nothing when an entry of the session was marked turned (a
// report of a turn or a bound Cuejack call committed first) or holds
// another sighting (a newer pass sighted a live process).
func (s *Store) ReleaseUntried(ctx context.Context, originator string, at Observed, sighting json.RawMessage) (bool, error) {
	if len(sighting) == 0 {
		return false, ErrInvalid
	}
	return s.release(ctx, originator, at.Waiter, &at.Incarnation, string(sighting), 0)
}

// release releases the waiter, or ends a session that has none ("", its
// incarnation and registered, as ReleaseRead); with untried (a checked sighting), only a
// session that ran no turn and whose entries all still hold that sighting.
func (s *Store) release(ctx context.Context, originator, waiter string, incarnation *int64, untried string, registered int64) (bool, error) {
	if !short(originator) || !short(waiter) && (waiter != "" || registered == 0) {
		return false, ErrInvalid
	}
	var released bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		at := now()
		res, err := tx.ExecContext(ctx, `UPDATE originators SET released_at=?,updated_at=?,incarnation=incarnation+1
WHERE id=?3 AND COALESCE(waiter,'')=?4 AND (released_at IS NULL OR waiter IS NULL) AND (?5 IS NULL OR incarnation=?5)
AND (?7=0 OR ?7=(SELECT max(registered) FROM agents WHERE originator=?3))
AND (?6='' OR NOT EXISTS(SELECT 1 FROM agents WHERE originator=?3 AND kind='session' AND (turned=1 OR sighting<>?6)))`,
			at, at, originator, waiter, incarnation, untried, registered)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return err
		}
		released = true
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET state='gone',forgotten=0,updated_at=? WHERE originator=? AND (state='active' OR forgotten=1)`, at, originator); err != nil {
			return err
		}
		return undeliverable(ctx, tx, originator)
	})
	return released, err
}

// Offered is a task offered to an originator for a claim.
type Offered struct {
	TaskID string
	State  string
	Reason string
}

// Offer records and returns tasks to offer originator for a claim to its
// current waiter (else ErrNotFound or ErrSuperseded as for TouchWaiter, and
// nothing is recorded), at most 100, oldest first: tasks held by another originator whose id starts with
// prefix and whose session has no live waiter (none registered, released, or
// silent past WaiterTimeout), that have not ended or have unacknowledged
// notices, and that were never offered to originator. Each task is offered to
// an originator at most once.
func (s *Store) Offer(ctx context.Context, originator, waiter, prefix string) ([]Offered, error) {
	if !short(originator) || !short(prefix) {
		return nil, ErrInvalid
	}
	var out []Offered
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = nil
		if err := waiterServes(ctx, tx, originator, waiter); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT t.id,t.state,COALESCE(t.reason,''),
COALESCE(o.waiter,''),COALESCE(o.seen_at,''),COALESCE(o.released_at,'')
FROM tasks t LEFT JOIN originators o ON o.id=COALESCE(t.route,t.originator)
WHERE substr(COALESCE(t.route,t.originator),1,length(?))=? AND COALESCE(t.route,t.originator)!=?
  AND (t.state IN ('submitted','working','input-required')
       OR EXISTS(SELECT 1 FROM notices n WHERE n.task_id=t.id AND n.acked_at IS NULL AND n.superseded_at IS NULL AND n.kind NOT IN `+peerKinds+`))
  AND NOT EXISTS(SELECT 1 FROM offers f WHERE f.originator=? AND f.task_id=t.id)
ORDER BY t.sequence`, prefix, prefix, originator, originator)
		if err != nil {
			return err
		}
		at := time.Now()
		for rows.Next() && len(out) < pageSize {
			var o Offered
			var holder Originator
			if err := rows.Scan(&o.TaskID, &o.State, &o.Reason, &holder.Waiter, &holder.SeenAt, &holder.ReleasedAt); err != nil {
				rows.Close()
				return err
			}
			if !holder.Live(at) {
				out = append(out, o)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		stamp := now()
		for _, o := range out {
			if _, err := tx.ExecContext(ctx, `INSERT INTO offers(originator,task_id,created_at) VALUES(?,?,?)`, originator, o.TaskID, stamp); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// OriginatorOfWaiter returns the id of the originator whose waiter is
// waiter, released or not: a load's relay that reconnects, also to a daemon
// that restarted, finds the session it bound. None is ErrNotFound; more
// than one, which no registration makes, is ErrConflict.
func (s *Store) OriginatorOfWaiter(ctx context.Context, waiter string) (string, error) {
	if !short(waiter) || waiter == "" {
		return "", ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM originators WHERE waiter=? LIMIT 2`, waiter)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		return "", ErrNotFound
	case 1:
		return ids[0], nil
	}
	return "", ErrConflict
}
