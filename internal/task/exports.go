package task

import (
	"context"
	"database/sql"
)

// The machine that runs another machine's work (B) exports the notices of
// each link handle as one stream per grant and history epoch: the link_export
// trigger numbers every notice routed to a link in the transaction of the
// notice, so the stream has no hole; the other machine pulls it in order and
// acknowledges the prefix it committed. Nothing is pruned.

// An Export is one notice of a link's stream.
type Export struct {
	Sequence   int64
	NoticeID   string
	Kind       string
	TaskID     string
	AttemptID  string
	ApprovalID string
	QuestionID string
	Detail     string
	CreatedAt  string
	// MessageID names the message of a state change (kind state), which
	// has no task.
	MessageID string
}

// An ExportPage is a bounded, ordered page of a link's stream under the
// epoch, with the prefix acknowledged so far and the last sequence.
type ExportPage struct {
	Epoch   string
	Exports []Export
	Acked   int64
	Last    int64
}

// approvalSummary is what an approval notice's call will do: its tool call's
// detail, else its title.
const approvalSummary = `(SELECT COALESCE(NULLIF(json_extract(tool_call,'$.detail'),''),json_extract(tool_call,'$.title')) FROM approvals WHERE id=n.approval_id)`

// exportDetail is a notice's detail on the wire; an approval notice's is its
// approval's summary, so the importer shows it with no wire change.
const exportDetail = `CASE WHEN n.kind='approval' THEN COALESCE(` + approvalSummary + `,n.detail) ELSE n.detail END`

// LinkExports reads the grant's stream after sequence after, at most limit
// notices in order, in one transaction that checks the epoch first:
// another epoch is ErrEpoch, quarantine ErrQuarantine.
func (s *Store) LinkExports(ctx context.Context, grant, epoch string, after int64, limit int) (ExportPage, error) {
	if !short(grant) || len(epoch) != 36 || after < 0 || limit < 1 || limit > pageSize {
		return ExportPage{}, ErrInvalid
	}
	out := ExportPage{Epoch: epoch, Exports: []Export{}}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkEpoch(ctx, tx, epoch); err != nil {
			return err
		}
		var err error
		if out.Acked, out.Last, err = streamPrefix(ctx, tx, grant, epoch); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT e.sequence,n.id,n.kind,COALESCE(n.task_id,''),COALESCE(n.attempt_id,''),COALESCE(n.approval_id,''),
COALESCE(n.question_id,''),`+exportDetail+`,n.created_at,COALESCE(n.message_id,'') FROM link_exports e JOIN notices n ON n.id=e.notice_id
WHERE e.grant_id=? AND e.epoch=? AND e.sequence>? ORDER BY e.sequence LIMIT ?`, grant, epoch, after, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Export
			if err := rows.Scan(&e.Sequence, &e.NoticeID, &e.Kind, &e.TaskID, &e.AttemptID, &e.ApprovalID, &e.QuestionID, &e.Detail, &e.CreatedAt, &e.MessageID); err != nil {
				return err
			}
			out.Exports = append(out.Exports, e)
		}
		return rows.Err()
	})
	return out, err
}

// streamPrefix is the grant's acknowledged prefix and last sequence under
// the epoch.
func streamPrefix(ctx context.Context, q querier, grant, epoch string) (acked, last int64, _ error) {
	err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT sequence FROM link_acks WHERE grant_id=?1 AND epoch=?2),0),
COALESCE((SELECT max(sequence) FROM link_exports WHERE grant_id=?1 AND epoch=?2),0)`, grant, epoch).Scan(&acked, &last)
	return acked, last, err
}

// AckExports records that the other machine committed the grant's stream
// through sequence through under the epoch, in one transaction that checks
// the epoch first. The prefix never moves back; one past the last
// exported sequence is ErrInvalid. The acknowledged notices are acked on
// this machine too. It returns the prefix now acknowledged.
func (s *Store) AckExports(ctx context.Context, grant, epoch string, through int64) (int64, error) {
	if !short(grant) || len(epoch) != 36 || through < 0 {
		return 0, ErrInvalid
	}
	var out int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkEpoch(ctx, tx, epoch); err != nil {
			return err
		}
		acked, last, err := streamPrefix(ctx, tx, grant, epoch)
		if err != nil {
			return err
		}
		if through > last {
			return ErrInvalid
		}
		out = max(acked, through)
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO link_acks(grant_id,epoch,sequence,updated_at) VALUES(?,?,?,?)
ON CONFLICT(grant_id,epoch) DO UPDATE SET sequence=excluded.sequence,updated_at=excluded.updated_at WHERE excluded.sequence>link_acks.sequence`,
			grant, epoch, out, at); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE notices SET acked_at=? WHERE acked_at IS NULL AND id IN
(SELECT notice_id FROM link_exports WHERE grant_id=? AND epoch=? AND sequence<=?)`, at, grant, epoch, out)
		return err
	})
	return out, err
}

// LinkStream is a grant's stream under this machine's epoch now: its last
// sequence and the prefix the other machine acknowledged.
func (s *Store) LinkStream(ctx context.Context, grant string) (acked, last int64, _ error) {
	var epoch string
	if err := s.db.QueryRowContext(ctx, `SELECT history_epoch FROM federation WHERE id=1`).Scan(&epoch); err != nil {
		return 0, 0, err
	}
	return streamPrefix(ctx, s.db, grant, epoch)
}
