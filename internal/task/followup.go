package task

import (
	"context"
	"database/sql"
	"errors"
)

// FollowUpControl is a queued message that waits while its task's own turn
// runs: an originator's followUp, which the service hands to the host before
// it acknowledges the message, or a sibling's message or a refusal from
// Cuejack that is not being steered; the driver hands each over on each
// step. The host shows it to the executor in place of a first report.
type FollowUpControl struct {
	Message Message
	TaskID  string
	Attempt string
	// Session and Incarnation name the host of that turn.
	Session     string
	Incarnation string
	// Files are the message's file uses, loaded with it.
	Files []FileUse
}

// followUpQuery selects the queued messages to hold for a task whose current
// attempt runs with no interrupt or cancel asked, with that attempt and its
// session: the originator's followUps, and the messages from a sibling or
// from Cuejack with no steer in flight. The originator's steer, its queue
// fallback and its interrupt are not held.
func followUpQuery(where string) string {
	cur := `FROM tasks t JOIN attempts a ON a.id=t.current_attempt JOIN sessions s ON s.id=a.session_id WHERE t.id=messages.task_id`
	return `SELECT ` + messageColumns + `,(SELECT a.id ` + cur + `),(SELECT s.id ` + cur + `),(SELECT COALESCE(s.incarnation,'') ` + cur + `)
FROM messages WHERE state='queued' AND (when_busy='followUp' AND ` + byOriginator + `
OR (sender IS NOT NULL OR from_cuejack=1) AND COALESCE(steer,'queued')='queued') AND EXISTS(SELECT 1 FROM tasks t
JOIN attempts a ON a.id=t.current_attempt WHERE t.id=messages.task_id AND a.phase='running' AND a.interrupt_requested=0 AND t.cancel_requested=0) AND ` + where
}

// followUps lists the session's followUps to hand to the host, oldest
// first.
func (s *Store) followUps(ctx context.Context, sessionID string) ([]FollowUpControl, error) {
	return s.scanFollowUps(ctx, followUpQuery(`task_id IN (SELECT a.task_id FROM attempts a JOIN tasks t ON t.id=a.task_id AND t.current_attempt=a.id WHERE a.session_id=?) ORDER BY sequence`), sessionID)
}

// FollowUpToHold returns message id as a followUp to hand to its host; ok is
// false when it is not one now.
func (s *Store) FollowUpToHold(ctx context.Context, id string) (fu FollowUpControl, ok bool, err error) {
	list, err := s.scanFollowUps(ctx, followUpQuery(`id=?`), id)
	if err != nil || len(list) == 0 {
		return FollowUpControl{}, false, err
	}
	return list[0], true, nil
}

func (s *Store) scanFollowUps(ctx context.Context, query string, args ...any) ([]FollowUpControl, error) {
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FollowUpControl
	for rows.Next() {
		var fu FollowUpControl
		m, err := scanMessage(withExtra{rows, []any{&fu.Attempt, &fu.Session, &fu.Incarnation}})
		if err != nil {
			return nil, err
		}
		fu.Message, fu.TaskID = m, m.TaskID
		out = append(out, fu)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ids := make([]string, len(out))
	for i, fu := range out {
		ids[i] = fu.Message.ID
	}
	uses, err := usesOf(ctx, s.db, OwnerMessage, ids...)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Files = uses[out[i].Message.ID]
	}
	return out, nil
}

// NoteFollowUp records what became of handing a queued message to its host at
// admission; a message no longer queued keeps its note.
func (s *Store) NoteFollowUp(ctx context.Context, id, note string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE messages SET delivery_note=? WHERE id=? AND state='queued'`, clipText(note, 1024), id)
		return err
	})
}

// followUpsShown applies the host's record that a refused report of a showed
// these followUps to the executor: each queued one of a's task is sent with
// a, so no later turn carries it and the task's end does not drop it. A
// repeat, or a message no longer queued, changes nothing.
func followUpsShown(ctx context.Context, tx *sql.Tx, a Attempt, ids []string) error {
	for _, id := range ids {
		m, err := messageWhere(ctx, tx, `id=?`, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if m.TaskID != a.TaskID || m.State != "queued" {
			continue
		}
		note := "Shown to the executor when it called task_done in attempt " + a.ID + ": the report was not recorded, so the executor handles the message first."
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='sent',attempt_id=?,delivery_note=? WHERE id=? AND state='queued'`, a.ID, note, m.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, m.TaskID, a.ID, "message.followup.shown", m.ID); err != nil {
			return err
		}
	}
	return nil
}

// withExtra scans a message row followed by more columns.
type withExtra struct {
	scanner
	extra []any
}

func (w withExtra) Scan(dest ...any) error { return w.scanner.Scan(append(dest, w.extra...)...) }
