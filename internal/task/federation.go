package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Identity is this machine's federation identity (federation.md): its
// machine id, minted once with the ledger, and its history epoch, minted
// with the ledger and again by every declared restore. RestoredAt is the
// quarantine marker: set by a declared restore, cleared only by the
// owner's release. StartCount counts daemon starts (the start gate).
type Identity struct {
	MachineID      string
	Epoch          string
	RestoredAt     string
	StartCount     int64
	KeyFingerprint string
}

// Restored reports whether the ledger is in quarantine.
func (i Identity) Restored() bool { return i.RestoredAt != "" }

var (
	// ErrLedgerBehind: the ledger counts fewer starts than the start file
	// records, so it is an older copy put back.
	ErrLedgerBehind = errors.New("the ledger is older than the last daemon start")
	// ErrKeyChanged: the federation key differs from the one the ledger
	// recorded.
	ErrKeyChanged = fmt.Errorf("the federation key is not the recorded one: %w", ErrConflict)
)

const identityColumns = `machine_id,history_epoch,COALESCE(restored_at,''),start_count,key_fingerprint`

func scanIdentity(row scanner) (Identity, error) {
	var i Identity
	err := row.Scan(&i.MachineID, &i.Epoch, &i.RestoredAt, &i.StartCount, &i.KeyFingerprint)
	return i, err
}

// Identity reads this machine's federation identity.
func (s *Store) Identity(ctx context.Context) (Identity, error) {
	return scanIdentity(s.db.QueryRowContext(ctx, `SELECT `+identityColumns+` FROM federation WHERE id=1`))
}

// CountStart is the start gate. last is the count the start file recorded after the previous
// start. A ledger that counts fewer starts is an older copy put back:
// ErrLedgerBehind, and nothing changes. Otherwise it counts this start
// and returns the identity with the new count, which the caller then
// writes to the start file.
func (s *Store) CountStart(ctx context.Context, last int64) (Identity, error) {
	var out Identity
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanIdentity(tx.QueryRowContext(ctx, `SELECT `+identityColumns+` FROM federation WHERE id=1`))
		if err != nil {
			return err
		}
		if cur.StartCount < last {
			return fmt.Errorf("%w (the ledger counts %d starts, the start file %d)", ErrLedgerBehind, cur.StartCount, last)
		}
		cur.StartCount++
		if _, err := tx.ExecContext(ctx, `UPDATE federation SET start_count=? WHERE id=1`, cur.StartCount); err != nil {
			return err
		}
		out = cur
		return nil
	})
	return out, err
}

// DeclareRestored records a declared restore in one transaction: it sets
// the quarantine marker, mints a new history epoch, so no request of the
// old history applies to this one, and raises the start count to at
// least floor (the start file's), so the next start passes the gate.
// Declaring again mints another epoch and keeps the first marker time.
func (s *Store) DeclareRestored(ctx context.Context, floor int64) (Identity, error) {
	epoch, err := identifier("hep_")
	if err != nil {
		return Identity{}, err
	}
	var out Identity
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE federation SET history_epoch=?,restored_at=COALESCE(restored_at,?),
start_count=max(start_count,?) WHERE id=1`, epoch, now(), floor); err != nil {
			return err
		}
		if err := endRestored(ctx, tx); err != nil {
			return err
		}
		out, err = scanIdentity(tx.QueryRowContext(ctx, `SELECT `+identityColumns+` FROM federation WHERE id=1`))
		return err
	})
	return out, err
}

// ReleaseRestored clears the quarantine marker (the owner's `machine
// release`). The epoch stays the one the restore minted. Releasing a
// ledger that is not in quarantine changes nothing.
func (s *Store) ReleaseRestored(ctx context.Context) (Identity, error) {
	var out Identity
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE federation SET restored_at=NULL WHERE id=1`); err != nil {
			return err
		}
		var err error
		out, err = scanIdentity(tx.QueryRowContext(ctx, `SELECT `+identityColumns+` FROM federation WHERE id=1`))
		return err
	})
	return out, err
}

// endHeard is how long the federation room stays for a machine after it was
// told that its pairing ended. Until it has read that answer it calls again,
// some seconds apart, and each call starts the time again.
const endHeard = 10 * time.Minute

// FederationHosted reports whether this machine hosts its federation room at
// at: it holds an active machine grant, a revoked one whose machine must still
// learn of the end (its next call, however late, must reach this machine), an
// invitation neither used nor expired, or an unanswered back invitation of an
// active pairing. A machine learned of the end when it was told and then did
// not call for endHeard, or when it paired again: it has one pairing.
func (s *Store) FederationHosted(ctx context.Context, at time.Time) (bool, error) {
	hosted := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM grants g WHERE kind='machine' AND (revoked_at IS NULL
  OR (told_at IS NULL OR told_at>?) AND NOT EXISTS(SELECT 1 FROM grants n WHERE n.kind='machine' AND n.machine_id=g.machine_id AND n.rowid>g.rowid)))
+ (SELECT count(*) FROM invitations i JOIN machines m ON m.pairing_id=i.back_of WHERE i.used_at IS NULL AND m.state='active')`,
			Stamp(at.Add(-endHeard))).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			hosted = true
			return nil
		}
		expiries, err := column(ctx, tx, `SELECT expires_at FROM invitations WHERE used_at IS NULL AND back_of IS NULL`)
		if err != nil {
			return err
		}
		for _, e := range expiries {
			if t, err := time.Parse(time.RFC3339Nano, e); err == nil && t.After(at) {
				hosted = true
			}
		}
		return nil
	})
	return hosted, err
}

// RecordKey records the fingerprint of the machine's federation key. A
// ledger that recorded another one is ErrKeyChanged: a lost or replaced
// key is never adopted as the machine's identity.
func (s *Store) RecordKey(ctx context.Context, fingerprint string) error {
	if len(fingerprint) != 64 {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var cur string
		if err := tx.QueryRowContext(ctx, `SELECT key_fingerprint FROM federation WHERE id=1`).Scan(&cur); err != nil {
			return err
		}
		switch cur {
		case fingerprint:
			return nil
		case "":
			_, err := tx.ExecContext(ctx, `UPDATE federation SET key_fingerprint=? WHERE id=1`, fingerprint)
			return err
		}
		return ErrKeyChanged
	})
}
