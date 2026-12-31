package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Scopes are what a machine grant allows (federation.md): delegation in
// Projects, canonical roots on the granting machine, and with View the
// read of its status. Later tasks use them; pairing only records them.
type Scopes struct {
	Projects []string `json:"projects"`
	View     bool     `json:"view"`
}

func (s Scopes) encode() string {
	if s.Projects == nil {
		s.Projects = []string{}
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func decodeScopes(text string) Scopes {
	var s Scopes
	_ = json.Unmarshal([]byte(text), &s)
	if s.Projects == nil {
		s.Projects = []string{}
	}
	return s
}

// MachineName is a machine's name: what the owner calls a paired machine,
// or what the granting machine calls the machine it invites.
var MachineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// An Invitation is B's one-time pairing code: only the secret's hash is kept.
type Invitation struct {
	ID        string
	Name      string
	Scopes    Scopes
	CreatedAt string
	ExpiresAt string
}

// The reasons a pairing with the correct secret is refused. The secret
// proves the owner's code, so the caller learns why.
const (
	PairExpired  = "expired"
	PairRevoked  = "revoked"
	PairConflict = "conflict"
)

// ErrQuarantine: the ledger was restored and its links are in quarantine
// until the owner releases them.
var ErrQuarantine = fmt.Errorf("the ledger was restored; federation is in quarantine: %w", ErrConflict)

// invitationKeep is how long an unused invitation is kept after its
// expiry, so a late repeat still gets its reason.
const invitationKeep = 24 * time.Hour

// CreateInvitation records an invitation for a machine named name, valid
// until expires. Unused invitations that expired more than a day before
// at are deleted in the same transaction; used ones stay with their grant.
func (s *Store) CreateInvitation(ctx context.Context, name, secretHash string, scopes Scopes, at, expires time.Time) (Invitation, error) {
	if !MachineName.MatchString(name) || len(secretHash) != 64 || (len(scopes.Projects) == 0 && !scopes.View) || len(scopes.Projects) > 16 {
		return Invitation{}, ErrInvalid
	}
	id, err := identifier("inv_")
	if err != nil {
		return Invitation{}, err
	}
	out := Invitation{ID: id, Name: name, Scopes: scopes, CreatedAt: Stamp(at), ExpiresAt: Stamp(expires)}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,expires_at FROM invitations WHERE used_at IS NULL AND back_of IS NULL`)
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
			if t, err := time.Parse(time.RFC3339Nano, expires); err == nil && at.Sub(t) > invitationKeep {
				gone = append(gone, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range gone {
			if _, err := tx.ExecContext(ctx, `DELETE FROM invitations WHERE id=? AND used_at IS NULL`, id); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO invitations(id,secret_hash,name,scopes,created_at,expires_at) VALUES(?,?,?,?,?,?)`,
			id, secretHash, name, scopes.encode(), out.CreatedAt, out.ExpiresAt)
		return err
	})
	return out, err
}

// A PairRequest is one pairing call as B sees it: the secret's hash, A's
// pairing id and machine id, and the fingerprint of the key A presented
// on the connection.
type PairRequest struct {
	SecretHash  string
	PairingID   string
	MachineID   string
	Fingerprint string
}

// Pair spends an invitation in one transaction. An unknown secret is
// ErrNotFound; a correct one that cannot pair gives its reason (PairExpired,
// PairRevoked, PairConflict) and changes nothing. In quarantine it is
// ErrQuarantine. Expiry is judged at at, B's clock.
func (s *Store) Pair(ctx context.Context, p PairRequest, at time.Time) (_ Grant, reason string, _ error) {
	if len(p.SecretHash) != 64 || len(p.Fingerprint) != 64 || !short(p.PairingID) || len(p.PairingID) > 64 || len(p.MachineID) != 36 {
		return Grant{}, "", ErrInvalid
	}
	id, err := identifier("grant_")
	if err != nil {
		return Grant{}, "", err
	}
	var out Grant
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		reason = ""
		var inv struct {
			id, name, scopes, expires, backState              string
			used, pairing, fingerprint, machine, grant, bound sql.NullString
		}
		err := tx.QueryRowContext(ctx, `SELECT i.id,i.name,i.scopes,i.expires_at,i.used_at,i.pairing_id,i.fingerprint,i.machine_id,i.grant_id,
i.bound_machine_id,COALESCE(m.state,'') FROM invitations i LEFT JOIN machines m ON m.pairing_id=i.back_of WHERE i.secret_hash=?`, p.SecretHash).
			Scan(&inv.id, &inv.name, &inv.scopes, &inv.expires, &inv.used, &inv.pairing, &inv.fingerprint, &inv.machine, &inv.grant,
				&inv.bound, &inv.backState)
		if err != nil {
			return notFound(err)
		}
		restored, err := restoredIn(ctx, tx)
		if err != nil {
			return err
		}
		if restored {
			return ErrQuarantine
		}
		if inv.used.Valid {
			if inv.pairing.String != p.PairingID || inv.fingerprint.String != p.Fingerprint || inv.machine.String != p.MachineID {
				reason = PairConflict
				return nil
			}
			g, err := scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=?`, inv.grant.String))
			if err != nil {
				return err
			}
			if g.RevokedAt != "" {
				reason = PairRevoked
				return told(ctx, tx, g.ID)
			}
			out = g
			return nil
		}
		switch {
		case inv.bound.Valid && inv.bound.String != p.MachineID:
			reason = PairConflict
			return nil
		case inv.bound.Valid && inv.backState != "active":
			reason = PairRevoked
			return nil
		case !inv.bound.Valid:
			if t, err := time.Parse(time.RFC3339Nano, inv.expires); err != nil || !at.Before(t) {
				reason = PairExpired
				return nil
			}
		}
		var taken int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM grants WHERE token_hash=?`, p.Fingerprint).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			reason = PairConflict
			return nil
		}
		when := Stamp(at)
		if _, err := tx.ExecContext(ctx, `INSERT INTO grants(id,name,token_hash,created_at,kind,machine_id,pairing_id,scopes) VALUES(?,?,?,?,'machine',?,?,?)`,
			id, inv.name, p.Fingerprint, when, p.MachineID, p.PairingID, inv.scopes); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invitations SET used_at=?,pairing_id=?,fingerprint=?,machine_id=?,grant_id=? WHERE id=?`,
			when, p.PairingID, p.Fingerprint, p.MachineID, id, inv.id); err != nil {
			return err
		}
		out, err = scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=?`, id))
		return err
	})
	if err != nil || reason != "" {
		return Grant{}, reason, err
	}
	return out, "", nil
}

func restoredIn(ctx context.Context, q querier) (bool, error) {
	var restored sql.NullString
	err := q.QueryRowContext(ctx, `SELECT restored_at FROM federation WHERE id=1`).Scan(&restored)
	return restored.Valid, err
}

// MachineGrants lists the machine grants this machine gave, oldest first.
func (s *Store) MachineGrants(ctx context.Context) ([]Grant, error) {
	return s.grants(ctx, "machine")
}

// GrantByKey returns the active machine grant whose key has fingerprint.
// An unknown key is ErrNotFound, a revoked one ErrGrantRevoked. It records
// the use as GrantByToken does.
func (s *Store) GrantByKey(ctx context.Context, fingerprint string) (Grant, error) {
	return s.grantByCredential(ctx, "machine", fingerprint)
}

// MachineTold records that a call with the revoked key of fingerprint is refused
// now: the other machine learns that the pairing ended (FederationHosted).
func (s *Store) MachineTold(ctx context.Context, fingerprint string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		ids, err := column(ctx, tx, `SELECT id FROM grants WHERE kind='machine' AND token_hash=?`, fingerprint)
		for _, id := range ids {
			err = errors.Join(err, told(ctx, tx, id))
		}
		return err
	})
}

// told records that the machine of revoked grant id knows now, at most once a
// minute.
func told(ctx context.Context, tx *sql.Tx, id string) error {
	at := time.Now()
	_, err := tx.ExecContext(ctx, `UPDATE grants SET told_at=? WHERE id=? AND revoked_at IS NOT NULL AND (told_at IS NULL OR told_at<?)`,
		Stamp(at), id, Stamp(at.Add(-time.Minute)))
	return err
}

// A Machine is A's pairing with another machine: what A knows of B and of its
// own credential, never the credential itself.
type Machine struct {
	PairingID string
	Name      string
	// MachineID, Address and Pin come from B's code; Fingerprint is A's
	// own key for this pairing.
	MachineID     string
	Address       string
	Pin           string
	Fingerprint   string
	State         string
	Reason        string
	GrantID       string
	Scopes        Scopes
	AcceptedEpoch string
	LastError     string
	CreatedAt     string
	UpdatedAt     string
	// Direction is out for a pairing machine add made, back for one a pairback
	// made. BackAddress ("" for the default) and BackScopes are what an out
	// pairing's back invitation offers.
	Direction   string
	BackAddress string
	BackScopes  Scopes
	// Typed is the direct addresses that this machine's owner typed for the
	// other machine, in the owner's order.
	Typed []TypedAddress
}

// A TypedAddress is one typed entry as stored: the address's text and, when
// set, the text of the IP to dial. The store keeps texts; their form is the
// service's check.
type TypedAddress struct {
	URL  string `json:"url"`
	Dial string `json:"dial,omitempty"`
}

// MaxTyped is the most direct addresses the owner types for one pairing.
const MaxTyped = 8

// Pairing directions.
const (
	DirectionOut  = "out"
	DirectionBack = "back"
)

const machineColumns = `pairing_id,name,machine_id,address,pin,fingerprint,state,reason,grant_id,scopes,accepted_epoch,last_error,created_at,updated_at,
direction,back_address,back_scopes,typed_addresses`

func scanMachine(row scanner) (Machine, error) {
	var m Machine
	var scopes, backScopes, typed string
	err := row.Scan(&m.PairingID, &m.Name, &m.MachineID, &m.Address, &m.Pin, &m.Fingerprint, &m.State, &m.Reason,
		&m.GrantID, &scopes, &m.AcceptedEpoch, &m.LastError, &m.CreatedAt, &m.UpdatedAt, &m.Direction, &m.BackAddress, &backScopes, &typed)
	m.Scopes, m.BackScopes = decodeScopes(scopes), decodeScopes(backScopes)
	if err == nil {
		err = json.Unmarshal([]byte(typed), &m.Typed)
	}
	if m.Typed == nil {
		m.Typed = []TypedAddress{}
	}
	return m, notFound(err)
}

// ErrTypedFull: the pairing has MaxTyped typed addresses.
var ErrTypedFull = fmt.Errorf("the machine has %d typed addresses: %w", MaxTyped, ErrConflict)

// TypeAddress changes the typed addresses of a pairing in one transaction. The
// store compares URLs as text with the stored entries: add is the caller's
// normalized form (federation.ParseTyped); a remove is that form or the exact
// text of a stored entry, so an entry that no parser accepts any more can
// still leave. An add past MaxTyped is ErrTypedFull.
func (s *Store) TypeAddress(ctx context.Context, pairingID string, add TypedAddress, remove ...string) (Machine, error) {
	if len(add.URL) > 200 || len(add.Dial) > 45 || (add.URL == "" && add.Dial != "") || len(remove) > 2 ||
		slices.ContainsFunc(remove, func(r string) bool { return len(r) > 200 }) {
		return Machine{}, ErrInvalid
	}
	var out Machine
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		m, err := scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		if err != nil {
			return err
		}
		typed := slices.DeleteFunc(slices.Clone(m.Typed), func(a TypedAddress) bool { return slices.Contains(remove, a.URL) })
		if add.URL != "" {
			if i := slices.IndexFunc(typed, func(a TypedAddress) bool { return a.URL == add.URL }); i >= 0 {
				typed[i].Dial = add.Dial
			} else {
				typed = append(typed, add)
			}
		}
		if slices.Equal(typed, m.Typed) {
			out = m
			return nil
		}
		if len(typed) > MaxTyped {
			return ErrTypedFull
		}
		body, err := json.Marshal(typed)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE machines SET typed_addresses=?,updated_at=? WHERE pairing_id=?`, string(body), now(), pairingID); err != nil {
			return err
		}
		out, err = scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		return err
	})
	return out, err
}

// ErrMachineName: another pairing that was not removed has the name.
var ErrMachineName = fmt.Errorf("another machine has this name: %w", ErrConflict)

// A PairedError refuses a second pairing with a machine: Name is this
// machine's pairing with it that is in progress or active. It is ErrConflict.
type PairedError struct{ Name string }

func (e *PairedError) Error() string {
	return "this machine already pairs with that machine, as " + e.Name
}
func (e *PairedError) Unwrap() error { return ErrConflict }

// AddMachine commits a pairing in state pairing, before A sends anything
// (the credential is already in its private file). codeHash identifies
// the invitation code: with a pairing of that code, in any state, the add is
// a repeat, which gives that pairing (found) before any check refuses it and
// commits nothing.
func (s *Store) AddMachine(ctx context.Context, m Machine, codeHash string) (_ Machine, found bool, _ error) {
	if !m.valid() || len(codeHash) != 64 {
		return Machine{}, false, ErrInvalid
	}
	m.Direction = DirectionOut
	var out Machine
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = machineByCode(ctx, tx, codeHash)
		if found = err == nil; found || !errors.Is(err, ErrNotFound) {
			return err
		}
		out, err = insertMachine(ctx, tx, m, codeHash)
		return err
	})
	return out, found, err
}

func (m Machine) valid() bool {
	return MachineName.MatchString(m.Name) && short(m.PairingID) && len(m.MachineID) == 36 && len(m.Pin) == 64 &&
		len(m.Fingerprint) == 64 && short(m.Address) && len(m.Address) <= 300 && len(m.BackAddress) <= 300 &&
		len(m.BackScopes.Projects) <= 16
}

// insertMachine commits m in state pairing. One machine has at most one
// pairing in progress or active: with another, m is a PairedError. Another
// pairing that was not removed with its name is ErrMachineName.
func insertMachine(ctx context.Context, tx *sql.Tx, m Machine, codeHash string) (Machine, error) {
	var held string
	switch err := tx.QueryRowContext(ctx, `SELECT name FROM machines WHERE machine_id=? AND state IN ('pairing','active') LIMIT 1`, m.MachineID).Scan(&held); {
	case err == nil:
		return Machine{}, &PairedError{Name: held}
	case !errors.Is(err, sql.ErrNoRows):
		return Machine{}, err
	}
	var taken int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM machines WHERE name=? AND state<>'removed'`, m.Name).Scan(&taken); err != nil {
		return Machine{}, err
	}
	if taken > 0 {
		return Machine{}, ErrMachineName
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO machines(pairing_id,name,machine_id,address,pin,fingerprint,code_hash,state,scopes,created_at,updated_at,
direction,back_address,back_scopes) VALUES(?,?,?,?,?,?,?,'pairing',?,?,?,?,?,?)`, m.PairingID, m.Name, m.MachineID, m.Address, m.Pin, m.Fingerprint,
		codeHash, m.Scopes.encode(), at, at, m.Direction, m.BackAddress, m.BackScopes.encode()); err != nil {
		return Machine{}, err
	}
	return scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, m.PairingID))
}

// MachineByCode returns the pairing made from the code with codeHash.
func (s *Store) MachineByCode(ctx context.Context, codeHash string) (Machine, error) {
	return machineByCode(ctx, s.db, codeHash)
}

func machineByCode(ctx context.Context, q querier, codeHash string) (Machine, error) {
	return scanMachine(q.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE code_hash=?`, codeHash))
}

// MachineByRef returns a pairing by its pairing id, or by the name of a
// pairing that was not removed.
func (s *Store) MachineByRef(ctx context.Context, ref string) (Machine, error) {
	return scanMachine(s.db.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=? OR (name=? AND state<>'removed')
ORDER BY pairing_id=? DESC LIMIT 1`, ref, ref, ref))
}

// Machines lists A's pairings, oldest first.
func (s *Store) Machines(ctx context.Context) ([]Machine, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+machineColumns+` FROM machines ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Machine{}
	for rows.Next() {
		m, err := scanMachine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ErrNotPairing: the pairing left the pairing state.
var ErrNotPairing = fmt.Errorf("the machine is not pairing: %w", ErrConflict)

// MachinePaired commits B's answer: the pairing becomes active with its
// grant, B's epoch (the accepted one) and scopes. Only a pairing in state
// pairing moves; an active one with the same grant is returned as it is.
func (s *Store) MachinePaired(ctx context.Context, pairingID, grantID, epoch string, scopes Scopes) (Machine, error) {
	if !short(grantID) || len(epoch) != 36 {
		return Machine{}, ErrInvalid
	}
	var out Machine
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		m, err := scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		if err != nil {
			return err
		}
		switch {
		case m.State == "active" && m.GrantID == grantID:
			out = m
			return nil
		case m.State != "pairing":
			return ErrNotPairing
		}
		if _, err := tx.ExecContext(ctx, `UPDATE machines SET state='active',grant_id=?,accepted_epoch=?,scopes=?,last_error='',updated_at=? WHERE pairing_id=?`,
			grantID, epoch, scopes.encode(), now(), pairingID); err != nil {
			return err
		}
		out, err = scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		return err
	})
	return out, err
}

// MachineFailed records that B refused the pairing for reason; only a pairing
// in state pairing moves. A pairing back refused as revoked ends the
// relationship: its grant to that machine is revoked with it.
func (s *Store) MachineFailed(ctx context.Context, pairingID, reason string) (Machine, error) {
	return s.machineEnd(ctx, pairingID, `UPDATE machines SET state='failed',reason=?,updated_at=? WHERE pairing_id=? AND state='pairing'`, reason,
		reason == PairRevoked, true)
}

// MachineError records the last error of a call to the machine, only while the
// pairing is still in state, the one the call read before it went.
func (s *Store) MachineError(ctx context.Context, pairingID, state, message string) (Machine, error) {
	if len(message) > 512 {
		message = message[:512]
	}
	var out Machine
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE machines SET last_error=?,updated_at=? WHERE pairing_id=? AND state=?`,
			message, now(), pairingID, state); err != nil {
			return err
		}
		var err error
		out, err = scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return out, err
}

// MachineReached clears the last error of calls to the machine after a later
// call succeeded. seen is the pairing as the caller read it before its call:
// only that error is cleared. Every write of an error moves updated_at, so an
// error recorded since, even with the same text, stays.
func (s *Store) MachineReached(ctx context.Context, seen Machine) error {
	if seen.LastError == "" {
		return nil
	}
	_, err := s.exec(ctx, `UPDATE machines SET last_error='',updated_at=? WHERE pairing_id=? AND last_error=? AND updated_at=?`,
		now(), seen.PairingID, seen.LastError, seen.UpdatedAt)
	return err
}

// RemoveMachine marks a pairing removed (A's owner ended it) and revokes this
// machine's grant to that machine of the same relationship. Removing again
// changes nothing.
func (s *Store) RemoveMachine(ctx context.Context, pairingID string) (Machine, error) {
	return s.machineEnd(ctx, pairingID, `UPDATE machines SET state='removed',reason=?,updated_at=? WHERE pairing_id=? AND state<>'removed'`,
		"removed by the owner", true, false)
}

// MachineRevoked records that the other machine refused this one's key: its
// owner revoked the grant or removed its pairing. Only an active pairing
// moves, and in the same transaction this machine's grant to that machine of
// the same relationship is revoked.
func (s *Store) MachineRevoked(ctx context.Context, pairingID string) (Machine, error) {
	return s.machineEnd(ctx, pairingID, `UPDATE machines SET state='revoked',reason=?,updated_at=? WHERE pairing_id=? AND state='active'`,
		"the other machine refused this machine's key", true, true)
}

// machineEnd applies an update that ends a pairing; when it moved the pairing,
// what waited on it settles (pairingEnded), and when revoke is set the grants
// of the same relationship (backGrants) are revoked in the same transaction.
// known: the other machine ended the pairing, so nothing must tell it.
func (s *Store) machineEnd(ctx context.Context, pairingID, query, text string, revoke, known bool) (Machine, error) {
	var out Machine
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, text, now(), pairingID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			if _, err := pairingEnded(ctx, tx, pairingID); err != nil {
				return err
			}
		}
		if n > 0 && revoke {
			grants, err := column(ctx, tx, `SELECT grant_id FROM invitations WHERE back_of=? AND grant_id IS NOT NULL
UNION SELECT grant_id FROM receipts WHERE kind='pairback' AND pairing_id=?`, pairingID, pairingID)
			if err != nil {
				return err
			}
			for _, g := range grants {
				if _, _, err := revokeGrant(ctx, tx, g); err != nil {
					return err
				}
				if known {
					if err := told(ctx, tx, g); err != nil {
						return err
					}
				}
			}
		}
		out, err = scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		return err
	})
	return out, err
}

// RevokeMachineGrant revokes a machine grant (RevokeGrant) and removes this
// machine's pairing with that machine of the same relationship. removed are
// the pairings it removed now; the caller deletes their credentials.
func (s *Store) RevokeMachineGrant(ctx context.Context, id string) (_ Grant, left int, removed []Machine, _ error) {
	var out Grant
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		removed = nil
		if out, left, err = revokeGrant(ctx, tx, id); err != nil {
			return err
		}
		pairings, err := column(ctx, tx, `SELECT back_of FROM invitations WHERE grant_id=? AND back_of IS NOT NULL
UNION SELECT pairing_id FROM receipts WHERE kind='pairback' AND grant_id=?`, id, id)
		if err != nil {
			return err
		}
		for _, p := range pairings {
			res, err := tx.ExecContext(ctx, `UPDATE machines SET state='removed',reason=?,updated_at=? WHERE pairing_id=? AND state<>'removed'`,
				"removed with this machine's grant", now(), p)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				if err != nil {
					return err
				}
				continue
			}
			if _, err := pairingEnded(ctx, tx, p); err != nil {
				return err
			}
			m, err := scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, p))
			if err != nil {
				return err
			}
			removed = append(removed, m)
		}
		return nil
	})
	return out, left, removed, err
}

func column(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// PairBack commits this machine's pairing back to the machine of grant
// in.Grant, through the one receipt gate: a committed receipt of the same code
// answers its pairing (found). Else m commits in state pairing with direction
// back, named as the grant, with its receipt (insertMachine's refusals).
func (s *Store) PairBack(ctx context.Context, in ReceiptIn, m Machine, codeHash string) (_ Machine, found bool, _ error) {
	if !in.valid() || len(codeHash) != 64 {
		return Machine{}, false, ErrInvalid
	}
	var out Machine
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		r, f, err := linked(ctx, tx, &in, ReceiptPairBack, func() (string, error) {
			g, err := scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=?`, in.Grant))
			switch {
			case err != nil:
				return "", err
			case g.RevokedAt != "":
				return "", ErrGrantRevoked
			case g.Kind != "machine" || g.MachineID != m.MachineID:
				return "", ErrInvalid
			}
			b := m
			b.Name, b.Direction, b.BackAddress, b.BackScopes = g.Name, DirectionBack, "", Scopes{}
			if !b.valid() {
				return "", ErrInvalid
			}
			if _, err := insertMachine(ctx, tx, b, codeHash); err != nil {
				return "", err
			}
			return b.PairingID, nil
		})
		if err != nil {
			return err
		}
		found = f
		id := m.PairingID
		if f {
			id = r.PairingID
		}
		out, err = scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, id))
		return err
	})
	return out, found, err
}

// A BackInvitation is A's invitation to the machine of one of its out pairings
// to pair back. AnsweredAt is set once that machine committed its pairing
// back; LastError is the last failed send.
type BackInvitation struct {
	ID         string
	PairingID  string
	MachineID  string
	SecretHash string
	Scopes     Scopes
	GrantID    string
	AnsweredAt string
	LastError  string
	CreatedAt  string
}

const backColumns = `id,back_of,bound_machine_id,secret_hash,scopes,COALESCE(grant_id,''),COALESCE(answered_at,''),last_error,created_at`

func scanBack(row scanner) (BackInvitation, error) {
	var b BackInvitation
	var scopes string
	err := row.Scan(&b.ID, &b.PairingID, &b.MachineID, &b.SecretHash, &scopes, &b.GrantID, &b.AnsweredAt, &b.LastError, &b.CreatedAt)
	b.Scopes = decodeScopes(scopes)
	return b, notFound(err)
}

// BackInvitation returns the back invitation of a pairing.
func (s *Store) BackInvitation(ctx context.Context, pairingID string) (BackInvitation, error) {
	return scanBack(s.db.QueryRowContext(ctx, `SELECT `+backColumns+` FROM invitations WHERE back_of=?`, pairingID))
}

// CreateBackInvitation commits the back invitation of an active out
// pairing, named as the pairing, with its back scopes and the secret's
// hash; the caller stores the code first. In quarantine it is
// ErrQuarantine; a pairing that is not active is ErrNotPairing; one that
// has a back invitation is ErrConflict.
func (s *Store) CreateBackInvitation(ctx context.Context, pairingID, secretHash string) (BackInvitation, error) {
	if len(secretHash) != 64 {
		return BackInvitation{}, ErrInvalid
	}
	id, err := identifier("inv_")
	if err != nil {
		return BackInvitation{}, err
	}
	var out BackInvitation
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if restored, err := restoredIn(ctx, tx); err != nil || restored {
			if err == nil {
				err = ErrQuarantine
			}
			return err
		}
		m, err := scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		if err != nil {
			return err
		}
		if m.State != "active" || m.Direction != DirectionOut {
			return ErrNotPairing
		}
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM invitations WHERE back_of=?`, pairingID).Scan(&held); err != nil {
			return err
		}
		if held > 0 {
			return ErrConflict
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO invitations(id,secret_hash,name,scopes,created_at,expires_at,back_of,bound_machine_id) VALUES(?,?,?,?,?,?,?,?)`,
			id, secretHash, m.Name, m.BackScopes.encode(), at, at, pairingID, m.MachineID); err != nil {
			return err
		}
		out, err = scanBack(tx.QueryRowContext(ctx, `SELECT `+backColumns+` FROM invitations WHERE id=?`, id))
		return err
	})
	return out, err
}

// BackAnswered records that the other machine committed its pairing back.
func (s *Store) BackAnswered(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `UPDATE invitations SET answered_at=COALESCE(answered_at,?),last_error='' WHERE id=? AND back_of IS NOT NULL`, now(), id)
	return err
}

// BackError records the last failed send of a back invitation.
func (s *Store) BackError(ctx context.Context, id, message string) error {
	if len(message) > 512 {
		message = message[:512]
	}
	_, err := s.exec(ctx, `UPDATE invitations SET last_error=? WHERE id=? AND back_of IS NOT NULL`, message, id)
	return err
}
