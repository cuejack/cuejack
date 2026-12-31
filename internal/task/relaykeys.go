package task

import (
	"context"
	"database/sql"
	"encoding/hex"
	"time"
)

// A RelayKeyRequest is a paired device's relay key that waits for the owner's
// confirmation on the Mac.
type RelayKeyRequest struct {
	ID          string
	Key         string
	DeviceID    string
	Name        string
	CreatedAt   string
	ExpiresAt   string
	ConfirmedAt string
}

// RelayKey reports whether key is a relay key as stored: 64 lower-case
// hex characters of a 32-byte X25519 public key.
func RelayKey(key string) bool {
	b, err := hex.DecodeString(key)
	return err == nil && len(b) == 32 && hex.EncodeToString(b) == key
}

func scanRelayKeyRequest(row scanner) (RelayKeyRequest, error) {
	var r RelayKeyRequest
	err := row.Scan(&r.ID, &r.Key, &r.DeviceID, &r.Name, &r.CreatedAt, &r.ExpiresAt, &r.ConfirmedAt)
	return r, notFound(err)
}

const relayKeySelect = `SELECT r.id,r.relay_key,r.device_id,d.name,r.created_at,r.expires_at,COALESCE(r.confirmed_at,'')
FROM relay_key_requests r JOIN devices d ON d.id=r.device_id`

// notExpired reports whether t, an RFC 3339 time, is after at; an unreadable
// time is not.
func notExpired(t string, at time.Time) bool {
	v, err := time.Parse(time.RFC3339Nano, t)
	return err == nil && at.Before(v)
}

// deleteExpiredRelayKeys deletes the requests whose time ran out.
func deleteExpiredRelayKeys(ctx context.Context, tx *sql.Tx, at time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,expires_at FROM relay_key_requests`)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var id, expires string
		if err := rows.Scan(&id, &expires); err != nil {
			rows.Close()
			return err
		}
		if !notExpired(expires, at) {
			gone = append(gone, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM relay_key_requests WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

// keyTaken reports whether key belongs to a device or to a request other
// than the one named by id.
func keyTaken(ctx context.Context, tx *sql.Tx, key, id string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM devices WHERE relay_key=?)+(SELECT count(*) FROM relay_key_requests WHERE relay_key=? AND id<>?)`,
		key, key, id).Scan(&n)
	return n > 0, err
}

// EnrollmentOpen reports whether a pairing code is live: issued, unspent
// and not expired. Only then may an unregistered key open a pairing
// channel.
func (s *Store) EnrollmentOpen(ctx context.Context) (bool, error) {
	return s.anyLive(ctx, `SELECT expires_at FROM enrollments WHERE used_at IS NULL`)
}

// anyLive reports whether query, whose one column is an expiry, gives a row
// that is live now; NULL never expires.
func (s *Store) anyLive(ctx context.Context, query string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	at := time.Now()
	for rows.Next() {
		var expires sql.NullString
		if err := rows.Scan(&expires); err != nil {
			return false, err
		}
		if !expires.Valid || notExpired(expires.String, at) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// RegisterRelayKey records key as the relay key that device deviceID
// asks for, until expires, for the owner to confirm. It returns
// confirmed true and no request when key is already the device's. A
// repeat of a pending key returns its request unchanged; another key
// replaces the device's request. A revoked device is ErrDeviceRevoked;
// a key of another device or request is ErrConflict.
func (s *Store) RegisterRelayKey(ctx context.Context, deviceID, key string, expires time.Time) (RelayKeyRequest, bool, error) {
	if !short(deviceID) || !RelayKey(key) {
		return RelayKeyRequest{}, false, ErrInvalid
	}
	id, err := identifier("rk_")
	if err != nil {
		return RelayKeyRequest{}, false, err
	}
	var out RelayKeyRequest
	var confirmed bool
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		d, err := scanDevice(tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id=? AND deleted_at IS NULL`, deviceID))
		if err != nil {
			return err
		}
		if d.RevokedAt != "" {
			return ErrDeviceRevoked
		}
		if d.RelayKey == key {
			confirmed = true
			return nil
		}
		at := time.Now().UTC()
		if err := deleteExpiredRelayKeys(ctx, tx, at); err != nil {
			return err
		}
		cur, err := scanRelayKeyRequest(tx.QueryRowContext(ctx, relayKeySelect+` WHERE r.device_id=?`, deviceID))
		switch {
		case err == nil && cur.Key == key:
			out = cur
			return nil
		case err != nil && err != ErrNotFound:
			return err
		}
		if taken, err := keyTaken(ctx, tx, key, ""); err != nil || taken {
			return orConflict(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM relay_key_requests WHERE device_id=?`, deviceID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO relay_key_requests(id,relay_key,device_id,created_at,expires_at) VALUES(?,?,?,?,?)`,
			id, key, deviceID, Stamp(at), Stamp(expires)); err != nil {
			return err
		}
		out, err = scanRelayKeyRequest(tx.QueryRowContext(ctx, relayKeySelect+` WHERE r.id=?`, id))
		return err
	})
	return out, confirmed, err
}

func orConflict(err error) error {
	if err != nil {
		return err
	}
	return ErrConflict
}

// ConfirmRelayKey is the owner's confirmation of request id, which must
// still ask for key: the key becomes the device's relay key at once. An
// unknown or expired request is ErrNotFound; another key, or a key a
// device took, is ErrConflict; a revoked device is ErrDeviceRevoked.
func (s *Store) ConfirmRelayKey(ctx context.Context, id, key string) (RelayKeyRequest, error) {
	if !short(id) || !RelayKey(key) {
		return RelayKeyRequest{}, ErrInvalid
	}
	var out RelayKeyRequest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		at := time.Now().UTC()
		if err := deleteExpiredRelayKeys(ctx, tx, at); err != nil {
			return err
		}
		r, err := scanRelayKeyRequest(tx.QueryRowContext(ctx, relayKeySelect+` WHERE r.id=?`, id))
		if err != nil {
			return err
		}
		if r.Key != key {
			return ErrConflict
		}
		stamp := Stamp(at)
		d, err := scanDevice(tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id=? AND deleted_at IS NULL`, r.DeviceID))
		if err != nil {
			return err
		}
		if d.RevokedAt != "" {
			return ErrDeviceRevoked
		}
		if taken, err := keyTaken(ctx, tx, key, id); err != nil || taken {
			return orConflict(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM relay_key_requests WHERE id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET relay_key=? WHERE id=?`, key, r.DeviceID); err != nil {
			return err
		}
		r.ConfirmedAt = stamp
		out = r
		return nil
	})
	return out, err
}

// RelayKeyRequests lists the requests that wait for the owner, oldest
// first, at most 100: not confirmed, not expired, of a device not
// revoked.
func (s *Store) RelayKeyRequests(ctx context.Context) ([]RelayKeyRequest, error) {
	rows, err := s.db.QueryContext(ctx, relayKeySelect+` WHERE r.confirmed_at IS NULL AND d.revoked_at IS NULL ORDER BY r.created_at,r.id LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	at := time.Now()
	out := []RelayKeyRequest{}
	for rows.Next() {
		r, err := scanRelayKeyRequest(rows)
		if err != nil {
			return nil, err
		}
		if notExpired(r.ExpiresAt, at) {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}
