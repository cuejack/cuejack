package task

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A connected agent's handle (a joined handle of an app grant) can be
// hidden (roster-hidden.md): it uses the forget columns (forgotten,
// forget_reason, forgot_at) but keeps its state active, so the grant's
// calls with it still bind, sends to it are kept and its channel
// subscription stays. The next contact after the hide shows it again
// (contactJoined); a handle hidden for HiddenEnd ends as a leave does. The
// owner's hide of an attached session is the same mark (HideSessions).
const (
	// IdleHide is how long a connected agent's handle goes without
	// contact before it hides by itself when it has no subscription.
	IdleHide = 7 * 24 * time.Hour
	// ContactWrite is how often a handle's bound calls write its contact
	// time at most.
	ContactWrite = time.Minute
	// HiddenEnd is how long a handle stays hidden with no contact before
	// it ends.
	HiddenEnd = 30 * 24 * time.Hour
	// IdleReason is the forget reason of a handle that hid by itself.
	IdleReason = "No request for 7 days."
)

// Hidden reports whether a is an active entry that the owner's lists hide: a
// connected agent's handle, or an attached session, which only its owner's
// screens leave out, and only while nothing waits for it.
func (a Agent) Hidden() bool {
	return (a.Kind == KindSession || a.Kind == KindJoined && a.Grant != "") && a.State == AgentActive && a.Forgotten
}

// HideSessions marks attached sessions as hidden by the owner, or with undo
// takes the mark off, all in one transaction or none. The state stays, so an
// active session works on as any other and an undo gives the former state
// back. The next contact takes the mark off (contactAgent). A repeat changes
// nothing, nor does an undo for a session that ForgetAgent ended.
func (s *Store) HideSessions(ctx context.Context, handles []string, reason string, undo bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, handle := range handles {
			a, err := agentByHandle(ctx, tx, handle)
			switch {
			case undo && errors.Is(err, ErrNotFound):
				continue // a handoff took the entry, and its mark
			case err != nil:
				return err
			case a.Kind != KindSession:
				return ErrNotTarget
			case !undo:
				err = markHidden(ctx, tx, handle, reason)
			case a.State == AgentActive || a.ReleasedAt != "":
				_, err = tx.ExecContext(ctx, `UPDATE agents SET forgotten=0,updated_at=? WHERE handle=? AND forgotten=1`, now(), handle)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func markHidden(ctx context.Context, tx *sql.Tx, handle, reason string) error {
	at := now()
	_, err := tx.ExecContext(ctx, `UPDATE agents SET forgotten=1,forget_reason=?,forgot_at=?,updated_at=? WHERE handle=? AND forgotten=0`, reason, at, at, handle)
	return err
}

// hideJoined hides joined handle a of an app grant. A hidden or left
// handle is unchanged: the first hide keeps its time.
func hideJoined(ctx context.Context, tx *sql.Tx, a Agent, reason string) error {
	var app bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM grants WHERE id=? AND kind='app')`, a.Grant).Scan(&app); err != nil {
		return err
	}
	if !app {
		return ErrNotTarget
	}
	if a.State != AgentActive {
		return nil
	}
	return markHidden(ctx, tx, a.Handle, reason)
}

// contactJoined records contact of joined handle a, in the transaction of the
// call that is its contact: a hidden handle shows again and its contact time
// is now; a shown one's contact time is written when it is ContactWrite old.
// The caller decides that the call is contact; a call that bound before the
// hide made no later transaction that comes here.
func contactJoined(ctx context.Context, tx *sql.Tx, a *Agent) error {
	if a.Kind != KindJoined {
		return nil
	}
	at := time.Now()
	if last, err := time.Parse(time.RFC3339Nano, a.ContactAt); !a.Forgotten && err == nil && at.Sub(last) < ContactWrite {
		return nil
	}
	stamp := Stamp(at)
	q := `UPDATE agents SET contact_at=? WHERE handle=?`
	if a.Forgotten {
		q = `UPDATE agents SET contact_at=?,forgotten=0,updated_at=?1 WHERE handle=?2`
	}
	if _, err := tx.ExecContext(ctx, q, stamp, a.Handle); err != nil {
		return err
	}
	a.Forgotten, a.ContactAt = false, stamp
	return nil
}

// HiddenCount counts the hidden handles of connected agents.
func (s *Store) HiddenCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agents WHERE kind='joined' AND grant_id<>'' AND state='active' AND forgotten=1`).Scan(&n)
	return n, err
}

// SweepHidden hides by itself each active, shown handle of an active app
// grant with no contact since IdleHide before at and no channel subscription
// that has not expired, and ends each handle hidden since HiddenEnd before
// at, as LeaveAgent does. Both decide in one transaction, so a call that
// binds first keeps its handle shown (its contact is written) or shows it
// again, and a call that binds after sees the sweep's result.
func (s *Store) SweepHidden(ctx context.Context, at time.Time) (hidden, ended []string, _ error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		hidden, ended = nil, nil
		rows, err := tx.QueryContext(ctx, `SELECT handle,originator FROM agents WHERE kind='joined' AND grant_id<>'' AND state='active' AND forgotten=1 AND forgot_at<?
ORDER BY rowid`, Stamp(at.Add(-HiddenEnd)))
		if err != nil {
			return err
		}
		var originators []string
		for rows.Next() {
			var handle, originator string
			if err := rows.Scan(&handle, &originator); err != nil {
				rows.Close()
				return err
			}
			ended, originators = append(ended, handle), append(originators, originator)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		stamp := now()
		for i, handle := range ended {
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET state='left',forgotten=0,updated_at=? WHERE handle=?`, stamp, handle); err != nil {
				return err
			}
			if err := undeliverable(ctx, tx, originators[i]); err != nil {
				return err
			}
		}
		rows, err = tx.QueryContext(ctx, `SELECT a.handle FROM agents a JOIN grants g ON g.id=a.grant_id AND g.kind='app' AND g.revoked_at IS NULL
WHERE a.kind='joined' AND a.state='active' AND a.forgotten=0 AND a.contact_at<?1
AND NOT EXISTS(SELECT 1 FROM channel_subscriptions c WHERE c.originator=a.originator AND c.terminated_at IS NULL AND c.expires_at>?2) ORDER BY a.rowid`,
			Stamp(at.Add(-IdleHide)), Stamp(at))
		if err != nil {
			return err
		}
		for rows.Next() {
			var handle string
			if err := rows.Scan(&handle); err != nil {
				rows.Close()
				return err
			}
			hidden = append(hidden, handle)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, handle := range hidden {
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET forgotten=1,forget_reason=?,forgot_at=?,updated_at=? WHERE handle=?`, IdleReason, Stamp(at), stamp, handle); err != nil {
				return err
			}
		}
		return nil
	})
	return hidden, ended, err
}

// UnhideAgent shows a connected agent's hidden handle or a stopped session
// again, by the owner's decision (an undo of the remove), and returns the row
// as it then is. A shown one is unchanged; a left handle is ErrLeft; any other
// entry is ErrNotTarget: an active session's hide is HideSessions's.
func (s *Store) UnhideAgent(ctx context.Context, handle string) (Agent, error) {
	var out Agent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		a, err := agentByHandle(ctx, tx, handle)
		switch {
		case err != nil:
			return err
		case a.Kind == KindSession && a.State == AgentGone && a.ReleasedAt != "":
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET forgotten=0,updated_at=? WHERE handle=? AND forgotten=1`, now(), handle); err != nil {
				return err
			}
			out, err = agentByHandle(ctx, tx, handle)
			return err
		case a.Kind != KindJoined || a.Grant == "":
			return ErrNotTarget
		case a.State != AgentActive:
			return ErrLeft
		}
		if err := contactJoined(ctx, tx, &a); err != nil {
			return err
		}
		out = a
		return nil
	})
	return out, err
}
