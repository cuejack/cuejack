package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
)

// Schedule targets (schedule.md): a new task from a delegate template, a
// peer message to a roster session, or a message to an executor task.
const (
	TargetDelegate = "delegate"
	TargetAgent    = "agent"
	TargetTask     = "task"
)

// Schedule states.
const (
	ScheduleActive = "active"
	SchedulePaused = "paused"
	ScheduleEnded  = "ended"
	// ScheduleFinalPending: a routine's cutoff came with no run framed final;
	// its summary turn waits for admission.
	ScheduleFinalPending = "final-pending"
)

// What a schedule keeps of a run's context: until its report is accepted
// (the originator closes it), or closed when its task ends.
const (
	RetainUntilAccepted = "untilAccepted"
	RetainCloseOnEnd    = "closeOnEnd"
)

// Occurrence outcomes and skip reasons.
const (
	Admitted = "admitted"
	Skipped  = "skipped"

	SkipBusy      = "busy"      // the last run, or the target task, has not settled
	SkipPending   = "pending"   // the session has not read the last message
	SkipApproval  = "approval"  // the last run waits for an approval or a question
	SkipUncertain = "uncertain" // the last run's result is not known: the owner resolves it
	SkipMissed    = "missed"    // the due passed while the daemon did not run, or beyond its grace
	SkipTooSoon   = "too-soon"  // less than schedule.MinGap after the last run
	SkipGone      = "gone"      // the session ended
	SkipFull      = "full"      // the session holds MaxQueued unread messages
	SkipInvalid   = "invalid"   // the run could not be made: the detail says why
)

// Why a schedule ended.
const (
	EndUntil     = "until"
	EndMaxRuns   = "max-runs"
	EndOnce      = "once"
	EndTaskEnded = "task-ended"
	EndDeleted   = "deleted"
	EndNoDue     = "no-due"
)

// NoticeSchedule is a notice about a schedule, to its route.
const NoticeSchedule = "schedule"

// SchedulePrefix starts the sender of a message a schedule sends: the schedule
// is not on the roster.
const SchedulePrefix = "schedule:"

var (
	// ErrScheduleName: the route has a schedule of that name that has not ended.
	ErrScheduleName = fmt.Errorf("the schedule name is used: %w", ErrConflict)
	// ErrScheduleEnded: the schedule ended; nothing changes it.
	ErrScheduleEnded = fmt.Errorf("the schedule ended: %w", ErrConflict)
	// ErrScheduleStale: the schedule changed since its run was prepared.
	ErrScheduleStale = fmt.Errorf("the schedule changed: %w", ErrConflict)
	// ErrRunRefused: a manual run is not admitted now (RunRefused says why).
	ErrRunRefused = fmt.Errorf("the run is not admitted now: %w", ErrConflict)
	// ErrNoDue: the cadence has no due before the cutoff.
	ErrNoDue = fmt.Errorf("the cadence has no due: %w", ErrInvalid)
	// ErrHasRoutine: the task has a routine that has not ended.
	ErrHasRoutine = fmt.Errorf("the task has a routine: %w", ErrConflict)
	// ErrSummaryPending: the routine ended; its final summary is pending,
	// and nothing changes it but delete.
	ErrSummaryPending = fmt.Errorf("the routine's final summary is pending: %w", ErrConflict)
)

// RunRefused is why a manual run was not admitted: a skip reason and its
// text.
type RunRefused struct {
	Reason, Detail string
}

func (r *RunRefused) Error() string { return r.Detail }
func (r *RunRefused) Unwrap() error { return ErrRunRefused }

// Template is a new-task schedule's delegate request as given; each run is a
// delegate of it with a new context.
type Template struct {
	Profile     string   `json:"profile,omitempty"`
	Provider    string   `json:"provider,omitempty"`
	Options     Options  `json:"options,omitzero"`
	Brief       string   `json:"brief"`
	Title       string   `json:"title,omitempty"`
	Cwd         string   `json:"cwd"`
	Worktree    *bool    `json:"worktree,omitempty"`
	Base        string   `json:"base,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	Name        string   `json:"name,omitempty"`
	KeepSession *bool    `json:"keepSession,omitempty"`
	References  []string `json:"referenceTaskIds,omitempty"`
}

// Schedule is one schedule as the ledger holds it.
type Schedule struct {
	ID           string
	Name         string
	Route        string // the originator its notices go to; "" for none
	RouteVersion int64
	KeyOwner     string // the key namespace of its runs, fixed at creation
	// SetBy is who set it: a roster handle or an originator, "" for the
	// owner; SetByName that handle's recorded name.
	SetBy     string
	SetByName *RecordedName // nil when SetBy is no roster agent
	Target    string
	Template  *Template
	Text      string
	// Handle and HandleName (recorded): an agent target; HandleKind its
	// roster kind and HandleState its state now.
	Handle, HandleKind, HandleState string
	HandleName                      RecordedName
	TaskID                          string
	Cadence                         schedule.Cadence
	Zone                            string
	Start, Until                    time.Time
	MaxRuns                         int
	Grace                           *time.Duration
	Retain                          string
	State, EndReason                string
	NextDue, Cursor, LastAdmitted   time.Time
	Runs, Skips, ManualRuns         int
	Revision                        int64
	CreatedAt, UpdatedAt            string
	// Routine: a task target with routine semantics (schedule-routines.md).
	Routine bool
}

// Spec is the schedule's time contract.
func (sc Schedule) Spec() (schedule.Spec, error) {
	return schedule.New(sc.Cadence, sc.Zone, sc.Start, sc.Until)
}

// Label names the schedule in Cuejack's text.
func (sc Schedule) Label() string { return "'" + sc.Name + "'" }

// Occurrence is one decided due of a schedule.
type Occurrence struct {
	Sequence   int64
	ScheduleID string
	// Due is the due instant in TimeLayout, or manual:<n>.
	Due, LastDue string
	Count        int
	Outcome      string
	Reason       string
	Detail       string
	Run          int
	// Settled is "" while an admitted run is in flight, else how it
	// settled: ended (its task), delivered, acked, gone, dropped or
	// settled (its attempt).
	Settled                                     string
	TaskID, MessageID, PeerMessageID, AttemptID string
	CreatedAt                                   string
}

// ScheduleIn creates a schedule. Route is the originator its notices go to
// ("" for none: the owner set it with no route); KeyOwner the originator
// whose key namespace its runs use (the route, for a new-task target).
// SetBy names who set it ("" the owner).
type ScheduleIn struct {
	Name, Route, KeyOwner, SetBy string
	Target                       string
	Template                     *Template
	Text                         string
	Handle                       string
	TaskID                       string
	Cadence                      schedule.Cadence
	Zone                         string
	Start, Until                 time.Time
	MaxRuns                      int
	Grace                        *time.Duration
	Retain                       string
	// Routine makes a task target a routine.
	Routine bool
	// Owner: the owner creates it, and may name any task.
	Owner bool
}

// MaxScheduleName bounds a schedule's name (one line, CheckLabel).
const MaxScheduleName = MaxLabel

func (in *ScheduleIn) check() error {
	if !CheckLabel(in.Name) || strings.TrimSpace(in.Name) != in.Name || in.Name == "" || len(in.Route) > 256 || len(in.SetBy) > 256 ||
		in.MaxRuns < 0 || (in.Grace != nil && *in.Grace < 0) {
		return ErrInvalid
	}
	if in.Retain == "" {
		in.Retain = RetainUntilAccepted
	}
	if in.Retain != RetainUntilAccepted && in.Retain != RetainCloseOnEnd {
		return ErrInvalid
	}
	switch in.Target {
	case TargetDelegate:
		if in.Template == nil || in.Route == "" || in.KeyOwner == "" || in.Handle != "" || in.TaskID != "" || in.Text != "" {
			return ErrInvalid
		}
		t := in.Template
		if strings.TrimSpace(t.Brief) == "" || len(t.Brief) > 255<<10 || t.Cwd == "" || (t.Profile == "" && t.Provider == "") {
			return ErrInvalid
		}
	case TargetAgent:
		if in.Template != nil || in.Handle == "" || in.TaskID != "" || !CheckBody(in.Text) {
			return ErrInvalid
		}
	case TargetTask:
		if in.Template != nil || in.Handle != "" || in.TaskID == "" || (strings.TrimSpace(in.Text) == "" && !in.Routine) || len(in.Text) > 255<<10 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if in.Retain == RetainCloseOnEnd && in.Target != TargetDelegate {
		return ErrInvalid
	}
	if in.Routine && (in.Target != TargetTask || in.Cadence.Once()) {
		return ErrInvalid
	}
	return nil
}

// CreateSchedule records a schedule, active, with its first due.
func (s *Store) CreateSchedule(ctx context.Context, in ScheduleIn) (Schedule, error) {
	if err := in.check(); err != nil {
		return Schedule{}, err
	}
	spec, err := schedule.New(in.Cadence, in.Zone, in.Start, in.Until)
	if err != nil {
		return Schedule{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	first, ok := spec.First()
	if !ok {
		return Schedule{}, ErrNoDue
	}
	var out Schedule
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		switch in.Target {
		case TargetAgent:
			if err := scheduleRecipient(ctx, tx, in.Handle); err != nil {
				return err
			}
		case TargetTask:
			who := in.Route
			if in.Owner {
				who = ""
			}
			t, err := owned(ctx, tx, who, in.TaskID)
			if err != nil {
				return err
			}
			switch {
			case Terminal(t.State):
				return ErrTaskEnded
			case t.Assignee != "":
				return ErrNotTarget
			}
			in.Route = t.Originator
		}
		id, err := identifier("sch_")
		if err != nil {
			return err
		}
		template := "{}"
		if in.Template != nil {
			b, err := json.Marshal(in.Template)
			if err != nil {
				return err
			}
			template = string(b)
		}
		cadence, err := json.Marshal(in.Cadence)
		if err != nil {
			return err
		}
		var grace any
		if in.Grace != nil {
			grace = in.Grace.Milliseconds()
		}
		var maxRuns any
		if in.MaxRuns > 0 {
			maxRuns = in.MaxRuns
		}
		var until any
		if !spec.Until.IsZero() {
			until = Stamp(spec.Until)
		}
		at := now()
		_, err = tx.ExecContext(ctx, `INSERT INTO schedules(id,name,route,key_owner,set_by,target,template,text,handle,task_id,cadence,tz,start_at,until_at,
max_runs,grace_ms,retain,state,next_due,created_at,updated_at,routine) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'active',?,?,?,?)`,
			id, in.Name, nullable(in.Route), nullable(in.KeyOwner), in.SetBy, in.Target, template, in.Text, nullable(in.Handle), nullable(in.TaskID),
			string(cadence), schedule.ZoneName(spec.Zone), Stamp(spec.Start), until, maxRuns, grace, in.Retain, Stamp(first), at, at, in.Routine)
		if isUnique(err) {
			return uniqueError(ctx, tx, in)
		}
		if err != nil {
			return err
		}
		if err := scheduleEvent(ctx, tx, id, "schedule.created", spec.Describe()+", first due "+Stamp(first)); err != nil {
			return err
		}
		out, err = scheduleByID(ctx, tx, id)
		return err
	})
	return out, err
}

// uniqueError tells a used name from a task that has a routine already.
func uniqueError(ctx context.Context, tx *sql.Tx, in ScheduleIn) error {
	if in.Routine {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM schedules WHERE task_id=? AND routine=1 AND state<>'ended'`, in.TaskID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrHasRoutine
		}
	}
	return ErrScheduleName
}

// isUnique reports a unique constraint failure.
func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// scheduleRecipient checks that a handle can take a schedule's messages:
// a session or joined client (not an executor) that has not ended.
func scheduleRecipient(ctx context.Context, q querier, handle string) error {
	var kind, state string
	var originator sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT kind,state,originator FROM agents WHERE handle=?`, handle).Scan(&kind, &state, &originator); err != nil {
		return notFound(err)
	}
	switch {
	case kind == KindExecutor || !originator.Valid:
		return ErrNotTarget
	case state != AgentActive:
		return ErrRecipientEnded
	}
	return nil
}

var scheduleColumns = `s.id,s.name,COALESCE(s.route,''),s.route_version,COALESCE(s.key_owner,''),s.set_by,
` + agentRecordSQL("s.set_by") + `,s.target,s.template,s.text,COALESCE(s.handle,''),
` + recordedNameSQL("h") + `,COALESCE(h.kind,''),COALESCE(h.state,''),COALESCE(s.task_id,''),s.cadence,s.tz,s.start_at,COALESCE(s.until_at,''),
COALESCE(s.max_runs,0),s.grace_ms,s.retain,s.state,s.end_reason,COALESCE(s.next_due,''),COALESCE(s.cursor,''),COALESCE(s.last_admitted,''),
s.runs,s.skips,s.manual_runs,s.revision,s.created_at,s.updated_at,s.routine`

const scheduleFrom = ` FROM schedules s LEFT JOIN agents h ON h.handle=s.handle`

func scanSchedule(row scanner) (Schedule, error) {
	var sc Schedule
	var template, cadence, start, until, next, cursor, last string
	var grace sql.NullInt64
	err := row.Scan(&sc.ID, &sc.Name, &sc.Route, &sc.RouteVersion, &sc.KeyOwner, &sc.SetBy, agentRecord{&sc.SetByName}, &sc.Target, &template, &sc.Text,
		&sc.Handle, &sc.HandleName.Name, &sc.HandleName.Source, &sc.HandleKind, &sc.HandleState, &sc.TaskID, &cadence, &sc.Zone, &start, &until, &sc.MaxRuns, &grace, &sc.Retain,
		&sc.State, &sc.EndReason, &next, &cursor, &last, &sc.Runs, &sc.Skips, &sc.ManualRuns, &sc.Revision, &sc.CreatedAt, &sc.UpdatedAt, &sc.Routine)
	if err != nil {
		return sc, notFound(err)
	}
	if sc.Target == TargetDelegate {
		sc.Template = &Template{}
		if err := json.Unmarshal([]byte(template), sc.Template); err != nil {
			return sc, err
		}
	}
	if err := json.Unmarshal([]byte(cadence), &sc.Cadence); err != nil {
		return sc, err
	}
	if grace.Valid {
		g := time.Duration(grace.Int64) * time.Millisecond
		sc.Grace = &g
	}
	for _, f := range []struct {
		text string
		to   *time.Time
	}{{start, &sc.Start}, {until, &sc.Until}, {next, &sc.NextDue}, {cursor, &sc.Cursor}, {last, &sc.LastAdmitted}} {
		if f.text == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, f.text)
		if err != nil {
			return sc, err
		}
		*f.to = t
	}
	return sc, nil
}

func scheduleByID(ctx context.Context, q querier, id string) (Schedule, error) {
	return scanSchedule(q.QueryRowContext(ctx, `SELECT `+scheduleColumns+scheduleFrom+` WHERE s.id=?`, id))
}

// Schedule reads one schedule.
func (s *Store) Schedule(ctx context.Context, id string) (Schedule, error) {
	return scheduleByID(ctx, s.db, id)
}

// ScheduleFilter selects schedules: a route's (Route; "" with Owner is
// every route's), ended ones only with Ended.
type ScheduleFilter struct {
	Route string
	Owner bool
	Ended bool
}

// Schedules lists schedules in creation order.
func (s *Store) Schedules(ctx context.Context, f ScheduleFilter) ([]Schedule, error) {
	where, args := []string{}, []any{}
	if !f.Owner || f.Route != "" {
		where, args = append(where, `s.route=?`), append(args, f.Route)
	}
	if !f.Ended {
		where = append(where, `s.state<>'ended'`)
	}
	q := `SELECT ` + scheduleColumns + scheduleFrom
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY s.sequence LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// FindSchedule finds a schedule by id, or by name among those not ended,
// else the newest ended one of that name: the route's, or for the owner
// (route "") any route's, where a name two routes share is ErrConflict.
func (s *Store) FindSchedule(ctx context.Context, route, ref string, owner bool) (Schedule, error) {
	if sc, err := scheduleByID(ctx, s.db, ref); err == nil {
		if !owner && sc.Route != route {
			return Schedule{}, ErrNotFound
		}
		return sc, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Schedule{}, err
	}
	q, args := `SELECT `+scheduleColumns+scheduleFrom+` WHERE s.name=? AND s.state<>'ended'`, []any{ref}
	if !owner {
		q, args = q+` AND s.route=?`, append(args, route)
	}
	rows, err := s.db.QueryContext(ctx, q+` LIMIT 2`, args...)
	if err != nil {
		return Schedule{}, err
	}
	defer rows.Close()
	var found []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return Schedule{}, err
		}
		found = append(found, sc)
	}
	switch {
	case rows.Err() != nil:
		return Schedule{}, rows.Err()
	case len(found) == 0:
		return endedByName(ctx, s.db, route, ref, owner)
	case len(found) > 1:
		return Schedule{}, ErrConflict
	}
	return found[0], nil
}

// endedByName finds an ended schedule by name when none that has not ended has
// it: the newest of that name, the route's or for the owner any route's, where
// names of two routes are ErrConflict.
func endedByName(ctx context.Context, q querier, route, ref string, owner bool) (Schedule, error) {
	where, args := ` WHERE s.name=? AND s.state='ended'`, []any{ref}
	if !owner {
		where, args = where+` AND s.route=?`, append(args, route)
	}
	var routes int
	if err := q.QueryRowContext(ctx, `SELECT count(DISTINCT COALESCE(s.route,''))`+scheduleFrom+where, args...).Scan(&routes); err != nil {
		return Schedule{}, err
	}
	if routes > 1 {
		return Schedule{}, ErrConflict
	}
	return scanSchedule(q.QueryRowContext(ctx, `SELECT `+scheduleColumns+scheduleFrom+where+` ORDER BY s.sequence DESC LIMIT 1`, args...))
}

const occurrenceColumns = `sequence,schedule_id,due,last_due,count,outcome,reason,detail,COALESCE(run,0),settled,COALESCE(task_id,''),COALESCE(message_id,''),
COALESCE(peer_message_id,''),COALESCE(attempt_id,''),created_at`

func scanOccurrence(row scanner) (Occurrence, error) {
	var o Occurrence
	err := row.Scan(&o.Sequence, &o.ScheduleID, &o.Due, &o.LastDue, &o.Count, &o.Outcome, &o.Reason, &o.Detail, &o.Run, &o.Settled,
		&o.TaskID, &o.MessageID, &o.PeerMessageID, &o.AttemptID, &o.CreatedAt)
	return o, notFound(err)
}

// Occurrences lists a schedule's newest occurrences, newest first.
func (s *Store) Occurrences(ctx context.Context, scheduleID string, limit int) ([]Occurrence, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences WHERE schedule_id=? ORDER BY sequence DESC LIMIT ?`,
		scheduleID, min(max(limit, 1), 500))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Occurrence{}
	for rows.Next() {
		o, err := scanOccurrence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OpenRun is a run whose task ended while its context stays open, and
// whether its report was accepted.
type OpenRun struct {
	TaskID, ContextID string
	Accepted          bool
}

// OpenRuns lists the runs of a schedule that ended while their context stays
// open, accepted or not.
func (s *Store) OpenRuns(ctx context.Context, scheduleID string) ([]OpenRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT o.task_id,c.id,EXISTS(SELECT 1 FROM results r WHERE `+currentReport+` AND r.accepted_at IS NOT NULL)
FROM schedule_occurrences o JOIN tasks t ON t.id=o.task_id JOIN contexts c ON c.id=t.context_id
WHERE o.schedule_id=? AND c.closed=0 AND t.state IN ('completed','failed','canceled','rejected')
ORDER BY o.sequence LIMIT 100`, scheduleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OpenRun{}
	for rows.Next() {
		var r OpenRun
		if err := rows.Scan(&r.TaskID, &r.ContextID, &r.Accepted); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// OpenOccurrence is the schedule's admitted run that has not settled, if any,
// whatever the length of its history.
func (s *Store) OpenOccurrence(ctx context.Context, scheduleID string) (*Occurrence, error) {
	o, err := scanOccurrence(s.db.QueryRowContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences
WHERE schedule_id=? AND outcome='admitted' AND settled='' ORDER BY sequence DESC LIMIT 1`, scheduleID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func scheduleEvent(ctx context.Context, tx *sql.Tx, id, kind, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO schedule_events(schedule_id,kind,detail,created_at) VALUES(?,?,?,?)`, id, kind, clipText(detail, 2048), now())
	return err
}

// ScheduleEvent is one recorded fact about a schedule.
type ScheduleEvent struct {
	Sequence  int64
	Kind      string
	Detail    string
	CreatedAt string
}

// ScheduleEvents lists a schedule's newest events, newest first.
func (s *Store) ScheduleEvents(ctx context.Context, id string, limit int) ([]ScheduleEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT sequence,kind,detail,created_at FROM schedule_events WHERE schedule_id=? ORDER BY sequence DESC LIMIT ?`,
		id, min(max(limit, 1), 500))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScheduleEvent{}
	for rows.Next() {
		var e ScheduleEvent
		if err := rows.Scan(&e.Sequence, &e.Kind, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// notifySchedule adds a schedule notice for its route, once per fact; a
// schedule with no route has no notice stream.
func notifySchedule(ctx context.Context, tx *sql.Tx, sc Schedule, fact, detail string) error {
	if sc.Route == "" {
		return nil
	}
	id, err := identifier("ntc_")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,route_version,kind,fact,schedule_id,detail,created_at)
SELECT ?,route,route_version,'schedule',?,id,?,? FROM schedules WHERE id=? AND route IS NOT NULL ON CONFLICT(fact) DO NOTHING`,
		id, "schedule:"+sc.ID+":"+fact, clipText(detail, 4096), now(), sc.ID)
	return err
}

// DueSchedules lists the active schedules whose next due is at or before
// at, and the final-pending routines due a try of their summary.
func (s *Store) DueSchedules(ctx context.Context, at time.Time) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduleColumns+scheduleFrom+` WHERE s.state IN ('active','final-pending') AND s.next_due<=?
ORDER BY s.next_due LIMIT 100`, Stamp(at))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// NextDue is the earliest next due of the active schedules and of the
// final-pending routines.
func (s *Store) NextDue(ctx context.Context) (time.Time, bool, error) {
	var next sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MIN(next_due) FROM schedules WHERE state IN ('active','final-pending')`).Scan(&next); err != nil || !next.Valid {
		return time.Time{}, false, err
	}
	t, err := time.Parse(time.RFC3339Nano, next.String)
	return t, err == nil, err
}
