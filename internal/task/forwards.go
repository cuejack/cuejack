package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The delegating machine (A) records each request to another machine as a
// forward before it sends it, and keeps references to the tasks and contexts
// the other machine committed.

// Forward states. A forward is sending until an answer; unknown when no
// definite answer came (a lost reply, or a restart while sending); it
// settles to committed or refused, and is never sent again. A send or
// message forward starts queued (outbox.go).
const (
	ForwardSending   = "sending"
	ForwardUnknown   = "unknown"
	ForwardCommitted = "committed"
	ForwardRefused   = "refused"
)

// A Forward is A's intent of one request to another machine. Its id is
// the request key the other machine sees; Key is the caller's own key,
// "" for a keyless call.
type Forward struct {
	ID         string
	PairingID  string
	MachineID  string
	Originator string
	Key        string
	Kind       string
	Digest     string
	Epoch      string
	State      string
	Reason     string
	TaskID     string
	CreatedAt  string
	UpdatedAt  string
	// Answer is, for a committed control, what its receipt answered
	// besides the task (JSON; "" for none).
	Answer string
	// MessageID is a send's copy of its message.
	MessageID string
	// Request is a message forward's request (JSON) while it is queued or
	// sending; "" after.
	Request string
	// Scope is the scope origin of the call that submitted it, by reference
	// (Grant or Context only, as recorded), resolved again when it goes
	// (OriginNow).
	Scope Origin
	// Ended is set when the forward's pairing ended (removed or revoked): its
	// outcome can no longer change.
	Ended bool
}

const forwardColumns = `id,pairing_id,machine_id,originator,COALESCE(request_key,''),kind,digest,epoch,state,reason,COALESCE(task_id,''),created_at,updated_at,answer,
COALESCE(message_id,''),request,origin_grant,origin_context,EXISTS(SELECT 1 FROM machines em WHERE em.pairing_id=forwards.pairing_id AND em.state IN ('removed','revoked'))`

func scanForward(row scanner) (Forward, error) {
	var f Forward
	err := row.Scan(&f.ID, &f.PairingID, &f.MachineID, &f.Originator, &f.Key, &f.Kind, &f.Digest, &f.Epoch, &f.State, &f.Reason,
		&f.TaskID, &f.CreatedAt, &f.UpdatedAt, &f.Answer, &f.MessageID, &f.Request, &f.Scope.Grant, &f.Scope.Context, &f.Ended)
	return f, notFound(err)
}

// ErrNotActive: the pairing is not active, so nothing is sent through it.
var ErrNotActive = fmt.Errorf("the machine is not paired: %w", ErrConflict)

// FindForward returns the forward an identical earlier request of the
// originator made. With a key: that key's forward, ErrConflict when its
// digest differs. Without one: the newest keyless forward with the
// digest that is still queued, sending or unknown, or that committed
// within recent. ErrNotFound when there is none.
func (s *Store) FindForward(ctx context.Context, originator, key, digest string, recent time.Duration) (Forward, error) {
	return findForward(ctx, s.db, originator, key, digest, recent)
}

func findForward(ctx context.Context, q querier, originator, key, digest string, recent time.Duration) (Forward, error) {
	if key != "" {
		f, err := scanForward(q.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE originator=? AND request_key=?`, originator, key))
		if err == nil && f.Digest != digest {
			return Forward{}, ErrConflict
		}
		return f, err
	}
	since := Stamp(time.Now().Add(-recent))
	return scanForward(q.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE originator=? AND request_key IS NULL AND digest=?
AND (state IN ('queued','sending','unknown') OR (state='committed' AND created_at>?)) ORDER BY rowid DESC LIMIT 1`, originator, digest, since))
}

// CreateForward commits a forward in state sending, before anything is
// sent (boundary 1): to the active pairing pairingID, under the history
// epoch A accepts for it. A ledger in quarantine sends nothing
// (ErrQuarantine). An identical request committed meanwhile is returned
// with existed set.
func (s *Store) CreateForward(ctx context.Context, pairingID, originator, key, kind, digest string, recent time.Duration) (_ Forward, existed bool, _ error) {
	if kind != ReceiptDelegate {
		return Forward{}, false, ErrInvalid
	}
	return s.createForward(ctx, ForwardIn{PairingID: pairingID, Originator: originator, Key: key, Kind: kind, Digest: digest}, recent)
}

// ForwardIn is a forward to create. A control (a message, cancel or accept)
// names its task and the epoch of the task's reference, which must be the one
// A accepts for the pairing now. A message with Request (JSON) is committed
// queued, else sending; either is checked against its line (lineCheck).
type ForwardIn struct {
	PairingID, Originator, Key, Kind, Digest string
	TaskID, Epoch                            string
	Request                                  string
	// Scope is the submitting call's scope origin by reference (its Grant
	// and Context are kept).
	Scope Origin
}

// CreateControl commits a control's forward as CreateForward does a
// delegate's; an accepted epoch other than in.Epoch is ErrEpoch.
func (s *Store) CreateControl(ctx context.Context, in ForwardIn, recent time.Duration) (_ Forward, existed bool, _ error) {
	switch in.Kind {
	case ReceiptMessage, ReceiptCancel, ReceiptAccept:
	default:
		return Forward{}, false, ErrInvalid
	}
	if !short(in.TaskID) || len(in.Epoch) != 36 || (in.Request != "" && (in.Kind != ReceiptMessage || !json.Valid([]byte(in.Request)))) {
		return Forward{}, false, ErrInvalid
	}
	return s.createForward(ctx, in, recent)
}

func (s *Store) createForward(ctx context.Context, in ForwardIn, recent time.Duration) (_ Forward, existed bool, _ error) {
	pairingID, originator, key, kind, digest := in.PairingID, in.Originator, in.Key, in.Kind, in.Digest
	if !short(pairingID) || !short(originator) || (key != "" && !short(key)) || len(digest) != 64 {
		return Forward{}, false, ErrInvalid
	}
	id, err := identifier("fwd_")
	if err != nil {
		return Forward{}, false, err
	}
	var out Forward
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		existed = false
		if restored, err := restoredIn(ctx, tx); err != nil || restored {
			if err == nil {
				err = ErrQuarantine
			}
			return err
		}
		f, err := findForward(ctx, tx, originator, key, digest, recent)
		if err == nil {
			out, existed = f, true
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		m, err := scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		if err != nil {
			return err
		}
		switch {
		case m.State != "active" || len(m.AcceptedEpoch) != 36:
			return ErrNotActive
		case in.Epoch != "" && in.Epoch != m.AcceptedEpoch:
			return ErrEpoch
		}
		state := ForwardSending
		if in.Request != "" {
			state = ForwardQueued
		}
		if kind == ReceiptMessage {
			if err := lineCheck(ctx, tx, pairingID, state == ForwardQueued); err != nil {
				return err
			}
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO forwards(id,pairing_id,machine_id,originator,request_key,kind,digest,epoch,state,task_id,created_at,updated_at,request,
origin_grant,origin_context) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, pairingID, m.MachineID, originator, nullable(key), kind, digest, m.AcceptedEpoch, state,
			nullable(in.TaskID), at, at, in.Request, in.Scope.Grant, in.Scope.Context); err != nil {
			return err
		}
		out, err = scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		return err
	})
	return out, existed, err
}

// ForwardByID returns a forward.
func (s *Store) ForwardByID(ctx context.Context, id string) (Forward, error) {
	return scanForward(s.db.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
}

// ForwardUnknown records why a forward that is sending or unknown has no
// definite outcome: it is unknown, to settle.
func (s *Store) ForwardUnknown(ctx context.Context, id, reason string) (Forward, error) {
	return s.forwardUpdate(ctx, id, ForwardUnknown, reason, "")
}

// ForwardRefused records the other machine's definite refusal (an answer, or
// a settle that found no receipt). A committed forward stays. A send's copy
// becomes refused in the same transaction, and its hop no longer counts: the
// other machine committed nothing. With note set the refusal is told to the
// sender (setOutcome): the drain recorded it, so no call answers it.
func (s *Store) ForwardRefused(ctx context.Context, id, reason, note string) (Forward, error) {
	return s.forwardUpdate(ctx, id, ForwardRefused, reason, note)
}

// forwardUpdate writes an outcome of a forward that is sending or unknown.
// Through a pairing that ended, every outcome is the end's: the forward stays
// unknown with endedReason, whatever the late answer was, since nothing that
// pairing brings changes it now.
func (s *Store) forwardUpdate(ctx context.Context, id, state, reason, note string) (Forward, error) {
	var out Forward
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		if err != nil {
			return err
		}
		ended, err := endedReason(ctx, tx, `SELECT ?`, f.PairingID)
		if err != nil {
			return err
		}
		if ended != "" {
			state, reason, note = ForwardUnknown, ended, ""
		}
		out, err = setOutcome(ctx, tx, f, state, reason, note, ForwardSending, ForwardUnknown)
		return err
	})
	return out, err
}

// StopSending runs at start, before any call is served: a forward still
// sending was in flight when the daemon stopped, so it may have reached the
// other machine. It becomes unknown, to settle, never to send again. A
// forward of a pairing that ended takes the end's reason.
func (s *Store) StopSending(ctx context.Context) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		ended, err := column(ctx, tx, `SELECT DISTINCT f.pairing_id FROM forwards f JOIN machines m ON m.pairing_id=f.pairing_id
WHERE f.state='sending' AND m.state IN ('removed','revoked')`)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE forwards SET state='unknown',reason=?,request='',updated_at=? WHERE state='sending'`,
			"The daemon stopped while it sent the request.", now()); err != nil {
			return err
		}
		for _, p := range ended {
			if err := endForwards(ctx, tx, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// UnknownForwards lists the forwards that wait to settle, oldest first, but
// those of kind send and message: their drain settles them.
func (s *Store) UnknownForwards(ctx context.Context) ([]Forward, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE state='unknown' AND kind NOT IN ('send','message') ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Forward
	for rows.Next() {
		f, err := scanForward(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// A RemoteTask is a reference: A's copy of a task another machine committed for one of
// its forwards: the detail at the last version that machine confirmed,
// under the history epoch of the forward.
type RemoteTask struct {
	MachineID   string
	TaskID      string
	ContextID   string
	ForwardID   string
	PairingID   string
	Originator  string
	Key         string
	Epoch       string
	Version     int64
	Detail      json.RawMessage
	ConfirmedAt string
}

const remoteTaskColumns = `r.machine_id,r.task_id,r.context_id,r.forward_id,f.pairing_id,f.originator,COALESCE(f.request_key,''),r.epoch,r.version,r.detail,r.confirmed_at`

func scanRemoteTask(row scanner) (RemoteTask, error) {
	var r RemoteTask
	var detail string
	err := row.Scan(&r.MachineID, &r.TaskID, &r.ContextID, &r.ForwardID, &r.PairingID, &r.Originator, &r.Key, &r.Epoch, &r.Version, &detail, &r.ConfirmedAt)
	r.Detail = json.RawMessage(detail)
	return r, notFound(err)
}

// A Confirmed is a task as another machine answered it: its ids, version
// and detail (JSON), under that machine's history epoch, and the report
// of each attempt the detail carries (JSON, by attempt id).
type Confirmed struct {
	TaskID    string
	ContextID string
	Epoch     string
	Version   int64
	Detail    json.RawMessage
	Reports   map[string]json.RawMessage
}

func (c Confirmed) valid() bool {
	for id, r := range c.Reports {
		if !short(id) || !json.Valid(r) {
			return false
		}
	}
	return short(c.TaskID) && short(c.ContextID) && len(c.Epoch) == 36 && c.Version >= 1 && json.Valid(c.Detail)
}

// CommitControl commits the other machine's receipt of a forward in one
// transaction: the forward becomes committed with the task id, and the
// remote context and the reference are created, or the reference applied
// by version. answer (JSON, or nil) is what a control's receipt answered
// besides the task. An answer under another epoch than the forward's, or than
// the one A accepts for the machine now, is ErrEpoch, and one through a pairing no longer active ErrNotActive; either changes nothing. A forward committed already with the same task is returned.
func (s *Store) CommitControl(ctx context.Context, id string, c Confirmed, answer json.RawMessage) (Forward, error) {
	if !c.valid() || (answer != nil && (!json.Valid(answer) || len(answer) > 64<<10)) {
		return Forward{}, ErrInvalid
	}
	var out Forward
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		if err != nil {
			return err
		}
		if out, err = commitForward(ctx, tx, f, c); err != nil || answer == nil || out.Answer != "" {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE forwards SET answer=? WHERE id=?`, string(answer), f.ID); err != nil {
			return err
		}
		out.Answer = string(answer)
		return nil
	})
	return out, err
}

func commitForward(ctx context.Context, tx *sql.Tx, f Forward, c Confirmed) (Forward, error) {
	switch {
	case f.Kind != ReceiptDelegate && f.TaskID != c.TaskID:
		// A control's receipt is about the task it named.
		return f, ErrConflict
	case f.State == ForwardCommitted && f.TaskID == c.TaskID:
		_, err := applyRemote(ctx, tx, f.MachineID, c)
		return f, err
	case f.State != ForwardSending && f.State != ForwardUnknown:
		return f, ErrConflict
	}
	if c.Epoch != f.Epoch {
		return f, ErrEpoch
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO remote_contexts(machine_id,context_id,pairing_id,originator,created_at) VALUES(?,?,?,?,?)
ON CONFLICT DO NOTHING`, f.MachineID, c.ContextID, f.PairingID, f.Originator, at); err != nil {
		return f, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO remote_tasks(machine_id,task_id,context_id,forward_id,epoch,version,detail,confirmed_at) VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT DO NOTHING`, f.MachineID, c.TaskID, c.ContextID, f.ID, c.Epoch, c.Version, string(c.Detail), at); err != nil {
		return f, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE forwards SET state='committed',task_id=?,reason='',request='',updated_at=? WHERE id=?`, c.TaskID, at, f.ID); err != nil {
		return f, err
	}
	f.State, f.TaskID, f.Reason = ForwardCommitted, c.TaskID, ""
	// applyRemote checks the pairing and the accepted epoch: a receipt
	// that fails them rolls all of this back.
	_, err := applyRemote(ctx, tx, f.MachineID, c)
	return f, err
}

// ApplyRemote applies a read of a referenced task: the same or a newer
// version replaces the detail and confirms it; an older one changes nothing.
// A read under another epoch than the reference's or the accepted one is
// ErrEpoch, and one through a pairing no longer active ErrNotActive: the
// reference stays frozen as it was.
func (s *Store) ApplyRemote(ctx context.Context, machineID string, c Confirmed) (RemoteTask, error) {
	if !c.valid() {
		return RemoteTask{}, ErrInvalid
	}
	var out RemoteTask
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = applyRemote(ctx, tx, machineID, c)
		return err
	})
	return out, err
}

func applyRemote(ctx context.Context, tx *sql.Tx, machineID string, c Confirmed) (RemoteTask, error) {
	r, err := scanRemoteTask(tx.QueryRowContext(ctx, `SELECT `+remoteTaskColumns+` FROM remote_tasks r JOIN forwards f ON f.id=r.forward_id
WHERE r.machine_id=? AND r.task_id=?`, machineID, c.TaskID))
	switch {
	case err != nil:
		return r, err
	case c.Epoch != r.Epoch:
		return r, ErrEpoch
	}
	if err := currentPairing(ctx, tx, r.PairingID, machineID, c.Epoch); err != nil {
		return r, err
	}
	if c.Version < r.Version {
		return r, nil
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `UPDATE remote_tasks SET version=?,detail=?,confirmed_at=? WHERE machine_id=? AND task_id=?`,
		c.Version, string(c.Detail), at, machineID, c.TaskID); err != nil {
		return r, err
	}
	// Reports are kept per attempt: a newer read replaces an attempt's
	// report, and never removes another attempt's.
	for attempt, report := range c.Reports {
		if err := keepRemoteReport(ctx, tx, machineID, c.TaskID, attempt, c.Version, report); err != nil {
			return r, err
		}
	}
	r.Version, r.Detail, r.ConfirmedAt = c.Version, c.Detail, at
	return r, nil
}

// currentPairing checks, where an answer of another machine is written,
// that the pairing it came through is still active, with that machine's
// id, and that epoch is the one A accepts for it now: an answer that
// arrives after a removal, a revocation or a history change applies
// nothing (ErrNotActive, ErrEpoch).
func currentPairing(ctx context.Context, tx *sql.Tx, pairingID, machineID, epoch string) error {
	var state, machine, accepted string
	if err := tx.QueryRowContext(ctx, `SELECT state,machine_id,accepted_epoch FROM machines WHERE pairing_id=?`, pairingID).
		Scan(&state, &machine, &accepted); err != nil {
		return notFound(err)
	}
	switch {
	case state != "active":
		return ErrNotActive
	case machine != machineID || accepted != epoch:
		return ErrEpoch
	}
	return nil
}

// RemoteTasks returns the references with task id taskID that belong to
// the originator, on any machine.
func (s *Store) RemoteTasks(ctx context.Context, originator, taskID string) ([]RemoteTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+remoteTaskColumns+` FROM remote_tasks r JOIN forwards f ON f.id=r.forward_id
WHERE r.task_id=? AND f.originator=? ORDER BY r.rowid`, taskID, originator)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteTask
	for rows.Next() {
		r, err := scanRemoteTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// OriginatorRemoteTasks returns the originator's references, at most
// limit, newest first. With open, only those open as their last
// confirmed detail shows them: not ended, ended with a report not
// accepted, or with a request that waits (approvalId or questionId).
func (s *Store) OriginatorRemoteTasks(ctx context.Context, originator string, open bool, limit int) ([]RemoteTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+remoteTaskColumns+` FROM remote_tasks r JOIN forwards f ON f.id=r.forward_id
WHERE f.originator=? AND (NOT ? OR json_extract(r.detail,'$.state') IN ('submitted','working','input-required')
  OR (json_extract(r.detail,'$.report') IS NOT NULL AND COALESCE(json_extract(r.detail,'$.report.acceptedAt'),'')='')
  OR COALESCE(json_extract(r.detail,'$.approvalId'),'')<>'' OR COALESCE(json_extract(r.detail,'$.questionId'),'')<>'')
ORDER BY r.rowid DESC LIMIT ?`, originator, open, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteTask
	for rows.Next() {
		r, err := scanRemoteTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RemoteRequest returns the pairing of the originator's reference whose
// task has the permission request or question id: the last detail
// confirmed names it, or a notice imported about the task did.
// ErrNotFound when none does.
func (s *Store) RemoteRequest(ctx context.Context, originator, id string) (string, error) {
	var pairing string
	err := s.db.QueryRowContext(ctx, `SELECT f.pairing_id FROM remote_tasks r JOIN forwards f ON f.id=r.forward_id
WHERE f.originator=?1 AND (json_extract(r.detail,'$.approvalId')=?2 OR json_extract(r.detail,'$.questionId')=?2
  OR EXISTS(SELECT 1 FROM imported_notices i WHERE i.machine_id=r.machine_id AND i.task_id=r.task_id AND (i.approval_id=?2 OR i.question_id=?2)))
LIMIT 1`, originator, id).Scan(&pairing)
	return pairing, notFound(err)
}

// KeyedForward returns the originator's delegate forward under its own key,
// whatever its digest: a peer task's digest names the machine its forward
// went to, which the caller learns from the forward. A send's or a control's
// forward is no delegate's.
func (s *Store) KeyedForward(ctx context.Context, originator, key string) (Forward, error) {
	if key == "" {
		return Forward{}, ErrNotFound
	}
	return scanForward(s.db.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE originator=? AND request_key=? AND kind='delegate'`,
		originator, key))
}

// RemoteContext returns the pairing of the originator's reference to
// context id on another machine. ErrNotFound when it has none.
func (s *Store) RemoteContext(ctx context.Context, originator, id string) (string, error) {
	var pairing string
	err := s.db.QueryRowContext(ctx, `SELECT pairing_id FROM remote_contexts WHERE originator=? AND context_id=? ORDER BY rowid DESC LIMIT 1`,
		originator, id).Scan(&pairing)
	return pairing, notFound(err)
}

// RemoteTaskOf returns the reference a committed forward made.
func (s *Store) RemoteTaskOf(ctx context.Context, forwardID string) (RemoteTask, error) {
	return scanRemoteTask(s.db.QueryRowContext(ctx, `SELECT `+remoteTaskColumns+` FROM remote_tasks r JOIN forwards f ON f.id=r.forward_id
WHERE r.forward_id=?`, forwardID))
}

// AdoptEpoch makes epoch the history epoch A accepts for an active pairing,
// when the other machine's health first shows it. Forwards and references of
// the old one stay as they are: frozen in their history. Its queued forwards
// were never sent, so they are refused, told, and the other machine's old
// history is not touched.
func (s *Store) AdoptEpoch(ctx context.Context, pairingID, epoch string) error {
	if len(epoch) != 36 {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE machines SET accepted_epoch=?,updated_at=? WHERE pairing_id=? AND state='active' AND accepted_epoch<>?1`,
			epoch, now(), pairingID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		_, err = refuseQueued(ctx, tx, `pairing_id=?`, pairingID, EpochChangedUnsent)
		return err
	})
}

// keepRemoteReport keeps a remote attempt's report at version: a report
// kept at a newer version stays.
func keepRemoteReport(ctx context.Context, tx *sql.Tx, machineID, taskID, attemptID string, version int64, report []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO remote_reports(machine_id,task_id,attempt_id,version,report) VALUES(?,?,?,?,?)
ON CONFLICT(machine_id,attempt_id) DO UPDATE SET version=excluded.version,report=excluded.report WHERE excluded.version>=remote_reports.version`,
		machineID, taskID, attemptID, version, string(report))
	return err
}

// PairingEndedNote is the delivery note of a copy to another machine that was
// open when its pairing ended.
func PairingEndedNote(machine string) string {
	return "The pairing with machine " + machine + " ended before the message was acknowledged. It may have been read there."
}

// PairingEnded reports whether a copy to another machine became undeliverable
// because its pairing ended, not because its recipient ended there.
func (m PeerMessage) PairingEnded() bool {
	return m.Remote == RemoteTo && m.State == MessageUndeliverable && m.DeliveryNote == PairingEndedNote(m.Machine)
}

// pairingEnded settles, in the transaction that ends a pairing (removed or
// revoked), what still waited on it: nothing comes back through an ended
// pairing (imports, settles and reads need it active), so a wait would last
// forever. An unknown forward stays unknown, with a reason that says so; its
// owner can check that machine. A forward still sending is left to its call:
// forwardUpdate fences that call's outcome, and a settle's, to the same. A
// copy of a message that was not acknowledged (queued or delivered, not
// refused) becomes undeliverable (it may have been read there), with
// PairingEndedNote, and its sender gets one undeliverable notice. It returns
// how many copies it ended.
func pairingEnded(ctx context.Context, tx *sql.Tx, pairingID string) (int, error) {
	// Its queued forwards were never sent: refused and told first, so their
	// copies are not taken as maybe read.
	if _, err := refuseQueued(ctx, tx, `pairing_id=?`, pairingID, PairingEndedUnsent); err != nil {
		return 0, err
	}
	if err := endForwards(ctx, tx, pairingID); err != nil {
		return 0, err
	}
	at := now()
	// An executor sender has no notice stream: its context's originator is
	// told.
	rows, err := tx.QueryContext(ctx, `SELECT m.id,COALESCE(m.machine,''),COALESCE(s.originator,c.route,c.originator,'') FROM forwards f
JOIN peer_messages m ON m.id=f.message_id LEFT JOIN agents s ON s.handle=m.sender LEFT JOIN contexts c ON s.kind='executor' AND c.id=s.native_key
WHERE f.pairing_id=? AND f.kind='send' AND m.remote='to' AND m.state IN ('queued','delivered') ORDER BY m.sequence`, pairingID)
	if err != nil {
		return 0, err
	}
	type open struct{ id, machine, sender string }
	var list []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.machine, &o.sender); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, o := range list {
		if _, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state='undeliverable',delivery_note=?,updated_at=? WHERE id=?`,
			PairingEndedNote(o.machine), at, o.id); err != nil {
			return 0, err
		}
		if o.sender == "" {
			continue
		}
		if err := notifyMessage(ctx, tx, o.sender, NoticeUndeliverable, o.id); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// EndedReason is the reason of a forward whose pairing with machine ended
// while its outcome was not known.
func EndedReason(machine string) string {
	return "The pairing with machine " + machine + " ended. This forward stays unknown; its owner can check that machine."
}

// endedReason is EndedReason for the pairing that pairingQuery (one
// argument) selects, "" while that pairing has not ended.
func endedReason(ctx context.Context, tx *sql.Tx, pairingQuery string, arg any) (string, error) {
	var name, state string
	err := tx.QueryRowContext(ctx, `SELECT name,state FROM machines WHERE pairing_id=(`+pairingQuery+`)`, arg).Scan(&name, &state)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && state != "removed" && state != "revoked") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return EndedReason(name), nil
}

// endForwards gives the unknown forwards of an ended pairing its reason.
func endForwards(ctx context.Context, tx *sql.Tx, pairingID string) error {
	reason, err := endedReason(ctx, tx, `SELECT ?`, pairingID)
	if err != nil || reason == "" {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE forwards SET reason=?,updated_at=? WHERE pairing_id=? AND state='unknown'`, reason, now(), pairingID)
	return err
}
