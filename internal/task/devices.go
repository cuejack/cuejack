package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A Device is one browser the owner paired with the owner web listener
// (rc.md). Its session secret is kept only as a SHA-256 hash.
type Device struct {
	ID        string
	Name      string
	CreatedAt string
	UsedAt    string
	RevokedAt string
	// RelayKey is the device's confirmed X25519 relay key, 64 hex
	// characters; "" for none.
	RelayKey string
}

// An Enrollment is a one-time pairing code the owner issued; only its hash
// is kept.
type Enrollment struct {
	Name      string
	CreatedAt string
	ExpiresAt string
}

var (
	// ErrDeviceRevoked: the owner revoked the device.
	ErrDeviceRevoked = fmt.Errorf("the device was revoked: %w", ErrDenied)
	// ErrDeviceIdle: the device was not used within the idle expiry.
	ErrDeviceIdle = fmt.Errorf("the device session expired: %w", ErrDenied)
)

// noPush takes a device's push registration.
const noPush = `push_token=NULL,push_env=NULL,push_at=NULL,activity_token=NULL,activity_env=NULL,activity_id=NULL,activity_at=NULL`

const deviceColumns = `id,name,created_at,used_at,COALESCE(revoked_at,''),COALESCE(relay_key,'')`

func scanDevice(row scanner) (Device, error) {
	var d Device
	err := row.Scan(&d.ID, &d.Name, &d.CreatedAt, &d.UsedAt, &d.RevokedAt, &d.RelayKey)
	return d, notFound(err)
}

func deviceName(name string) bool {
	return short(name) && len(name) <= 128 && !strings.ContainsAny(name, "\n\r")
}

// EnrollDevice records a one-time code for a device named name, valid
// until expires. Codes that expired unused are deleted in the same
// transaction.
func (s *Store) EnrollDevice(ctx context.Context, name, codeHash string, expires time.Time) (Enrollment, error) {
	if !deviceName(name) || len(codeHash) != 64 {
		return Enrollment{}, ErrInvalid
	}
	at := time.Now().UTC()
	out := Enrollment{Name: name, CreatedAt: Stamp(at), ExpiresAt: Stamp(expires)}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := deleteExpiredRelayKeys(ctx, tx, at); err != nil {
			return err
		}
		if err := deleteExpiredEnrollments(ctx, tx, at); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO enrollments(code_hash,name,created_at,expires_at) VALUES(?,?,?,?)`,
			codeHash, name, out.CreatedAt, out.ExpiresAt)
		return err
	})
	return out, err
}

func deleteExpiredEnrollments(ctx context.Context, tx *sql.Tx, at time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT code_hash,expires_at FROM enrollments WHERE used_at IS NULL`)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var hash, expires string
		if err := rows.Scan(&hash, &expires); err != nil {
			rows.Close()
			return err
		}
		if t, err := time.Parse(time.RFC3339Nano, expires); err == nil && !at.Before(t) {
			gone = append(gone, hash)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, hash := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM relay_key_requests WHERE code_hash=?`, hash); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM enrollments WHERE code_hash=? AND used_at IS NULL`, hash); err != nil {
			return err
		}
	}
	return nil
}

// PairDevice spends the enrollment whose code hashes to codeHash and records
// its device with relay key key, in one immediate transaction, so two
// requests with one code cannot both see it unspent. The device is named
// name, or the enrollment's name when name is "" (the code is the owner's
// consent). An unknown, spent or expired code (or one whose expiry cannot be
// read) is ErrNotFound and changes nothing: a code works once. An earlier
// device of the key ends, revoked and without its key: the phone pairs again;
// ended is its id, "" for none. A key of a waiting request is ErrConflict and spends nothing.
func (s *Store) PairDevice(ctx context.Context, codeHash, name, key string) (_ Device, ended string, _ error) {
	if len(codeHash) != 64 || (name != "" && !deviceName(name)) || !RelayKey(key) {
		return Device{}, "", ErrInvalid
	}
	id, err := identifier("dev_")
	if err != nil {
		return Device{}, "", err
	}
	var out Device
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var enrolled, expires string
		var used sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT name,expires_at,used_at FROM enrollments WHERE code_hash=?`, codeHash).Scan(&enrolled, &expires, &used); err != nil {
			return notFound(err)
		}
		at := time.Now().UTC()
		if t, err := time.Parse(time.RFC3339Nano, expires); used.Valid || err != nil || !at.Before(t) {
			return ErrNotFound
		}
		if name == "" {
			name = enrolled
		}
		if err := deleteExpiredRelayKeys(ctx, tx, at); err != nil {
			return err
		}
		stamp := Stamp(at)
		if _, err := tx.ExecContext(ctx, dropPhoneConnections+`relay_key=?)`, key); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `UPDATE devices SET relay_key=NULL,revoked_at=COALESCE(revoked_at,?),`+noPush+` WHERE relay_key=? RETURNING id`, stamp, key).Scan(&ended); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if taken, err := keyTaken(ctx, tx, key, ""); err != nil || taken {
			return orConflict(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO devices(id,name,created_at,used_at,relay_key) VALUES(?,?,?,?,?)`,
			id, name, stamp, stamp, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE enrollments SET used_at=?,device_id=? WHERE code_hash=?`, stamp, id, codeHash); err != nil {
			return err
		}
		var err error
		out, err = scanDevice(tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id=?`, id))
		return err
	})
	return out, ended, err
}

// Devices lists every device, revoked ones included, oldest first.
func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	return s.devices(ctx, `SELECT `+deviceColumns+` FROM devices WHERE deleted_at IS NULL ORDER BY rowid`)
}

// RecentDevices lists the devices not revoked, newest first, at most 100
// (the pairing notice picks the new ones).
func (s *Store) RecentDevices(ctx context.Context) ([]Device, error) {
	return s.devices(ctx, `SELECT `+deviceColumns+` FROM devices WHERE revoked_at IS NULL AND deleted_at IS NULL ORDER BY rowid DESC LIMIT 100`)
}

func (s *Store) devices(ctx context.Context, query string) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PhonesHosted reports whether this machine hosts its phones' room: a device
// is paired, or a pairing code is live. One statement reads both: a code
// becomes a device in one transaction.
func (s *Store) PhonesHosted(ctx context.Context) (bool, error) {
	return s.anyLive(ctx, `SELECT NULL FROM devices WHERE revoked_at IS NULL AND deleted_at IS NULL
UNION ALL SELECT expires_at FROM enrollments WHERE used_at IS NULL`)
}

// RevokeDevice revokes a device for good: its next request is refused, and
// its push token and connection records go in the same transaction. Revoking again returns the
// device as it is.
func (s *Store) RevokeDevice(ctx context.Context, id string) (Device, error) {
	if !short(id) {
		return Device{}, ErrInvalid
	}
	var out Device
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET revoked_at=?,`+noPush+` WHERE id=? AND revoked_at IS NULL AND deleted_at IS NULL`, now(), id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, dropPhoneConnections+`id=?)`, id); err != nil {
			return err
		}
		var err error
		out, err = scanDevice(tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id=? AND deleted_at IS NULL`, id))
		return err
	})
	return out, err
}

// DeviceByRelayKey returns the active device whose confirmed relay key is
// key. An unknown or malformed key is ErrNotFound, a revoked device
// ErrDeviceRevoked, and one not used within idle (or whose last use cannot be
// read) ErrDeviceIdle. It records the use at most once a minute, only while
// the device is not revoked, so a device in use keeps its record.
func (s *Store) DeviceByRelayKey(ctx context.Context, key string, idle time.Duration) (Device, error) {
	if !RelayKey(key) {
		return Device{}, ErrNotFound
	}
	return s.activeDevice(ctx, `relay_key=?`, key, idle)
}

// activeDevice is the device of where (one column compared with arg) when
// it is active, and records its use at most once a minute.
func (s *Store) activeDevice(ctx context.Context, where, arg string, idle time.Duration) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE deleted_at IS NULL AND `+where, arg))
	if err != nil {
		return Device{}, err
	}
	if d.RevokedAt != "" {
		return Device{}, ErrDeviceRevoked
	}
	at := time.Now().UTC()
	used, err := time.Parse(time.RFC3339Nano, d.UsedAt)
	if err != nil || at.Sub(used) > idle {
		return Device{}, ErrDeviceIdle
	}
	if at.Sub(used) > time.Minute {
		stamp := Stamp(at)
		res, err := s.exec(ctx, `UPDATE devices SET used_at=? WHERE id=? AND revoked_at IS NULL AND used_at=?`, stamp, d.ID, d.UsedAt)
		if err != nil {
			return Device{}, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return Device{}, err
		}
		if n == 1 {
			d.UsedAt = stamp
			return d, nil
		}
		// Another request recorded a use first, or the owner revoked it.
		if d, err = scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id=?`, d.ID)); err != nil {
			return Device{}, err
		}
		if d.RevokedAt != "" {
			return Device{}, ErrDeviceRevoked
		}
	}
	return d, nil
}

// deviceHistory are the writes that name the device that made them.
var deviceHistory = []string{"approvals", "questions", "events", "owner_inputs", "owner_stops"}

// PurgeDevices deletes every device whose last use (its pairing, if it was
// never used) is before cutoff, active or revoked: its relay key, its push
// token, push rows and connection records, its spent enrollment and its key request go. A device
// that no write names is deleted whole; one that writes name stays as a
// tombstone with its id and name, so those writes keep their source, and no
// list or session finds it. A device whose times cannot be read stays. It
// returns the purged devices.
func (s *Store) PurgeDevices(ctx context.Context, cutoff time.Time) ([]Device, error) {
	var gone []Device
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		gone = nil
		rows, err := tx.QueryContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE deleted_at IS NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			d, err := scanDevice(rows)
			if err != nil {
				rows.Close()
				return err
			}
			last, err := time.Parse(time.RFC3339Nano, d.UsedAt)
			if err != nil {
				last, err = time.Parse(time.RFC3339Nano, d.CreatedAt)
			}
			if err == nil && last.Before(cutoff) {
				gone = append(gone, d)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		stamp := now()
		for _, d := range gone {
			for _, q := range []string{`DELETE FROM enrollments WHERE device_id=?`, `DELETE FROM relay_key_requests WHERE device_id=?`, `DELETE FROM pushes WHERE device_id=?`,
				`DELETE FROM phone_connections WHERE device_id=?`} {
				if _, err := tx.ExecContext(ctx, q, d.ID); err != nil {
					return err
				}
			}
			named := false
			for _, table := range deviceHistory {
				var n int
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE device_id=?)`, d.ID).Scan(&n); err != nil {
					return err
				}
				named = named || n == 1
			}
			if !named {
				if _, err := tx.ExecContext(ctx, `DELETE FROM devices WHERE id=?`, d.ID); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE devices SET relay_key=NULL,`+noPush+`,revoked_at=COALESCE(revoked_at,?),deleted_at=? WHERE id=?`,
				stamp, stamp, d.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return gone, err
}
