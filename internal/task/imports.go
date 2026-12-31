package task

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/cuejack/cuejack/internal/files"
)

// The delegating machine (A) imports another machine's link stream: in one
// transaction the next contiguous notices with their references, reports and
// local notices, and the cursor; only that prefix is then acknowledged.

// An Imported is one notice of another machine's link stream, with the
// request key that created its task and the task as that machine read it
// for the page.
type Imported struct {
	Sequence int64
	NoticeID string
	Kind     string
	TaskID   string
	// MessageID, instead of a task, names a message whose state changed:
	// Detail is its MessageState.
	MessageID  string
	AttemptID  string
	ApprovalID string
	QuestionID string
	Detail     string
	CreatedAt  string
	Key        string
	// Report is, for a result or update, the report of the attempt it
	// names (JSON), kept as that attempt's report.
	Report json.RawMessage
	// Files are that report's files, in order, held here already (their
	// objects) or recorded ended (Ended): the import makes this machine's
	// own use and copy of each, 7 days from now.
	Files []File
	Task  Confirmed
}

// What became of an imported notice.
const (
	ImportDelivered = "delivered" // a local notice to the forward's originator
	ImportUnmatched = "unmatched" // no forward of this pairing names its task: kept for A's owner
	ImportFrozen    = "frozen"    // its reference is of another history: kept, not applied
	ImportApplied   = "applied"   // a message's state change, applied to this machine's copy
)

// ErrChangedDuplicate: a notice came again with other content, or at
// another sequence. Nothing of the page is committed.
var ErrChangedDuplicate = fmt.Errorf("a notice came again with other content: %w", ErrConflict)

// remoteKinds are the kinds a task notice of another machine may have on
// this one; another kind is kept unmatched.
var remoteKinds = []string{NoticeResult, NoticeUpdate, NoticeIdle, NoticeInterrupted, NoticeUncertain, NoticeResolved, NoticeApproval,
	NoticeQuestion, NoticeCanceled, NoticeDeclined, NoticeDropped, NoticeSibling}

// ImportCursor is the contiguous prefix of the pairing's stream imported
// under epoch.
func (s *Store) ImportCursor(ctx context.Context, pairingID, epoch string) (int64, error) {
	return importCursor(ctx, s.db, pairingID, epoch)
}

func importCursor(ctx context.Context, q querier, pairingID, epoch string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT sequence FROM link_cursors WHERE pairing_id=? AND epoch=?`, pairingID, epoch).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// ImportNotices commits, in one transaction, the notices of the pairing's
// stream under epoch that continue its cursor: each one recorded unique
// per machine and notice id, its task's reference created (from its
// forward, when the receipt has not arrived yet) or applied by version,
// its reports kept per attempt, and a local notice added to the forward's
// originator; then the cursor. A notice at or below the cursor that was
// imported the same is skipped; one that differs, or a notice id imported
// at another sequence, is ErrChangedDuplicate. A gap stops the import
// where it is. The transaction checks first that this ledger is outside
// quarantine (ErrQuarantine) and that the pairing is active, with that
// machine id, under epoch (ErrNotActive, ErrEpoch). It returns the cursor.
func (s *Store) ImportNotices(ctx context.Context, pairingID, machineID, epoch string, items []Imported) (int64, error) {
	if !short(pairingID) || len(machineID) != 36 || len(epoch) != 36 {
		return 0, ErrInvalid
	}
	for _, it := range items {
		if it.Sequence < 1 || !short(it.NoticeID) || len(it.NoticeID) > 64 || !short(it.Kind) || len(it.Kind) > 32 {
			return 0, ErrInvalid
		}
		if it.MessageID != "" {
			// A message's state change carries no task.
			if len(it.MessageID) > 64 || it.TaskID != "" || it.Task.TaskID != "" || len(it.Report) > 0 || len(it.Files) > 0 || len(it.Detail) > 4096 {
				return 0, ErrInvalid
			}
			continue
		}
		if it.Task.TaskID != it.TaskID || it.Task.Epoch != epoch || !it.Task.valid() || (len(it.Report) > 0 && (it.AttemptID == "" || !json.Valid(it.Report))) ||
			(len(it.Files) > 0 && (len(it.Report) == 0 || len(it.Files) > files.MaxFiles)) {
			return 0, ErrInvalid
		}
	}
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b Imported) int { return cmp.Compare(a.Sequence, b.Sequence) })
	var cursor int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if restored, err := restoredIn(ctx, tx); err != nil || restored {
			if err == nil {
				err = ErrQuarantine
			}
			return err
		}
		if err := currentPairing(ctx, tx, pairingID, machineID, epoch); err != nil {
			return err
		}
		var err error
		if cursor, err = importCursor(ctx, tx, pairingID, epoch); err != nil {
			return err
		}
		start := cursor
		for _, it := range items {
			if it.Sequence > cursor+1 {
				break // a gap: the cursor stays before it
			}
			if it.Sequence <= cursor {
				if err := sameImport(ctx, tx, pairingID, machineID, epoch, it); err != nil {
					return err
				}
				continue
			}
			if err := importNotice(ctx, tx, pairingID, machineID, epoch, it); err != nil {
				return err
			}
			cursor = it.Sequence
		}
		if cursor == start {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO link_cursors(pairing_id,epoch,sequence,updated_at) VALUES(?,?,?,?)
ON CONFLICT(pairing_id,epoch) DO UPDATE SET sequence=excluded.sequence,updated_at=excluded.updated_at WHERE excluded.sequence>link_cursors.sequence`,
			pairingID, epoch, cursor, now())
		return err
	})
	return cursor, err
}

// sameImport checks that a notice at or below the cursor is the one
// imported at its sequence: the same machine and the same digest of every
// field the notice cannot change.
func sameImport(ctx context.Context, tx *sql.Tx, pairingID, machineID, epoch string, it Imported) error {
	var machine, digest string
	err := tx.QueryRowContext(ctx, `SELECT machine_id,digest FROM imported_notices WHERE pairing_id=? AND epoch=? AND sequence=?`,
		pairingID, epoch, it.Sequence).Scan(&machine, &digest)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (machine != machineID || digest != it.digest())) {
		return ErrChangedDuplicate
	}
	return err
}

// digest is the canonical digest of the fields a notice keeps for good:
// all but its task's snapshot, which only grows by version.
func (it Imported) digest() string {
	fields := []any{it.Sequence, it.NoticeID, it.Kind, it.TaskID, it.AttemptID, it.ApprovalID, it.QuestionID, it.Detail, it.CreatedAt, it.Key}
	if it.MessageID != "" {
		// Only a message's state change has it.
		fields = append(fields, it.MessageID)
	}
	b, _ := json.Marshal(fields)
	return TokenHash(string(b))
}

// importNotice imports the notice that continues the cursor.
func importNotice(ctx context.Context, tx *sql.Tx, pairingID, machineID, epoch string, it Imported) error {
	var seen int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM imported_notices WHERE machine_id=? AND notice_id=?`, machineID, it.NoticeID).Scan(&seen); err != nil {
		return err
	}
	if seen > 0 {
		return ErrChangedDuplicate
	}
	if it.MessageID != "" {
		outcome, local, err := applyMessageState(ctx, tx, pairingID, epoch, it)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO imported_notices(machine_id,notice_id,pairing_id,epoch,sequence,kind,message_id,context_id,attempt_id,approval_id,
question_id,outcome,local_notice_id,created_at,imported_at,digest) VALUES(?,?,?,?,?,?,?,'','','','',?,?,?,?,?)`, machineID, it.NoticeID, pairingID, epoch,
			it.Sequence, it.Kind, it.MessageID, outcome, local, it.CreatedAt, now(), it.digest())
		return err
	}
	outcome, originator, err := importTask(ctx, tx, pairingID, machineID, epoch, it)
	if err != nil {
		return err
	}
	if outcome == ImportDelivered && len(it.Report) > 0 {
		// The report of the attempt the notice names, in the transaction
		// that moves the cursor; a newer one already kept stays.
		if err := keepRemoteReport(ctx, tx, machineID, it.TaskID, it.AttemptID, it.Task.Version, it.Report); err != nil {
			return err
		}
		if err := importReportFiles(ctx, tx, it.AttemptID, it.Files); err != nil {
			return err
		}
	}
	if outcome == ImportDelivered && !slices.Contains(remoteKinds, it.Kind) {
		outcome = ImportUnmatched
	}
	var local any
	if outcome == ImportDelivered {
		id, err := identifier("ntc_")
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notices(id,originator,kind,fact,machine_id,detail,created_at) VALUES(?,?,?,?,?,?,?)`,
			id, originator, it.Kind, "import:"+machineID+":"+it.NoticeID, machineID, clipText(it.Detail, 4000), now()); err != nil {
			return err
		}
		local = id
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO imported_notices(machine_id,notice_id,pairing_id,epoch,sequence,kind,task_id,context_id,attempt_id,approval_id,
question_id,outcome,local_notice_id,created_at,imported_at,digest) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, machineID, it.NoticeID, pairingID, epoch,
		it.Sequence, it.Kind, it.TaskID, it.Task.ContextID, it.AttemptID, it.ApprovalID, it.QuestionID, outcome, local, it.CreatedAt, now(), it.digest())
	return err
}

// importTask applies the notice's task to its reference and returns the
// originator a local notice goes to. A task without a reference creates
// it from the forward its key names, when that forward of this pairing
// waits for its receipt (the notice came before the reply); else the
// notice is unmatched. A reference of another history, or of another
// pairing, is not applied.
func importTask(ctx context.Context, tx *sql.Tx, pairingID, machineID, epoch string, it Imported) (outcome, originator string, _ error) {
	r, err := scanRemoteTask(tx.QueryRowContext(ctx, `SELECT `+remoteTaskColumns+` FROM remote_tasks r JOIN forwards f ON f.id=r.forward_id
WHERE r.machine_id=? AND r.task_id=?`, machineID, it.TaskID))
	switch {
	case errors.Is(err, ErrNotFound):
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=? AND pairing_id=? AND machine_id=? AND kind='delegate'`,
			it.Key, pairingID, machineID))
		switch {
		case errors.Is(err, ErrNotFound):
			return ImportUnmatched, "", nil
		case err != nil:
			return "", "", err
		case (f.State != ForwardSending && f.State != ForwardUnknown) || f.Epoch != epoch:
			return ImportUnmatched, "", nil
		}
		if _, err := commitForward(ctx, tx, f, it.Task); err != nil {
			return "", "", err
		}
		return ImportDelivered, f.Originator, nil
	case err != nil:
		return "", "", err
	case r.PairingID != pairingID:
		return ImportUnmatched, "", nil
	case r.Epoch != epoch:
		return ImportFrozen, "", nil
	}
	if _, err := applyRemote(ctx, tx, machineID, it.Task); err != nil {
		return "", "", err
	}
	return ImportDelivered, r.Originator, nil
}

// LinkImport is what a pairing imported under an epoch: its cursor and
// how many notices it imported, by outcome.
type LinkImport struct {
	Cursor   int64
	Outcomes map[string]int
}

// Imports reads what the pairing imported under epoch.
func (s *Store) Imports(ctx context.Context, pairingID, epoch string) (LinkImport, error) {
	out := LinkImport{Outcomes: map[string]int{}}
	var err error
	if out.Cursor, err = importCursor(ctx, s.db, pairingID, epoch); err != nil {
		return out, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT outcome,count(*) FROM imported_notices WHERE pairing_id=? AND epoch=? GROUP BY outcome`, pairingID, epoch)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var outcome string
		var n int
		if err := rows.Scan(&outcome, &n); err != nil {
			return out, err
		}
		out.Outcomes[outcome] = n
	}
	return out, rows.Err()
}

// importReportFiles records this machine's own use of each file of another
// machine's report (owner the report's attempt id there, no context, so
// it ends FileTTL from now), in the import's transaction. The list on
// that machine only grows, so the files past those recorded are new: a
// later notice of the same attempt adds only those.
func importReportFiles(ctx context.Context, tx *sql.Tx, attemptID string, fs []File) error {
	if len(fs) == 0 {
		return nil
	}
	var have int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM file_uses WHERE owner_kind=? AND owner_id=?`, OwnerReport, attemptID).Scan(&have); err != nil {
		return err
	}
	if have >= len(fs) {
		return nil
	}
	_, err := insertUses(ctx, tx, OwnerReport, attemptID, "", fs[have:], nil)
	return err
}
