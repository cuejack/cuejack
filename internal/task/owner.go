package task

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// The owner document (owner-sync.md): the owner's settings that every
// paired Mac shares, one entry per key, each with its version.

// An OwnerVersion is a hybrid logical clock: Wall (Unix milliseconds), then
// Count (the logical count within one Wall), then Machine (the id of the
// machine that wrote it) order two versions.
type OwnerVersion struct {
	Wall    int64
	Count   int64
	Machine string
}

// After reports whether v orders after o.
func (v OwnerVersion) After(o OwnerVersion) bool {
	if v.Wall != o.Wall {
		return v.Wall > o.Wall
	}
	if v.Count != o.Count {
		return v.Count > o.Count
	}
	return v.Machine > o.Machine
}

// next is the version of a local write by machine at now (Unix ms),
// given top, the highest version seen: max(now, top's wall), and the
// count above top's when the walls are equal.
func (top OwnerVersion) next(now int64, machine string) OwnerVersion {
	if now > top.Wall {
		return OwnerVersion{Wall: now, Machine: machine}
	}
	return OwnerVersion{Wall: top.Wall, Count: top.Count + 1, Machine: machine}
}

// An OwnerEntry is one key of the owner document with its version. A nil Value
// is a tombstone: the key is unset, its default.
type OwnerEntry struct {
	Key   string
	Value json.RawMessage
	OwnerVersion
}

// wins reports whether e replaces o in a merge. Equal versions with different
// values arise when a restored Mac whose clock went back issues a version
// again; the value comparison (the stored bytes, a tombstone lowest) is
// arbitrary but the same on every machine, so every order of merges ends with
// the same entry.
func (e OwnerEntry) wins(o OwnerEntry) bool {
	if e.OwnerVersion != o.OwnerVersion {
		return e.After(o.OwnerVersion)
	}
	switch {
	case e.Value == nil:
		return false
	case o.Value == nil:
		return true
	}
	return bytes.Compare(e.Value, o.Value) > 0
}

// An OwnerDocument is this machine's owner document: its entries by key
// and its revision, which moves with every change of an entry.
type OwnerDocument struct {
	Revision int64
	Entries  []OwnerEntry
}

// OwnerMachineNames prefixes the display name keys: machineNames/<id>.
const OwnerMachineNames = "machineNames/"

// maxOwnerClock bounds a wall and a count, so they stay exact in JSON
// numbers.
const maxOwnerClock = 1 << 53

// ownerShape is the shape check of incoming entries; a test replaces it
// to act as a later version that accepts more values.
var ownerShape = ownerKnown

func ownerEntries(ctx context.Context, q querier) (map[string]OwnerEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT key,value,wall,count,machine_id FROM owner_entries`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]OwnerEntry{}
	for rows.Next() {
		var e OwnerEntry
		var value sql.NullString
		if err := rows.Scan(&e.Key, &value, &e.Wall, &e.Count, &e.Machine); err != nil {
			return nil, err
		}
		if value.Valid {
			e.Value = json.RawMessage(value.String)
		}
		out[e.Key] = e
	}
	return out, rows.Err()
}

// OwnerRevision reads this machine's owner document revision.
func (s *Store) OwnerRevision(ctx context.Context) (int64, error) {
	var rev int64
	err := s.db.QueryRowContext(ctx, `SELECT owner_revision FROM federation WHERE id=1`).Scan(&rev)
	return rev, err
}

// OwnerDocument reads this machine's owner document, its entries by key.
func (s *Store) OwnerDocument(ctx context.Context) (OwnerDocument, error) {
	var out OwnerDocument
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT owner_revision FROM federation WHERE id=1`).Scan(&out.Revision); err != nil {
			return err
		}
		entries, err := ownerEntries(ctx, tx)
		for _, e := range entries {
			out.Entries = append(out.Entries, e)
		}
		sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Key < out.Entries[j].Key })
		return err
	})
	return out, err
}

func putOwner(ctx context.Context, tx *sql.Tx, e OwnerEntry) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES(?,?,?,?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value,wall=excluded.wall,count=excluded.count,machine_id=excluded.machine_id`,
		e.Key, nullJSON(e.Value), e.Wall, e.Count, e.Machine)
	return err
}

// nullJSON is a value as a column: NULL for none.
func nullJSON(v json.RawMessage) any {
	if v == nil {
		return nil
	}
	return string(v)
}

// dropUnchanged removes from values each value equal to its stored entry:
// saving the value a key already has is no edit, so it takes no new version,
// keeps the key's conflict record and loses to a newer edit of another
// machine. A first write and a removal stay.
func dropUnchanged(ctx context.Context, tx *sql.Tx, values map[string]json.RawMessage) error {
	entries, err := ownerEntries(ctx, tx)
	if err != nil {
		return err
	}
	for key, value := range values {
		if e, ok := entries[key]; ok && value != nil && e.Value != nil && sameJSON(value, e.Value) {
			delete(values, key)
		}
	}
	return nil
}

// sameJSON reports whether a and b are the same JSON value, whatever their
// spacing or member order.
func sameJSON(a, b json.RawMessage) bool {
	decode := func(raw json.RawMessage) (any, bool) {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var v any
		return v, d.Decode(&v) == nil
	}
	va, okA := decode(a)
	vb, okB := decode(b)
	return okA && okB && reflect.DeepEqual(va, vb)
}

// ownerChanged moves the owner document's revision and the settings
// revision, so a settings change made at the earlier revision conflicts.
func ownerChanged(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `UPDATE federation SET owner_revision=owner_revision+1 WHERE id=1`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE settings SET revision=revision+1 WHERE id=1`)
	return err
}

func selfID(ctx context.Context, q querier) (string, error) {
	var self string
	err := q.QueryRowContext(ctx, `SELECT machine_id FROM federation WHERE id=1`).Scan(&self)
	return self, err
}

// ownerClockNow is the wall clock of local writes; tests replace it.
var ownerClockNow = func() int64 { return time.Now().UnixMilli() }

// writeOwner writes this machine's own values (nil unsets a key), in the
// caller's transaction, and ends the conflict record of each key. The settings
// revision is the caller's to move.
func writeOwner(ctx context.Context, tx *sql.Tx, values map[string]json.RawMessage) error {
	entries, err := ownerEntries(ctx, tx)
	if err != nil {
		return err
	}
	// The highest version seen: every stored entry, and the observed floor of
	// merged versions this machine left out.
	var top OwnerVersion
	if err := tx.QueryRowContext(ctx, `SELECT owner_seen_wall,owner_seen_count FROM federation WHERE id=1`).Scan(&top.Wall, &top.Count); err != nil {
		return err
	}
	for _, e := range entries {
		if e.After(top) {
			top = e.OwnerVersion
		}
	}
	self, err := selfID(ctx, tx)
	if err != nil {
		return err
	}
	v := top.next(ownerClockNow(), self)
	writesName := false
	for key, value := range values {
		writesName = writesName || strings.HasPrefix(key, OwnerMachineNames)
		e := OwnerEntry{Key: key, Value: value, OwnerVersion: v}
		if err := putOwner(ctx, tx, e); err != nil {
			return err
		}
		entries[key] = e
		if _, err := tx.ExecContext(ctx, `DELETE FROM owner_conflicts WHERE key=?`, key); err != nil {
			return err
		}
	}
	names := 0
	for key, e := range entries {
		if strings.HasPrefix(key, OwnerMachineNames) && e.Value != nil {
			names++
		}
	}
	if writesName && names > maxMachineNames {
		return ErrInvalid
	}
	_, err = tx.ExecContext(ctx, `UPDATE federation SET owner_revision=owner_revision+1 WHERE id=1`)
	return err
}

// SetMachineName writes one display-name key without a caller revision.
// The current value and the owner version are read in the same transaction
// as the write, so a concurrent owner merge cannot make the command stale.
func (s *Store) SetMachineName(ctx context.Context, id, name string) error {
	if !machineIDPattern.MatchString(id) || (name != "" && !DisplayNameValid(name)) {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		key := OwnerMachineNames + id
		var raw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT value FROM owner_entries WHERE key=?`, key).Scan(&raw)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		var current string
		if raw.Valid {
			if err := json.Unmarshal([]byte(raw.String), &current); err != nil {
				return err
			}
		}
		if current == name {
			return nil
		}
		var value json.RawMessage
		if name != "" {
			value, err = json.Marshal(name)
			if err != nil {
				return err
			}
		}
		if err := writeOwner(ctx, tx, map[string]json.RawMessage{key: value}); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE settings SET revision=revision+1 WHERE id=1`)
		return err
	})
}

// checkOwner checks another machine's entries: a malformed envelope is
// ErrInvalid; out are the entries to merge, skipped the known keys whose
// values this version cannot accept, and seen the highest version of every
// envelope-valid entry, left out or not.
func checkOwner(entries []OwnerEntry) (out []OwnerEntry, skipped []string, seen OwnerVersion, err error) {
	out = make([]OwnerEntry, 0, len(entries))
	for _, e := range entries {
		if bytes.Equal(e.Value, []byte("null")) {
			e.Value = nil
		}
		if e.Wall < 0 || e.Wall > maxOwnerClock || e.Count < 0 || e.Count > maxOwnerClock ||
			!machineIDPattern.MatchString(e.Machine) || len(e.Key) > 256 {
			return nil, nil, OwnerVersion{}, ErrInvalid
		}
		if e.Value != nil {
			var compact bytes.Buffer
			if err := json.Compact(&compact, e.Value); err != nil {
				return nil, nil, OwnerVersion{}, ErrInvalid
			}
			e.Value = compact.Bytes()
		}
		if e.After(seen) {
			seen = e.OwnerVersion
		}
		known, ok := ownerShape(e.Key, e.Value)
		switch {
		case !known:
			continue
		case !ok:
			skipped = append(skipped, e.Key)
			continue
		}
		out = append(out, e)
	}
	return out, skipped, seen, nil
}

// mergeOwner takes every checked entry that wins over the local one, and
// records a conflict where it replaces a value this machine (self) wrote with
// another value. It returns how many it took.
func mergeOwner(ctx context.Context, tx *sql.Tx, self string, entries []OwnerEntry) (int, error) {
	local, err := ownerEntries(ctx, tx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, e := range entries {
		cur, ok := local[e.Key]
		if ok && !e.wins(cur) {
			continue
		}
		if ok && cur.Machine == self && !bytes.Equal(cur.Value, e.Value) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO owner_conflicts(key,mine,at) VALUES(?,?,?)
ON CONFLICT(key) DO UPDATE SET mine=excluded.mine,at=excluded.at`,
				e.Key, nullJSON(cur.Value), now()); err != nil {
				return 0, err
			}
		}
		if err := putOwner(ctx, tx, e); err != nil {
			return 0, err
		}
		local[e.Key] = e
		changed++
	}
	return changed, nil
}

// OwnerMerge is what applying another machine's owner document did: Changed
// entries were taken, and this machine's document is at Revision. Skipped are
// the keys of entries left out because this version cannot accept their
// values.
type OwnerMerge struct {
	RetentionChanged bool
	Changed          int
	Skipped          []string
	Revision         int64
}

// MergeOwner applies the owner document that the machine peer of pairingID
// answered, in one transaction: the quarantine marker (ErrQuarantine) and the
// pairing (ErrNotPairing when it is not active with peer) are read first. A
// malformed envelope is ErrInvalid, and nothing is applied.
func (s *Store) MergeOwner(ctx context.Context, pairingID, peer string, entries []OwnerEntry) (OwnerMerge, error) {
	entries, skipped, seen, err := checkOwner(entries)
	if err != nil {
		return OwnerMerge{}, err
	}
	out := OwnerMerge{Skipped: skipped}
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
		if m.State != "active" || m.MachineID != peer {
			return ErrNotPairing
		}
		// Every version observed raises the floor of local writes, applied or
		// not.
		if _, err := tx.ExecContext(ctx, `UPDATE federation SET owner_seen_wall=?,owner_seen_count=? WHERE id=1
AND (owner_seen_wall<? OR (owner_seen_wall=? AND owner_seen_count<?))`, seen.Wall, seen.Count, seen.Wall, seen.Wall, seen.Count); err != nil {
			return err
		}
		self, err := selfID(ctx, tx)
		if err != nil {
			return err
		}
		before, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		out.Changed, err = mergeOwner(ctx, tx, self, entries)
		if err != nil {
			return err
		}
		if out.Changed > 0 {
			if err := ownerChanged(ctx, tx); err != nil {
				return err
			}
		}
		after, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		out.RetentionChanged = before.ActivityRetention() != after.ActivityRetention()
		return tx.QueryRowContext(ctx, `SELECT owner_revision FROM federation WHERE id=1`).Scan(&out.Revision)
	})
	return out, err
}

// An OwnerConflict is a value this machine had set that a merge replaced: Mine
// (nil: not set) and when it was replaced here. Theirs and Machine are the
// key's current value and writer.
type OwnerConflict struct {
	Key     string
	Mine    json.RawMessage
	Theirs  json.RawMessage
	Machine string
	At      string
}

// OwnerConflicts reads the conflict record, newest first.
func (s *Store) OwnerConflicts(ctx context.Context) ([]OwnerConflict, error) {
	// The winning value and its machine are the current entry's, so they
	// cannot go stale.
	rows, err := s.db.QueryContext(ctx, `SELECT c.key,c.mine,e.value,e.machine_id,c.at
FROM owner_conflicts c JOIN owner_entries e ON e.key=c.key ORDER BY c.at DESC,c.key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OwnerConflict
	for rows.Next() {
		var c OwnerConflict
		var mine, theirs sql.NullString
		if err := rows.Scan(&c.Key, &mine, &theirs, &c.Machine, &c.At); err != nil {
			return nil, err
		}
		if mine.Valid {
			c.Mine = json.RawMessage(mine.String)
		}
		if theirs.Valid {
			c.Theirs = json.RawMessage(theirs.String)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ErrNoConflict: the conflict record has no entry for that key.
var ErrNoConflict = fmt.Errorf("no setting of that key was changed by sync: %w", ErrNotFound)

// ResolveOwnerConflict ends the conflict record of key: with useMine it writes
// the recorded value of this machine again as an ordinary local write; else it
// only dismisses the record.
func (s *Store) ResolveOwnerConflict(ctx context.Context, key string, useMine bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var mine sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT mine FROM owner_conflicts WHERE key=?`, key).Scan(&mine)
		if err == sql.ErrNoRows {
			return ErrNoConflict
		}
		if err != nil {
			return err
		}
		if !useMine {
			_, err := tx.ExecContext(ctx, `DELETE FROM owner_conflicts WHERE key=?`, key)
			return err
		}
		var value json.RawMessage
		if mine.Valid {
			value = json.RawMessage(mine.String)
		}
		if err := writeOwner(ctx, tx, map[string]json.RawMessage{key: value}); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE settings SET revision=revision+1 WHERE id=1`)
		return err
	})
}
