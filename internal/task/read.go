package task

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// TaskReader supplies the ledger facts of a task view. A snapshot reader is
// valid only within its ReadTaskSnapshot callback and exposes no writes.
type TaskReader interface {
	Get(context.Context, string) (Task, error)
	// NoticeTask is a task's row with its context's option facts and executor
	// only.
	NoticeTask(context.Context, string) (Task, error)
	ContextOfIncarnation(context.Context, string) (string, error)
	// BriefReference reports whether the brief of the context's governing
	// turn carries taskID as a reference, and the holder that taskID must
	// have for it to be readable.
	BriefReference(ctx context.Context, contextID, taskID string) (holder string, ok bool, err error)
	Context(context.Context, string) (Context, error)
	Attempts(context.Context, string) ([]Attempt, error)
	AttemptResults(context.Context, string) (map[string]Result, error)
	// AttemptResult is one attempt's result; nil for none.
	AttemptResult(context.Context, string) (*Result, error)
	// PublishedReport is a swarm parent's report: its publication's result
	// with the parent's own acceptance; nil for none.
	PublishedReport(context.Context, string) (*Result, error)
	// AttemptSettings is the settings one attempt reported in effect; nil for
	// none.
	AttemptSettings(context.Context, string) (*TurnSettings, error)
	AttemptUsage(context.Context, string) (map[string][]TurnUsage, error)
	// ReadUsage is the usage read (Store.ReadUsage) in the same snapshot.
	ReadUsage(context.Context, UsageSelection, func(UsageRecord) error) (UsageRead, error)
	Messages(context.Context, string) ([]Message, error)
	Sends(context.Context, []string) (map[string][]Send, map[string]int, error)
	ActivityHead(context.Context, Scope) (int64, error)
	ActivityTail(context.Context, Scope, int64, int) ([]Line, error)
	ActivityDeletedAt(context.Context, Scope) (ActivityDeleted, error)
	// Uses are the file uses of owners of one kind, by owner.
	Uses(ctx context.Context, kind string, owners ...string) (map[string][]FileUse, error)
}

// ReadTaskSnapshot reads scope and all returned task data in one ledger
// snapshot. ReadOnly makes the pinned SQLite driver start a deferred read
// transaction, rather than the IMMEDIATE transaction used for writes. WAL
// writers can commit while it is open; none of their later data enters it.
func (s *Store) ReadTaskSnapshot(ctx context.Context, read func(TaskReader) error) error {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = read(taskSnapshot{tx})
	if err == nil {
		err = tx.Commit()
	}
	// database/sql may have rolled the transaction back on cancellation
	// before Commit or a query runs. Keep that outcome as cancellation,
	// rather than exposing its scheduling-dependent ErrTxDone.
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type taskSnapshot struct{ q querier }

func (r taskSnapshot) Get(ctx context.Context, id string) (Task, error) {
	return load(ctx, r.q, id)
}
func (r taskSnapshot) NoticeTask(ctx context.Context, id string) (Task, error) {
	return noticeTask(ctx, r.q, id)
}
func (r taskSnapshot) AttemptResult(ctx context.Context, attempt string) (*Result, error) {
	return attemptResult(ctx, r.q, attempt)
}
func (r taskSnapshot) PublishedReport(ctx context.Context, parent string) (*Result, error) {
	return publishedReport(ctx, r.q, parent)
}

func (r taskSnapshot) ContextOfIncarnation(ctx context.Context, inc string) (string, error) {
	return contextOfIncarnation(ctx, r.q, inc)
}
func (r taskSnapshot) BriefReference(ctx context.Context, contextID, taskID string) (string, bool, error) {
	return briefReference(ctx, r.q, contextID, taskID)
}
func (r taskSnapshot) Context(ctx context.Context, id string) (Context, error) {
	return contextByID(ctx, r.q, id)
}
func (r taskSnapshot) Attempts(ctx context.Context, id string) ([]Attempt, error) {
	return readAttempts(ctx, r.q, id)
}
func (r taskSnapshot) AttemptResults(ctx context.Context, id string) (map[string]Result, error) {
	return readAttemptResults(ctx, r.q, id)
}
func (r taskSnapshot) AttemptUsage(ctx context.Context, id string) (map[string][]TurnUsage, error) {
	return readAttemptUsage(ctx, r.q, id)
}
func (r taskSnapshot) Uses(ctx context.Context, kind string, owners ...string) (map[string][]FileUse, error) {
	return usesOf(ctx, r.q, kind, owners...)
}
func (r taskSnapshot) Messages(ctx context.Context, id string) ([]Message, error) {
	return readMessages(ctx, r.q, id)
}
func (r taskSnapshot) Sends(ctx context.Context, ids []string) (map[string][]Send, map[string]int, error) {
	return readSends(ctx, r.q, ids)
}
func (r taskSnapshot) ActivityHead(ctx context.Context, scope Scope) (int64, error) {
	return readActivityHead(ctx, r.q, scope)
}
func (r taskSnapshot) ActivityTail(ctx context.Context, scope Scope, upTo int64, n int) ([]Line, error) {
	return readActivityTail(ctx, r.q, scope, upTo, n)
}
func (r taskSnapshot) ActivityDeletedAt(ctx context.Context, scope Scope) (ActivityDeleted, error) {
	return readActivityDeletedAt(ctx, r.q, scope)
}

func (r taskSnapshot) AttemptSettings(ctx context.Context, id string) (*TurnSettings, error) {
	return attemptSettings(ctx, r.q, id)
}

// AttemptSettings is the settings attempt id reported in effect when it
// accepted its turn; nil for none.
func (s *Store) AttemptSettings(ctx context.Context, id string) (*TurnSettings, error) {
	return attemptSettings(ctx, s.db, id)
}

// NoticeTask reads what a notice's item shows of task id.
func (s *Store) NoticeTask(ctx context.Context, id string) (Task, error) {
	return noticeTask(ctx, s.db, id)
}

// PublishedReport reads a swarm parent's report (publishedReport).
func (s *Store) PublishedReport(ctx context.Context, parent string) (*Result, error) {
	return publishedReport(ctx, s.db, parent)
}

// AttemptResult reads one attempt's result; nil for none.
func (s *Store) AttemptResult(ctx context.Context, attempt string) (*Result, error) {
	return attemptResult(ctx, s.db, attempt)
}

const noticeTaskSelect = `SELECT ` + taskColumns + `,` + endUnknown + ` FROM tasks t WHERE t.id=?`

// noticeTask reads what a notice's item shows of its task: the task's row with
// EndUnknown, and its context's option facts and executor, in two statements.
func noticeTask(ctx context.Context, q querier, id string) (Task, error) {
	var unknown bool
	t, err := scanTask(andColumn{q.QueryRowContext(ctx, noticeTaskSelect, id), &unknown})
	if err != nil {
		return t, err
	}
	t.EndUnknown = unknown
	return withOptions(ctx, q, t)
}

// attemptResult reads one attempt's result by its key; nil for an attempt
// without one.
func attemptResult(ctx context.Context, q querier, attempt string) (*Result, error) {
	r, err := resultOf(ctx, q, attempt)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// BriefReference is briefReference outside a snapshot.
func (s *Store) BriefReference(ctx context.Context, contextID, taskID string) (string, bool, error) {
	return briefReference(ctx, s.db, contextID, taskID)
}

// briefReference: the references a brief turn carries (NextAttempt) of
// the task that governs the context's session now (governingTask): the
// task's own, checked against its holder, and for a swarm member the
// parent's, checked against the parent's holder (swarmReferences).
func briefReference(ctx context.Context, q querier, contextID, taskID string) (string, bool, error) {
	gov, err := governingTask(ctx, q, contextID)
	if err != nil || gov == "" {
		return "", false, err
	}
	g, err := load(ctx, q, gov)
	if err != nil {
		return "", false, err
	}
	if slices.Contains(g.ReferenceTaskIDs, taskID) {
		return g.Originator, true, nil
	}
	parent, err := memberParent(ctx, q, contextID)
	if err != nil || parent == "" {
		return "", false, err
	}
	p, err := load(ctx, q, parent)
	if err != nil {
		return "", false, err
	}
	return p.Originator, slices.Contains(p.ReferenceTaskIDs, taskID), nil
}

// governingTask is the task whose turn the context's session runs now:
// its unsettled attempt's, else the task its own background work holds
// live (a cycle, or an approval or question of it that waits); "" for an
// idle session, as after a turn that ended without a report.
func governingTask(ctx context.Context, q querier, contextID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT a.task_id FROM attempts a JOIN sessions s ON s.id=a.session_id
WHERE s.context_id=? AND a.phase NOT IN `+settledPhases+` ORDER BY a.sequence LIMIT 1`, contextID).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	h, err := holderIn(ctx, q, contextID)
	if err != nil || !h.live {
		return "", err
	}
	return h.taskID, nil
}
