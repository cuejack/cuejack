package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/cuejack/cuejack/internal/files"
	"strings"
	"time"
)

// Owner inputs (docs/modules/inputs.md): text the owner sends to a session the
// user started, entered there as the user's own input. It is a separate path
// from peer messages: a peer message is never the owner's intent, and nothing
// here makes a notice or a digest.

// Owner input states. Recorded: persisted, not given to the session yet.
// Unknown: given to the session's harness, with no answer yet; Cuejack never
// gives it again. Delivered: the harness confirmed it took the input.
// Refused: it did not take it, or it was never given (Reason says why).
const (
	InputRecorded  = "recorded"
	InputUnknown   = "unknown"
	InputDelivered = "delivered"
	InputRefused   = "refused"
)

// MaxInputReason bounds an input's reason, in bytes.
const MaxInputReason = 1024

// OwnerInput is one owner input to a session.
type OwnerInput struct {
	ID  string
	Key string
	// DeviceID is the paired device it came from; empty for a local owner
	// call.
	DeviceID string
	// DeviceName is that device's name, read with the input.
	DeviceName string
	// To is the recipient's roster handle; Originator its session binding.
	To         string
	Originator string
	Timing     string
	TurnID     string
	Text       string
	State      string
	Reason     string
	CreatedAt  string
	UpdatedAt  string
	// ItemAt is when a read of the session's conversation first saw the item
	// that carries the input; empty until then.
	ItemAt string
	// Files are a new input's files, in order; a read leaves them to Uses
	// (OwnerInputUse).
	Files []File
}

// ErrInputTarget: the recipient is not a session the user started that has
// not ended (an executor, a joined client, a gone or left session).
var ErrInputTarget = errors.New("the agent is not a live session the user started")

const inputColumns = `i.id,i.key,COALESCE(i.device_id,''),COALESCE(d.name,''),i.recipient,i.originator,i.body,i.state,i.reason,
i.created_at,i.updated_at,i.timing,i.turn_id,COALESCE(i.item_at,'') FROM owner_inputs i LEFT JOIN devices d ON d.id=i.device_id`

func scanInput(row scanner) (OwnerInput, error) {
	var in OwnerInput
	err := row.Scan(&in.ID, &in.Key, &in.DeviceID, &in.DeviceName, &in.To, &in.Originator, &in.Text, &in.State, &in.Reason, &in.CreatedAt, &in.UpdatedAt, &in.Timing, &in.TurnID, &in.ItemAt)
	return in, notFound(err)
}

// inputsWhere reads the inputs that where selects. A row that cannot be read fails
// it: a partial read is no evidence.
func inputsWhere(ctx context.Context, q querier, where string, args ...any) ([]OwnerInput, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+inputColumns+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OwnerInput
	for rows.Next() {
		in, err := scanInput(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// RecordInput persists an owner input to the session with roster handle
// in.To before anything returns. A repeat of the key returns the original
// with deduplicated set, whatever its state; the same key with another
// recipient, text, files, device, timing or turn is ErrConflict. An input with
// files may have no text; its uses commit with it. A new input needs a session
// (kind session, state active) with a binding, checked in the insert's
// transaction; any other recipient is ErrInputTarget, an unknown handle
// ErrNotFound, a body CheckBody refuses ErrInvalid.
func (s *Store) RecordInput(ctx context.Context, in OwnerInput) (_ OwnerInput, deduplicated bool, _ error) {
	if !short(in.Key) || !short(in.To) || (!CheckBody(in.Text) && (in.Text != "" || len(in.Files) == 0)) || len(in.DeviceID) > 64 || len(in.TurnID) > 256 || (in.Timing != "" && in.Timing != "queue" && in.Timing != "steer" && in.Timing != "interrupt") {
		return OwnerInput{}, false, ErrInvalid
	}
	var out OwnerInput
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := repeatedInput(ctx, tx, in)
		if err == nil {
			out, deduplicated = old, true
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		a, err := ownSession(ctx, tx, in.To)
		if err != nil {
			return err
		}
		id, err := identifier("inp_")
		if err != nil {
			return err
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO owner_inputs(id,key,device_id,recipient,originator,body,state,reason,created_at,updated_at,timing,turn_id)
VALUES(?,?,NULLIF(?,''),?,?,?,'recorded','',?,?,?,?)`, id, in.Key, in.DeviceID, a.Handle, a.Originator, in.Text, at, at, in.Timing, in.TurnID); err != nil {
			return err
		}
		if _, err := insertUses(ctx, tx, OwnerInputUse, id, "", in.Files, nil); err != nil {
			return err
		}
		out, err = scanInput(tx.QueryRowContext(ctx, `SELECT `+inputColumns+` WHERE i.id=?`, id))
		if err != nil || in.DeviceID == "" || len(in.Files) == 0 {
			return err
		}
		var waiting int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(u.size),0) FROM file_uses u JOIN owner_inputs i ON i.id=u.owner_id
WHERE u.owner_kind='input' AND u.ended_at IS NULL AND i.state='recorded' AND i.device_id=?`, in.DeviceID).Scan(&waiting); err != nil {
			return err
		}
		if waiting > MaxDeviceFiles {
			return ErrFilesWait
		}
		return nil
	})
	return out, deduplicated, err
}

// MaxDeviceFiles bounds the bytes of files that one device's inputs may have
// waiting for their sessions, which keep them however long they wait.
const MaxDeviceFiles = 2 * files.MaxMessageBytes

// ErrFilesWait refuses an input whose files would pass MaxDeviceFiles.
var ErrFilesWait = errors.New("the device's files that wait for a session are at their bound")

// RepeatedInput reads the input that a request repeats: the one under its
// key. ErrNotFound for a new key, ErrConflict for another request under it.
// It needs the names, hashes and sizes of the files only.
func (s *Store) RepeatedInput(ctx context.Context, in OwnerInput) (OwnerInput, error) {
	return repeatedInput(ctx, s.db, in)
}

func repeatedInput(ctx context.Context, q querier, in OwnerInput) (OwnerInput, error) {
	old, err := scanInput(q.QueryRowContext(ctx, `SELECT `+inputColumns+` WHERE i.key=?`, in.Key))
	if err != nil {
		return old, err
	}
	same, err := sameFiles(ctx, q, OwnerInputUse, old.ID, in.Files)
	if err != nil {
		return OwnerInput{}, err
	}
	if !same || old.To != in.To || old.Text != in.Text || old.DeviceID != in.DeviceID || old.Timing != in.Timing || old.TurnID != in.TurnID {
		return OwnerInput{}, ErrConflict
	}
	return old, nil
}

// FirstDeviceInput reports, at the hand-over of in, whether it comes from a
// paired device and no such input was delivered to its session yet. One whose
// hand-over is unknown does not count: the session may not have it.
func (s *Store) FirstDeviceInput(ctx context.Context, in OwnerInput) (bool, error) {
	if in.DeviceID == "" {
		return false, nil
	}
	var first bool
	err := s.db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM owner_inputs WHERE originator=? AND device_id IS NOT NULL AND state='delivered')`, in.Originator).Scan(&first)
	return first, err
}

// InputFile reads the live use id of a file that an input to the session with
// handle and binding originator carries; ErrNotFound for any other.
func (s *Store) InputFile(ctx context.Context, originator, handle, id string) (FileUse, error) {
	u, err := scanUse(s.db.QueryRowContext(ctx, `SELECT `+useColumns+` FROM file_uses WHERE id=? AND owner_kind='input' AND ended_at IS NULL
AND owner_id IN (SELECT id FROM owner_inputs WHERE originator=? AND recipient=?)`, id, originator, handle))
	return u, notFound(err)
}

// ownSession reads the agent with handle, in tx, as a session the user
// started that has not ended (kind session, state active, with a binding);
// any other agent is ErrInputTarget, an unknown handle ErrNotFound.
func ownSession(ctx context.Context, tx *sql.Tx, handle string) (Agent, error) {
	a, err := agentByHandle(ctx, tx, handle)
	if err != nil {
		return Agent{}, err
	}
	if a.Kind != KindSession || a.State != AgentActive || a.Originator == "" {
		return Agent{}, ErrInputTarget
	}
	return a, nil
}

// InputByID reads one owner input.
func (s *Store) InputByID(ctx context.Context, id string) (OwnerInput, error) {
	return scanInput(s.db.QueryRowContext(ctx, `SELECT `+inputColumns+` WHERE i.id=?`, id))
}

// NextInput returns a recorded input to an active session, or nil.
// Timed controls pass queued inputs, so a queued prompt cannot hold a
// running turn's steer or interrupt. Old drivers receive queue input only.
func (s *Store) NextInput(ctx context.Context, originator string, timed bool) (*OwnerInput, error) {
	in, err := scanInput(s.db.QueryRowContext(ctx, `SELECT `+inputColumns+`
WHERE i.originator=? AND i.state='recorded' AND (? OR i.timing IN ('','queue'))
AND EXISTS(SELECT 1 FROM agents a WHERE a.handle=i.recipient AND a.state='active')
ORDER BY (i.timing IN ('steer','interrupt')) DESC,i.rowid LIMIT 1`, originator, timed))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// WaitingInputs reads the inputs that were recorded before at and not given yet.
func (s *Store) WaitingInputs(ctx context.Context, at time.Time) ([]OwnerInput, error) {
	return inputsWhere(ctx, s.db, ` WHERE i.state='recorded' AND i.created_at<=? ORDER BY i.rowid`, Stamp(at))
}

// ClaimInput moves a recorded input to unknown, right before a push
// session is given it: after this nothing gives it again. It reports
// whether it moved; an input in any other state, or to a session that is not
// active (the owner hid it), does not.
func (s *Store) ClaimInput(ctx context.Context, id string) (bool, error) {
	return s.moveInput(ctx, id, InputRecorded, InputUnknown, "", ` AND EXISTS(SELECT 1 FROM agents a WHERE a.handle=recipient AND a.state='active')`)
}

// SettleInput records what a push session's harness did with an input it
// was given (unknown): delivered when it confirmed it took it, refused
// when it proved it did not. Unknown keeps the state and records why nothing
// confirmed it. It reports whether it wrote; a settled input never moves
// again.
func (s *Store) SettleInput(ctx context.Context, id, state, reason string) (bool, error) {
	if state != InputDelivered && state != InputRefused && state != InputUnknown {
		return false, ErrInvalid
	}
	return s.moveInput(ctx, id, InputUnknown, state, reason, "")
}

// ReportInput records a pull session's driver report on an input to
// originator, under waiter: sending claims it (recorded to unknown, as
// ClaimInput), delivered or refused settles it (as SettleInput). The
// waiter must serve the input's session now, checked in the transaction
// of the move: a replaced waiter is ErrSuperseded, a released or missing
// one ErrNotFound, an input to another session ErrNotFound, and nothing
// moves. It reports whether the input moved.
func (s *Store) ReportInput(ctx context.Context, id, originator, waiter, outcome, reason string) (bool, error) {
	from, state := InputUnknown, outcome
	switch outcome {
	case "sending":
		from, state = InputRecorded, InputUnknown
	case InputDelivered, InputRefused:
	default:
		return false, ErrInvalid
	}
	if !short(originator) || !short(waiter) || len(waiter) > 128 {
		return false, ErrInvalid
	}
	var moved bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		in, err := scanInput(tx.QueryRowContext(ctx, `SELECT `+inputColumns+` WHERE i.id=?`, id))
		if err != nil {
			return err
		}
		if in.Originator != originator {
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
		if state == InputUnknown {
			reason = ""
		}
		moved, err = setInput(ctx, tx, id, from, state, clipText(reason, MaxInputReason-4), "")
		return err
	})
	return moved, err
}

// RefuseInput refuses a recorded input that was never given, saying why.
// It reports whether it moved.
func (s *Store) RefuseInput(ctx context.Context, id, reason string) (bool, error) {
	return s.moveInput(ctx, id, InputRecorded, InputRefused, reason, "")
}

func (s *Store) moveInput(ctx context.Context, id, from, state, reason, and string) (bool, error) {
	var moved bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		moved, err = setInput(ctx, tx, id, from, state, clipText(reason, MaxInputReason-4), and)
		return err
	})
	return moved, err
}

// setInput moves an input from one state; and is more of its condition.
func setInput(ctx context.Context, tx *sql.Tx, id, from, state, reason, and string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE owner_inputs SET state=?,reason=?,updated_at=? WHERE id=? AND state=?`+and, state, reason, now(), id, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	if from == InputRecorded {
		// The hand-over: the time of its files starts.
		_, err = tx.ExecContext(ctx, `UPDATE file_uses SET ends_at=? WHERE owner_kind='input' AND owner_id=? AND ended_at IS NULL`, Stamp(time.Now().Add(FileTTL)), id)
	}
	return true, err
}

// InputEnded is the reason of an input whose session ended before it was
// given.
const InputEnded = "The session ended before it took the message. It was not sent."

// endInputs refuses the recorded inputs to the ended (gone or left) handles
// of originator, in the transaction that ended them. An input already given
// (unknown) keeps its state: it may have been read.
func endInputs(ctx context.Context, tx *sql.Tx, originator string) error {
	_, err := tx.ExecContext(ctx, `UPDATE owner_inputs SET state='refused',reason=?,updated_at=?
WHERE originator=? AND state='recorded' AND recipient IN (SELECT handle FROM agents WHERE originator=? AND state IN ('gone','left'))`,
		InputEnded, now(), originator, originator)
	return err
}

// InputForgotten is the reason of an input whose session the owner hid and that
// did not come back within FileTTL.
const InputForgotten = "The session is hidden and did not come back in 7 days. The message was not sent."

// endForgottenInputs refuses the recorded inputs to the sessions that the owner hid
// (ForgetAgent) FileTTL before at. The file sweep runs it, and each contact that
// makes a session active again, before it does: contact until then revives the
// session, and its inputs with it.
func endForgottenInputs(ctx context.Context, tx *sql.Tx, at time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE owner_inputs SET state='refused',reason=?,updated_at=?
WHERE rowid IN (SELECT i.rowid FROM agents a CROSS JOIN owner_inputs i ON i.originator=a.originator AND i.state='recorded' AND i.recipient=a.handle
WHERE a.state<>'active' AND a.forgot_at<=?)`, InputForgotten, now(), Stamp(at.Add(-FileTTL)))
	return err
}

// How long an input stays one of its session's open inputs.
const (
	// InputItemWait is how long a given input (unknown or delivered) waits
	// for its conversation item, from when it was recorded.
	InputItemWait = 24 * time.Hour
	// InputRefusedShown is how long a refused input stays, from its refusal.
	InputRefusedShown = 30 * time.Minute
	// MaxOpenInputs bounds one read of a session's open inputs.
	MaxOpenInputs = 64
)

// OpenUntil is when an open input stops being one by time alone; a recorded
// one has none (ok false). It is the same arithmetic as the openInputs query,
// on the same columns.
func (in OwnerInput) OpenUntil() (_ time.Time, ok bool) {
	from, wait := in.CreatedAt, InputItemWait
	switch in.State {
	case InputRefused:
		from, wait = in.UpdatedAt, InputRefusedShown
	case InputUnknown, InputDelivered:
	default:
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, from)
	if err != nil {
		return time.Time{}, false
	}
	return at.Add(wait), true
}

// openInputs selects the open inputs to a session's handle: arguments
// originator, handle, the refusal floor and the item floor.
const openInputs = ` WHERE i.originator=?1 AND i.recipient=?2 AND (
(i.state='refused' AND i.updated_at>?3) OR
(i.state='recorded' AND EXISTS(SELECT 1 FROM agents a WHERE a.handle=i.recipient AND a.state='active')) OR
(i.state IN ('unknown','delivered') AND i.item_at IS NULL AND i.created_at>?4
 AND EXISTS(SELECT 1 FROM agents a WHERE a.handle=i.recipient AND a.state='active')))`

// OpenInputs reads the open inputs to the session with handle and binding
// originator at time at, newest first, at most MaxOpenInputs, and how many
// older ones it left out.
func (s *Store) OpenInputs(ctx context.Context, originator, handle string, at time.Time) (_ []OwnerInput, more int, _ error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	args := []any{originator, handle, Stamp(at.Add(-InputRefusedShown)), Stamp(at.Add(-InputItemWait))}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM owner_inputs i`+openInputs, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	out, err := inputsWhere(ctx, tx, openInputs+` ORDER BY i.rowid DESC LIMIT ?5`, append(args, MaxOpenInputs)...)
	return out, total - len(out), err
}

// MarkInputItems records that the conversation of the session with binding
// originator carries the items of the inputs ids, and reports how many it
// marked. At most MaxOpenInputs ids.
func (s *Store) MarkInputItems(ctx context.Context, originator string, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if !short(originator) || len(ids) > MaxOpenInputs {
		return 0, ErrInvalid
	}
	args := []any{now(), originator}
	for _, id := range ids {
		args = append(args, id)
	}
	var marked int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE owner_inputs SET item_at=? WHERE originator=? AND item_at IS NULL AND id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
		if err != nil {
			return err
		}
		marked, err = res.RowsAffected()
		return err
	})
	return int(marked), err
}

// KeyedInput is what the ledger holds for a request key of a session.
type KeyedInput struct {
	Key      string
	Recorded bool
	Open     bool
	Input    OwnerInput
}

// InputsByKey reads, for each of keys in their order, the input that the
// session with handle and binding originator has under that request key,
// at time at. A key of another session, and an unknown one, is not
// recorded. At most MaxOpenInputs keys. It reads only.
func (s *Store) InputsByKey(ctx context.Context, originator, handle string, keys []string, at time.Time) ([]KeyedInput, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	if len(keys) > MaxOpenInputs {
		return nil, ErrInvalid
	}
	tx, err := s.db.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	in := `(?` + strings.Repeat(",?", len(keys)-1) + `)`
	args := []any{originator, handle, Stamp(at.Add(-InputRefusedShown)), Stamp(at.Add(-InputItemWait))}
	for _, k := range keys {
		args = append(args, k)
	}
	open := map[string]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT i.key FROM owner_inputs i`+openInputs+` AND i.key IN `+in, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		open[k] = true
	}
	// A failed read is no evidence: without this check a key that the
	// query did not reach would read as recorded and no longer open.
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	byKey := map[string]OwnerInput{}
	found, err := inputsWhere(ctx, tx, ` WHERE i.originator=?1 AND i.recipient=?2 AND i.key IN `+in, append([]any{originator, handle}, args[4:]...)...)
	if err != nil {
		return nil, err
	}
	for _, r := range found {
		byKey[r.Key] = r
	}
	out := make([]KeyedInput, 0, len(keys))
	for _, k := range keys {
		r, ok := byKey[k]
		out = append(out, KeyedInput{Key: k, Recorded: ok, Open: open[k], Input: r})
	}
	return out, nil
}

// InputIDs gives the whole id of each input of the session with binding
// originator that its first digits name; digits that two of them share
// name none.
func (s *Store) InputIDs(ctx context.Context, originator string, short []string) (map[string]string, error) {
	if len(short) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(short)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT substr(id,5,8),min(id) FROM owner_inputs WHERE originator=? AND substr(id,5,8) IN (SELECT value FROM json_each(?))
GROUP BY 1 HAVING count(*)=1`, originator, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var digits, id string
		if err := rows.Scan(&digits, &id); err != nil {
			return nil, err
		}
		out[digits] = id
	}
	return out, rows.Err()
}

// InputsOf reads the inputs ids of the session with binding originator, by
// id. At most MaxOpenInputs ids.
func (s *Store) InputsOf(ctx context.Context, originator string, ids []string) (map[string]OwnerInput, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > MaxOpenInputs {
		return nil, ErrInvalid
	}
	args := []any{originator}
	for _, id := range ids {
		args = append(args, id)
	}
	found, err := inputsWhere(ctx, s.db, ` WHERE i.originator=? AND i.id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	out := map[string]OwnerInput{}
	for _, in := range found {
		out[in.ID] = in
	}
	return out, nil
}
