package task

import (
	"context"
	"database/sql"
)

// Interrupt control states of a peer message (PeerMessage.Control). An
// interrupt is a control operation bound to the turn observed when it was
// requested: pending until a transport tries it, sending while its outcome
// is unknown (recovery checks that same turn again, never the current one),
// then ended (the bound turn ended at Cuejack's request: only the turn, never
// "the work stopped") or stale (that turn was no longer the running one; the
// message is delivered as queue). A steer that found its turn gone is stale
// too.
const (
	// ControlResolving is a steer whose recipient nobody observed yet (an
	// executor's send, stored at import, mode queue) until the service
	// decides its mode (ResolveSend); no queue read or digest takes it.
	ControlResolving = "resolving"
	ControlPending   = "pending"
	ControlSending   = "sending"
	ControlEnded     = "ended"
	ControlStale     = "stale"
)

// queueOnly admits task notices and queue messages, never a steer or
// interrupt message (those are delivered alone) nor an unresolved one.
const queueOnly = ` AND (n.kind<>'message' OR m.id IS NULL OR (m.mode='queue' AND m.control<>'resolving'))`

// unresolved selects a steer or interrupt whose recipient nobody observed
// yet (an executor's send to its originator, bound at import; a message
// from another machine): control resolving, until ResolveSend decides.
// A copy to another machine is that machine's to decide.
const unresolved = `m.state='queued' AND m.mode='queue' AND m.control='resolving' AND m.remote IS NOT 'to'`

// unresolvedSends is the send resolver's read, up to five times a second: the
// partial index peer_messages_resolving holds only resolving rows, so the read never
// visits a message decided before.
var unresolvedSends = `SELECT m.id` + peerColumns + ` FROM peer_messages m` + peerJoins + ` WHERE ` + unresolved + ` ORDER BY m.sequence LIMIT 100`

// UnresolvedSends lists the steers whose delivery is not decided yet,
// oldest first, at most 100.
func (s *Store) UnresolvedSends(ctx context.Context) ([]PeerMessage, error) {
	rows, err := s.db.QueryContext(ctx, unresolvedSends)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PeerMessage
	for rows.Next() {
		var m PeerMessage
		if err := rows.Scan(append([]any{&m.ID}, m.fields()...)...); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ResolveSend decides, once, the delivery of an unresolved steer or
// interrupt: the mode asked, bound to turn (an interrupt pending), or
// queue, with why. It reports whether it decided; a message already
// read, ended or decided is left as it is, and so is a mode other than
// the one asked.
func (s *Store) ResolveSend(ctx context.Context, id, mode, turn, note string) (bool, error) {
	if (mode != DeliveryQueue) != short(turn) || (mode != DeliverySteer && mode != DeliveryInterrupt && mode != DeliveryQueue) || len(note) > 1024 {
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE peer_messages AS m SET mode=?1,turn_id=NULLIF(?2,''),control=CASE ?1 WHEN 'interrupt' THEN 'pending' ELSE '' END,
delivery_note=NULLIF(?3,''),updated_at=?4 WHERE m.id=?5 AND (?1='queue' OR m.delivery=?1) AND `+unresolved, mode, turn, note, now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// NextControl returns the originator's oldest steer or interrupt message
// notice that no open digest carries and that has not fallen back to queue,
// or nil. It is delivered alone, before any queue digest.
func (s *Store) NextControl(ctx context.Context, originator string) (*Notice, error) {
	return nextControl(ctx, s.db, originator)
}

// HandControl is NextControl for a pull read that hands the message over as
// its digest: in one transaction it reads the message and records that digest
// as handed; the digest's one notice is the message. A poll that finds none
// writes nothing and takes no write lock.
func (s *Store) HandControl(ctx context.Context, originator, waiter string) (*Digest, error) {
	if c, err := nextControl(ctx, s.db, originator); err != nil || c == nil {
		return nil, err
	}
	var out *Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := waiterServes(ctx, tx, originator, waiter); err != nil {
			return err
		}
		c, err := nextControl(ctx, tx, originator)
		if err != nil || c == nil {
			return err
		}
		out, err = recordHanded(ctx, tx, originator, []Notice{*c})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.handOverDigest(ctx, out), nil
}

func nextControl(ctx context.Context, q querier, originator string) (*Notice, error) {
	rows, err := q.QueryContext(ctx, noticeSelect(`n.route_version`)+` WHERE n.originator=? AND n.kind='message' AND `+unsent+`
AND m.mode<>'queue' AND m.state='queued' ORDER BY n.sequence LIMIT 1`, originator)
	if err != nil {
		return nil, err
	}
	list, err := scanNotices(ctx, q, rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// SetControl moves a queued peer message's delivery on: its control state
// from one of from to control, and its mode to mode when given (queue for a
// fallback). It reports whether it moved, so a stale transport's report
// changes nothing.
func (s *Store) SetControl(ctx context.Context, messageID string, from []string, control, mode string) (bool, error) {
	switch control {
	case ControlSending, ControlEnded, ControlStale:
	default:
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE peer_messages SET control=?,mode=COALESCE(NULLIF(?,''),mode),updated_at=?
WHERE id=? AND state='queued' AND mode<>'queue' AND control IN (SELECT value FROM json_each(?))`, control, mode, now(), messageID, jsonList(from))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// BeginSolo commits the send intent for a digest of exactly one notice (a
// steer, or a message after its interrupt ended the turn), when no open
// digest carries it and the settings deliver. It returns nil otherwise.
func (s *Store) BeginSolo(ctx context.Context, originator, plugin, noticeID string) (*Digest, error) {
	var out *Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		settings, err := readSettings(ctx, tx)
		if err != nil || !settings.Delivers(plugin) {
			return err
		}
		rows, err := tx.QueryContext(ctx, noticeSelect(`n.route_version`)+` WHERE n.id=? AND n.originator=? AND `+unsent, noticeID, originator)
		if err != nil {
			return err
		}
		list, err := scanNotices(ctx, tx, rows)
		if err != nil || len(list) == 0 {
			return err
		}
		out, err = beginDigest(ctx, tx, originator, list)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.handOverDigest(ctx, out), nil
}
