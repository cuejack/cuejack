package task

import (
	"context"
	"database/sql"
	"errors"
)

// Owner stops (docs/modules/inputs.md): the owner's request to end the current
// turn of a session the user started, as Esc in its terminal.

// Owner stop states. Recorded: persisted, not acted on yet. Unknown: the
// harness was asked to end the turn, with no answer yet; Cuejack never asks
// again. Ended: the harness confirmed it ended the turn. Refused: the turn
// was not stopped (Reason says why).
const (
	StopRecorded = "recorded"
	StopUnknown  = "unknown"
	StopEnded    = "ended"
	StopRefused  = "refused"
)

// OwnerStop is one owner stop of a session's turn.
type OwnerStop struct {
	ID  string
	Key string
	// DeviceID is the paired device it came from; empty for a local owner
	// call.
	DeviceID string
	// To is the recipient's roster handle; Originator its session binding.
	To         string
	Originator string
	// TurnID is the turn the owner saw running; only that turn is stopped.
	TurnID    string
	State     string
	Reason    string
	CreatedAt string
	UpdatedAt string
}

const stopColumns = `id,key,COALESCE(device_id,''),recipient,originator,turn_id,state,reason,created_at,updated_at FROM owner_stops`

func scanStop(row scanner) (OwnerStop, error) {
	var st OwnerStop
	err := row.Scan(&st.ID, &st.Key, &st.DeviceID, &st.To, &st.Originator, &st.TurnID, &st.State, &st.Reason, &st.CreatedAt, &st.UpdatedAt)
	return st, notFound(err)
}

// RecordStop persists an owner stop of turn st.TurnID of the session with
// roster handle st.To before anything returns. A repeat of the key returns
// the original with deduplicated set, whatever its state; the same key with
// another recipient, turn or device is ErrConflict. A new stop needs a
// session the user started that has not ended, checked in the insert's
// transaction (ErrInputTarget otherwise, ErrNotFound for an unknown handle).
func (s *Store) RecordStop(ctx context.Context, st OwnerStop) (_ OwnerStop, deduplicated bool, _ error) {
	if !short(st.Key) || !short(st.To) || !short(st.TurnID) || len(st.DeviceID) > 64 {
		return OwnerStop{}, false, ErrInvalid
	}
	var out OwnerStop
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := scanStop(tx.QueryRowContext(ctx, `SELECT `+stopColumns+` WHERE key=?`, st.Key))
		if err == nil {
			if old.To != st.To || old.TurnID != st.TurnID || old.DeviceID != st.DeviceID {
				return ErrConflict
			}
			out, deduplicated = old, true
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		a, err := ownSession(ctx, tx, st.To)
		if err != nil {
			return err
		}
		id, err := identifier("stp_")
		if err != nil {
			return err
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO owner_stops(id,key,device_id,recipient,originator,turn_id,state,reason,created_at,updated_at)
VALUES(?,?,NULLIF(?,''),?,?,?,'recorded','',?,?)`, id, st.Key, st.DeviceID, a.Handle, a.Originator, st.TurnID, at, at); err != nil {
			return err
		}
		out, err = scanStop(tx.QueryRowContext(ctx, `SELECT `+stopColumns+` WHERE id=?`, id))
		return err
	})
	return out, deduplicated, err
}

// StopByID reads one owner stop.
func (s *Store) StopByID(ctx context.Context, id string) (OwnerStop, error) {
	return scanStop(s.db.QueryRowContext(ctx, `SELECT `+stopColumns+` WHERE id=?`, id))
}

// NextStop returns the oldest recorded stop of originator's sessions whose
// recipient is still active, or nil.
func (s *Store) NextStop(ctx context.Context, originator string) (*OwnerStop, error) {
	st, err := scanStop(s.db.QueryRowContext(ctx, `SELECT `+stopColumns+` WHERE originator=? AND state='recorded'
AND EXISTS(SELECT 1 FROM agents a WHERE a.handle=recipient AND a.state='active') ORDER BY rowid LIMIT 1`, originator))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// ClaimStop moves a recorded stop to unknown, right before a push
// session's harness is asked to end the turn: after this nothing asks
// again. It reports whether it moved.
func (s *Store) ClaimStop(ctx context.Context, id string) (bool, error) {
	return s.moveStop(ctx, id, StopRecorded, StopUnknown, "")
}

// SettleStop records what the harness did with a stop it was asked for
// (unknown): ended when it confirmed, refused when it proved it did not
// stop the turn. A settled stop never moves again.
func (s *Store) SettleStop(ctx context.Context, id, state, reason string) (bool, error) {
	if state != StopEnded && state != StopRefused {
		return false, ErrInvalid
	}
	return s.moveStop(ctx, id, StopUnknown, state, reason)
}

// RefuseStop refuses a recorded stop that was never acted on, saying why.
func (s *Store) RefuseStop(ctx context.Context, id, reason string) (bool, error) {
	return s.moveStop(ctx, id, StopRecorded, StopRefused, reason)
}

// ReportStop records a pull session's driver report on a stop to
// originator, under waiter: sending claims it (recorded to unknown), ended
// settles it from unknown, refused settles it from recorded (the driver
// proved it did not act) or from unknown (the harness refused the turn).
// The waiter must serve the stop's session now, checked in the transaction
// of the move, as ReportInput. It reports whether the stop moved.
func (s *Store) ReportStop(ctx context.Context, id, originator, waiter, outcome, reason string) (bool, error) {
	from := []string{StopUnknown}
	state := outcome
	switch outcome {
	case "sending":
		from, state = []string{StopRecorded}, StopUnknown
	case StopEnded:
	case StopRefused:
		from = []string{StopRecorded, StopUnknown}
	default:
		return false, ErrInvalid
	}
	if !short(originator) || !short(waiter) || len(waiter) > 128 {
		return false, ErrInvalid
	}
	var moved bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		st, err := scanStop(tx.QueryRowContext(ctx, `SELECT `+stopColumns+` WHERE id=?`, id))
		if err != nil {
			return err
		}
		if st.Originator != originator {
			return ErrNotFound
		}
		o, err := originatorByID(ctx, tx, originator)
		switch {
		case err != nil:
			return err
		case o.Waiter == "" || o.ReleasedAt != "":
			return ErrNotFound
		case o.Waiter != waiter:
			return ErrSuperseded
		}
		if state == StopUnknown || state == StopEnded {
			reason = ""
		}
		for _, f := range from {
			if moved, err = setStop(ctx, tx, id, f, state, clipText(reason, MaxInputReason-4)); err != nil || moved {
				return err
			}
		}
		return nil
	})
	return moved, err
}

func (s *Store) moveStop(ctx context.Context, id, from, state, reason string) (bool, error) {
	var moved bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		moved, err = setStop(ctx, tx, id, from, state, clipText(reason, MaxInputReason-4))
		return err
	})
	return moved, err
}

func setStop(ctx context.Context, tx *sql.Tx, id, from, state, reason string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE owner_stops SET state=?,reason=?,updated_at=? WHERE id=? AND state=?`, state, reason, now(), id, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// StopSessionEnded is the reason of a stop whose session ended before it was
// acted on.
const StopSessionEnded = "The session ended before the stop reached it. Nothing was stopped."

// endStops refuses the recorded stops of the ended (gone or left) handles
// of originator, in the transaction that ended them. A stop already acted
// on (unknown) keeps its state.
func endStops(ctx context.Context, tx *sql.Tx, originator string) error {
	_, err := tx.ExecContext(ctx, `UPDATE owner_stops SET state='refused',reason=?,updated_at=?
WHERE originator=? AND state='recorded' AND recipient IN (SELECT handle FROM agents WHERE originator=? AND state IN ('gone','left'))`,
		StopSessionEnded, now(), originator, originator)
	return err
}
