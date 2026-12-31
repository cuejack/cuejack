package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/plan"
)

const attemptColumns = `id,task_id,generation,COALESCE(session_id,''),nonce,text,COALESCE(message_id,''),phase,COALESCE(host_turn,0),
stop_reason,error,idle,COALESCE(resolution,''),COALESCE(resolution_error,''),resolution_asserted,COALESCE(resolution_basis,''),
created_at,COALESCE(ended_at,''),interrupt_requested,COALESCE(delivery,''),COALESCE(turn_id,''),background,background_unknown,after_idle,COALESCE(after_idle_at,''),harness_error,
COALESCE(settings,''),tools_failed,refused`

func scanAttempt(row scanner) (Attempt, error) {
	var a Attempt
	var settings string
	err := row.Scan(&a.ID, &a.TaskID, &a.Generation, &a.SessionID, &a.Nonce, &a.Text, &a.MessageID, &a.Phase, &a.HostTurn,
		&a.StopReason, &a.Error, &a.Idle, &a.Resolution, &a.ResolutionError, &a.ResolutionAsserted, &a.ResolutionBasis,
		&a.CreatedAt, &a.EndedAt, &a.InterruptRequested, &a.Delivery, &a.TurnID, &a.Background, &a.BackgroundUnknown, &a.AfterIdle, &a.AfterIdleAt, &a.HarnessError, &settings,
		&a.ToolsFailed, &a.Refused)
	if err != nil {
		return a, notFound(err)
	}
	a.Settings, err = turnSettings(settings)
	return a, err
}

// turnSettings decodes an attempt's recorded settings; nil for none.
func turnSettings(raw string) (*TurnSettings, error) {
	if raw == "" {
		return nil, nil
	}
	var t TurnSettings
	return &t, json.Unmarshal([]byte(raw), &t)
}

func attemptByID(ctx context.Context, q querier, id string) (Attempt, error) {
	return scanAttempt(q.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE id=?`, id))
}

const sessionColumns = `id,context_id,profile,cwd,COALESCE(incarnation,''),state,journal_cursor,COALESCE(capabilities,''),COALESCE(config,''),
COALESCE(unreachable,''),COALESCE(unreachable_since,''),(SELECT keep_session FROM contexts WHERE contexts.id=sessions.context_id),
cleanup,cleanup_detail,cleanup_tries,harness_seen,retired_at IS NOT NULL`

func scanSession(row scanner) (Session, error) {
	var s Session
	var caps, config, unreachable, since string
	var keep sql.NullBool
	var tries sql.NullInt64
	var seen sql.NullString
	err := row.Scan(&s.ID, &s.ContextID, &s.Profile, &s.Cwd, &s.Incarnation, &s.State, &s.JournalCursor, &caps, &config, &unreachable, &since,
		&keep, &s.Cleanup, &s.CleanupDetail, &tries, &seen, &s.Retired)
	if seen.Valid {
		s.HarnessSeen = &seen.String
	}
	if keep.Valid {
		s.KeepSession = &keep.Bool
	}
	if tries.Valid {
		n := int(tries.Int64)
		s.CleanupTries = &n
	}
	if caps != "" {
		s.Capabilities = []byte(caps)
	}
	if config != "" {
		s.Config = []byte(config)
	}
	s.Unreachable = hostCondition(unreachable, since)
	return s, notFound(err)
}

func hostCondition(reason, since string) *HostCondition {
	if reason == "" {
		return nil
	}
	return &HostCondition{Reason: reason, Since: since}
}

// maxUnreachableReason bounds the recorded reason (bytes, on a rune boundary).
const maxUnreachableReason = 1024

// HostUnreachable records that work has waited since `since` for the
// session's host, which could not be reached, and why. The first since is
// kept and an unchanged reason writes nothing; a new condition is an event
// on the context's latest task. A closed session never takes one: that is a
// no-op, decided in the same transaction. It never changes any task or
// attempt.
func (s *Store) HostUnreachable(ctx context.Context, sessionID, reason string, since time.Time) error {
	if reason == "" {
		return ErrInvalid
	}
	if len(reason) > maxUnreachableReason {
		cut := maxUnreachableReason
		for cut > 0 && !utf8.RuneStart(reason[cut]) {
			cut--
		}
		reason = reason[:cut]
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var contextID, current, state string
		err := tx.QueryRowContext(ctx, `SELECT context_id,COALESCE(unreachable,''),state FROM sessions WHERE id=?`, sessionID).Scan(&contextID, &current, &state)
		if err != nil {
			return notFound(err)
		}
		if state == "closed" || current == reason {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET unreachable=?,unreachable_since=COALESCE(unreachable_since,?) WHERE id=?`,
			reason, Stamp(since), sessionID); err != nil {
			return err
		}
		if current != "" {
			return nil
		}
		return contextEvent(ctx, tx, contextID, "host.unreachable", reason)
	})
}

// Why a host condition ended.
const (
	HostAnswered = "host answered"
	NoWorkWaits  = "no work waits"
	closedEnd    = "session closed"
)

// EndHostCondition clears the session's condition, saying why (HostAnswered
// or NoWorkWaits); without one it does nothing.
func (s *Store) EndHostCondition(ctx context.Context, sessionID, why string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return endHostCondition(ctx, tx, sessionID, why) })
}

// endHostCondition is the one way a condition ends, on every path (the
// driver's, MarkClosed, closing an unstarted session): the fields are
// cleared and one host.unreachable.ended event records why, in tx.
func endHostCondition(ctx context.Context, tx *sql.Tx, sessionID, why string) error {
	var contextID string
	err := tx.QueryRowContext(ctx, `UPDATE sessions SET unreachable=NULL,unreachable_since=NULL WHERE id=? AND unreachable IS NOT NULL
RETURNING context_id`, sessionID).Scan(&contextID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return contextEvent(ctx, tx, contextID, "host.unreachable.ended", why)
}

// Session reads one executor session.
func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	return scanSession(s.queryRow(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id=?`, id))
}

// ActiveSessions lists sessions that are open or closing.
func (s *Store) ActiveSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.query(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE state<>'closed' ORDER BY sequence`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		v, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SessionWanted reports whether a session needs its host now: a task in its
// context is not terminal, a turn is unsettled, a message is queued, a
// question is pending (an answer to relay, or a loss to import when the host
// died), or a close is pending. A wanted host is reconnected or restarted;
// only a pending attempt starts a turn.
func (s *Store) SessionWanted(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.queryRow(ctx, `SELECT
 (SELECT count(*) FROM sessions WHERE id=?1 AND state='closing') +
 (SELECT count(*) FROM questions WHERE session_id=?1 AND state='pending') +
 (SELECT count(*) FROM attempts WHERE session_id=?1 AND phase NOT IN `+settledPhases+`) +
 (SELECT count(*) FROM tasks t JOIN sessions s ON s.context_id=t.context_id WHERE s.id=?1 AND t.state IN ('submitted','working','input-required')) +
 (SELECT count(*) FROM messages m JOIN tasks t ON t.id=m.task_id JOIN sessions s ON s.context_id=t.context_id WHERE s.id=?1 AND m.state='queued')`,
		id).Scan(&n)
	return n > 0, err
}

// SessionOwed reports whether the session owes work now, so its adapter stays
// awake: a close is pending, a question waits, a turn has not settled, a task
// waits for its first turn, or a message is queued. Unlike SessionWanted, an
// open task does not count.
func (s *Store) SessionOwed(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.queryRow(ctx, `SELECT
 (SELECT count(*) FROM sessions WHERE id=?1 AND state='closing') +
 (SELECT count(*) FROM questions WHERE session_id=?1 AND state='pending') +
 (SELECT count(*) FROM attempts WHERE session_id=?1 AND phase NOT IN `+settledPhases+`) +
 (SELECT count(*) FROM tasks t JOIN sessions s ON s.context_id=t.context_id WHERE s.id=?1 AND t.state='submitted') +
 (SELECT count(*) FROM messages m JOIN tasks t ON t.id=m.task_id JOIN sessions s ON s.context_id=t.context_id WHERE s.id=?1 AND m.state='queued')`,
		id).Scan(&n)
	return n > 0, err
}

// SetIncarnation records the host incarnation before the host is prepared, so
// a crash between the two never produces a second incarnation. The first one
// recorded wins and is returned.
func (s *Store) SetIncarnation(ctx context.Context, sessionID, incarnation string) (string, error) {
	var out string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET incarnation=? WHERE id=? AND incarnation IS NULL`, incarnation, sessionID); err != nil {
			return err
		}
		return notFound(tx.QueryRowContext(ctx, `SELECT incarnation FROM sessions WHERE id=?`, sessionID).Scan(&out))
	})
	return out, err
}

// Framing is what a turn's text is built from: the task, whether the turn
// is its brief, the messages it carries oldest first (after the brief, those
// sent before the first turn), and the agents the executor may send to (its
// sibling executors and its originator), fixed when the attempt is made.
type Framing struct {
	Task     Task
	Brief    bool
	Messages []Message
	// Siblings are the executors of the same originator's other open
	// contexts that have a task that has not ended, at most MaxSiblings;
	// MoreSiblings counts the rest. Originator is that originator's roster
	// handle, if it has one.
	Siblings     []Sibling
	MoreSiblings int
	Originator   string
	// References are the tasks of other contexts that a brief turn's task
	// names in referenceTaskIds, in their order, each with its result if
	// it has one. Its task tool reads only tasks of its own workspace;
	// tasks of its own context are already in its conversation.
	References []Reference
	// Setup is the outcome of the workspace's setup script on the context's
	// first turn, when a script was found; nil otherwise.
	Setup *Setup
	// Swarm, on a swarm member's brief turn, names its swarm (SwarmFrame);
	// a member's turns have no Siblings and no Originator.
	Swarm *SwarmFrame
	// Files are the files of the brief, its references and its messages.
	Files FrameFiles
}

// TurnHead is the first two lines of every turn's text: the ids of its task
// and its context.
func TurnHead(taskID, contextID string) string {
	return "Cuejack task: " + taskID + "\nContext: " + contextID
}

// firstTurnSetup is the setup outcome of the context's workspace when the
// context has no attempt yet and the workspace's setup found a script.
func firstTurnSetup(ctx context.Context, tx *sql.Tx, contextID string) (*Setup, error) {
	var any bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attempts a JOIN sessions s ON s.id=a.session_id WHERE s.context_id=?)`,
		contextID).Scan(&any); err != nil || any {
		return nil, err
	}
	w, err := workspaceOf(ctx, tx, contextID)
	if err != nil || w == nil || w.Setup.State == "" || w.Setup.State == SetupNone {
		return nil, err
	}
	return &w.Setup, nil
}

// Reference is a referenced task as a brief turn shows it. Unavailable is
// a task that the holder of the task taking the turn does not hold now: it
// shows nothing else.
type Reference struct {
	TaskID      string
	Unavailable bool
	ContextID   string
	State       string
	Reason      string
	Result      *Result
}

// references reads the tasks of other contexts that t names in
// referenceTaskIds, with the result of each one's current attempt. Each is
// checked against t's holder now, as delegate checks it: a claim since the
// submission can have moved either task.
func references(ctx context.Context, tx querier, t Task) ([]Reference, error) {
	var out []Reference
	for _, id := range t.ReferenceTaskIDs {
		r := Reference{TaskID: id}
		switch err := heldBy(ctx, tx, id, t.Originator); {
		case errors.Is(err, ErrNotFound):
			r.Unavailable = true
			out = append(out, r)
			continue
		case err != nil:
			return nil, err
		}
		var attempt string
		if err := tx.QueryRowContext(ctx, `SELECT context_id,state,COALESCE(reason,''),COALESCE(current_attempt,'') FROM tasks WHERE id=?`, id).
			Scan(&r.ContextID, &r.State, &r.Reason, &attempt); err != nil {
			return nil, err
		}
		if r.ContextID == t.ContextID {
			continue
		}
		var err error
		if r.Result, err = publicReport(ctx, tx, id, r.State, attempt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// References reads the references of task id as its brief turn would read
// them now (references), in one read-only snapshot: the delegate answer
// sizes the reports with them.
func (s *Store) References(ctx context.Context, id string) ([]Reference, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := load(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return references(ctx, tx, t)
}

// Compose builds the text of a turn: the task's brief, or a message to it.
type Compose func(Framing) string

// NextAttempt returns the attempt the session should send now. A pending
// attempt (intent committed, host acknowledgement unknown) is returned again
// with its original nonce, so a resend cannot start a second turn. It returns
// nil when nothing should be sent.
func (s *Store) NextAttempt(ctx context.Context, sessionID string, compose Compose) (out *Attempt, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		ses, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id=?`, sessionID))
		if err != nil {
			return err
		}
		if ses.State != "open" || ses.Incarnation == "" {
			return nil
		}
		a, err := scanAttempt(tx.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE session_id=?
AND phase NOT IN `+settledPhases+` ORDER BY sequence LIMIT 1`, sessionID))
		if err == nil {
			// A pending attempt is resent only while its task still wants it; a
			// cancel is relayed instead and never starts the work first.
			if a.Phase == PhasePending {
				var cancel bool
				if err := tx.QueryRowContext(ctx, `SELECT cancel_requested FROM tasks WHERE id=?`, a.TaskID).Scan(&cancel); err != nil {
					return err
				}
				if !cancel {
					out = &a
				}
			}
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		settings, err := readSettings(ctx, tx)
		if err != nil || !settings.Enabled(ses.Profile) {
			return err
		}
		// A failed adjustment holds new turns until a new one replaces it:
		// running them with other settings would ignore it.
		c, err := contextByID(ctx, tx, ses.ContextID)
		if err != nil || c.AdjustBlocked() {
			return err
		}
		// A task its session's own work holds keeps the session.
		held, err := holderIn(ctx, tx, ses.ContextID)
		if err != nil || held.live {
			return err
		}
		waiting := held.taskID
		var msgs []Message
		if waiting != "" {
			msgs, err = queuedMessages(ctx, tx, waiting)
		} else {
			msgs, err = turnMessages(ctx, tx, ses.ContextID)
		}
		if err != nil {
			return err
		}
		var taskID string
		switch {
		case len(msgs) > 0:
			taskID = msgs[0].TaskID
		case waiting != "":
			return nil
		default:
			err = tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE context_id=? AND state='submitted' AND cancel_requested=0
ORDER BY sequence LIMIT 1`, ses.ContextID).Scan(&taskID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		t, err := load(ctx, tx, taskID)
		if err != nil {
			return err
		}
		// A restored ledger starts no turn of a machine link's task until its
		// owner releases the quarantine.
		if IsLink(t.Originator) {
			if restored, err := restoredIn(ctx, tx); err != nil || restored {
				return err
			}
		}
		// This transaction is what makes two sessions' passes start tasks that
		// wait for their workspace one at a time.
		if t.State == Submitted && t.Waiting != "" {
			return nil
		}
		// The name and its provenance are one write.
		name, titled := TaskNamed(t)
		if _, err := tx.ExecContext(ctx, executorTaskNameUpdate,
			name, titled, now(), ses.ContextID); err != nil {
			return err
		}
		frame := Framing{Task: t, Messages: msgs, Brief: len(msgs) == 0}
		if frame.Brief {
			// Messages sent before the first turn go with the brief.
			if msgs, err = queuedMessages(ctx, tx, t.ID); err != nil {
				return err
			}
			frame.Messages = msgs
			if frame.References, err = references(ctx, tx, t); err != nil {
				return err
			}
		}
		// A member's brief turn names its swarm from the stored roster; a
		// member has no open-sibling list and no originator handle.
		parent, err := memberParent(ctx, tx, ses.ContextID)
		if err != nil {
			return err
		}
		switch {
		case parent != "" && frame.Brief:
			if frame.Swarm, err = swarmFrame(ctx, tx, parent, ses.ContextID); err != nil {
				return err
			}
			// The swarm's references go with each member's first brief,
			// read with the parent's holder (swarmReferences).
			refs, err := swarmReferences(ctx, tx, parent)
			if err != nil {
				return err
			}
			frame.References = append(frame.References, refs...)
		case parent == "":
			if frame.Siblings, frame.MoreSiblings, frame.Originator, err = siblings(ctx, tx, ses.ContextID); err != nil {
				return err
			}
		}
		if frame.Setup, err = firstTurnSetup(ctx, tx, ses.ContextID); err != nil {
			return err
		}
		if frame.Brief {
			// The references' files are bound now, with the reports and
			// holders this brief shows.
			if err := bindReferences(ctx, tx, t.ID, ses.ContextID, frame.References); err != nil {
				return err
			}
		}
		if frame.Files, err = frameFiles(ctx, tx, t, frame.Brief, frame.References, frame.Messages); err != nil {
			return err
		}
		turnFiles := []string{}
		frame.Files.shown = &turnFiles
		next := Attempt{TaskID: t.ID, Generation: t.Generation, SessionID: ses.ID, Text: compose(frame), Phase: PhasePending, CreatedAt: now()}
		if next.ID, err = identifier("att_"); err != nil {
			return err
		}
		if next.Nonce, err = identifier("n_"); err != nil {
			return err
		}
		var messageID any
		if !frame.Brief && len(msgs) > 0 {
			messageID, next.MessageID = msgs[0].ID, msgs[0].ID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,message_id,phase,created_at,files)
VALUES(?,?,?,?,?,?,?,?,?,?)`, next.ID, next.TaskID, next.Generation, next.SessionID, next.Nonce, next.Text, messageID, next.Phase, next.CreatedAt, jsonList(turnFiles)); err != nil {
			return err
		}
		if frame.Brief {
			// A routine's first run is its brief.
			if err := bindInitial(ctx, tx, t.ID, next.ID); err != nil {
				return err
			}
		}
		ids := make([]string, len(msgs))
		for i, m := range msgs {
			ids[i] = m.ID
			if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='sent',attempt_id=? WHERE id=? AND state='queued'`, next.ID, m.ID); err != nil {
				return err
			}
		}
		if err := stateChanged(tx.ExecContext(ctx, `UPDATE tasks SET state='working',reason=NULL,current_attempt=?,latest_plan=NULL,
plan_revision=plan_revision+(latest_plan IS NOT NULL),updated_at=? WHERE id=? AND `+notEnded, next.ID, now(), t.ID)); err != nil {
			return err
		}
		var detail string
		switch len(ids) {
		case 0:
		case 1:
			detail = "message " + ids[0]
		default:
			detail = "messages " + strings.Join(ids, ", ")
		}
		if frame.Brief {
			detail = strings.TrimSuffix("brief, "+detail, ", ")
		}
		if err := event(ctx, tx, t.ID, next.ID, "attempt.created", detail); err != nil {
			return err
		}
		// The new turn invalidates waits the originator has not read yet.
		if err := supersede(ctx, tx, t.ID, NoticeIdle, NoticeInterrupted, NoticeResolved); err != nil {
			return err
		}
		out = &next
		return nil
	})
	return out, err
}

// MaxTurnText bounds the message text one turn carries, with the lines
// that name the messages' files; a turn always takes at least one message,
// and the rest wait for the next turn.
const MaxTurnText = 512 << 10

// turnMessages chooses the messages the context's next turn carries: the
// queued messages of one task that can take a turn (the task of the oldest
// queued interrupt message, else of the oldest queued message), within
// MaxTurnText. Interrupt messages are chosen first, so the message that ended
// a turn is always in the next one; the turn shows them oldest first.
func turnMessages(ctx context.Context, tx *sql.Tx, contextID string) ([]Message, error) {
	var taskID string
	// A steer in flight is the host's until it answers: it may already be in
	// the executor's turn, so no next turn carries it meanwhile.
	err := tx.QueryRowContext(ctx, `SELECT m.task_id FROM messages m JOIN tasks t ON t.id=m.task_id
WHERE t.context_id=? AND m.state='queued' AND COALESCE(m.steer,'')<>'pending' AND t.state IN ('working','input-required') AND COALESCE(t.reason,'')<>'owner-resolution'
AND t.cancel_requested=0 ORDER BY m.when_busy='interrupt' DESC, m.sequence LIMIT 1`, contextID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return queuedMessages(ctx, tx, taskID)
}

// queuedMessages chooses the queued messages of one task that its next turn
// carries, within MaxTurnText: interrupt messages first, then the others
// in order up to the first that does not fit; the turn shows them oldest
// first. A steer in flight is not queued for this.
func queuedMessages(ctx context.Context, tx *sql.Tx, taskID string) ([]Message, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,task_id,text,when_busy,state,COALESCE(sender,''),from_cuejack,COALESCE(thread_id,''),hop,created_at,`+senderMember+` FROM messages
WHERE task_id=? AND state='queued' AND COALESCE(steer,'')<>'pending' ORDER BY sequence`, taskID)
	if err != nil {
		return nil, err
	}
	var queued []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.TaskID, &m.Text, &m.WhenBusy, &m.State, &m.Sender, &m.FromCuejack, &m.Thread, &m.Hop, &m.CreatedAt, &m.SenderMember); err != nil {
			rows.Close()
			return nil, err
		}
		queued = append(queued, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A message costs its text and the lines that name its files: the
	// turn's text carries both, and the host journals that text.
	ids := make([]string, len(queued))
	for i, m := range queued {
		ids[i] = m.ID
	}
	uses, err := usesOf(ctx, tx, OwnerMessage, ids...)
	if err != nil {
		return nil, err
	}
	take := make([]bool, len(queued))
	size, n := 0, 0
	for _, interrupts := range []bool{true, false} {
		for i, m := range queued {
			if (m.WhenBusy == Interrupt) != interrupts {
				continue
			}
			cost := len(m.Text) + len(FileLines(uses[m.ID], true))
			// The first that does not fit ends the group: a newer message
			// never goes ahead of an older one of the same kind.
			if n > 0 && size+cost > MaxTurnText {
				break
			}
			take[i], size, n = true, size+cost, n+1
		}
	}
	out := make([]Message, 0, n)
	for i, m := range queued {
		if take[i] {
			out = append(out, m)
		}
	}
	return out, nil
}

// PendingAttempt returns the session's attempt whose prompt is committed but
// not acknowledged by the host, or nil.
func (s *Store) PendingAttempt(ctx context.Context, sessionID string) (*Attempt, error) {
	a, err := scanAttempt(s.queryRow(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE session_id=? AND phase='pending'
ORDER BY sequence LIMIT 1`, sessionID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ContextTitle is the title of the context's first task that has one, "" for
// none.
func (s *Store) ContextTitle(ctx context.Context, contextID string) (string, error) {
	var title string
	err := s.queryRow(ctx, `SELECT title FROM tasks WHERE context_id=? AND title<>'' ORDER BY sequence LIMIT 1`, contextID).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return title, err
}

func prompted(ctx context.Context, tx *sql.Tx, attemptID string, turn int) error {
	res, err := tx.ExecContext(ctx, `UPDATE attempts SET phase='running',host_turn=? WHERE id=? AND phase='pending'`, turn, attemptID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	a, err := attemptByID(ctx, tx, attemptID)
	if err != nil {
		return err
	}
	if err := event(ctx, tx, a.TaskID, a.ID, "attempt.sent", fmt.Sprintf("turn %d", turn)); err != nil {
		return err
	}
	return bindWaitingSteers(ctx, tx, a)
}

func eventForAttempt(ctx context.Context, tx *sql.Tx, attemptID, kind, detail string) error {
	a, err := attemptByID(ctx, tx, attemptID)
	if err != nil {
		return err
	}
	return event(ctx, tx, a.TaskID, a.ID, kind, detail)
}

// MarkUnsent records that the host refused a pending attempt before its intent,
// so the turn never started. The task fails with a daemon result naming the
// refusal; nothing retries it.
func (s *Store) MarkUnsent(ctx context.Context, attemptID, reason string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		a, err := attemptByID(ctx, tx, attemptID)
		if err != nil || a.Phase != PhasePending {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET phase='unsent',error=?,ended_at=? WHERE id=?`, reason, now(), a.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, a.TaskID, a.ID, "attempt.unsent", reason); err != nil {
			return err
		}
		return report(ctx, tx, a, ObservedReport{Outcome: "failed", Summary: "The executor session did not take the turn: " + reason}, "daemon")
	})
}

// ObservedReport is an executor's structured report as journaled by its host.
type ObservedReport struct {
	Outcome   string
	Summary   string
	Branch    string
	Commits   []string
	Checks    []string
	Questions []string
	Late      bool
	// Outputs are the report's typed fields, checked by the host.
	Outputs outputs.Typed
	// Files are the report's files, imported from the host's spool.
	Files []File
}

// ObservedApproval is a permission request, or its end, as journaled.
type ObservedApproval struct {
	HostID   string
	ToolCall json.RawMessage
	Options  json.RawMessage
	Request  json.RawMessage
	Outcome  string // selected or cancelled, for a decided request
	OptionID string
	By       string
}

// Observation kinds imported from a host journal.
const (
	ObsPrompt            = "prompt"
	ObsActivity          = "activity"
	ObsName              = "name"
	ObsApproval          = "approval"
	ObsApprovalDecided   = "approval_decided"
	ObsApprovalWithdrawn = "approval_withdrawn"
	ObsApprovalLost      = "approval_lost"
	ObsCancel            = "cancel"
	ObsTurnEnd           = "turn_end"
	ObsStopEvidence      = "stop_evidence"
	ObsIdle              = "idle"
	ObsReport            = "report"
	ObsRecovery          = "recovery"
	ObsResolved          = "resolved"
	ObsPromptCancelled   = "prompt_cancelled"
	ObsClosed            = "closed"
	// ObsCleanup is what became of the harness session after close (Cleanup).
	ObsCleanup      = "cleanup"
	ObsCapabilities = "capabilities"
	ObsSend         = "send"
	ObsSteer        = "steer"
	// ObsFollowUpShown names, in FollowUps, the followUps a refused report
	// showed to the executor.
	ObsFollowUpShown = "followup_shown"
	// ObsReportProcesses counts, in Background, the processes a report's turn
	// started that ran after it.
	ObsReportProcesses = "report_processes"
	// ObsConfig is the session configuration an adapter offered.
	ObsConfig = "config"
	// ObsNote is a timeline line with no state effect.
	ObsNote = "note"
	// ObsSleepStopped is work the executor began on its own that a sleep
	// stopped.
	ObsSleepStopped = "sleep_stopped"
)

// Observation is one host journal record the ledger imports. Turn attributes
// records that carry no attempt id. Line is the record's one-line timeline
// entry, if it has one, and Entry its transcript entry (JSON, at most 64 KiB);
// At is the journal time.
type Observation struct {
	Plan         *plan.Snapshot
	AutoName     *string
	Seq          int64
	Kind         string
	Turn         int
	AttemptID    string
	Line         string
	Entry        json.RawMessage
	At           string
	StopReason   string
	Error        string
	Verdict      string
	Basis        string // resolved: verified or owner-asserted
	Approval     *ObservedApproval
	Question     *ObservedQuestion
	Report       *ObservedReport
	Capabilities json.RawMessage
	// Config holds "configOptions" and "modes" as offered; a missing member
	// keeps the previous value. Any record may carry it (setting answers do).
	Config map[string]json.RawMessage
	// Launch is a setup's settings; the first one imported for a session
	// becomes its context's Launch.
	Launch *ObservedLaunch
	// Send is a message the executor sent through its bridge (siblings.go).
	Send *ObservedSend
	// Steer is the host's answer to a steer (steer.go).
	Steer *ObservedSteer
	// FollowUps are the message ids of ObsFollowUpShown (followup.go).
	FollowUps []string
	// Background counts the processes the host saw outside the adapter's
	// group when an idle turn ended, of those the turn started;
	// BackgroundUnknown says that the host could not list them.
	// HarnessError is the harness's own error the host saw then, one line.
	Background        int
	BackgroundUnknown bool
	HarnessError      string
	// ToolsFailed counts the idle turn's tool calls when every one failed.
	ToolsFailed int
	// Refused: the provider refused the idle turn (a content filter); its
	// message, when it gave one, is HarnessError.
	Refused bool
	// Limit is what a turn end proved about its provider's limits; nil when it
	// proved nothing.
	Limit *ObservedLimit
	// Settings are the settings a setup or a next-turn adjustment left in
	// effect, as the host journaled them.
	Settings *ObservedSettings
	// Wakes is a wakes record (ObsWakes; task-background.md).
	Wakes *ObservedWakes
	// HarnessSession: the record says the adapter created or loaded the
	// harness session.
	HarnessSession bool
	// Cleanup is CleanupDeleted, CleanupKept or CleanupPending (ObsCleanup),
	// as the host's typed record says, with its display text in Error; AutoTry
	// that the record ends an automatic delete try.
	Cleanup string
	AutoTry bool
	// Usage is the token usage of a turn end (ObsTurnEnd); nil when its host
	// captured none.
	Usage *ObservedUsage
}

// ObservedSettings are settings the host journaled in effect, those it
// could not confirm, and the adjustment revision they applied (0: none, the
// previous one stands).
type ObservedSettings struct {
	Effective  map[string]string `json:"effective"`
	Unverified []string          `json:"unverified,omitempty"`
	Revision   int64             `json:"revision,omitempty"`
	// ByHarness lists the settings the adapter changed by itself since Cuejack
	// last applied them.
	ByHarness []string `json:"byHarness,omitempty"`
	// ModelName is the display name the session's own options gave the
	// model in effect when the host reported it ("Opus 5.5" for "opus");
	// a report without options keeps the previous name while the model is
	// unchanged.
	ModelName string `json:"modelName,omitempty"`
	// Cleared maps the speed revision Revision cleared for its model; it is
	// written into the revision's override on import. Before and Requested are
	// the revision's baseline and request, from which its side effects are
	// recorded on import.
	Cleared   map[string]string `json:"-"`
	Before    map[string]string `json:"-"`
	Requested map[string]string `json:"-"`
	// Origins maps each setting at its target to the request that set it, as
	// the record that set the session's targets last stated them
	// (OriginsStated). Nil when no record stated them.
	Origins       map[string]TargetOrigin `json:"origins"`
	OriginsStated bool                    `json:"-"`
}

// Import applies host journal records [from, next) in one transaction and
// advances the session's cursor to next. from must equal the stored cursor,
// so a page is applied exactly once; records naming attempts this ledger never
// created are skipped.
func (s *Store) Import(ctx context.Context, sessionID string, from, next int64, obs []Observation) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		return importPage(ctx, tx, SessionPage{SessionID: sessionID, From: from, Next: next, Obs: obs})
	})
}

// importPage is one session's page inside a transaction: the cursor moves from
// the stored value, then each record is applied.
func importPage(ctx context.Context, tx *sql.Tx, p SessionPage) error {
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET journal_cursor=? WHERE id=? AND journal_cursor=?`, p.Next, p.SessionID, p.From)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	for _, o := range p.Obs {
		if err := apply(ctx, tx, p.SessionID, o); err != nil {
			return fmt.Errorf("journal seq %d (%s): %w", o.Seq, o.Kind, err)
		}
	}
	return nil
}

// importCleanup is the cleanup transition of a host record.
func importCleanup(ctx context.Context, tx *sql.Tx, sessionID string, o Observation) error {
	switch o.Cleanup {
	case CleanupDeleted, CleanupKept, CleanupPending:
	default:
		return ErrInvalid
	}
	try := 0
	if o.AutoTry {
		try = 1
	}
	// SQLite evaluates each SET expression on the row before the update.
	_, err := tx.ExecContext(ctx, `UPDATE sessions SET cleanup_tries=cleanup_tries+?1,
cleanup=CASE WHEN ?2='pending' AND cleanup_tries+?1>=?3 THEN 'kept' ELSE ?2 END,cleanup_detail=?4
WHERE id=?5 AND cleanup<>'deleted'`, try, o.Cleanup, AutoDeleteTries, clipText(strings.ToValidUTF8(o.Error, ""), 1000), sessionID)
	return err
}

// CleanupReview lists the closed sessions of contexts that recorded false
// whose harness session is not deleted and that are retired or whose cleanup
// the ledger does not know (an unknown try count, or a kept one with unknown
// harness_seen): what the owner's purge listing reviews.
func (s *Store) CleanupReview(ctx context.Context) ([]Session, error) {
	return s.sessions(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE state='closed' AND cleanup<>'deleted'
AND (SELECT keep_session FROM contexts WHERE contexts.id=sessions.context_id) IS 0
AND (retired_at IS NOT NULL OR cleanup_tries IS NULL OR (cleanup='kept' AND harness_seen IS NULL)) ORDER BY sequence`)
}

// harnessFact is the one writer of harness_seen: it takes an imported
// observation, never a value.
func harnessFact(ctx context.Context, tx *sql.Tx, sessionID string, o Observation) error {
	var err error
	switch {
	case o.HarnessSession:
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET harness_seen=? WHERE id=? AND harness_seen IS NOT ?`, HarnessSeenCreated, sessionID, HarnessSeenCreated)
	case o.Kind == ObsClosed:
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET harness_seen=? WHERE id=? AND harness_seen=''`, HarnessSeenNone, sessionID)
	}
	return err
}

// ReconcileCleanup fills what the ledger does not know of a session's imported
// history by replaying the observations of the journal's records up to the
// ledger's cursor, which its imports already applied: their cleanup records
// (ObsCleanup), their closed record (ObsClosed) and their session records
// (HarnessSession), in order. The caller passes them only when the journal
// continues the imported history. It is fenced by the cursor: a cursor that
// moved is ErrConflict and changes nothing.
func (s *Store) ReconcileCleanup(ctx context.Context, sessionID string, cursor int64, history []Observation) error {
	for _, o := range history {
		if o.Kind != ObsCleanup && o.Kind != ObsClosed && !o.HarnessSession {
			return ErrInvalid
		}
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var at int64
		var tries sql.NullInt64
		var seen sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT journal_cursor,cleanup_tries,harness_seen FROM sessions WHERE id=?`, sessionID).
			Scan(&at, &tries, &seen); err != nil {
			return notFound(err)
		}
		switch {
		case tries.Valid && seen.Valid:
			return nil
		case at != cursor:
			return ErrConflict
		}
		if !seen.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET harness_seen='' WHERE id=?`, sessionID); err != nil {
				return err
			}
			for _, o := range history {
				if err := harnessFact(ctx, tx, sessionID, o); err != nil {
					return err
				}
			}
		}
		if tries.Valid {
			return nil
		}
		var cleanups []Observation
		for _, o := range history {
			if o.Kind == ObsCleanup {
				cleanups = append(cleanups, o)
			}
		}
		reset := `UPDATE sessions SET cleanup_tries=0 WHERE id=?`
		if len(cleanups) > 0 {
			reset = `UPDATE sessions SET cleanup='',cleanup_detail='',cleanup_tries=0 WHERE id=?`
		}
		if _, err := tx.ExecContext(ctx, reset, sessionID); err != nil {
			return err
		}
		for _, o := range cleanups {
			if err := importCleanup(ctx, tx, sessionID, o); err != nil {
				return err
			}
		}
		return nil
	})
}

func apply(ctx context.Context, tx *sql.Tx, sessionID string, o Observation) error {
	o.At = ledgerText(o.At) // the ledger's layout
	if err := harnessFact(ctx, tx, sessionID, o); err != nil {
		return err
	}
	if o.Config != nil {
		if err := config(ctx, tx, sessionID, o.Config); err != nil {
			return err
		}
	}
	if o.Launch != nil {
		if err := launch(ctx, tx, sessionID, *o.Launch, o.At); err != nil {
			return err
		}
	}
	if o.Settings != nil {
		if err := sessionSettings(ctx, tx, sessionID, *o.Settings); err != nil {
			return err
		}
	}
	switch o.Kind {
	case ObsName:
		if o.AutoName == nil {
			return ErrInvalid
		}
		_, err := tx.ExecContext(ctx, executorAutoNameUpdate, AgentName(*o.AutoName), now(), sessionID)
		return err
	case ObsClosed:
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET state='closed',closed_at=? WHERE id=? AND state<>'closed'`, now(), sessionID); err != nil {
			return err
		}
		return closeQuestions(ctx, tx, sessionID)
	case ObsCapabilities:
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET capabilities=? WHERE id=?`, string(o.Capabilities), sessionID)
		return err
	case ObsCleanup:
		return importCleanup(ctx, tx, sessionID, o)
	case ObsConfig:
		return nil // applied above
	case ObsWakes:
		return importWakes(ctx, tx, sessionID, o)
	}
	if o.Kind == ObsTurnEnd {
		// Before the attempt lookup, which skips a turn this ledger did not
		// start: its tokens were spent all the same.
		if err := recordUsage(ctx, tx, sessionID, o); err != nil {
			return err
		}
	}
	var a Attempt
	var err error
	if o.AttemptID != "" {
		a, err = attemptByID(ctx, tx, o.AttemptID)
		if err == nil && a.SessionID != sessionID {
			err = ErrNotFound
		}
	} else {
		a, err = scanAttempt(tx.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE session_id=? AND host_turn=?`, sessionID, o.Turn))
		if errors.Is(err, ErrNotFound) && o.Turn == 0 && o.Question != nil {
			// A question from before the session's first turn (an MCP
			// server's at startup) belongs to the attempt about to be sent,
			// so it is never left out.
			a, err = scanAttempt(tx.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE session_id=? ORDER BY sequence LIMIT 1`, sessionID))
		}
	}
	if errors.Is(err, ErrNotFound) {
		return nil // not a turn this ledger started
	}
	if err != nil {
		return err
	}
	if o.Plan != nil {
		if err := importPlan(ctx, tx, a, o); err != nil {
			return err
		}
		return timeline(ctx, tx, a, o)
	}
	if err := applyTo(ctx, tx, a, o); err != nil {
		return err
	}
	return timeline(ctx, tx, a, o)
}

// activityRetention bounds the timeline lines kept per attempt.
const activityRetention = 200

// timeline appends the record's line, with its transcript entry and the
// approval it concerns, to its attempt's timeline, keeping the last 200
// lines per attempt.
func timeline(ctx context.Context, tx *sql.Tx, a Attempt, o Observation) error {
	if o.Line == "" {
		return nil
	}
	var entry, approvalID sql.NullString
	if len(o.Entry) > 0 {
		entry = sql.NullString{String: string(o.Entry), Valid: true}
	}
	if o.Approval != nil {
		err := tx.QueryRowContext(ctx, `SELECT id FROM approvals WHERE session_id=? AND host_id=?`, a.SessionID, o.Approval.HostID).Scan(&approvalID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO activity(task_id,attempt_id,line,at,entry,approval_id) VALUES(?,?,?,?,?,?)`,
		a.TaskID, a.ID, o.Line, o.At, entry, approvalID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM activity WHERE attempt_id=?1 AND sequence<=(SELECT sequence FROM activity
WHERE attempt_id=?1 ORDER BY sequence DESC LIMIT 1 OFFSET ?2)`, a.ID, activityRetention)
	return err
}

// config merges the configuration an adapter offered into the session's.
func config(ctx context.Context, tx *sql.Tx, sessionID string, offered map[string]json.RawMessage) error {
	var raw sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT config FROM sessions WHERE id=?`, sessionID).Scan(&raw); err != nil {
		return notFound(err)
	}
	merged := map[string]json.RawMessage{}
	if raw.Valid {
		if err := json.Unmarshal([]byte(raw.String), &merged); err != nil {
			return err
		}
	}
	for k, v := range offered {
		if len(v) > 0 && string(v) != "null" {
			merged[k] = v
		}
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET config=?,config_at=?,config_seq=(SELECT COALESCE(MAX(config_seq),0)+1 FROM sessions) WHERE id=?`,
		string(b), now(), sessionID)
	return err
}

// launch records a session's first successful setup on its context, once:
// the settings in effect, those unconfirmed, and each setting the setup
// changed from what the adapter reported before without targeting it
// (sideEffects, the targets as the request). A failed setup is recorded until
// one succeeds. Later setups (a new adapter restoring the targets) and
// adjustments leave it; the context's adjustment shows those.
func launch(ctx context.Context, tx *sql.Tx, sessionID string, l ObservedLaunch, at string) error {
	if l.Applied == nil {
		l.Applied = map[string]string{}
	}
	if at == "" {
		at = now()
	}
	out := Launch{Targets: l.Targets, Effective: l.Applied, Unverified: l.Unverified, Unmet: l.Unmet, Error: l.Error, At: at}
	if l.Error == "" {
		out.Cleared = l.Cleared
	}
	// A setup that targets nothing sets nothing, so it changes nothing.
	if fx := sideEffects(l.Before, l.Applied, l.Targets); len(fx) > 0 && len(l.Targets) > 0 && l.Error == "" {
		out.SideEffects = fx
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE contexts SET launch=?
WHERE (launch IS NULL OR json_extract(launch,'$.error') IS NOT NULL) AND id=(SELECT context_id FROM sessions WHERE id=?)`,
		string(b), sessionID)
	return err
}

// applyTo applies a turn-attributed record's state effect.
func applyTo(ctx context.Context, tx *sql.Tx, a Attempt, o Observation) error {
	switch o.Kind {
	case ObsPrompt:
		if err := prompted(ctx, tx, a.ID, o.Turn); err != nil {
			return err
		}
		// Edges from here are this prompt's, unless a cycle the session
		// started runs on: it keeps holding.
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET edge=NULL WHERE id=? AND cycle_since IS NULL`, a.SessionID); err != nil {
			return err
		}
		return turnRan(ctx, tx, a)
	case ObsActivity:
		// Activity after the idle turn end: the executor goes on by itself
		// (a background job woke it). It is shown, never taken as a state.
		if !a.Idle {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE attempts SET after_idle=after_idle+1,after_idle_at=? WHERE id=?`, o.At, a.ID)
		return err
	case ObsNote:
		return nil
	case ObsSleepStopped:
		return sleepStopped(ctx, tx, a, o.Seq)
	case ObsCancel:
		return setPhase(ctx, tx, a, PhaseCancelling, PhaseRunning)
	case ObsTurnEnd:
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET stop_reason=?,error=? WHERE id=?`, o.StopReason, o.Error, a.ID); err != nil {
			return err
		}
		if o.Limit != nil {
			if err := recordLimit(ctx, tx, a.ID, o.Seq, o.At, *o.Limit); err != nil {
				return err
			}
			if err := memberLimit(ctx, tx, a, *o.Limit); err != nil {
				return err
			}
		}
		if a.Phase == PhaseCancelling {
			return setPhase(ctx, tx, a, PhaseDraining, PhaseCancelling)
		}
		return setPhase(ctx, tx, a, PhaseEnded, PhaseRunning, PhasePending)
	case ObsStopEvidence:
		// The originator's interrupt ends the turn as interrupted, unless the
		// task was also asked to cancel; its message is the next attempt.
		phase := PhaseCancelled
		if a.InterruptRequested {
			var cancel bool
			if err := tx.QueryRowContext(ctx, `SELECT cancel_requested FROM tasks WHERE id=?`, a.TaskID).Scan(&cancel); err != nil {
				return err
			}
			if !cancel {
				phase = PhaseInterrupted
			}
		}
		if err := setPhase(ctx, tx, a, phase, PhaseRunning, PhaseCancelling, PhaseDraining, PhaseEnded); err != nil {
			return err
		}
		return settle(ctx, tx, a, "")
	case ObsIdle:
		harnessErr := clipText(strings.ToValidUTF8(o.HarnessError, ""), 500) // within the column's 512 with " …"
		toolsFailed := max(o.ToolsFailed, 0)
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET idle=1,background=?,background_unknown=?,harness_error=?,tools_failed=?,refused=? WHERE id=?`,
			o.Background, o.BackgroundUnknown, harnessErr, toolsFailed, o.Refused, a.ID); err != nil {
			return err
		}
		a.Background, a.BackgroundUnknown, a.HarnessError = o.Background, o.BackgroundUnknown, harnessErr
		a.ToolsFailed, a.Refused = toolsFailed, o.Refused
		return settle(ctx, tx, a, NoticeIdle)
	case ObsRecovery:
		switch o.Verdict {
		case PhaseInterrupted:
			if err := setPhase(ctx, tx, a, PhaseInterrupted, PhasePending, PhaseRunning, PhaseCancelling, PhaseDraining); err != nil {
				return err
			}
			return settle(ctx, tx, a, NoticeInterrupted)
		case PhaseUncertain:
			if err := setPhase(ctx, tx, a, PhaseUncertain, PhasePending, PhaseRunning, PhaseCancelling, PhaseDraining); err != nil {
				return err
			}
			return uncertain(ctx, tx, a)
		}
		return fmt.Errorf("unknown recovery verdict %q", o.Verdict)
	case ObsResolved:
		if err := setPhase(ctx, tx, a, PhaseResolved, PhaseUncertain); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET resolution_basis=NULLIF(?,'') WHERE id=?`, o.Basis, a.ID); err != nil {
			return err
		}
		a.ResolutionBasis = o.Basis
		return resolved(ctx, tx, a)
	case ObsPromptCancelled:
		// The host recorded the cancel before it ever received the prompt.
		if err := setPhase(ctx, tx, a, PhaseCancelled, PhasePending); err != nil {
			return err
		}
		return settle(ctx, tx, a, "")
	case ObsSend:
		if o.Send == nil {
			return ErrInvalid
		}
		s := *o.Send
		s.At = o.At
		return siblingSend(ctx, tx, a, s)
	case ObsSteer:
		if o.Steer == nil {
			return ErrInvalid
		}
		return steered(ctx, tx, a, *o.Steer)
	case ObsFollowUpShown:
		return followUpsShown(ctx, tx, a, o.FollowUps)
	case ObsReport:
		if o.Report == nil {
			return ErrInvalid
		}
		return report(ctx, tx, a, *o.Report, "executor")
	case ObsReportProcesses:
		return reportProcesses(ctx, tx, a, o.Background)
	case ObsApproval, ObsApprovalDecided, ObsApprovalWithdrawn, ObsApprovalLost:
		if o.Approval == nil {
			return ErrInvalid
		}
		return approval(ctx, tx, a, o.Kind, *o.Approval)
	case ObsQuestion, ObsQuestionRefused, ObsQuestionAnswered, ObsQuestionWithdrawn, ObsQuestionCompleted, ObsQuestionLost:
		if o.Question == nil {
			return ErrInvalid
		}
		return question(ctx, tx, a, o.Kind, *o.Question)
	}
	return fmt.Errorf("unknown observation kind %q", o.Kind)
}

// setPhase moves an attempt to phase when it is in one of from; otherwise it
// leaves it, so a repeated or superseded record changes nothing.
func setPhase(ctx context.Context, tx *sql.Tx, a Attempt, phase string, from ...string) error {
	ended := ""
	switch phase {
	case PhaseEnded, PhaseCancelled, PhaseInterrupted, PhaseUncertain:
		ended = now()
	}
	res, err := tx.ExecContext(ctx, `UPDATE attempts SET phase=?,ended_at=COALESCE(ended_at,NULLIF(?,'')) WHERE id=? AND phase IN (SELECT value FROM json_each(?))`,
		phase, ended, a.ID, jsonList(from))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return event(ctx, tx, a.TaskID, a.ID, "attempt."+phase, "")
	}
	return nil
}

// current loads the attempt's task when the attempt still governs it: it is
// the task's current attempt, the task is not terminal and the attempt has no
// result. Otherwise the record is history and changes no state.
func current(ctx context.Context, tx *sql.Tx, a Attempt) (*Task, error) {
	t, err := load(ctx, tx, a.TaskID)
	if err != nil {
		return nil, err
	}
	if t.AttemptID != a.ID || Terminal(t.State) || t.Result != nil {
		return nil, nil
	}
	return &t, nil
}

// settle applies the end of a turn without a report: a requested cancel
// completes; otherwise an idle or interrupted turn waits for the originator.
// A stop with no cancel request changes nothing (kind is empty).
func settle(ctx context.Context, tx *sql.Tx, a Attempt, kind string) error {
	t, err := current(ctx, tx, a)
	if err != nil || t == nil {
		return err
	}
	if t.CancelRequested {
		if err := finish(ctx, tx, t.ID, Canceled); err != nil {
			return err
		}
		return notifyCanceled(ctx, tx, t.ID, a.ID)
	}
	if kind == "" {
		return nil
	}
	var routine *routineNoReport
	if kind == NoticeIdle {
		// A routine's run with a next run waits for it, before the session's
		// own work is asked.
		held, end, err := routineWait(ctx, tx, a)
		if err != nil || held {
			return err
		}
		routine = end
		// The session will be woken: the task still works (task-background.md).
		if wait, err := waits(ctx, tx, a); err != nil || wait {
			return err
		}
	}
	if routine != nil {
		return routine.apply(ctx, tx, t.ID, a.ID)
	}
	if err := setState(ctx, tx, t.ID, InputRequired, ReasonNoReport); err != nil {
		return err
	}
	view := IdleView{Background: a.Background, BackgroundUnknown: a.BackgroundUnknown, HarnessError: a.HarnessError,
		ToolsFailed: a.ToolsFailed, Refused: a.Refused}
	if detail := IdleDetail(view); kind == NoticeIdle && detail != "" {
		return notifyDetail(ctx, tx, t.ID, a.ID, kind, kind+":"+a.ID, detail)
	}
	return notify(ctx, tx, t.ID, a.ID, "", kind, kind+":"+a.ID)
}

// IdleDetail says what the host saw when an idle turn ended with background
// processes the turn started still running, without a process list (unknown),
// on a harness error, refused by the provider, or with every tool call
// failed: an observation, not a promise. "" with none of them. It states
// facts only: what Cuejack saw, then what a message does (IdleMessage).
func IdleDetail(v IdleView) string {
	if v.Background <= 0 && !v.BackgroundUnknown && v.HarnessError == "" && v.ToolsFailed <= 0 && !v.Refused {
		return ""
	}
	out := idleLead(v.Refused, v.HarnessError)
	if !v.Refused && v.HarnessError != "" {
		out += " Harness error: " + strings.TrimRight(v.HarnessError, ".") + "."
	}
	if v.ToolsFailed > 0 {
		out += fmt.Sprintf(" Every tool call in this turn failed (%d of %d). The task's activity shows the error.", v.ToolsFailed, v.ToolsFailed)
	}
	switch {
	case v.Background == 1:
		out += " 1 background process still runs."
	case v.Background > 1:
		out += fmt.Sprintf(" %d background processes still run.", v.Background)
	case v.BackgroundUnknown:
		out += " Process list unavailable: background processes may still run."
	}
	return out + " " + IdleMessage
}

// idleLead is how the facts of an idle prompt end start: the plain end,
// or, when the provider refused the turn, that refusal with its message
// when the host had one (harnessErr). The end of a wait that followed it
// starts so too (background.go).
func idleLead(refused bool, harnessErr string) string {
	if !refused {
		return "The turn ended without a report."
	}
	out := "The provider refused the turn, and the turn ended without a report."
	if harnessErr != "" {
		out += " Provider message: " + strings.TrimRight(harnessErr, ".") + "."
	}
	return out
}

// IdleMessage is what a message to a no-report task can do.
const IdleMessage = "A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."

// IdleText is an idle notice's facts: its detail, or without one the
// plain end and IdleMessage.
func IdleText(detail string) string {
	if detail != "" {
		return detail
	}
	return "The turn ended without a report. " + IdleMessage
}

// resolved applies the host's confirmation of an owner resolution. A task with
// a cancel request ends canceled; otherwise it waits for an explicit message
// in a new generation, keeping the partial activity. Nothing re-runs by itself.
func resolved(ctx context.Context, tx *sql.Tx, a Attempt) error {
	t, err := current(ctx, tx, a)
	if err != nil || t == nil || t.Reason != ReasonOwnerResolution {
		return err
	}
	if err := supersede(ctx, tx, t.ID, NoticeUncertain); err != nil {
		return err
	}
	if t.CancelRequested {
		if err := finish(ctx, tx, t.ID, Canceled); err != nil {
			return err
		}
		return notify(ctx, tx, t.ID, a.ID, "", NoticeCanceled, "canceled:"+t.ID)
	}
	if err := stateChanged(tx.ExecContext(ctx, `UPDATE tasks SET state='input-required',reason='no-report',generation=generation+1,updated_at=?
WHERE id=? AND `+notEnded, now(), t.ID)); err != nil {
		return err
	}
	if err := event(ctx, tx, t.ID, a.ID, "task.resolved", a.ResolutionBasis+": "+a.Resolution); err != nil {
		return err
	}
	return notify(ctx, tx, t.ID, a.ID, "", NoticeResolved, "resolved:"+a.ID)
}

// RejectResolution records the host's refusal of an owner resolution, such as
// execution processes still running. The attempt stays uncertain and keeps
// blocking its session; the owner may resolve again.
func (s *Store) RejectResolution(ctx context.Context, attemptID, reason string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE attempts SET resolution_error=? WHERE id=? AND phase='uncertain' AND resolution IS NOT NULL AND resolution_error IS NULL`, reason, attemptID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return eventForAttempt(ctx, tx, attemptID, "attempt.resolution.refused", reason)
		}
		return nil
	})
}

func uncertain(ctx context.Context, tx *sql.Tx, a Attempt) error {
	if err := deliveryUnknown(ctx, tx, a.ID); err != nil {
		return err
	}
	t, err := current(ctx, tx, a)
	if err != nil || t == nil {
		return err
	}
	if err := setState(ctx, tx, t.ID, InputRequired, ReasonOwnerResolution); err != nil {
		return err
	}
	return notify(ctx, tx, t.ID, a.ID, "", NoticeUncertain, "uncertain:"+a.ID)
}

// report records an attempt's result once. When the attempt governs its task,
// the task becomes completed or failed; a result replacing an unacknowledged
// idle notice supersedes it, and one following an acknowledged notice arrives
// as an update. A result for an attempt that no longer governs its task (a
// late report) is kept with an update notice and changes no state.
func report(ctx context.Context, tx *sql.Tx, a Attempt, r ObservedReport, source string) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM results WHERE attempt_id=?`, a.ID).Scan(&exists); err != nil || exists > 0 {
		return err
	}
	if r.Outcome != "succeeded" && r.Outcome != "failed" {
		return ErrInvalid
	}
	// The host checked the typed fields; ones that do not check (a journal
	// from another version) are unknown, and the report itself is kept.
	dropped := ""
	if err := r.Outputs.Check(); err != nil {
		r.Outputs, dropped = outputs.Typed{}, "; typed fields unknown: "+err.Error()
	}
	typed, err := json.Marshal(r.Outputs)
	if err != nil {
		return err
	}
	t, err := current(ctx, tx, a)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO results(attempt_id,task_id,source,outcome,summary,branch,commits,checks,questions,late,created_at,outputs)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, a.ID, a.TaskID, source, r.Outcome, r.Summary, r.Branch, jsonList(r.Commits), jsonList(r.Checks),
		jsonList(r.Questions), r.Late, now(), string(typed)); err != nil {
		return err
	}
	detail := r.Outcome
	if r.Late {
		detail += " late"
	}
	detail += dropped
	if err := event(ctx, tx, a.TaskID, a.ID, "report.recorded", detail); err != nil {
		return err
	}
	// A report of the attempt confirms its turn was delivered.
	if err := deliveryKnown(ctx, tx, a.ID); err != nil {
		return err
	}
	if len(r.Files) > 0 {
		var contextID string
		if err := tx.QueryRowContext(ctx, `SELECT context_id FROM tasks WHERE id=?`, a.TaskID).Scan(&contextID); err != nil {
			return err
		}
		if _, err := insertUses(ctx, tx, OwnerReport, a.ID, contextID, r.Files, nil); err != nil {
			return err
		}
	}
	if t == nil {
		// A late report settles what its own attempt left pending.
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE attempt_id=? AND acked_at IS NULL AND superseded_at IS NULL
AND kind IN ('idle','interrupted','resolved')`, now(), a.ID); err != nil {
			return err
		}
		return notify(ctx, tx, a.TaskID, a.ID, "", NoticeUpdate, "result:"+a.ID)
	}
	state := Completed
	if r.Outcome == "failed" {
		state = Failed
	}
	if err := finish(ctx, tx, t.ID, state); err != nil {
		return err
	}
	var seen int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM notices WHERE task_id=? AND kind IN ('idle','interrupted','resolved') AND acked_at IS NOT NULL`, t.ID).Scan(&seen); err != nil {
		return err
	}
	if err := supersede(ctx, tx, t.ID, NoticeIdle, NoticeInterrupted, NoticeResolved); err != nil {
		return err
	}
	kind := NoticeResult
	if seen > 0 {
		kind = NoticeUpdate
	}
	return notify(ctx, tx, t.ID, a.ID, "", kind, "result:"+a.ID)
}

// reportProcesses gives the attempt's result notice the processes that ran
// after its report, while no one has seen it.
func reportProcesses(ctx context.Context, tx *sql.Tx, a Attempt, background int) error {
	detail := ReportDetail(background)
	if detail == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE notices SET detail=? WHERE fact=? AND detail='' AND acked_at IS NULL AND handed_at IS NULL AND superseded_at IS NULL
AND NOT EXISTS (SELECT 1 FROM digest_notices d WHERE d.notice_id=notices.id)
AND NOT EXISTS (SELECT 1 FROM link_exports l WHERE l.notice_id=notices.id)`, detail, "result:"+a.ID)
	return err
}

// ReportDetail is a result notice's detail: the background processes that
// still ran when the report came; "" with none.
func ReportDetail(background int) string {
	switch {
	case background <= 0:
		return ""
	case background == 1:
		return "1 background process still runs; it stops when the context closes."
	}
	return fmt.Sprintf("%d background processes still run; they stop when the context closes.", background)
}

func approval(ctx context.Context, tx *sql.Tx, a Attempt, kind string, o ObservedApproval) error {
	if kind == ObsApproval {
		id, err := identifier("appr_")
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO approvals(id,session_id,host_id,task_id,attempt_id,tool_call,options,request,state,created_at)
VALUES(?,?,?,?,?,?,?,?,'pending',?) ON CONFLICT(session_id,host_id) DO NOTHING`, id, a.SessionID, o.HostID, a.TaskID, a.ID,
			string(rawOr(o.ToolCall, "{}")), string(rawOr(o.Options, "[]")), string(rawOr(o.Request, "{}")), now())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if err := event(ctx, tx, a.TaskID, a.ID, "approval.requested", id); err != nil {
			return err
		}
		if t, err := current(ctx, tx, a); err != nil || t == nil {
			return err
		}
		// A member's request shows on its parent (swarm.md).
		on, attempt, err := publicNotice(ctx, tx, a.TaskID, a.ID)
		if err != nil {
			return err
		}
		if err := notify(ctx, tx, on, attempt, id, NoticeApproval, "approval:"+id); err != nil {
			return err
		}
		return recomputeWait(ctx, tx, a.TaskID)
	}
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM approvals WHERE session_id=? AND host_id=?`, a.SessionID, o.HostID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	state, outcome := strings.TrimPrefix(kind, "approval_"), ""
	if kind == ObsApprovalDecided {
		state, outcome = "resolved", o.OptionID
		if o.Outcome == "cancelled" {
			outcome = "cancelled"
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE approvals SET state=?,outcome=NULLIF(?,''),outcome_by=NULLIF(?,''),relayed=CASE WHEN decision IS NULL THEN relayed ELSE 1 END
WHERE id=? AND state='pending'`, state, outcome, o.By, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := event(ctx, tx, a.TaskID, a.ID, "approval."+state, strings.TrimSpace(id+" "+outcome)); err != nil {
		return err
	}
	if err := approvalEnded(ctx, tx, id); err != nil {
		return err
	}
	if err := supersedeApproval(ctx, tx, id); err != nil {
		return err
	}
	return recomputeWait(ctx, tx, a.TaskID)
}

func rawOr(v json.RawMessage, fallback string) json.RawMessage {
	if len(v) == 0 {
		return json.RawMessage(fallback)
	}
	return v
}

// Controls are what the daemon must relay to a session's host.
type Controls struct {
	Cancel    *Attempt   // a pending or running attempt whose task asked to cancel
	Decisions []Approval // decided in the ledger, not yet held by the host
	// Answers are questions answered in the ledger, not yet held by the
	// host, with their secret values (Secret).
	Answers []Question
	Resolve *Attempt // an uncertain attempt the owner resolved
	Closing bool
	// DeleteSession asks the closing host to delete the harness session.
	DeleteSession bool
	Last          *Attempt // the session's last sent attempt, which close names
	// Steers are messages bound to a running turn that the host has not
	// answered yet, oldest first.
	Steers []SteerControl
	// FollowUps wait while their task's turn runs; the host holds them for
	// that turn's report.
	FollowUps []FollowUpControl
}

// Controls reads the session's controls awaiting relay.
func (s *Store) Controls(ctx context.Context, sessionID string) (Controls, error) {
	var c Controls
	ses, err := s.Session(ctx, sessionID)
	if err != nil {
		return c, err
	}
	c.Closing = ses.State == "closing"
	// Only a context that recorded the choice to delete asks for it: one from
	// before the choice keeps its session.
	c.DeleteSession = c.Closing && ses.KeepSession != nil && !*ses.KeepSession
	one := func(query string) (*Attempt, error) {
		a, err := scanAttempt(s.queryRow(ctx, `SELECT `+attemptColumns+` FROM attempts a WHERE session_id=? AND (`+query+`) ORDER BY sequence DESC LIMIT 1`, sessionID))
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return &a, err
	}
	// A cancel of the task, or its originator's interrupt of the running turn
	// (a message with whenBusy interrupt): both stop the turn through the
	// host, named by attempt and nonce, so they never reach another turn. A
	// cancel of a task its session's own work holds stops that work: the cycle
	// the session started, and the inputs of it that wait.
	if c.Cancel, err = one(`(phase IN ('pending','running') AND EXISTS(SELECT 1 FROM tasks t WHERE t.id=a.task_id AND t.cancel_requested=1))
OR (phase='running' AND interrupt_requested=1)
OR (phase='ended' AND idle=1 AND EXISTS(SELECT 1 FROM tasks t WHERE t.id=a.task_id AND t.current_attempt=a.id AND t.cancel_requested=1 AND t.state IN ('working','input-required')))`); err != nil {
		return c, err
	}
	if c.Resolve, err = one(`phase='uncertain' AND resolution IS NOT NULL AND resolution_error IS NULL`); err != nil {
		return c, err
	}
	if c.Last, err = one(`host_turn IS NOT NULL`); err != nil {
		return c, err
	}
	if c.Steers, err = s.steers(ctx, sessionID); err != nil {
		return c, err
	}
	if c.FollowUps, err = s.followUps(ctx, sessionID); err != nil {
		return c, err
	}
	if c.Answers, err = s.answers(ctx, sessionID); err != nil {
		return c, err
	}
	rows, err := s.query(ctx, `SELECT `+approvalColumns+` FROM `+approvalFrom+`
WHERE a.session_id=? AND a.state='pending' AND a.decision IS NOT NULL AND a.relayed=0 ORDER BY a.sequence`, sessionID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return c, err
		}
		c.Decisions = append(c.Decisions, a)
	}
	return c, rows.Err()
}

// MarkRelayed records that the host holds an approval decision.
func (s *Store) MarkRelayed(ctx context.Context, approvalID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE approvals SET relayed=1 WHERE id=?`, approvalID)
		return err
	})
}

// MarkClosed records that the host closed the session, and settles the
// questions it leaves (lost, secrets cleared, noticed) in the same
// transaction.
func (s *Store) MarkClosed(ctx context.Context, sessionID string) error {
	return s.markClosed(ctx, sessionID, false)
}

// MarkNeverStarted closes a closing session for which the driver found no host
// spec, as MarkClosed does, and records the cleanup kept with NoHostSpec when
// none is recorded. A missing file proves nothing of the harness session: it
// writes nothing of it.
func (s *Store) MarkNeverStarted(ctx context.Context, sessionID string) error {
	return s.markClosed(ctx, sessionID, true)
}

func (s *Store) markClosed(ctx context.Context, sessionID string, neverStarted bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET state='closed',closed_at=? WHERE id=? AND state='closing'`, now(), sessionID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		if neverStarted {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET cleanup='kept',cleanup_detail=? WHERE id=? AND cleanup=''`, NoHostSpec, sessionID); err != nil {
				return err
			}
		}
		if err := closeQuestions(ctx, tx, sessionID); err != nil {
			return err
		}
		return endHostCondition(ctx, tx, sessionID, closedEnd)
	})
}

// Steering is whether the last adapter known to run a profile (or a
// provider) advertised steering, from the capabilities its session
// recorded at initialize.
const (
	SteeringSupported   = "supported"
	SteeringUnsupported = "unsupported"
	SteeringUnknown     = "unknown"
)

// Steering says, from the most recent session of the profile (provider
// empty) or of the provider (profile empty) whose adapter reported
// capabilities, whether it advertised steering; SteeringUnknown before any.
func (s *Store) Steering(ctx context.Context, profile, provider string) (string, error) {
	var supported sql.NullBool
	err := s.db.QueryRowContext(ctx, `SELECT json_extract(s.capabilities,'$._meta.steering.supported') FROM sessions s JOIN contexts c ON c.id=s.context_id
WHERE s.capabilities IS NOT NULL AND ((?1<>'' AND s.profile=?1) OR (?2<>'' AND c.provider=?2)) ORDER BY s.sequence DESC LIMIT 1`, profile, provider).Scan(&supported)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return SteeringUnknown, nil
	case err != nil:
		return "", err
	case supported.Valid && supported.Bool:
		return SteeringSupported, nil
	}
	return SteeringUnsupported, nil
}

// ProfileCapabilities returns the most recent capabilities an adapter of the
// profile reported to a host, or nil.
func (s *Store) ProfileCapabilities(ctx context.Context, profile string) ([]byte, error) {
	var caps string
	err := s.db.QueryRowContext(ctx, `SELECT capabilities FROM sessions WHERE profile=? AND capabilities IS NOT NULL ORDER BY sequence DESC LIMIT 1`, profile).Scan(&caps)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return []byte(caps), err
}

// ProfileConfig returns the configuration that an adapter of the profile
// offered most recently (a session's "configOptions" and "modes", as config
// keeps them) and when it was recorded, or nil before any.
func (s *Store) ProfileConfig(ctx context.Context, profile string) (config []byte, at string, err error) {
	var c, when string
	err = s.db.QueryRowContext(ctx, `SELECT config, config_at FROM sessions WHERE profile=? AND config_seq IS NOT NULL
ORDER BY config_seq DESC LIMIT 1`, profile).Scan(&c, &when)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	return []byte(c), when, err
}

// ProviderConfig is ProfileConfig for every session of a provider, by the
// provider its context's snapshot names, or nil before any.
func (s *Store) ProviderConfig(ctx context.Context, provider string) (config []byte, at string, err error) {
	var c, when string
	err = s.db.QueryRowContext(ctx, `SELECT s.config, s.config_at FROM sessions s JOIN contexts c ON c.id=s.context_id
WHERE c.config IS NOT NULL AND json_extract(c.config, '$.provider')=? AND s.config_seq IS NOT NULL
ORDER BY s.config_seq DESC LIMIT 1`, provider).Scan(&c, &when)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	return []byte(c), when, err
}

// sessionSettings keeps the settings the host journaled in effect last, as
// the host's own state does: a setup's, or an adjustment's (also a failed
// one's, which may have changed some), with the revision last applied.
func sessionSettings(ctx context.Context, tx *sql.Tx, sessionID string, o ObservedSettings) error {
	if v := o.Cleared["speed"]; v != "" && o.Revision > 0 {
		var contextID string
		if err := tx.QueryRowContext(ctx, `SELECT context_id FROM sessions WHERE id=?`, sessionID).Scan(&contextID); err != nil {
			return err
		}
		if err := clearSpeed(ctx, tx, contextID, o.Revision, v); err != nil {
			return err
		}
	}
	if o.Revision > 0 && o.Before != nil {
		var contextID string
		if err := tx.QueryRowContext(ctx, `SELECT context_id FROM sessions WHERE id=?`, sessionID).Scan(&contextID); err != nil {
			return err
		}
		if err := revisionSideEffects(ctx, tx, contextID, o.Revision, o.Before, o.Effective, o.Requested); err != nil {
			return err
		}
	}
	// The settings the host journaled last are the context's settings now, so
	// a later restore or adjustment supersedes a change by the harness also
	// when its prompt reply is lost.
	if o.Effective != nil {
		e, err := json.Marshal(o.Effective)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE contexts SET adjust_effective=?,adjust_unverified=? WHERE id=(SELECT context_id FROM sessions WHERE id=?)`,
			string(e), jsonList(o.Unverified), sessionID); err != nil {
			return err
		}
	}
	if o.Revision == 0 || o.ModelName == "" || !o.OriginsStated {
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(turn_settings,'') FROM sessions WHERE id=?`, sessionID).Scan(&raw); err != nil {
			return err
		}
		if raw != "" {
			var prev ObservedSettings
			if err := json.Unmarshal([]byte(raw), &prev); err != nil {
				return err
			}
			if o.Revision == 0 {
				o.Revision = prev.Revision
			}
			if o.ModelName == "" && o.Effective["model"] != "" && o.Effective["model"] == prev.Effective["model"] {
				o.ModelName = prev.ModelName
			}
			if !o.OriginsStated {
				o.Origins = prev.Origins
			}
		}
	}
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET turn_settings=? WHERE id=?`, string(b), sessionID)
	return err
}

// turnRan records on an attempt whose prompt the host journaled the settings
// the session held then, with the override of the revision they applied, and
// the adapter and harness versions known then. Without journaled settings it
// records nothing; a repeat changes nothing.
func turnRan(ctx context.Context, tx *sql.Tx, a Attempt) error {
	var raw, contextID string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(turn_settings,''),context_id FROM sessions WHERE id=?`, a.SessionID).Scan(&raw, &contextID); err != nil {
		return err
	}
	if raw == "" {
		return nil
	}
	var o ObservedSettings
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return err
	}
	ts := TurnSettings{Effective: o.Effective, Unverified: o.Unverified, ByHarness: o.ByHarness, ModelName: o.ModelName, Origins: o.Origins}
	// The versions are copied now, so a later upgrade does not change what
	// this turn ran with.
	if err := tx.QueryRowContext(ctx, `SELECT
COALESCE((SELECT json_extract(capabilities,'$.agentInfo.name')||'@'||json_extract(capabilities,'$.agentInfo.version') FROM sessions WHERE id=?1),''),
COALESCE((SELECT json_extract(p.catalog,'$.harness') FROM provider_catalogs p JOIN contexts c ON c.provider=p.provider WHERE c.id=?2),'')`,
		a.SessionID, contextID).Scan(&ts.Adapter, &ts.Harness); err != nil {
		return err
	}
	if o.Revision > 0 {
		var adjust string
		err := tx.QueryRowContext(ctx, `SELECT adjust FROM adjust_revisions WHERE context_id=? AND revision=?`, contextID, o.Revision).Scan(&adjust)
		switch {
		case err == nil:
			if err := json.Unmarshal([]byte(adjust), &ts.Adjust); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			ts.AdjustUnknown = true
		default:
			return err
		}
	}
	b, err := json.Marshal(ts)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE attempts SET settings=? WHERE id=? AND settings IS NULL`, string(b), a.ID)
	return err
}

// Unretired lists the closed sessions whose host directory is not yet retired,
// oldest first.
func (s *Store) Unretired(ctx context.Context) ([]Session, error) {
	return s.sessions(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE state='closed' AND retired_at IS NULL ORDER BY sequence`)
}

// Retire records that a closed session's host directory was retired: its
// journal's last records imported and, for a deleted session, the directory
// removed.
func (s *Store) Retire(ctx context.Context, sessionID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET retired_at=? WHERE id=? AND state='closed' AND retired_at IS NULL`, now(), sessionID)
		return err
	})
}

// PurgeCandidates lists the retired closed sessions whose harness session was
// not deleted and whose context asked for deletion. The caller checks each
// one's host journal: identity comes only from there.
func (s *Store) PurgeCandidates(ctx context.Context) ([]Session, error) {
	return s.sessions(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE state='closed' AND retired_at IS NOT NULL AND cleanup<>'deleted'
AND EXISTS(SELECT 1 FROM contexts c WHERE c.id=sessions.context_id AND c.kind='executor' AND c.keep_session=0)
ORDER BY sequence`)
}

func (s *Store) sessions(ctx context.Context, query string, args ...any) ([]Session, error) {
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		v, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Unretire clears a closed session's retirement before a purge runs its
// delete-only host: the durable mark that its journal may grow, so the
// driver's retirement imports the records after a daemon stop.
func (s *Store) Unretire(ctx context.Context, sessionID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET retired_at=NULL WHERE id=? AND state='closed'`, sessionID)
		return err
	})
}

// Writes of an executor's roster entry by its context (agents_executor_native).
const (
	// executorTaskNameUpdate names the entry after its task.
	executorTaskNameUpdate = `UPDATE agents SET task_name=?1,task_titled=?2,updated_at=?3 WHERE kind='executor' AND native_key=?4 AND (task_name<>?1 OR task_titled<>?2)`
	// executorAutoNameUpdate records the session's own title.
	executorAutoNameUpdate = `UPDATE agents SET auto_name=?,updated_at=? WHERE kind='executor'
AND native_key=(SELECT context_id FROM sessions WHERE id=?) AND auto_name<>?1`
)
