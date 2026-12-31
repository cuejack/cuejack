package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The outbox of sends and messages to another machine
// (federation-outbox.md): a forward of kind send or message is committed
// queued, whatever that machine's state, and a drain sends the line of
// its pairing in order. The line is the pairing's forwards of these two
// kinds under the epoch A accepts now, queued, sending or unknown, by
// rowid.

// ForwardQueued: a send or message forward committed and not sent yet.
const ForwardQueued = "queued"

// HeldMax bounds the forwards that wait in one pairing's line.
const HeldMax = 100

// Hold is how long a queued forward waits for its machine.
const Hold = 24 * time.Hour

var (
	// ErrHeldFull: HeldMax forwards wait in the line already.
	ErrHeldFull = errors.New("the line of the pairing is full")
	// ErrLineWaits: an interrupt cannot pass the forwards that wait.
	ErrLineWaits = errors.New("forwards wait in the line of the pairing")
)

// lineFilter selects the line of the pairing ?1: its queued forwards, and
// those sending or unknown under the accepted epoch (one of an earlier epoch
// never settles). A queued one that may no longer go is refused when it is
// picked (admit).
const lineFilter = `pairing_id=?1 AND kind IN ('send','message') AND (state='queued' OR (state IN ('sending','unknown')
AND epoch=(SELECT accepted_epoch FROM machines WHERE pairing_id=?1)))`

// admit is the one admission check of a forward that leaves queued or comes
// back to it (the pick, the claim, the requeue), in that transition's
// transaction. hold says it stays queued (quarantine, until the owner's
// release); why, when set, is the refusal the sender is told: nothing of it
// was written.
func admit(ctx context.Context, tx *sql.Tx, f Forward) (hold bool, why string, _ error) {
	if restored, err := restoredIn(ctx, tx); err != nil || restored {
		return restored, "", err
	}
	var name, state, accepted string
	if err := tx.QueryRowContext(ctx, `SELECT name,state,accepted_epoch FROM machines WHERE pairing_id=?`, f.PairingID).Scan(&name, &state, &accepted); err != nil {
		return false, "", err
	}
	switch {
	case state != "active":
		return false, PairingEndedUnsent(name), nil
	case f.Epoch != accepted:
		return false, EpochChangedUnsent(name), nil
	}
	return false, "", nil
}

// ErrHeld: this machine is in restore quarantine, so the line waits for the
// owner's release.
var ErrHeld = fmt.Errorf("the line waits for the release of this machine: %w", ErrQuarantine)

// lineCheck refuses a new forward of the line, in the transaction that
// commits it: a queued one when HeldMax wait; an interrupt (sent at
// once) when one waits queued or unknown. One sending is in flight now,
// as the interrupt will be: two calls at once have no order.
func lineCheck(ctx context.Context, tx *sql.Tx, pairingID string, queued bool) error {
	var n, waiting int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE state<>'sending') FROM forwards WHERE `+lineFilter, pairingID).
		Scan(&n, &waiting); err != nil {
		return err
	}
	switch {
	case queued && n >= HeldMax:
		return ErrHeldFull
	case !queued && waiting > 0:
		return ErrLineWaits
	}
	return nil
}

// NextInLine is the head of the pairing's line, the drain's pick:
// ErrNotFound when the line is empty, ErrHeld in quarantine. A queued
// head that may no longer go is refused and told first (admit).
func (s *Store) NextInLine(ctx context.Context, pairingID string) (Forward, error) {
	var out Forward
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for {
			f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE `+lineFilter+` ORDER BY rowid LIMIT 1`, pairingID))
			if err != nil {
				return err
			}
			if f.State != ForwardQueued {
				out = f
				return nil
			}
			hold, why, err := admit(ctx, tx, f)
			switch {
			case err != nil:
				return err
			case hold:
				return ErrHeld
			case why == "":
				out = f
				return nil
			}
			if _, err := setOutcome(ctx, tx, f, ForwardRefused, why, why, ForwardQueued); err != nil {
				return err
			}
		}
	})
	return out, err
}

// LinePairings lists the active pairings whose line is not empty.
func (s *Store) LinePairings(ctx context.Context) ([]string, error) {
	var out []string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = column(ctx, tx, `SELECT pairing_id FROM machines m WHERE state='active' AND EXISTS(SELECT 1 FROM forwards f
WHERE f.pairing_id=m.pairing_id AND f.kind IN ('send','message') AND f.state IN ('queued','sending','unknown') AND f.epoch=m.accepted_epoch)`)
		return err
	})
	return out, err
}

// ClaimForward makes a queued forward sending, in one transaction, when
// admit lets it go and it is the head of its line: of a call and the
// drain that try one forward, one sends it. ok is false when it is not
// claimed; the forward is returned as it is now (refused when admit
// refused it).
func (s *Store) ClaimForward(ctx context.Context, id string) (_ Forward, _ Origin, ok bool, _ error) {
	var out Forward
	var o Origin
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		if err != nil {
			return err
		}
		out = f
		if f.State != ForwardQueued {
			return nil
		}
		hold, why, err := admit(ctx, tx, f)
		switch {
		case err != nil || hold:
			return err
		case why != "":
			out, err = setOutcome(ctx, tx, f, ForwardRefused, why, why, ForwardQueued)
			return err
		}
		// The sender's scope as it is now, after any transfer before this
		// claim: a revoked or restricted sender sends nothing, and the
		// request carries the level read here.
		if o, why, err = senderNow(ctx, tx, f.Scope); err != nil {
			return err
		} else if why != "" {
			if _, err := refuseQueued(ctx, tx, `id=?`, id, func(string) string { return why }); err != nil {
				return err
			}
			out, err = scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
			return err
		}
		var head string
		err = tx.QueryRowContext(ctx, `SELECT f.id FROM forwards f JOIN machines m ON m.pairing_id=f.pairing_id
WHERE f.pairing_id=?1 AND m.state='active' AND f.epoch=m.accepted_epoch AND f.kind IN ('send','message') AND f.state IN ('queued','sending','unknown')
ORDER BY f.rowid LIMIT 1`, f.PairingID).Scan(&head)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && head != id) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE forwards SET state='sending',updated_at=? WHERE id=?`, now(), id); err != nil {
			return err
		}
		out.State, ok = ForwardSending, true
		return nil
	})
	return out, o, ok, err
}

// Requeue makes a sending forward queued again: the relay refused its dial, so
// nothing was written. admit decides as for the claim.
func (s *Store) Requeue(ctx context.Context, id string) (Forward, error) {
	var out Forward
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		if err != nil || f.State != ForwardSending {
			out = f
			return err
		}
		if _, why, err := admit(ctx, tx, f); err != nil || why != "" {
			if err == nil {
				out, err = setOutcome(ctx, tx, f, ForwardRefused, why, why, ForwardSending)
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE forwards SET state='queued',updated_at=? WHERE id=? AND state='sending'`, now(), id); err != nil {
			return err
		}
		f.State = ForwardQueued
		out = f
		return nil
	})
	return out, err
}

// HeldExpired, PairingEndedUnsent and EpochChangedUnsent are why a queued
// forward was refused here.
func HeldExpired(machine string) string {
	return "Machine " + machine + " was away for 24 hours. Nothing was sent."
}

func PairingEndedUnsent(machine string) string {
	return "The pairing with " + machine + " ended before the message was sent. Nothing was sent."
}

func EpochChangedUnsent(machine string) string {
	return "Machine " + machine + "'s ledger history changed before the message was sent. Nothing was sent."
}

// ExpireForwards refuses each queued forward committed before now - Hold, and
// tells its sender. It returns how many it refused.
func (s *Store) ExpireForwards(ctx context.Context, at time.Time) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = refuseQueued(ctx, tx, `created_at<?`, Stamp(at.Add(-Hold)), HeldExpired)
		return err
	})
	return n, err
}

// RefuseQueued refuses a queued forward with why and tells its sender:
// it may not go, so nothing was sent.
func (s *Store) RefuseQueued(ctx context.Context, id, why string) (Forward, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := refuseQueued(ctx, tx, `id=?`, id, func(string) string { return why })
		return err
	})
	if err != nil {
		return Forward{}, err
	}
	return s.ForwardByID(ctx, id)
}

// refuseQueued refuses the queued forwards that where (one argument)
// selects, each with why(its machine's name), and tells their senders.
func refuseQueued(ctx context.Context, tx *sql.Tx, where string, arg any, why func(string) string) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE state='queued' AND `+where+` ORDER BY rowid`, arg)
	if err != nil {
		return 0, err
	}
	var list []Forward
	for rows.Next() {
		f, err := scanForward(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, f := range list {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM machines WHERE pairing_id=?`, f.PairingID).Scan(&name); err != nil {
			return 0, err
		}
		if _, err := setOutcome(ctx, tx, f, ForwardRefused, why(name), why(name), ForwardQueued); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// setOutcome writes state and reason on forward f when it is in one of from,
// and clears its request. With note set the refusal is told.
func setOutcome(ctx context.Context, tx *sql.Tx, f Forward, state, reason, note string, from ...string) (Forward, error) {
	if len(reason) > 512 {
		reason = reason[:512]
	}
	var text string
	if f.Kind == ReceiptMessage && f.Request != "" {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(request,'$.text'),'') FROM forwards WHERE id=?`, f.ID).Scan(&text); err != nil {
			return f, err
		}
	}
	q := `UPDATE forwards SET state=?,reason=?,request='',updated_at=? WHERE id=? AND state IN (`
	args := []any{state, reason, now(), f.ID}
	for i, s := range from {
		if i > 0 {
			q += ","
		}
		q += "?"
		args = append(args, s)
	}
	res, err := tx.ExecContext(ctx, q+`)`, args...)
	if err != nil {
		return f, err
	}
	out, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, f.ID))
	if err != nil {
		return f, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 || out.State != ForwardRefused {
		return out, err
	}
	at := now()
	if out.MessageID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET hops=max(hops-1,0),updated_at=? WHERE id=(SELECT thread_id FROM peer_messages WHERE id=?)`,
			at, out.MessageID); err != nil {
			return out, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state='refused',delivery_note=COALESCE(NULLIF(?,''),delivery_note),updated_at=? WHERE id=?`,
			clipText(note, 1024), at, out.MessageID); err != nil {
			return out, err
		}
	}
	if note == "" {
		return out, nil
	}
	if out.MessageID != "" {
		sender, err := copySender(ctx, tx, out.MessageID)
		if err != nil || sender == "" {
			return out, err
		}
		return out, notifyMessage(ctx, tx, sender, NoticeUndeliverable, out.MessageID)
	}
	if out.Kind != ReceiptMessage {
		return out, nil
	}
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM machines WHERE pairing_id=?`, out.PairingID).Scan(&name); err != nil {
		return out, err
	}
	id, err := identifier("ntc_")
	if err != nil {
		return out, err
	}
	detail := fmt.Sprintf("Your message to the task %s on machine %s was not sent: %s Read the task with task, then decide again. Its text: %s",
		out.TaskID, name, note, clipText(text, 2048))
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,kind,fact,machine_id,detail,created_at) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(fact) DO NOTHING`, id, out.Originator, NoticeDropped, NoticeDropped+":"+out.ID, out.MachineID, clipText(detail, 4000), at)
	return out, err
}

// OriginNow resolves a forward's scope origin, kept by reference, as it is
// now: its grant's scope, or its chain root's level; the zero Origin for none.
// A revoked grant is ErrGrantRevoked.
func (s *Store) OriginNow(ctx context.Context, ref Origin) (Origin, error) {
	return originNow(ctx, s.db, ref)
}

func originNow(ctx context.Context, q querier, ref Origin) (Origin, error) {
	switch {
	case ref.Grant != "":
		return grantOrigin(ctx, q, ref.Grant)
	case ref.Context != "":
		return contextOrigin(ctx, q, ref.Context)
	}
	return Origin{}, nil
}

// SenderNow is a queued forward's sender scope as it is now (OriginNow),
// and why the sender may not send it: its grant was revoked, or it no
// longer reaches other machines (not Use all my Macs); "" when it may.
func (s *Store) SenderNow(ctx context.Context, ref Origin) (Origin, string, error) {
	return senderNow(ctx, s.db, ref)
}

func senderNow(ctx context.Context, q querier, ref Origin) (Origin, string, error) {
	o, err := originNow(ctx, q, ref)
	switch {
	case errors.Is(err, ErrGrantRevoked):
		return o, "Its sender's grant was revoked. Nothing was sent.", nil
	case err != nil:
		return o, "", err
	case o.Risky != "" && !o.AllMacs:
		return o, "Its sender may no longer reach other machines. Nothing was sent.", nil
	}
	return o, "", nil
}

// copySender is the originator told about a copy of a message: its sender's,
// or for an executor sender its context's.
func copySender(ctx context.Context, tx *sql.Tx, messageID string) (string, error) {
	var sender string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(s.originator,c.route,c.originator,'') FROM peer_messages m
LEFT JOIN agents s ON s.handle=m.sender LEFT JOIN contexts c ON s.kind='executor' AND c.id=s.native_key WHERE m.id=?`, messageID).Scan(&sender)
	return sender, err
}
