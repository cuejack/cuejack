package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// A Table is a table of Tables (tables.md) as this Cuejack keeps it: the
// host's own table (Role "host"), with its roster and invitations, or a
// player's copy of a table it joined (Role "player"), which holds only
// what the player needs to reconnect.
type Table struct {
	ID   string
	Role string
	Name string
	// HostKey is the host owner's X25519 public key, 64 hex characters;
	// HostName is the host's name at the table.
	HostKey  string
	HostName string
	// Address is the URL of the table's room at the relay on a player's
	// copy; "" on the host's own table.
	Address string
	// SelfName is this owner's name at the table.
	SelfName string
	// ExpiresAt is a temporary table's end; "" is a durable table.
	ExpiresAt string
	CreatedAt string
	// ContactAt is a player's last authenticated contact with the host; "" is
	// none since CreatedAt. SaveJoinedTable keeps it.
	ContactAt string
}

// A TablePlayer is one player in a host's roster: an owner key and the
// name it gave.
type TablePlayer struct {
	TableID  string
	Key      string
	Name     string
	JoinedAt string
}

// A TableInvitation is a host's invitation; only its secret's SHA-256 is
// kept (TokenHash).
type TableInvitation struct {
	ID        string
	TableID   string
	Reusable  bool
	Uses      int
	ExpiresAt string
	CreatedAt string
}

// Bounds of Tables.
const (
	MaxHostedTables     = 32
	MaxJoinedTables     = 64
	MaxTablePlayers     = 32
	MaxTableInvitations = 32
)

var (
	// ErrTableExpired: the temporary table's end has passed.
	ErrTableExpired = fmt.Errorf("the table expired: %w", ErrDenied)
	// ErrInvitationExpired: the invitation's end has passed.
	ErrInvitationExpired = fmt.Errorf("the invitation expired: %w", ErrDenied)
	// ErrNotAtTable: the key is not in the table's roster.
	ErrNotAtTable = fmt.Errorf("the key is not at the table: %w", ErrDenied)
	// ErrKicked: the host removed the key from the table; no invitation admits
	// it again.
	ErrKicked = fmt.Errorf("the key was removed from the table: %w", ErrDenied)
	// ErrTableFull: a bound of Tables is reached.
	ErrTableFull = fmt.Errorf("the table limit is reached: %w", ErrConflict)
)

var (
	tableID  = regexp.MustCompile(`^tbl_[0-9a-f]{32}$`)
	hexKey   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	tableCol = `id,role,name,host_key,host_name,address,self_name,expires_at,created_at`
	// readCol is tableCol and the player's last contact.
	readCol = tableCol + `,contact_at`
)

// TableIDValid reports whether id has the form of a table id.
func TableIDValid(id string) bool { return tableID.MatchString(id) }

func scanTable(row scanner) (Table, error) {
	var t Table
	err := row.Scan(&t.ID, &t.Role, &t.Name, &t.HostKey, &t.HostName, &t.Address, &t.SelfName, &t.ExpiresAt, &t.CreatedAt, &t.ContactAt)
	return t, notFound(err)
}

// expired reports whether a table or invitation end has passed at now.
func expired(at string, now time.Time) bool { return at != "" && at <= Stamp(now) }

func (t Table) valid() bool {
	return (t.Role == "host" || t.Role == "player") && DisplayNameValid(t.Name) && hexKey.MatchString(t.HostKey) &&
		DisplayNameValid(t.HostName) && DisplayNameValid(t.SelfName) && len(t.Address) <= 300
}

// CreateTable records a new table that this Cuejack hosts and returns
// it with its id.
func (s *Store) CreateTable(ctx context.Context, t Table) (Table, error) {
	t.Role, t.Address = "host", ""
	if t.HostName != t.SelfName || !t.valid() {
		return Table{}, ErrInvalid
	}
	id, err := identifier("tbl_")
	if err != nil {
		return Table{}, err
	}
	t.ID, t.CreatedAt = id, now()
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tables WHERE role='host'`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxHostedTables {
			return ErrTableFull
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO tables(`+tableCol+`) VALUES(?,?,?,?,?,?,?,?,?)`,
			t.ID, t.Role, t.Name, t.HostKey, t.HostName, t.Address, t.SelfName, t.ExpiresAt, t.CreatedAt)
		return err
	})
	return t, err
}

// SaveJoinedTable records a player's copy of a table it joined, or
// replaces the copy of a table it joined before from the same host key.
// A table this Cuejack hosts, or a copy pinned to another host key, is
// never replaced (ErrConflict).
func (s *Store) SaveJoinedTable(ctx context.Context, t Table) error {
	t.Role = "player"
	if !TableIDValid(t.ID) || !t.valid() || t.Address == "" {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := scanTable(tx.QueryRowContext(ctx, `SELECT `+readCol+` FROM tables WHERE id=?`, t.ID))
		switch {
		case err == nil && (old.Role != "player" || old.HostKey != t.HostKey):
			// Another host cannot take over a table by its id: the id is the
			// host's choice, the pinned key is not.
			return ErrConflict
		case err == nil:
			t.CreatedAt = old.CreatedAt
		case errors.Is(err, ErrNotFound):
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tables WHERE role='player'`).Scan(&n); err != nil {
				return err
			}
			if n >= MaxJoinedTables {
				return ErrTableFull
			}
			t.CreatedAt = now()
		default:
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO tables(`+tableCol+`) VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name,host_key=excluded.host_key,host_name=excluded.host_name,address=excluded.address,
  self_name=excluded.self_name,expires_at=excluded.expires_at`,
			t.ID, t.Role, t.Name, t.HostKey, t.HostName, t.Address, t.SelfName, t.ExpiresAt, t.CreatedAt)
		return err
	})
}

// Tables lists every table, hosted and joined, oldest first.
func (s *Store) Tables(ctx context.Context) ([]Table, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+readCol+` FROM tables ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Table
	for rows.Next() {
		t, err := scanTable(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Table reads one table.
func (s *Store) Table(ctx context.Context, id string) (Table, error) {
	return scanTable(s.db.QueryRowContext(ctx, `SELECT `+readCol+` FROM tables WHERE id=?`, id))
}

// TablePlayers lists a hosted table's roster in join order.
func (s *Store) TablePlayers(ctx context.Context, id string) ([]TablePlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT table_id,key,name,joined_at FROM table_players WHERE table_id=? ORDER BY joined_at,key`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TablePlayer
	for rows.Next() {
		var p TablePlayer
		if err := rows.Scan(&p.TableID, &p.Key, &p.Name, &p.JoinedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TableInvitations lists a hosted table's invitations, oldest first.
func (s *Store) TableInvitations(ctx context.Context, id string) ([]TableInvitation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,table_id,reusable,uses,expires_at,created_at FROM table_invitations WHERE table_id=? ORDER BY created_at,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TableInvitation
	for rows.Next() {
		var i TableInvitation
		if err := rows.Scan(&i.ID, &i.TableID, &i.Reusable, &i.Uses, &i.ExpiresAt, &i.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// hostedTable reads a hosted table in tx and refuses one whose end has
// passed at now.
func hostedTable(ctx context.Context, tx *sql.Tx, id string, now time.Time) (Table, error) {
	t, err := scanTable(tx.QueryRowContext(ctx, `SELECT `+readCol+` FROM tables WHERE id=? AND role='host'`, id))
	if err == nil && expired(t.ExpiresAt, now) {
		return Table{}, ErrTableExpired
	}
	return t, err
}

// CreateTableInvitation records an invitation to a hosted table whose
// secret hashes to secretHash, valid until expiresAt (at most the
// table's end).
func (s *Store) CreateTableInvitation(ctx context.Context, tableID, secretHash string, reusable bool, expiresAt, at time.Time) (TableInvitation, error) {
	if !hexKey.MatchString(secretHash) || !expiresAt.After(at) {
		return TableInvitation{}, ErrInvalid
	}
	id, err := identifier("tin_")
	if err != nil {
		return TableInvitation{}, err
	}
	inv := TableInvitation{ID: id, TableID: tableID, Reusable: reusable, ExpiresAt: Stamp(expiresAt), CreatedAt: Stamp(at)}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		t, err := hostedTable(ctx, tx, tableID, at)
		if err != nil {
			return err
		}
		if t.ExpiresAt != "" && inv.ExpiresAt > t.ExpiresAt {
			return ErrInvalid
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM table_invitations WHERE table_id=? AND expires_at>?`, tableID, Stamp(at)).Scan(&n); err != nil {
			return err
		}
		if n >= MaxTableInvitations {
			return ErrTableFull
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO table_invitations(id,table_id,secret_hash,reusable,uses,expires_at,created_at) VALUES(?,?,?,?,0,?,?)`,
			inv.ID, inv.TableID, secretHash, inv.Reusable, inv.ExpiresAt, inv.CreatedAt)
		return err
	})
	return inv, err
}

// invitation finds the invitation whose secret hashes to secretHash and
// its table, and checks both ends at now.
func invitation(ctx context.Context, tx *sql.Tx, secretHash string, now time.Time) (Table, TableInvitation, error) {
	var inv TableInvitation
	err := tx.QueryRowContext(ctx, `SELECT id,table_id,reusable,uses,expires_at,created_at FROM table_invitations WHERE secret_hash=?`, secretHash).
		Scan(&inv.ID, &inv.TableID, &inv.Reusable, &inv.Uses, &inv.ExpiresAt, &inv.CreatedAt)
	if err != nil {
		return Table{}, TableInvitation{}, notFound(err)
	}
	t, err := hostedTable(ctx, tx, inv.TableID, now)
	if err != nil {
		return Table{}, TableInvitation{}, err
	}
	if expired(inv.ExpiresAt, now) {
		return Table{}, TableInvitation{}, ErrInvitationExpired
	}
	return t, inv, nil
}

// A Clock is read inside an admission's transaction, after it holds the write
// lock, so a wait for the lock never lets a passed end through.
type Clock func() time.Time

// CheckTableInvitation reads the table that a valid invitation names,
// changing nothing: a preview before a join.
func (s *Store) CheckTableInvitation(ctx context.Context, secretHash string, clock Clock) (Table, error) {
	var t Table
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		t, _, err = invitation(ctx, tx, secretHash, clock())
		return err
	})
	return t, err
}

// AdmitTablePlayer is a join: in one transaction it checks the invitation
// whose secret hashes to secretHash and its table at now, refuses a kicked key
// (ErrKicked), uses a one-time invitation up (it is deleted), and puts the key
// in the roster (a key already there keeps its join time and takes the new
// name).
func (s *Store) AdmitTablePlayer(ctx context.Context, secretHash, key, name string, clock Clock) (Table, error) {
	if !hexKey.MatchString(key) || !DisplayNameValid(name) {
		return Table{}, ErrInvalid
	}
	var t Table
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var inv TableInvitation
		var err error
		now := clock()
		if t, inv, err = invitation(ctx, tx, secretHash, now); err != nil {
			return err
		}
		if t.HostKey == key {
			return ErrInvalid
		}
		var kicked int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM table_kicked WHERE table_id=? AND key=?`, t.ID, key).Scan(&kicked); err != nil {
			return err
		}
		if kicked > 0 {
			return ErrKicked
		}
		var n int
		var present bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(max(key=?),0) FROM table_players WHERE table_id=?`, key, t.ID).Scan(&n, &present); err != nil {
			return err
		}
		if !present && n >= MaxTablePlayers {
			return ErrTableFull
		}
		if inv.Reusable {
			_, err = tx.ExecContext(ctx, `UPDATE table_invitations SET uses=uses+1 WHERE id=?`, inv.ID)
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM table_invitations WHERE id=?`, inv.ID)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO table_players(table_id,key,name,joined_at) VALUES(?,?,?,?)
ON CONFLICT(table_id,key) DO UPDATE SET name=excluded.name`, t.ID, key, name, Stamp(now))
		return err
	})
	return t, err
}

// TableMember reads a hosted table for a key in its roster, checking the
// table's end at now: every request after admission.
func (s *Store) TableMember(ctx context.Context, tableID, key string, clock Clock) (Table, error) {
	var t Table
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		if t, err = hostedTable(ctx, tx, tableID, clock()); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM table_players WHERE table_id=? AND key=?`, tableID, key).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotAtTable
		}
		return nil
	})
	return t, err
}

// RemoveTablePlayer takes a key out of a hosted table's roster: a leave, or
// with kicked a kick, which also records the key so that no invitation admits
// it again. A key not in it is ErrNotAtTable.
func (s *Store) RemoveTablePlayer(ctx context.Context, tableID, key string, kicked bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if kicked {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO table_kicked(table_id,key,kicked_at) VALUES(?,?,?)`, tableID, key, now()); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM table_players WHERE table_id=? AND key=?`, tableID, key)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return cmpErr(err, ErrNotAtTable)
		}
		return nil
	})
}

func cmpErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

// DeleteTable deletes a table with every record of it (roster, invitations and
// kicked keys on the host; seats, messages and their notices on every side):
// the break-up. A table that is gone is ErrNotFound.
func (s *Store) DeleteTable(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := deleteTableMessages(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM tables WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return cmpErr(err, ErrNotFound)
		}
		return nil
	})
}

// DeleteIdleTable deletes a player's copy of a table with its records, as
// DeleteTable, only while its last contact is still contactAt, the value the
// caller read: a contact recorded since keeps the table. It reports whether it
// deleted.
func (s *Store) DeleteIdleTable(ctx context.Context, id, contactAt string) (bool, error) {
	deleted := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tables WHERE id=? AND role='player' AND contact_at=?`, id, contactAt).Scan(&n); err != nil || n == 0 {
			return err
		}
		if err := deleteTableMessages(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM tables WHERE id=?`, id)
		deleted = err == nil
		return err
	})
	return deleted, err
}

// TouchTable records a player's authenticated contact with the host of a
// joined table at now.
func (s *Store) TouchTable(ctx context.Context, id string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE tables SET contact_at=? WHERE id=? AND role='player'`, Stamp(now), id)
	return err
}

// DeleteExpiredTableInvitations deletes the invitations whose end has
// passed at now.
func (s *Store) DeleteExpiredTableInvitations(ctx context.Context, now time.Time) error {
	_, err := s.exec(ctx, `DELETE FROM table_invitations WHERE expires_at<=?`, Stamp(now))
	return err
}
