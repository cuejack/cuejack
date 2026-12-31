package task

import (
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
)

// A device's Live Activity (docs/modules/push-activity.md): the update
// token of the one activity that the device's app started, with the
// activity's identity and the time this Mac first heard of it. An
// update is a state, the newest wins: it has no row in pushes.

// ActivityID reports whether id names a Live Activity as the phone gives
// it: 1 to 64 letters, digits and hyphens (iOS gives a UUID).
func ActivityID(id string) bool {
	if len(id) < 1 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '-' {
			return false
		}
	}
	return true
}

// ActivityDevice is a device's Live Activity on this Mac. Activity is ""
// when the device has none. Token is "" for none, and for an activity
// that this Mac ended or whose token Apple ended: its identity and start
// stay, so the same activity cannot start its time again.
type ActivityDevice struct {
	ID   string
	Name string
	// Token is a secret by type: no format or encoding shows it.
	Token    redact.Secret
	Env      string
	Activity string
	// StartedAt is when this Mac first registered Activity.
	StartedAt string
	// Seq is the number of the device's last applied push write.
	Seq int64
}

const activityColumns = `d.id,d.name,d.activity_token,COALESCE(d.activity_env,''),COALESCE(d.activity_id,''),COALESCE(d.activity_at,''),d.push_seq FROM devices d`

func scanActivity(row scanner) (ActivityDevice, error) {
	var d ActivityDevice
	err := row.Scan(&d.ID, &d.Name, &d.Token, &d.Env, &d.Activity, &d.StartedAt, &d.Seq)
	return d, notFound(err)
}

// RegisterActivity is the device's write "this is the update token of my
// activity", with its number seq. The answer is the device's whole push record
// as it holds after the call. A device that is unknown, revoked or deleted is
// ErrNotFound; a value that is not valid is ErrInvalid.
func (s *Store) RegisterActivity(ctx context.Context, id, activity string, token redact.Secret, env string, seq int64) (PushDevice, error) {
	if !short(id) || !ActivityID(activity) || !PushToken(token.Reveal()) || (env != PushProduction && env != PushSandbox) || !PushSeq(seq) {
		return PushDevice{}, ErrInvalid
	}
	return s.pushWrite(ctx, id, `UPDATE devices SET activity_at=CASE WHEN activity_id IS ?1 THEN activity_at ELSE ?4 END,
activity_id=?1,activity_token=?2,activity_env=?3,push_seq=?6
WHERE id=?5 AND revoked_at IS NULL AND deleted_at IS NULL AND push_seq<?6`, activity, token.Reveal(), env, now(), id, seq)
}

// EndActivity is the device's write "my activity is over", with its number
// seq. It names the activity, so the end of an earlier activity that the phone
// reports late never ends the current one.
func (s *Store) EndActivity(ctx context.Context, id, activity string, seq int64) (PushDevice, error) {
	if !short(id) || !ActivityID(activity) || !PushSeq(seq) {
		return PushDevice{}, ErrInvalid
	}
	return s.pushWrite(ctx, id, `UPDATE devices SET
activity_token=CASE WHEN activity_id IS ?1 THEN NULL ELSE activity_token END,
activity_env=CASE WHEN activity_id IS ?1 THEN NULL ELSE activity_env END,
activity_at=CASE WHEN activity_id IS ?1 THEN NULL ELSE activity_at END,
activity_id=CASE WHEN activity_id IS ?1 THEN NULL ELSE activity_id END,
push_seq=?3
WHERE id=?2 AND revoked_at IS NULL AND deleted_at IS NULL AND push_seq<?3`, activity, id, seq)
}

// EndActivityToken removes token as the update token of the device with id:
// this Mac ended the activity, or Apple said the token ended. It reports
// whether a token was removed.
func (s *Store) EndActivityToken(ctx context.Context, id string, token redact.Secret) (bool, error) {
	if !short(id) || token.Empty() || len(token.Reveal()) > 400 {
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE devices SET activity_token=NULL,activity_env=NULL WHERE id=?1 AND activity_token=?2`, id, token.Reveal())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ActivityOf reads the Live Activity of the device with id. An unknown
// or deleted device is ErrNotFound.
func (s *Store) ActivityOf(ctx context.Context, id string) (ActivityDevice, error) {
	return scanActivity(s.db.QueryRowContext(ctx, `SELECT `+activityColumns+` WHERE d.id=? AND d.deleted_at IS NULL`, id))
}

// ActivityDevices lists the devices whose activity takes updates at at:
// with an update token, not revoked, not deleted, and used within idle.
// At most 64, the most recently used: the cut keeps the newest.
func (s *Store) ActivityDevices(ctx context.Context, at time.Time, idle time.Duration) ([]ActivityDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+activityColumns+`
WHERE d.activity_token IS NOT NULL AND d.revoked_at IS NULL AND d.deleted_at IS NULL AND d.used_at>=? ORDER BY d.used_at DESC,d.rowid DESC LIMIT 64`, Stamp(at.Add(-idle)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActivityDevice
	for rows.Next() {
		d, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
