package task

import (
	"context"
	"database/sql"
)

// MaxPhoneConnections is how many connection records the ledger keeps of one
// device: the newest that arrived, as many as the phone itself keeps.
const MaxPhoneConnections = 200

// PhoneConnection is one connection record a phone sent (rc-connection-record.md).
// Its start, in microseconds since 1970, names it among its device's; Body is the
// record as the service encoded it.
type PhoneConnection struct {
	DeviceID, Device string
	Start            int64
	Body             []byte
}

// KeepPhoneConnections records list for the active device id, in its order. A
// record with a start it has already changes nothing. A device
// that is unknown, revoked or deleted is ErrNotFound.
func (s *Store) KeepPhoneConnections(ctx context.Context, id string, list []PhoneConnection) error {
	if !short(id) {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM devices WHERE id=? AND revoked_at IS NULL AND deleted_at IS NULL`, id).Scan(&one); err != nil {
			return notFound(err)
		}
		for _, c := range list {
			if _, err := tx.ExecContext(ctx, `INSERT INTO phone_connections(device_id,start,body) VALUES(?,?,?) ON CONFLICT DO NOTHING`, id, c.Start, string(c.Body)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM phone_connections WHERE device_id=?1 AND id NOT IN
(SELECT id FROM phone_connections WHERE device_id=?1 ORDER BY id DESC LIMIT ?2)`, id, MaxPhoneConnections)
		return err
	})
}

// PhoneConnections lists the records of device id, or of every device when id
// is "": those that arrived last first.
func (s *Store) PhoneConnections(ctx context.Context, id string) ([]PhoneConnection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.id,d.name,c.start,c.body FROM phone_connections c JOIN devices d ON d.id=c.device_id
WHERE ?1='' OR d.id=?1 ORDER BY c.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PhoneConnection
	for rows.Next() {
		var c PhoneConnection
		if err := rows.Scan(&c.DeviceID, &c.Device, &c.Start, &c.Body); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// dropPhoneConnections deletes the records of the devices that where (a
// condition on devices) names.
const dropPhoneConnections = `DELETE FROM phone_connections WHERE device_id IN (SELECT id FROM devices WHERE `
