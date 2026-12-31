package task

import (
	"context"
	"database/sql"
	"errors"
)

// MCP Events (docs/modules/events.md): a poll's digests and the end of a
// webhook subscription that the subscriber must be told of. A poll keeps no
// row of its own: its position is a digest's sequence, and one route per
// originator makes every open digest of a polled originator a poll's.

// ErrRouted: the originator's notices go by another route of events: a
// poll while a webhook subscription is active, or a first webhook
// subscription while digests a poll sent wait for its confirming cursor.
var ErrRouted = errors.New("the originator's events go by another route")

// PollOptions shape one events poll.
type PollOptions struct {
	// After is the position the client's cursor names, in the ledger
	// history Epoch. FromNow: the request had no position (a null cursor,
	// or one that was not this originator's, a gap).
	After   int64
	Epoch   string
	FromNow bool
	// Hold: a later pass of an open push stream, from the position after
	// the events it wrote. A written event is no receipt, so nothing at or
	// before After is delivered; the request that opened the stream was
	// the receipt of what its cursor passed.
	Hold bool
	// Floor, when set, is the oldest creation time a digest the client did
	// not take is sent again at (the client's maxAgeMs).
	Floor string
	// Max bounds the digests of the result (at least 1).
	Max int
	// Plugin is the name whose delivery setting holds new digests ("" none).
	Plugin string
	// Fit returns how many leading notices fit one digest.
	Fit func([]Notice) int
}

// Poll is one poll's answer.
type Poll struct {
	// Digests are the events, oldest first: the open digests the client was
	// not proven to take, then new ones.
	Digests []Digest
	// Cursor is the position after the last digest; with none, the
	// newest position the request may pass (past digests that ended
	// without delivery, before any it may still be sent), or for one from
	// now the newest position that passes no open digest. Epoch is the
	// ledger history the position belongs to.
	Cursor int64
	Epoch  string
	// Truncated: the request's position was not served (another history,
	// ahead of the table), or digests after it ended without delivery
	// (older than Floor, or withdrawn earlier): the client may have missed
	// them.
	Truncated bool
	// HasMore: another event waits beyond Max.
	HasMore bool
}

// pollScan bounds the digests one poll looks at after its position.
const pollScan = 256

// PollEvents serves an events poll for originator in one transaction. A
// position of another ledger history (a declared restore minted a new
// epoch) or ahead of the table is a gap before anything else: from now,
// truncated. Every open digest at or before the request's position is
// delivered: the client stored a cursor past it, which is its receipt.
// The digests after it are looked at oldest first: one whose notices were
// all handled is closed and passed; one made before Floor is withdrawn
// (the client declined it, its notices stay for pull) and is a gap; one
// that ended earlier without delivery, its notices still pending, is a
// gap too, so a retry after a lost answer learns it again; an open one is
// sent again under its id. Until the first event, the cursor passes the
// digests that are no event. Then the pending notices that no open digest
// carries form new digests. A request from now gets no digests and a
// position that passes no open digest, so the next poll sends them. A
// webhook subscription of the originator is ErrRouted; an expired one is
// ended first. A failed read fails the poll and its transaction.
func (s *Store) PollEvents(ctx context.Context, originator string, opt PollOptions) (Poll, error) {
	if !short(originator) || opt.Max < 1 || opt.After < 0 {
		return Poll{}, ErrInvalid
	}
	var out Poll
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = Poll{}
		var expires string
		switch err := tx.QueryRowContext(ctx, `SELECT expires_at FROM channel_subscriptions WHERE originator=? AND terminated_at IS NULL`,
			originator).Scan(&expires); {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case expires > now():
			return ErrRouted
		default:
			if err := endSubscriptions(ctx, tx, originator); err != nil {
				return err
			}
		}
		if err := tx.QueryRowContext(ctx, `SELECT history_epoch FROM federation WHERE id=1`).Scan(&out.Epoch); err != nil {
			return err
		}
		var top int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0) FROM digests`).Scan(&top); err != nil {
			return err
		}
		after, fromNow := opt.After, opt.FromNow
		if !fromNow && (opt.Epoch != out.Epoch || after > top) {
			// A position this ledger history never gave: start from now.
			fromNow, out.Truncated = true, true
		}
		if fromNow {
			var oldest sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT MIN(sequence) FROM digests WHERE originator=? AND phase='sending'`, originator).Scan(&oldest); err != nil {
				return err
			}
			out.Cursor = top
			if oldest.Valid {
				out.Cursor = min(top, oldest.Int64-1)
			}
			return nil
		}
		out.Cursor = after
		if !opt.Hold {
			if _, err := deliverUpTo(ctx, tx, originator, after); err != nil {
				return err
			}
		}
		later, err := laterDigests(ctx, tx, originator, after)
		if err != nil {
			return err
		}
		for _, o := range later {
			full := len(out.Digests) == opt.Max
			var event bool
			switch {
			case o.phase != DigestSending:
				// Ended earlier: a gap while one of its notices is pending.
				if o.pending && !full {
					out.Truncated = true
				}
			default:
				settled, err := closeSettled(ctx, tx, o.id, "its notices were handled without a confirmed receipt")
				if err != nil {
					return err
				}
				switch {
				case settled:
				case opt.Floor != "" && o.created < opt.Floor:
					if full {
						// The next poll withdraws it and says so.
						continue
					}
					if _, err := tx.ExecContext(ctx, `UPDATE digests SET phase='closed',detail=?,updated_at=? WHERE id=? AND sequence=? AND phase='sending'`,
						"the client's maxAgeMs skipped it", now(), o.id, o.seq); err != nil {
						return err
					}
					out.Truncated = true
				default:
					event = true
				}
			}
			if full {
				if event {
					out.HasMore = true
					break
				}
				continue
			}
			if !event {
				if len(out.Digests) == 0 {
					out.Cursor = o.seq
				}
				continue
			}
			d, err := digestByID(ctx, tx, o.id)
			if err != nil {
				return err
			}
			out.Digests = append(out.Digests, d)
		}
		if len(later) == pollScan && !out.HasMore {
			// More digests follow the ones looked at.
			out.HasMore = true
		}
		settings, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		for !out.HasMore && settings.Delivers(opt.Plugin) {
			notices, err := automaticNotices(ctx, tx, originator)
			if err != nil {
				return err
			}
			if len(notices) == 0 {
				break
			}
			if len(out.Digests) == opt.Max {
				out.HasMore = true
				break
			}
			if opt.Fit != nil {
				notices = notices[:max(1, min(len(notices), opt.Fit(notices)))]
			}
			d, err := beginDigest(ctx, tx, originator, notices)
			if err != nil {
				return err
			}
			out.Digests = append(out.Digests, *d)
		}
		if n := len(out.Digests); n > 0 {
			out.Cursor = out.Digests[n-1].Sequence
		}
		return nil
	})
	return out, err
}

// deliverUpTo delivers every open digest of originator at or before
// position after.
func deliverUpTo(ctx context.Context, tx *sql.Tx, originator string, after int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM digests WHERE originator=? AND phase='sending' AND sequence<=? ORDER BY sequence`, originator, after)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, _, err := deliverDigest(ctx, tx, originator, id, ""); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

type laterDigest struct {
	seq     int64
	id      string
	phase   string
	created string
	// pending: a closed digest one of whose notices is still pending at
	// the routing version it carried, so nothing delivered it.
	pending bool
}

// laterDigests are the open and closed digests of originator after
// position after, oldest first, at most pollScan.
func laterDigests(ctx context.Context, tx *sql.Tx, originator string, after int64) ([]laterDigest, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.sequence,d.id,d.phase,d.created_at,
d.phase='closed' AND EXISTS (SELECT 1 FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id WHERE dn.digest_id=d.id
 AND n.originator=d.originator AND n.route_version=dn.route_version AND n.acked_at IS NULL AND n.superseded_at IS NULL)
FROM digests d WHERE d.originator=? AND d.sequence>? AND d.phase IN ('sending','closed') ORDER BY d.sequence LIMIT ?`, originator, after, pollScan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []laterDigest
	for rows.Next() {
		var o laterDigest
		if err := rows.Scan(&o.seq, &o.id, &o.phase, &o.created, &o.pending); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// terminateSubscriptions ends the subscription of an originator whose
// handle ended: as endSubscriptions, but an active row stays, marked with
// its envelope's id, so the pusher tells the subscriber (Terminations). A
// subscription that had already expired ends as an expiry does: no
// envelope.
func terminateSubscriptions(ctx context.Context, tx *sql.Tx, originator string) error {
	at := now()
	expired, err := tx.ExecContext(ctx, `DELETE FROM channel_subscriptions WHERE originator=? AND terminated_at IS NULL AND expires_at<=?`, originator, at)
	if err != nil {
		return err
	}
	marked, err := tx.ExecContext(ctx, `UPDATE channel_subscriptions SET terminated_at=?,terminated_id='msg_terminated_'||lower(hex(randomblob(16)))
WHERE originator=? AND terminated_at IS NULL`, at, originator)
	if err != nil {
		return err
	}
	e, _ := expired.RowsAffected()
	m, _ := marked.RowsAffected()
	if e+m == 0 {
		return nil
	}
	return releaseHandle(ctx, tx, originator)
}

// Terminated is an ended subscription the subscriber is to be told of:
// when it ended, and its envelope's webhook-id.
type Terminated struct {
	Subscription
	TerminatedAt string
	MessageID    string
}

// Terminations are the subscriptions that ended with their handle and wait
// for their terminated envelope, oldest first, at most limit.
func (s *Store) Terminations(ctx context.Context, limit int) ([]Terminated, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionColumns+`,terminated_at,terminated_id FROM channel_subscriptions
WHERE terminated_at IS NOT NULL ORDER BY rowid LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Terminated
	for rows.Next() {
		var t Terminated
		var target string
		if err := rows.Scan(&t.ID, &t.Grant, &t.Originator, &target, &t.ExpiresAt, &t.LastPushAt, &t.CreatedAt, &t.UpdatedAt,
			&t.TerminatedAt, &t.MessageID); err != nil {
			return nil, err
		}
		t.Target = []byte(target)
		out = append(out, t)
	}
	return out, rows.Err()
}

// TerminationPending says whether the termination of subscription id with
// envelope messageID still waits: the pusher asks it after reserving a
// send, so a stale list never sends a finished one again.
func (s *Store) TerminationPending(ctx context.Context, id, messageID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM channel_subscriptions WHERE id=? AND terminated_id=?`, id, messageID).Scan(&n)
	return n == 1, err
}

// EndTerminated removes the termination of subscription id with envelope
// messageID: it was sent, refused or given up. It touches no other row.
func (s *Store) EndTerminated(ctx context.Context, id, messageID string) error {
	_, err := s.exec(ctx, `DELETE FROM channel_subscriptions WHERE id=? AND terminated_id=?`, id, messageID)
	return err
}
