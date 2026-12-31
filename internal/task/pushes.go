package task

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
)

// Push notifications to paired devices (docs/modules/push.md). A device
// keeps at most one push token with its APNs environment; `pushes` keeps
// one row per device and item, so an item is queued once whatever reads
// it again. The rows are a record of hints: nothing reads them to decide
// a task, an approval or an input.

// APNs environments of a push token.
const (
	PushProduction = "production"
	PushSandbox    = "sandbox"
)

// Push states. Queued: waits for its send or its next try. Sent: Apple
// took it. Failed: Apple refused it for good. Expired: no send succeeded
// within its lifetime. Settled: its item stopped waiting before a send.
// Dropped: over the device's hourly budget when its send was due; never
// sent.
const (
	PushQueued  = "queued"
	PushSent    = "sent"
	PushFailed  = "failed"
	PushExpired = "expired"
	PushSettled = "settled"
	PushDropped = "dropped"
)

// PushToken reports whether token is a push token as Cuejack keeps it:
// 64 to 400 lower-case hex characters, an even count.
func PushToken(token string) bool {
	if len(token) < 64 || len(token) > 400 || len(token)%2 != 0 {
		return false
	}
	for _, c := range token {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// PushDevice is a device's push registration; Token is "" without one.
type PushDevice struct {
	ID   string
	Name string
	// Token is a secret by type: no format or encoding shows it.
	Token redact.Secret
	Env   string
	// At is when this token was first registered.
	At string
	// SentAt is when Apple last took a push for the device; "" for never.
	SentAt string
	// Seq is the number of the device's last applied push write; 0 before any.
	Seq int64
	// Activity is the device's Live Activity as the same read of the row gave
	// it.
	Activity ActivityDevice
}

const pushDeviceColumns = `d.id,d.name,d.push_token,COALESCE(d.push_env,''),COALESCE(d.push_at,''),d.push_seq,
COALESCE((SELECT max(p.updated_at) FROM pushes p WHERE p.device_id=d.id AND p.state='sent'),''),
d.activity_token,COALESCE(d.activity_env,''),COALESCE(d.activity_id,''),COALESCE(d.activity_at,'') FROM devices d`

func scanPushDevice(row scanner) (PushDevice, error) {
	var d PushDevice
	a := &d.Activity
	err := row.Scan(&d.ID, &d.Name, &d.Token, &d.Env, &d.At, &d.Seq, &d.SentAt, &a.Token, &a.Env, &a.Activity, &a.StartedAt)
	a.ID, a.Name, a.Seq = d.ID, d.Name, d.Seq
	return d, notFound(err)
}

// MaxPushSeq is the greatest number of a push write: 2^53, the greatest
// whole number that every JSON reader keeps exact.
const MaxPushSeq = 1 << 53

// PushSeq reports whether seq is a push write's number.
func PushSeq(seq int64) bool { return seq >= 0 && seq <= MaxPushSeq }

// RegisterPush is the device's write "this token and environment", with its
// number seq. The answer is the registration that holds after the call: the
// write was applied, or is the recorded one of an exact repeat, exactly when
// its Seq is seq. A device that is unknown, revoked or deleted is ErrNotFound;
// a token, env or seq that is not valid is ErrInvalid.
func (s *Store) RegisterPush(ctx context.Context, id string, token redact.Secret, env string, seq int64) (PushDevice, error) {
	if !short(id) || !PushToken(token.Reveal()) || (env != PushProduction && env != PushSandbox) || !PushSeq(seq) {
		return PushDevice{}, ErrInvalid
	}
	return s.pushWrite(ctx, id, `UPDATE devices SET push_at=CASE WHEN push_token IS ?1 AND push_env IS ?2 THEN push_at ELSE ?3 END,
push_token=?1,push_env=?2,push_seq=?5
WHERE id=?4 AND revoked_at IS NULL AND deleted_at IS NULL AND push_seq<?5`, token.Reveal(), env, now(), id, seq)
}

// UnregisterPush is the device's write "no token", with its number seq, under
// RegisterPush's rule.
func (s *Store) UnregisterPush(ctx context.Context, id string, seq int64) (PushDevice, error) {
	if !short(id) || !PushSeq(seq) {
		return PushDevice{}, ErrInvalid
	}
	return s.pushWrite(ctx, id, `UPDATE devices SET push_token=NULL,push_env=NULL,push_at=NULL,push_seq=?2
WHERE id=?1 AND revoked_at IS NULL AND deleted_at IS NULL AND push_seq<?2`, id, seq)
}

// pushWrite runs one conditional write of a device's registration and
// reads what holds after it, in one transaction.
func (s *Store) pushWrite(ctx context.Context, id, update string, args ...any) (PushDevice, error) {
	var out PushDevice
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, update, args...); err != nil {
			return err
		}
		var err error
		out, err = scanPushDevice(tx.QueryRowContext(ctx, `SELECT `+pushDeviceColumns+` WHERE d.id=? AND d.revoked_at IS NULL AND d.deleted_at IS NULL`, id))
		return err
	})
	return out, err
}

// EndPushToken deletes token as the push registration of the device with id,
// because Apple said it ended. It reports whether a registration was deleted.
func (s *Store) EndPushToken(ctx context.Context, id string, token redact.Secret) (bool, error) {
	if !short(id) || token.Empty() || len(token.Reveal()) > 400 {
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE devices SET push_token=NULL,push_env=NULL,push_at=NULL
WHERE id=?1 AND push_token=?2`, id, token.Reveal())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// PushOf reads the push registration of the device with id; a device
// without one has an empty Token. An unknown or deleted device is
// ErrNotFound.
func (s *Store) PushOf(ctx context.Context, id string) (PushDevice, error) {
	return scanPushDevice(s.db.QueryRowContext(ctx, `SELECT `+pushDeviceColumns+` WHERE d.id=? AND d.deleted_at IS NULL`, id))
}

// PushDevices lists the devices that take pushes at at: with a token, not
// revoked, not deleted, and used within idle (a device whose last use
// cannot be read is left out). At most 64, the most recently used: the
// cut keeps the newest.
func (s *Store) PushDevices(ctx context.Context, at time.Time, idle time.Duration) ([]PushDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+pushDeviceColumns+`
WHERE d.push_token IS NOT NULL AND d.revoked_at IS NULL AND d.deleted_at IS NULL AND d.used_at>=? ORDER BY d.used_at DESC,d.rowid DESC LIMIT 64`, Stamp(at.Add(-idle)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushDevice
	for rows.Next() {
		d, err := scanPushDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Push is one row of pushes: the record of one item for one device.
type Push struct {
	DeviceID string
	// Item is the item's own identity ("approval:<id>"); with DeviceID it
	// is the row's key.
	Item     string
	Kind     string
	State    string
	Attempts int
	// APNsID, Status and Reason are Apple's last answer: its apns-id, the
	// HTTP status and the reason word; Status 0 is no answer.
	APNsID    string
	Status    int
	Reason    string
	CreatedAt string
	UpdatedAt string
	// NextAt is when a queued row is tried next.
	NextAt string
	// Since is when the row's item began to wait: the order of the rows that
	// are due. The worker gives it; no id stands in for it.
	Since string
}

const pushColumns = `device_id,item,kind,state,attempts,apns_id,status,reason,created_at,updated_at,next_at,since FROM pushes`

func scanPush(row scanner) (Push, error) {
	var p Push
	err := row.Scan(&p.DeviceID, &p.Item, &p.Kind, &p.State, &p.Attempts, &p.APNsID, &p.Status, &p.Reason, &p.CreatedAt, &p.UpdatedAt, &p.NextAt, &p.Since)
	return p, notFound(err)
}

// QueuePush records item of kind for the device at at, once: a row that
// exists is returned as it is with created false. A row settled without a
// send (its item stopped waiting before a try took it) is queued again,
// as a new row is, with created true: its item waits again. A new row is
// queued at at, with since as the time its item began to wait. The device
// must have a push token (else ErrNotFound).
func (s *Store) QueuePush(ctx context.Context, deviceID, item, kind string, since, at time.Time) (_ Push, created bool, _ error) {
	if !short(deviceID) || !short(item) || kind == "" || len(kind) > 32 {
		return Push{}, false, ErrInvalid
	}
	var out Push
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		created = false
		old, err := scanPush(tx.QueryRowContext(ctx, `SELECT `+pushColumns+` WHERE device_id=? AND item=?`, deviceID, item))
		if err == nil && old.State != PushSettled {
			out = old
			return nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		settled := err == nil
		var has int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE id=? AND push_token IS NOT NULL AND revoked_at IS NULL AND deleted_at IS NULL)`, deviceID).Scan(&has); err != nil {
			return err
		}
		if has == 0 {
			return ErrNotFound
		}
		stamp := Stamp(at)
		if settled {
			if _, err := tx.ExecContext(ctx, `UPDATE pushes SET kind=?,state='queued',attempts=0,apns_id='',status=0,reason='',created_at=?,updated_at=?,next_at=?,since=?
WHERE device_id=? AND item=? AND state=?`, kind, stamp, stamp, stamp, Stamp(since), deviceID, item, PushSettled); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO pushes(device_id,item,kind,state,created_at,updated_at,next_at,since) VALUES(?,?,?,'queued',?,?,?,?)`,
			deviceID, item, kind, stamp, stamp, stamp, Stamp(since)); err != nil {
			return err
		}
		created = true
		out, err = scanPush(tx.QueryRowContext(ctx, `SELECT `+pushColumns+` WHERE device_id=? AND item=?`, deviceID, item))
		return err
	})
	return out, created, err
}

// DuePush reads one queued row of a device and item as it is now, with the
// device's registration as it is now, in one read. ErrNotFound when the row is
// no longer queued or the device no longer takes pushes at at.
func (s *Store) DuePush(ctx context.Context, deviceID, item string, at time.Time, idle time.Duration) (Push, PushDevice, error) {
	var p Push
	var d PushDevice
	err := s.db.QueryRowContext(ctx, `SELECT p.device_id,p.item,p.kind,p.state,p.attempts,p.apns_id,p.status,p.reason,p.created_at,p.updated_at,p.next_at,p.since,
d.id,d.name,d.push_token,d.push_env,d.push_at FROM pushes p JOIN devices d ON d.id=p.device_id
WHERE p.device_id=? AND p.item=? AND p.state='queued' AND d.push_token IS NOT NULL AND d.revoked_at IS NULL AND d.deleted_at IS NULL AND d.used_at>=?`,
		deviceID, item, Stamp(at.Add(-idle))).Scan(&p.DeviceID, &p.Item, &p.Kind, &p.State, &p.Attempts, &p.APNsID, &p.Status, &p.Reason, &p.CreatedAt, &p.UpdatedAt, &p.NextAt, &p.Since,
		&d.ID, &d.Name, &d.Token, &d.Env, &d.At)
	return p, d, notFound(err)
}

// DuePushes lists the queued rows whose next try is due at at, in the
// order of their items' wait (Since), the longest wait first, at most
// limit (1 to 64). Rows of one wait time go by item, then device, so
// one device's rows do not all go before another's.
func (s *Store) DuePushes(ctx context.Context, at time.Time, limit int) ([]Push, error) {
	if limit < 1 || limit > 64 {
		return nil, ErrInvalid
	}
	return s.pushes(ctx, `SELECT `+pushColumns+` WHERE state='queued' AND next_at<=? ORDER BY since,item,device_id LIMIT ?`, Stamp(at), limit)
}

// NextPush is the earliest next try of a queued row; ok is false when
// none is queued or its time cannot be read.
func (s *Store) NextPush(ctx context.Context) (_ time.Time, ok bool, _ error) {
	var next sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT min(next_at) FROM pushes WHERE state='queued'`).Scan(&next); err != nil || !next.Valid {
		return time.Time{}, false, err
	}
	at, err := time.Parse(time.RFC3339Nano, next.String)
	return at, err == nil, nil
}

// Pushes lists the rows of the device with id, newest first, at most 100.
func (s *Store) Pushes(ctx context.Context, deviceID string) ([]Push, error) {
	return s.pushes(ctx, `SELECT `+pushColumns+` WHERE device_id=? ORDER BY created_at DESC,item LIMIT 100`, deviceID)
}

func (s *Store) pushes(ctx context.Context, query string, args ...any) ([]Push, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Push
	for rows.Next() {
		p, err := scanPush(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DroppedPushes counts the device's rows dropped at or after since.
func (s *Store) DroppedPushes(ctx context.Context, deviceID string, since time.Time) (int, error) {
	return s.countPushes(ctx, deviceID, PushDropped, "", since)
}

// SentPushes counts the device's rows that Apple took at or after since,
// without the rows of kind except ("" for none): the hourly budget.
func (s *Store) SentPushes(ctx context.Context, deviceID, except string, since time.Time) (int, error) {
	return s.countPushes(ctx, deviceID, PushSent, except, since)
}

// countPushes counts rows by the time they reached state.
func (s *Store) countPushes(ctx context.Context, deviceID, state, except string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pushes WHERE device_id=? AND state=? AND kind<>? AND updated_at>=?`, deviceID, state, except, Stamp(since)).Scan(&n)
	return n, err
}

// MovePush records the result of one try of a queued row: p's State, Attempts,
// APNsID, Status, Reason and NextAt replace the row's. It reports whether it
// moved.
func (s *Store) MovePush(ctx context.Context, p Push, at time.Time) (bool, error) {
	switch p.State {
	case PushQueued, PushSent, PushFailed, PushExpired, PushSettled, PushDropped:
	default:
		return false, ErrInvalid
	}
	if len(p.Reason) > 64 || len(p.APNsID) > 36 || p.Attempts < 0 {
		return false, ErrInvalid
	}
	if p.NextAt == "" {
		p.NextAt = Stamp(at)
	}
	res, err := s.exec(ctx, `UPDATE pushes SET state=?,attempts=?,apns_id=?,status=?,reason=?,updated_at=?,next_at=?
WHERE device_id=? AND item=? AND state='queued'`, p.State, p.Attempts, p.APNsID, p.Status, p.Reason, Stamp(at), p.NextAt, p.DeviceID, p.Item)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// PurgePushes deletes the rows created before cutoff and returns their
// count. A queued row that old has long passed its lifetime.
func (s *Store) PurgePushes(ctx context.Context, cutoff time.Time) (int, error) {
	res, err := s.exec(ctx, `DELETE FROM pushes WHERE created_at<?`, Stamp(cutoff))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// MaxReplyInputs bounds one read of ReplyInputs.
const MaxReplyInputs = 256

// ReplyInputs lists the owner inputs that a reply push can still answer, at
// most MaxReplyInputs, the newest; cut says that older ones were left out.
// They are returned oldest first.
func (s *Store) ReplyInputs(ctx context.Context, since time.Time, itemPrefix string) (_ []OwnerInput, cut bool, _ error) {
	if !short(itemPrefix) {
		return nil, false, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+inputColumns+`
WHERE i.state='delivered' AND i.created_at>=?1 AND d.push_token IS NOT NULL AND d.revoked_at IS NULL AND d.deleted_at IS NULL AND i.created_at>d.push_at
AND NOT EXISTS(SELECT 1 FROM pushes p WHERE p.device_id=i.device_id AND p.item=?2||i.id AND p.state<>'queued')
ORDER BY i.created_at DESC,i.id DESC LIMIT ?3`, Stamp(since), itemPrefix, MaxReplyInputs+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []OwnerInput
	for rows.Next() {
		in, err := scanInput(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, in)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > MaxReplyInputs {
		out, cut = out[:MaxReplyInputs], true
	}
	slices.Reverse(out)
	return out, cut, nil
}
