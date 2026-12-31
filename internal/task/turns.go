package task

import (
	"context"
	"database/sql"
	"errors"
)

// TurnEnding is the note every view gives a task that ended with a report
// while its attempt's turn still runs.
const TurnEnding = "reported; the turn is ending"

// settledPhases are the phases of Attempt.Settled, in SQL; unsettledSQL is
// an attempt a whose turn still occupies its session.
const (
	settledPhases = `('ended','cancelled','interrupted','resolved','unsent')`
	unsettledSQL  = `a.phase NOT IN ` + settledPhases
)

// TurnNote is the one classification of the report-before-turn-end window:
// TurnEnding for a completed or failed task whose current attempt, in phase,
// is a live turn, else "".
func TurnNote(state, phase string) string {
	if (state == Completed || state == Failed) && (phase == PhaseRunning || phase == PhaseCancelling) {
		return TurnEnding
	}
	return ""
}

// turnNote reads TurnNote for task t's current attempt.
func turnNote(ctx context.Context, q querier, t Task) (string, error) {
	if (t.State != Completed && t.State != Failed) || t.AttemptID == "" {
		return "", nil
	}
	var phase string
	err := q.QueryRowContext(ctx, `SELECT phase FROM attempts WHERE id=?`, t.AttemptID).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return TurnNote(t.State, phase), err
}

// openTurn is the first task whose attempt has a turn that has not ended
// in a session of a context of workspace id, with its TurnNote; "" for
// none.
func openTurn(ctx context.Context, q querier, id string) (taskID, note string, _ error) {
	var state, phase string
	var current bool
	err := q.QueryRowContext(ctx, `SELECT `+publicTask+`,t.state,a.phase,a.id=COALESCE(t.current_attempt,'') FROM attempts a JOIN tasks t ON t.id=a.task_id
JOIN sessions s ON s.id=a.session_id JOIN contexts c ON c.id=s.context_id WHERE c.workspace_id=? AND `+unsettledSQL+` ORDER BY a.sequence LIMIT 1`, id).
		Scan(&taskID, &state, &phase, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err == nil && current {
		note = TurnNote(state, phase)
	}
	return taskID, note, err
}

// turnWait is the sentence that says task id's turn has not ended, with
// its TurnNote when it has one.
func turnWait(id, note string) string {
	if note != "" {
		return "Task " + id + " " + note + "."
	}
	return "Task " + id + " has a turn that has not ended."
}
