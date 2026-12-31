package task

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/files"
)

// Store has one service-owned connection. CLI clients never open the database.
type Store struct {
	// db reads; writes is the same database, for writable, open and Close.
	db     reader
	writes *sql.DB
	wakes  wakes
	// commits counts the commits that changed a row (Commits).
	commits atomic.Int64
	stmts   statements
	// drain is drainQuery and changes changesQuery, which every write
	// transaction runs.
	drain, changes *sql.Stmt
	// notes say what the migrations this open applied changed.
	notes []string
	// afterOpenTasksPage, a test seam, runs after OpenTasksOf read its
	// page and count, before it completes the tasks
	// (TestOpenTasksPageAndCountAreOneState).
	afterOpenTasksPage func()
	// afterBudgetSum, a test seam, runs where a budget deletion has summed the
	// kept bytes and not yet deleted.
	afterBudgetSum func()
	// handleRandom, a test seam, is the source of new roster handles
	// (SetHandleRandom); nil is crypto/rand.
	handleRandom io.Reader
	// defaultRelay is the relay setting's default (SetDefaultRelay); ""
	// is DefaultRelayURL.
	defaultRelay string
	// files is the files folder (SetFiles); nil refuses files.
	files *files.Store
}

// reads is what a reader of the ledger may do: no Exec.
type reads interface {
	querier
	PrepareContext(context.Context, string) (*sql.Stmt, error)
}

// reader is the ledger for all but its writers (writable).
type reader struct {
	reads
	begin func(context.Context) (readTx, error)
}

// readTx is a read-only transaction: all its reads see one state.
type readTx struct {
	reads
	driver.Tx // Commit and Rollback
}

func readerOf(db *sql.DB) reader {
	return reader{db, func(ctx context.Context) (readTx, error) {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		return readTx{tx, tx}, err
	}}
}

// MigrationNotes says what the ledger steps applied at this open changed,
// for the daemon's log.
func (s *Store) MigrationNotes() []string { return s.notes }

// closeWait bounds Close's wait for a connection that is still in use.
const closeWait = 5 * time.Second

// Close closes the ledger. database/sql closes a connection in use only when
// it comes back: a transaction or rows whose context ended give theirs back in
// the background, after their caller returned. Close waits for that, so when
// it returns no connection to the file is open and the last one's close has
// checkpointed the WAL. The wait is bounded: database/sql can leave a
// requested open counted after Close, which no wait settles.
//
// That last close checkpoints only on a connection whose interrupt flag is
// clear. A canceled context interrupts the statement it runs, and SQLite keeps
// the flag until the connection's next statement starts, so a connection
// interrupted last (a daemon stop) would leave the WAL. Close therefore takes
// the connection, opening one if a discarded connection left none, runs one
// statement on it and closes the pool while it holds it: releasing it then is
// the last close, with the flag clear.
func (s *Store) Close() error {
	s.stmts.close()
	s.drain.Close()
	s.changes.Close()
	end := time.Now().Add(closeWait)
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	last, connErr := s.writes.Conn(ctx)
	if connErr == nil {
		// Not under ctx: its deadline would interrupt this statement.
		_, _ = last.ExecContext(context.Background(), `SELECT 1`)
	}
	err := s.writes.Close()
	if connErr == nil {
		_ = last.Close()
	}
	for s.writes.Stats().OpenConnections > 0 && time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	return err
}

// statements are the hot reads, each prepared once (Store.query). The
// driver's steps run them for every session; parsing each anew cost more
// than running it.
type statements struct {
	mu sync.Mutex
	m  map[string]*sql.Stmt
}

func (st *statements) close() {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range st.m {
		p.Close()
	}
	st.m = nil
}

// prepared returns query prepared on the database, preparing it the first
// time; database/sql prepares it again on a connection that has not seen
// it. It must not run inside a transaction: preparing takes the
// connection, which the transaction holds.
func (s *Store) prepared(ctx context.Context, query string) (*sql.Stmt, error) {
	st := &s.stmts
	st.mu.Lock()
	p := st.m[query]
	st.mu.Unlock()
	if p != nil {
		return p, nil
	}
	// Prepared without the lock: preparing waits for the connection, which
	// a transaction may hold meanwhile.
	p, err := s.db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if q := st.m[query]; q != nil {
		p.Close()
		return q, nil
	}
	if st.m == nil {
		st.m = map[string]*sql.Stmt{}
	}
	st.m[query] = p
	return p, nil
}

// query runs a prepared query outside a transaction.
func (s *Store) query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	p, err := s.prepared(ctx, query)
	if err != nil {
		return nil, err
	}
	return p.QueryContext(ctx, args...)
}

// queryRow runs a prepared one-row query outside a transaction.
func (s *Store) queryRow(ctx context.Context, query string, args ...any) scanner {
	p, err := s.prepared(ctx, query)
	if err != nil {
		return failedRow{err}
	}
	return p.QueryRowContext(ctx, args...)
}

// failedRow is a row whose query could not be prepared.
type failedRow struct{ err error }

func (r failedRow) Scan(...any) error { return r.err }

const pageSize = 100

var profileName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func now() string { return Stamp(time.Now()) }

func identifier(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// NewKey returns a fresh request key for callers that mint one before sending.
func NewKey() string {
	k, err := identifier("key_")
	if err != nil {
		panic(err)
	}
	return k
}

func short(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 256 }

// inTx runs fn in one immediate transaction. When ctx carries a joined
// handle's fence (WithFence), the transaction first checks it, so an
// operation commits only while the handle is still bound to the calling
// connection and has not left.
func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.commit(ctx, func(tx *sql.Tx) error {
		if f, ok := FenceFrom(ctx); ok {
			if err := checkFence(ctx, tx, f); err != nil {
				return err
			}
		}
		if err := fn(tx); err != nil {
			return err
		}
		return settleSwarms(ctx, tx)
	})
}

// exec runs one statement that writes, outside a transaction of the caller.
func (s *Store) exec(ctx context.Context, query string, args ...any) (res sql.Result, err error) {
	err = s.commit(ctx, func(tx *sql.Tx) (err error) {
		res, err = tx.ExecContext(ctx, query, args...)
		return err
	})
	return res, err
}

// writable is the ledger's connection with SQLite's leave to write, which
// done ends. commit and Compact alone take it: on any other way SQLite refuses a
// write (wakeSchema), also one hidden in a query.
func (s *Store) writable(ctx context.Context) (conn *sql.Conn, done func(), err error) {
	if conn, err = s.writes.Conn(ctx); err != nil {
		return nil, nil, err
	}
	done = func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA query_only=ON`); err != nil {
			// It could still write: the pool drops it and opens another.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		conn.Close()
	}
	if _, err = conn.ExecContext(ctx, `PRAGMA query_only=OFF`); err != nil {
		done()
	}
	return conn, done, err
}

// commit is the one place where the ledger commits: after a commit that
// changed a row it publishes the transaction's wakes with WakeCommit.
func (s *Store) commit(ctx context.Context, fn func(*sql.Tx) error) error {
	conn, done, err := s.writable(ctx)
	if err != nil {
		return err
	}
	defer done()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	count := tx.StmtContext(ctx, s.changes)
	var before, after int64
	if err := count.QueryRowContext(ctx).Scan(&before); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := count.QueryRowContext(ctx).Scan(&after); err != nil {
		return err
	}
	keys, err := drainWakes(ctx, tx, tx.StmtContext(ctx, s.drain))
	if err != nil {
		return err
	}
	if after != before {
		keys = append(keys, WakeCommit)
	}
	if err := tx.Commit(); err != nil {
		// SQLite may have committed before it failed: everyone reads.
		s.commits.Add(1)
		s.wakes.publish([]string{wakeAll})
		return err
	}
	if after != before && ctx.Value(streamKey{}) == nil {
		s.commits.Add(1)
	}
	s.wakes.publish(keys)
	return nil
}

// Commits counts the commits of this run that changed a row: while it stands,
// a list read after it was taken is current. Left out are the two streams that
// change no task's state, no report and no claim, and make a commit every few
// seconds: a waiter's poll, which stamps when it was seen, and pages of
// activity lines alone. What depends on such a stamp's age needs a clock.
func (s *Store) Commits() int64 { return s.commits.Load() }

type streamKey struct{}

// stream marks ctx's commits as ones that Commits leaves out.
func stream(ctx context.Context) context.Context { return context.WithValue(ctx, streamKey{}, true) }

type scanner interface{ Scan(...any) error }

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// event records a fact about a task, attributed to an attempt and that
// attempt's generation when attempt is set, else to the task's generation.
func event(ctx context.Context, tx *sql.Tx, taskID, attemptID, kind, detail string) error {
	return eventBy(ctx, tx, taskID, attemptID, kind, detail, "")
}

// eventBy is an event that a device of the owner web listener caused; "" is
// none.
func eventBy(ctx context.Context, tx *sql.Tx, taskID, attemptID, kind, detail, deviceID string) error {
	var res sql.Result
	var err error
	if attemptID != "" {
		res, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,attempt_id,generation,kind,detail,device_id,created_at)
SELECT task_id,id,generation,?,?,?,? FROM attempts WHERE id=? AND task_id=?`, kind, detail, nullable(deviceID), now(), attemptID, taskID)
	} else {
		res, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,generation,kind,detail,device_id,created_at)
SELECT id,generation,?,?,?,? FROM tasks WHERE id=?`, kind, detail, nullable(deviceID), now(), taskID)
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("event subject is missing"))
	}
	return nil
}

// nullable is NULL for "".
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const taskColumns = `t.sequence,t.id,t.context_id,COALESCE(t.route,t.originator),t.request_key,t.profile,t.cwd,t.brief,t.state,
COALESCE(t.reason,''),t.cancel_requested,t.generation,COALESCE(t.current_attempt,''),t.created_at,t.updated_at,COALESCE(t.cancel_basis,''),t.title,
t.start,t.options,t.version,COALESCE(t.latest_plan,''),COALESCE(t.cancel_by,''),COALESCE(t.cancel_close,''),COALESCE(t.cancel_closed,'')`

func scanTask(row scanner) (Task, error) {
	var t Task
	var call, latest string
	err := row.Scan(&t.Sequence, &t.ID, &t.ContextID, &t.Originator, &t.Key, &t.Profile, &t.Cwd, &t.Brief, &t.State,
		&t.Reason, &t.CancelRequested, &t.Generation, &t.AttemptID, &t.CreatedAt, &t.UpdatedAt, &t.CancelBasis, &t.Title, &t.Start, &call, &t.Version, &latest,
		&t.CancelBy, &t.CancelClose, &t.CancelClosed)
	if err != nil {
		return t, notFound(err)
	}
	if latest != "" {
		if err := json.Unmarshal([]byte(latest), &t.LatestPlan); err != nil {
			return t, err
		}
	}
	return t, json.Unmarshal([]byte(call), &t.Call)
}

// load reads a task with its references and current result.
func load(ctx context.Context, q querier, id string) (Task, error) {
	t, err := scanTask(q.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks t WHERE t.id=?`, id))
	if err != nil {
		return t, err
	}
	return complete(ctx, q, t)
}

// waitEndedSQL is IdleView.WaitEnded of attempt a.
const waitEndedSQL = `COALESCE((SELECT e.detail FROM events e WHERE e.task_id=a.task_id AND e.attempt_id=a.id AND e.kind='attempt.wait.ended'
  ORDER BY e.sequence DESC LIMIT 1),'')`

// idleOf reads what the task's current attempt showed after its idle turn
// end, while the task waits with reason no-report; nil otherwise.
func idleOf(ctx context.Context, q querier, t Task) (*IdleView, error) {
	if t.State != InputRequired || t.Reason != ReasonNoReport || t.AttemptID == "" {
		return nil, nil
	}
	var v IdleView
	err := q.QueryRowContext(ctx, `SELECT background,background_unknown,harness_error,tools_failed,refused,after_idle,COALESCE(after_idle_at,''),`+waitEndedSQL+`
FROM attempts a WHERE a.id=? AND a.idle=1`, t.AttemptID).
		Scan(&v.Background, &v.BackgroundUnknown, &v.HarnessError, &v.ToolsFailed, &v.Refused, &v.AfterIdle, &v.AfterIdleAt, &v.WaitEnded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &v, err
}

func complete(ctx context.Context, q querier, t Task) (Task, error) {
	rows, err := q.QueryContext(ctx, `SELECT reference_id FROM task_references WHERE task_id=? ORDER BY position`, t.ID)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	t.ReferenceTaskIDs = []string{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return t, err
		}
		t.ReferenceTaskIDs = append(t.ReferenceTaskIDs, ref)
	}
	if err := rows.Err(); err != nil {
		return t, err
	}
	if t.Workspace, err = workspaceOf(ctx, q, t.ContextID); err != nil {
		return t, err
	}
	if t, err = withOptions(ctx, q, t); err != nil {
		return t, err
	}
	if t, err = withWaiting(ctx, q, t); err != nil {
		return t, err
	}
	if t.Routine, err = routineOf(ctx, q, t.ID); err != nil {
		return t, err
	}
	if t.HarnessSession, err = harnessSessionOf(ctx, q, t.ContextID); err != nil {
		return t, err
	}
	var reason, since string
	err = q.QueryRowContext(ctx, `SELECT unreachable,unreachable_since FROM sessions
WHERE context_id=? AND unreachable IS NOT NULL AND ? IN ('submitted','working','input-required')`, t.ContextID, t.State).Scan(&reason, &since)
	switch {
	case err == nil:
		t.HostUnreachable = hostCondition(reason, since)
	case !errors.Is(err, sql.ErrNoRows):
		return t, err
	}
	if t.Idle, err = idleOf(ctx, q, t); err != nil {
		return t, err
	}
	if t.Turn, err = turnNote(ctx, q, t); err != nil {
		return t, err
	}
	if t.Swarm, err = swarmOf(ctx, q, t.ID); err != nil {
		return t, err
	}
	if t.Swarm != nil {
		// A parent's report is its publication's result, with the
		// parent's own acceptance.
		if p := t.Swarm.Publication; p != nil {
			if t.Result, err = reportOf(ctx, q, t.State, p.AttemptID); t.Result != nil {
				t.Result.AcceptedAt = p.AcceptedAt
			}
		}
		return t, err
	}
	t.Result, err = reportOf(ctx, q, t.State, t.AttemptID)
	return t, err
}

// contextFactsSelect is a task's context facts (withOptions): ?1 the task, ?2
// its context.
const contextFactsSelect = `SELECT provider,options,COALESCE(config,''),COALESCE(launch,''),COALESCE(assignee,''),adjust,adjust_effective,adjust_unverified,
COALESCE((SELECT settings FROM attempts WHERE task_id=?1 AND settings IS NOT NULL ORDER BY sequence DESC LIMIT 1),''),
COALESCE((SELECT handle FROM agents WHERE kind='executor' AND native_key=contexts.id),''),
COALESCE((SELECT id FROM tasks WHERE context_id=contexts.id ORDER BY sequence LIMIT 1),''),
COALESCE((SELECT json_extract(x.config,'$.leftOut') FROM sessions x WHERE x.context_id=contexts.id AND json_valid(x.config)),'')
FROM contexts WHERE id=?2`

// withOptions completes t with its context's facts: its provider,
// assignee, executor and option facts (one statement).
func withOptions(ctx context.Context, q querier, t Task) (Task, error) {
	var options, config, launch, adjust, effective, unverified, ran, launchTask, leftOut string
	if err := q.QueryRowContext(ctx, contextFactsSelect, t.ID, t.ContextID).Scan(&t.Provider, &options, &config, &launch, &t.Assignee, &adjust, &effective, &unverified, &ran, &t.Executor, &launchTask, &leftOut); err != nil {
		return t, err
	}
	var err error
	if t.OptionFacts, err = optionFacts(t.ID, launchTask, t.Call, options, config, launch, adjust, effective, unverified, ran); err != nil {
		return t, err
	}
	t.OptionFacts.LeftOut = rawOrNil(leftOut)
	return t, nil
}

// withWaiting completes t with what it waits for (its workspace, its
// background work or its routine's next run) and its oldest open ask.
func withWaiting(ctx context.Context, q querier, t Task) (Task, error) {
	var err error
	if t.Waiting, err = waiting(ctx, q, t); err != nil {
		return t, err
	}
	if t.Background, err = backgroundOf(ctx, q, t); err != nil {
		return t, err
	}
	if t.Background != nil {
		t.Waiting = waitingText(*t.Background)
	} else if t.State == Working {
		// A routine waits between runs.
		waits, err := routineWaits(ctx, q, []string{t.ID})
		if err != nil {
			return t, err
		}
		if h, ok := waits[t.ID]; ok {
			t.Waiting = h.line()
		}
	}
	asks, err := openAsks(ctx, q, []string{t.ID})
	if err != nil {
		return t, err
	}
	t.AskedAt = asks[t.ID]
	return t, nil
}

// reportOf reads a task's report, as currentReport matches it: the result
// of its current attempt when Reported(state), else none.
func reportOf(ctx context.Context, q querier, state, attemptID string) (*Result, error) {
	if attemptID == "" || !Reported(state) {
		return nil, nil
	}
	r, err := resultOf(ctx, q, attemptID)
	switch {
	case err == nil:
		return &r, nil
	case errors.Is(err, ErrNotFound):
		return nil, nil
	}
	return nil, err
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// heldBy checks that originator holds the task now: its route, else the
// originator that delegated it. A task held by another is ErrNotFound, as a
// missing one, so a check reveals nothing.
func heldBy(ctx context.Context, q querier, taskID, originator string) error {
	var holder string
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(route,originator) FROM tasks WHERE id=?`, taskID).Scan(&holder); err != nil {
		return notFound(err)
	}
	if holder != originator {
		return ErrNotFound
	}
	return nil
}

func resultOf(ctx context.Context, q querier, attemptID string) (Result, error) {
	var r Result
	var commits, checks, questions, typed string
	var accepted sql.NullString
	err := q.QueryRowContext(ctx, `SELECT attempt_id,source,outcome,summary,branch,commits,checks,questions,late,created_at,accepted_at,outputs
FROM results WHERE attempt_id=?`, attemptID).Scan(&r.AttemptID, &r.Source, &r.Outcome, &r.Summary, &r.Branch,
		&commits, &checks, &questions, &r.Late, &r.CreatedAt, &accepted, &typed)
	if err != nil {
		return r, notFound(err)
	}
	r.AcceptedAt = accepted.String
	for _, f := range []struct {
		raw string
		dst *[]string
	}{{commits, &r.Commits}, {checks, &r.Checks}, {questions, &r.Questions}} {
		if err := json.Unmarshal([]byte(f.raw), f.dst); err != nil {
			return r, err
		}
	}
	return r, json.Unmarshal([]byte(typed), &r.Outputs)
}

// Get reads one task.
func (s *Store) Get(ctx context.Context, id string) (Task, error) {
	return load(ctx, s.db, id)
}

// questionWaits and approvalWaits match a task t with a question or a
// permission request that waits for its originator (pending, not answered or
// decided, not escalated), whatever the task's state.
const (
	questionWaits = `EXISTS(SELECT 1 FROM questions q WHERE q.task_id=t.id AND q.state='pending' AND q.action IS NULL AND q.escalated=0)`
	approvalWaits = `EXISTS(SELECT 1 FROM approvals a WHERE a.task_id=t.id AND a.state='pending' AND a.decision IS NULL AND a.escalated=0)`
)

// memberQuestionWaits and memberApprovalWaits match a swarm parent t whose
// member has such a request: the request's public task is the parent
// (requestFrom), so a reason filter lists the parent. A member's own wait
// and close checks keep the member-local conditions above.
const (
	memberQuestionWaits = `EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id JOIN questions q ON q.task_id=mt.id
  WHERE m.parent_task=t.id AND q.state='pending' AND q.action IS NULL AND q.escalated=0)`
	memberApprovalWaits = `EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id JOIN approvals a ON a.task_id=mt.id
  WHERE m.parent_task=t.id AND a.state='pending' AND a.decision IS NULL AND a.escalated=0)`
)

// openTask matches an open task t: not ended, ended with a report not accepted
// yet, or with a question or approval that waits. TaskFilter.Open and
// CloseIfSettled share it.
const openTask = `(t.state IN ('submitted','working','input-required')
  OR ` + unacceptedReport + `
  OR ` + questionWaits + ` OR ` + approvalWaits + `)`

// requestOpen matches a task t with a question or approval that waits, for its
// originator or for the owner alone. Whether anyone can still answer it is for
// PublicNeedsOf.
const requestOpen = `(EXISTS(SELECT 1 FROM questions oq WHERE oq.task_id=t.id AND oq.state='pending' AND oq.action IS NULL)
  OR EXISTS(SELECT 1 FROM approvals oa WHERE oa.task_id=t.id AND oa.state='pending' AND oa.decision IS NULL))`

// Reported reports whether a task in state has a report.
func Reported(state string) bool {
	return state == Completed || state == Failed
}

// currentReport matches the result r that is task t's report, as Reported
// decides it.
const currentReport = `r.attempt_id=t.current_attempt AND t.state IN ('` + Completed + `','` + Failed + `')`

// unacceptedReport matches a task t whose report (currentReport) is not
// accepted yet.
const unacceptedReport = `(EXISTS(SELECT 1 FROM results r WHERE ` + currentReport + ` AND r.accepted_at IS NULL) OR ` + unacceptedPublication + `)`

// taskWaits matches a task t that keeps its context from closing, also after
// its report is accepted (ContextTask TaskWaits). The close (CloseIfSettled)
// and what views offer to close (ContextTasks) share it.
const taskWaits = `(t.state IN ('submitted','working','input-required') OR ` + questionWaits + ` OR ` + approvalWaits + ` OR ` + ownerWaits + `)`

// endUnknown matches a task t whose current turn has no known end, also after
// its report: only the owner's resolution settles it.
const endUnknown = `(COALESCE(t.reason,'')='` + ReasonOwnerResolution + `'
  OR EXISTS(SELECT 1 FROM attempts ow WHERE ow.id=t.current_attempt AND ow.phase='` + PhaseUncertain + `'))`

// ownerWaits matches a task t that waits for the owner, also when it ended: a
// question only when it is a link or escalated. A follow-up accepts no such
// task, nor one whose question waits for its caller (questionWaits). A new
// owner wait belongs here.
const ownerWaits = `(` + endUnknown + `
  OR EXISTS(SELECT 1 FROM questions oq WHERE oq.task_id=t.id AND oq.state='pending' AND oq.action IS NULL AND (oq.escalated=1 OR oq.mode='url'))
  OR EXISTS(SELECT 1 FROM approvals oa WHERE oa.task_id=t.id AND oa.state='pending' AND oa.decision IS NULL
    AND ` + noAgentDecides + `))`

// TaskFilter selects tasks. Empty fields match everything.
//
// Reason also matches a task with a question or approval that waits
// (questionWaits, approvalWaits), and Open keeps such a task.
type TaskFilter struct {
	Originator string
	State      string
	Reason     string
	// Open keeps tasks that have not ended, ended with a report that is not
	// accepted yet, or have a question or approval that waits.
	Open bool
	// Asking, with Open, also keeps a task whose request waits for the owner
	// alone, until that ends (requestOpen).
	Asking bool
	// Newest lists newest first: After, when set, is then the sequence the
	// page starts below.
	Newest bool
	After  int64
	// Assignees, when set, lists the peer tasks assigned to these handles
	// instead of the tasks an originator holds.
	Assignees []string
	// Limit is the page size, 1 to 100; 0 is 100.
	Limit int
}

// List pages tasks by sequence, oldest first unless Newest, at most Limit
// per page; more reports that another page follows the last task returned.
func (s *Store) List(ctx context.Context, f TaskFilter) (_ []Task, more bool, _ error) {
	if f.After < 0 || (f.Assignees != nil && f.Originator != "") || f.Limit < 0 || f.Limit > pageSize {
		return nil, false, ErrInvalid
	}
	limit := f.Limit
	if limit == 0 {
		limit = pageSize
	}
	var assignees any
	if f.Assignees != nil {
		assignees = jsonList(f.Assignees)
	}
	page, order := `t.sequence>?`, `t.sequence`
	if f.Newest {
		page, order = `(?1=0 OR t.sequence<?1)`, `t.sequence DESC`
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks t
WHERE `+page+` AND (?='' OR COALESCE(t.route,t.originator)=?) AND (?='' OR t.state=?)
  AND (?='' OR t.reason=? OR (?='`+ReasonQuestion+`' AND (`+questionWaits+` OR `+memberQuestionWaits+`))
    OR (?='`+ReasonApproval+`' AND (`+approvalWaits+` OR `+memberApprovalWaits+`)))
  AND (NOT ? OR `+openTask+` OR (? AND `+requestOpen+`))
  AND (? IS NULL OR t.context_id IN (SELECT id FROM contexts WHERE assignee IN (SELECT value FROM json_each(?))))
ORDER BY `+order+` LIMIT ?`, f.After, f.Originator, f.Originator, f.State, f.State, f.Reason, f.Reason, f.Reason, f.Reason, f.Open, f.Asking, assignees, assignees, limit+1)
	if err != nil {
		return nil, false, err
	}
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			rows.Close()
			return nil, false, err
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if more = len(out) > limit; more {
		out = out[:limit]
	}
	for i := range out {
		if out[i], err = complete(ctx, s.db, out[i]); err != nil {
			return nil, false, err
		}
	}
	if out == nil {
		out = []Task{}
	}
	return out, more, nil
}

// Events pages the event log, optionally for one task.
func (s *Store) Events(ctx context.Context, taskID string, after int64) ([]Event, error) {
	if after < 0 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sequence,task_id,COALESCE(attempt_id,''),generation,kind,detail,COALESCE(device_id,''),created_at
FROM events WHERE sequence>? AND (?='' OR task_id=?) ORDER BY sequence LIMIT ?`, after, taskID, taskID, pageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Sequence, &e.TaskID, &e.AttemptID, &e.Generation, &e.Kind, &e.Detail, &e.DeviceID, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Attempts reads a task's attempts in order.
func (s *Store) Attempts(ctx context.Context, taskID string) ([]Attempt, error) {
	return readAttempts(ctx, s.db, taskID)
}

func readAttempts(ctx context.Context, q querier, taskID string) ([]Attempt, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE task_id=? ORDER BY sequence`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Attempt{}
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AttemptResults returns the result of each of a task's attempts that has
// one, by attempt id: late reports of earlier attempts included.
func (s *Store) AttemptResults(ctx context.Context, taskID string) (map[string]Result, error) {
	return readAttemptResults(ctx, s.db, taskID)
}

func readAttemptResults(ctx context.Context, q querier, taskID string) (map[string]Result, error) {
	rows, err := q.QueryContext(ctx, `SELECT attempt_id FROM results WHERE task_id=?`, taskID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]Result{}
	for _, id := range ids {
		if out[id], err = resultOf(ctx, q, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// digest identifies a delegation's content, so a repeated key with changed
// content conflicts instead of returning a different task.
func digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// MaxTitle bounds a task's title (and a workspace's, which a delegation copies
// from it), in characters. Each surface with less room shortens it for
// display.
const MaxTitle = 160

// MaxLabel bounds an agent's, a schedule's and a routine's name, in
// characters.
const MaxLabel = 80

// CheckTitle reports whether s is a task title: one line of at most
// MaxTitle characters of UTF-8, without control characters, not blank and
// without leading or trailing space.
func CheckTitle(s string) bool { return checkLine(s, MaxTitle) }

// CheckLabel reports whether s is a name: CheckTitle's rule with at most
// MaxLabel characters.
func CheckLabel(s string) bool { return checkLine(s, MaxLabel) }

func checkLine(s string, max int) bool {
	if strings.TrimSpace(s) != s || s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// DelegateOutcome says what a delegation did with its request, as the
// transaction that decided it saw.
type DelegateOutcome int

const (
	DelegateCreated DelegateOutcome = iota
	DelegateFoundByKey
	DelegateFoundRecent
	DelegateFoundByReceipt
)

// Repeat reports whether the request found an earlier task.
func (o DelegateOutcome) Repeat() bool { return o != DelegateCreated }

// Delegate records a task, in a new context or an existing one of the same
// originator. The originator's request key makes it idempotent: a repeat with
// the same content returns the original task, a changed one conflicts. With
// in.Recent set, an identical request of the originator recorded within that
// window is returned too. The outcome says which happened.
func (s *Store) Delegate(ctx context.Context, in Delegate) (_ Task, outcome DelegateOutcome, _ error) {
	peer, err := in.check()
	if err != nil {
		return Task{}, DelegateCreated, err
	}
	sum := delegateDigest(in)
	var out Task
	var followed []string
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var id string
		r, found, err := linked(ctx, tx, in.Receipt, ReceiptDelegate, func() (string, error) {
			var accepted *[]string
			if in.Receipt == nil {
				// Only a delegation on this machine accepts what it consumes,
				// never a machine's request.
				accepted = &followed
			}
			err := s.delegateTx(ctx, tx, in, sum, peer, &id, &outcome, accepted)
			return id, err
		})
		if err == nil {
			if found {
				id, outcome = r.TaskID, DelegateFoundByReceipt
			}
			out, err = load(ctx, tx, id)
		}
		if err == nil && outcome == DelegateCreated && out.Start == StartWorkspaceIdle && len(out.ReferenceTaskIDs) > 0 {
			out.NewerOpen, err = newerOpen(ctx, tx, out, in.Originator)
		}
		return err
	})
	if err == nil && len(followed) > 0 {
		out.Accepted = followed
	}
	return out, outcome, err
}

// check refuses a delegation no rule admits; peer reports a peer task. A
// field the agent gave that breaks a rule is a Cause, each named
// (Invalid); a field only the service sets is plain ErrInvalid.
func (in Delegate) check() (peer bool, _ error) {
	peer = in.Assignee != "" || in.To != ""
	idle := in.Start == StartWorkspaceIdle
	var c causes
	c.short("originator", in.Originator)
	c.short("key", in.Key)
	switch {
	case strings.TrimSpace(in.Brief) == "":
		c.add(Cause{Field: "brief", Rule: RuleMissing})
	case len(in.Brief) > 256<<10:
		c.add(Cause{Field: "brief", Rule: RuleTooLong, Size: len(in.Brief), Limit: 256 << 10})
	case peer && len(in.Brief) > MaxMessageBody:
		c.add(Cause{Field: "brief", Rule: RuleTooLong, Size: len(in.Brief), Limit: MaxMessageBody, With: "to"})
	case peer && !CheckBody(in.Brief):
		c.add(Cause{Field: "brief", Rule: RuleBadValue, With: "to"})
	}
	if len(in.ReferenceTaskIDs) > 32 {
		c.add(Cause{Field: "referenceTaskIds", Rule: RuleTooMany, Size: len(in.ReferenceTaskIDs), Limit: 32})
	}
	if in.Title != "" && !CheckTitle(in.Title) {
		c.add(Cause{Field: "title", Rule: RuleBadValue})
	}
	for _, f := range []struct{ field, v string }{{"profile", in.Profile}, {"provider", in.Provider}} {
		if f.v != "" && !profileName.MatchString(f.v) {
			c.add(Cause{Field: f.field, Rule: RuleBadValue, Given: f.v})
		}
	}
	for _, f := range []struct{ field, v string }{{"model", in.Options.Model}, {"effort", in.Options.Effort}, {"mode", in.Options.Mode}, {"speed", in.Options.Speed}} {
		if len(f.v) > 256 {
			c.add(Cause{Field: f.field, Rule: RuleTooLong, Size: len(f.v), Limit: 256})
		}
	}
	if in.Cwd != "" && (!filepath.IsAbs(in.Cwd) || filepath.Clean(in.Cwd) != in.Cwd) {
		c.add(Cause{Field: "cwd", Rule: RuleNotAbsolute, Given: in.Cwd})
	}
	if in.Routine != nil && len(in.Routine.Given) > 4096 {
		c.add(Cause{Field: "routine", Rule: RuleTooLong, Size: len(in.Routine.Given), Limit: 4096})
	}
	worktreeOff := in.WorktreeOption != nil && !*in.WorktreeOption
	if peer {
		with := "to"
		if in.To == "" {
			with = "a peer context"
		}
		c.notWith(in.Routine != nil, "routine", "", with)
		c.notWith(in.Profile != "", "profile", in.Profile, with)
		c.notWith(in.Provider != "", "provider", in.Provider, with)
		c.notWith(in.Options.Model != "", "model", in.Options.Model, with)
		c.notWith(in.Options.Effort != "", "effort", in.Options.Effort, with)
		c.notWith(in.Options.Mode != "", "mode", in.Options.Mode, with)
		c.notWith(in.Options.Speed != "", "speed", in.Options.Speed, with)
		c.notWith(in.Cwd != "", "cwd", in.Cwd, with)
		c.notWith(in.WorktreeOption != nil, "worktree", worktreeText(in.WorktreeOption), with)
		c.notWith(in.Base != "", "base", in.Base, with)
		c.notWith(in.Branch != "", "branch", in.Branch, with)
		c.notWith(in.Name != "", "name", in.Name, with)
		c.notWith(in.Workspace != "", "workspace", in.Workspace, with)
		c.notWith(in.DefaultBase, "defaultBase", "", with)
		c.notWith(idle, "start", in.Start, with)
		if len(in.To) > 256 {
			c.add(Cause{Field: "to", Rule: RuleTooLong, Size: len(in.To), Limit: 256})
		}
	}
	if !peer && in.ContextID == "" {
		if in.Profile == "" && in.Provider == "" {
			c.add(Cause{Field: "provider", Rule: RuleMissing})
		}
		if in.Cwd == "" {
			c.add(Cause{Field: "cwd", Rule: RuleMissing})
		}
	}
	if worktreeOff && !peer {
		c.notWith(in.Base != "", "base", in.Base, "worktree false")
		c.notWith(in.Branch != "", "branch", in.Branch, "worktree false")
		c.notWith(in.Workspace != "", "workspace", in.Workspace, "worktree false")
	}
	// A new context joins an existing workspace, resolved by the service, or
	// gets a new one; never both.
	if in.Workspace != "" && !peer {
		c.notWith(in.Base != "", "base", in.Base, "workspace")
		c.notWith(in.Branch != "", "branch", in.Branch, "workspace")
	}
	c.notWith(in.ContextID != "" && in.Branch != "" && !peer, "branch", in.Branch, "contextId")
	// A name's rule (CheckTitle) applies to new work, after the key lookup, so
	// a retry of a request from before that rule (a name of at most 256 bytes
	// then) still finds its task; this bound only keeps out what neither rule
	// admits.
	if len(in.Name) > 4*MaxLabel {
		c.add(Cause{Field: "name", Rule: RuleTooLong, Size: len(in.Name), Limit: 4 * MaxLabel})
	}
	if len(in.Workspace) > 4*MaxTitle {
		c.add(Cause{Field: "workspace", Rule: RuleTooLong, Size: len(in.Workspace), Limit: 4 * MaxTitle})
	}
	// A default base goes with the base of a new worktree, never alone.
	if in.DefaultBase {
		switch {
		case in.Base == "":
			c.add(Cause{Field: "defaultBase", Rule: RuleNeeds, With: "base"})
		case !validRef(in.Base):
			c.add(Cause{Field: "base", Rule: RuleBadValue, Given: in.Base})
		}
		if !peer {
			c.notWith(in.ContextID != "", "defaultBase", "", "contextId")
			c.notWith(in.Workspace != "", "defaultBase", "", "workspace")
			c.notWith(worktreeOff, "defaultBase", "", "worktree false")
		}
	}
	// Only a task in an existing workspace waits for it: one it joins, or
	// its continued context's (checked with the context).
	switch in.Start {
	case "", StartNow:
	case StartWorkspaceIdle:
		if !peer && in.ContextID == "" && in.Join == "" {
			c.add(Cause{Field: "start", Rule: RuleNeeds, Given: in.Start, With: "workspace or contextId"})
		}
	default:
		c.add(Cause{Field: "start", Rule: RuleBadValue, Given: in.Start})
	}
	if err := c.err(); err != nil {
		return peer, err
	}
	// What only the service and the federation set, checked after what the
	// agent gave, so a missing cwd is named before the join it left unresolved.
	if in.Recent < 0 || (in.Routine != nil && in.Receipt != nil) || (in.ContextID != "" && (in.Snapshot != nil || in.Worktree != nil || in.Join != "")) ||
		(peer && (in.Worktree != nil || in.Join != "" || in.Snapshot != nil)) ||
		(in.WorktreeOption != nil && !*in.WorktreeOption && in.Worktree != nil && in.Worktree.Kind != DirectoryKind) ||
		(in.Workspace != "" && (in.Worktree != nil || (in.ContextID == "" && in.Join == ""))) ||
		(in.RosterRepository != "" && !cleanAbs(in.RosterRepository)) || (in.DefaultRepository != "" && !in.DefaultBase) ||
		(in.Targets != nil && (in.ContextID == "" || peer)) ||
		(in.Receipt != nil && (!in.Receipt.valid() || in.Receipt.Key != in.Key || in.Recent != 0)) {
		return peer, ErrInvalid
	}
	// Only another machine's peer task names its delegating session.
	if (in.From != "" || in.FromName != "") && (in.Receipt == nil || !peer || in.ContextID != "" || len(in.From) < 3 || len(in.From) > 256 ||
		!strings.Contains(in.From, "@") || len(in.FromName) > 512) {
		return peer, ErrInvalid
	}
	return peer, nil
}

// worktreeText is a worktree option as the tools write it.
func worktreeText(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return "true"
	}
	return "false"
}

// delegateTx is Delegate's effect in tx: the task an identical earlier request
// created (without a receipt only: a machine's request is judged by its
// receipt alone, linked), else a new one; *id names it.
//
// With accepted set, a new task accepts the reports it consumes
// (acceptFollowedUp) and *accepted names them; a schedule's run passes nil: no
// originator consumed anything.
func (s *Store) delegateTx(ctx context.Context, tx *sql.Tx, in Delegate, sum string, peer bool, out *string, outcome *DelegateOutcome, accepted *[]string) error {
	var err error
	if in.Receipt == nil {
		if *out, *outcome, err = existing(ctx, tx, in, sum); err != nil || *out != "" {
			return err
		}
	}
	if peer && in.Assignee == "" {
		return ErrInvalid // a new peer request resolves its target first
	}
	var c Context
	if peer {
		c, err = peerContext(ctx, tx, in)
	} else {
		c, err = s.contextFor(ctx, tx, in)
	}
	if err != nil {
		return err
	}
	if in.DefaultBase {
		if in.Worktree == nil || in.Worktree.Kind == DirectoryKind {
			return &Invalid{Causes: []Cause{{Field: "defaultBase", Rule: RuleNeeds, With: "a new worktree"}}}
		}
		if !cleanAbs(in.DefaultRepository) {
			return ErrInvalid
		}
		if err := setRepoBase(ctx, tx, in.DefaultRepository, in.Base, in.Originator); err != nil {
			return err
		}
	}
	start := StartNow
	if in.Start == StartWorkspaceIdle {
		if in.ContextID != "" && c.Workspace == nil {
			return &Invalid{Causes: []Cause{{Field: "start", Rule: RuleContextHasNone, Given: in.Start}}}
		}
		start = in.Start
	}
	if err := followable(ctx, tx, in.ReferenceTaskIDs, in.Originator); err != nil {
		return err
	}
	id, err := identifier("task_")
	if err != nil {
		return err
	}
	// The options a continuation names become its context's adjustment,
	// with the task: its session applies them before its next turn.
	if in.ContextID != "" && in.Options != (Options{}) {
		if err := continued(ctx, tx, c, in.Targets, in.Options, id); err != nil {
			return err
		}
	}
	options, err := json.Marshal(in.Options)
	if err != nil {
		return err
	}
	// The task's name: its title, else the name it was given. A new name
	// follows the title's rule, also beside a title.
	if in.Name != "" && !CheckLabel(in.Name) {
		return &Invalid{Causes: []Cause{{Field: "name", Rule: RuleBadValue}}}
	}
	title := in.Title
	if title == "" {
		title = in.Name
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,title,state,start,options,created_at,updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, c.ID, in.Originator, in.Key, sum, c.Profile, c.Cwd, in.Brief, title, Submitted, start, string(options), at, at); err != nil {
		return err
	}
	for i, ref := range in.ReferenceTaskIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_references(task_id,position,reference_id) VALUES(?,?,?)`, id, i, ref); err != nil {
			return err
		}
	}
	if err := event(ctx, tx, id, "", "task.submitted", ""); err != nil {
		return err
	}
	if _, err := insertUses(ctx, tx, OwnerBrief, id, c.ID, in.Files, nil); err != nil {
		return err
	}
	if accepted != nil {
		if *accepted, err = acceptFollowedUp(ctx, tx, in.Originator, c.ID, id); err != nil {
			return err
		}
	}
	if in.Routine != nil {
		if err := createRoutine(ctx, tx, in, id, title); err != nil {
			return err
		}
	}
	if peer {
		t, err := load(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := newPeerAttempt(ctx, tx, t, in.Brief, ""); err != nil {
			return err
		}
	}
	*out = id
	return nil
}

// Existing returns the task an earlier identical request created: by the
// request key, or for a request with Recent set, within that window. The
// request is compared as given (delegateDigest), never as resolved, so a
// retry finds its task after the owner changed or removed its profile. A
// key used for other content is ErrConflict; no match is ErrNotFound.
func (s *Store) Existing(ctx context.Context, in Delegate) (_ Task, outcome DelegateOutcome, _ error) {
	id, outcome, err := existing(ctx, s.db, in, delegateDigest(in))
	if err == nil && id == "" {
		err = ErrNotFound
	}
	if err != nil {
		return Task{}, DelegateCreated, err
	}
	out, err := load(ctx, s.db, id)
	return out, outcome, err
}

// delegateDigest identifies a delegation's content. The worktree choice and
// options are digested as requested, never as resolved: a base branch that
// moved or a profile the owner edited does not make a repeat conflict.
// Omitted fields leave the digest of a request without them unchanged.
func delegateDigest(in Delegate) string {
	return digest(struct {
		Profile, Brief, Cwd, ContextID string
		Refs                           []string
		Worktree                       *bool     `json:",omitempty"`
		Base                           string    `json:",omitempty"`
		Name                           string    `json:",omitempty"`
		Workspace                      string    `json:",omitempty"`
		Provider                       string    `json:"Harness,omitempty"` // its earlier key: digests stay the same
		Model                          string    `json:",omitempty"`
		Effort                         string    `json:",omitempty"`
		Mode                           string    `json:",omitempty"`
		To                             string    `json:",omitempty"`
		Title                          string    `json:",omitempty"`
		Start                          string    `json:",omitempty"`
		Speed                          string    `json:",omitempty"`
		Branch                         string    `json:",omitempty"`
		DefaultBase                    bool      `json:",omitempty"`
		KeepSession                    *bool     `json:",omitempty"`
		Routine                        string    `json:",omitempty"`
		Files                          []FileKey `json:",omitempty"`
	}{in.Profile, in.Brief, in.Cwd, in.ContextID, in.ReferenceTaskIDs, in.WorktreeOption, in.Base, in.Name, in.Workspace,
		in.Provider, in.Options.Model, in.Options.Effort, in.Options.Mode, in.To, in.Title, startDigest(in.Start), in.Options.Speed, in.Branch, in.DefaultBase,
		in.KeepSession, routineDigest(in.Routine), Keys(in.Files)})
}

// routineDigest is a routine request in its delegation's digest: as
// written (RoutineIn.Given), "" for none.
func routineDigest(r *RoutineIn) string {
	if r == nil {
		return ""
	}
	return "routine:" + r.Given
}

// startDigest is a request's start in its digest: "" for now, so the
// digests of requests from before start stay the same.
func startDigest(start string) string {
	if start == StartNow {
		return ""
	}
	return start
}

// existing finds the task of an identical earlier request inside tx: by
// key (other content conflicts), else, with Recent set, within the window.
// It returns "" and DelegateCreated when there is none.
func existing(ctx context.Context, tx querier, in Delegate, sum string) (id string, _ DelegateOutcome, _ error) {
	var oldSum string
	err := tx.QueryRowContext(ctx, `SELECT id,request_digest FROM tasks WHERE originator=? AND request_key=?`, in.Originator, in.Key).Scan(&id, &oldSum)
	switch {
	case err == nil && oldSum != sum:
		return "", DelegateCreated, ErrConflict
	case err == nil:
		return id, DelegateFoundByKey, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", DelegateCreated, err
	case in.Recent <= 0:
		return "", DelegateCreated, nil
	}
	id, err = recent(ctx, tx, recentTask, in.Originator, sum, recentSince(in.Recent))
	if id == "" {
		return "", DelegateCreated, err
	}
	return id, DelegateFoundRecent, err
}

// The window searches (recent): a keyless repeat's filter, the cutoff, the
// newest by arrival. Each names its window index (INDEXED BY): with
// statistics SQLite may prefer an index in arrival order, such as
// (sender, sequence), which reads the whole history of the sender back
// from its newest row; a missing index is an error, never a scan.
const (
	recentTask    = `SELECT id FROM tasks INDEXED BY tasks_recent WHERE originator=? AND request_digest=? AND created_at>? ORDER BY sequence DESC LIMIT 1`
	recentMessage = `SELECT id FROM messages INDEXED BY messages_recent WHERE originator=? AND task_id=? AND created_at>? AND text=? AND when_busy=? AND ` + byOriginator + `
  AND ` + filesSigMessage + `=? ORDER BY sequence DESC LIMIT 1`
	recentSend = `SELECT id FROM peer_messages INDEXED BY peer_messages_recent WHERE sender=? AND created_at>? AND to_text=? AND body=? AND COALESCE(reply_to,'')=?
AND delivery=? AND state<>'refused' AND ` + filesSigPeer + `=? ORDER BY sequence DESC LIMIT 1`
	recentWorkspace = `SELECT id FROM workspaces INDEXED BY workspaces_recent WHERE created_by=? AND request_key IS NOT NULL AND request_digest=? AND created_at>?
ORDER BY rowid DESC LIMIT 1`
)

// recent returns the first column of query's row: the newest matching
// request by arrival (sequence or rowid) among those created after the cutoff
// (recentSince), or "" when there is none. The query filters every row
// itself: a row stamped earlier than an older one (the clock went back) is
// one row that fails the cutoff, never the end of the search.
func recent(ctx context.Context, q querier, query string, args ...any) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, query, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// recentSince is the cutoff of a repeat's window: a request created at it
// or before is outside the window. Wall time bounds the window only; the
// newest match is chosen by arrival.
func recentSince(window time.Duration) string { return Stamp(time.Now().Add(-window)) }

// contextFor returns the named context, which must belong to the originator,
// be open and match any given profile and cwd, or creates a new one with its
// executor session.
func (s *Store) contextFor(ctx context.Context, tx *sql.Tx, in Delegate) (Context, error) {
	if in.ContextID != "" {
		c, err := contextByID(ctx, tx, in.ContextID)
		if err != nil {
			return c, err
		}
		switch {
		case c.Originator != in.Originator:
			return c, ErrNotFound
		case c.Kind == ContextSwarm:
			return c, ErrSwarm
		case c.Closed:
			return c, ErrConflict
		}
		return c, continuationCauses(in, c).err()
	}
	w, err := newWorkspaceOf(ctx, tx, in)
	if err != nil {
		return Context{}, err
	}
	return s.executorContext(ctx, tx, in, w)
}

// continuationCauses names each field of a continuation that differs from
// its context: a context keeps its configuration, cwd and workspace.
func continuationCauses(in Delegate, c Context) causes {
	var out causes
	differs := func(field, given, has string) {
		if given != "" && given != has {
			out.add(Cause{Field: field, Rule: RuleContextDiffers, Given: given, Has: has})
		}
	}
	differs("provider", in.Provider, c.Provider)
	differs("profile", in.Profile, c.Profile)
	differs("cwd", in.Cwd, c.Cwd)
	wt := c.Workspace
	if in.WorktreeOption != nil {
		has := wt != nil && wt.Kind == WorktreeKind
		differs("worktree", worktreeText(in.WorktreeOption), worktreeText(&has))
	}
	switch {
	case in.Base == "":
	case wt == nil || wt.Base == "":
		out.add(Cause{Field: "base", Rule: RuleContextHasNone, Given: in.Base})
	default:
		differs("base", in.Base, wt.Base)
	}
	switch {
	case in.Workspace == "":
	case wt == nil:
		out.add(Cause{Field: "workspace", Rule: RuleContextHasNone, Given: in.Workspace})
	case in.Workspace != wt.Name && in.Workspace != wt.ID && in.Workspace != wt.Title:
		out.add(Cause{Field: "workspace", Rule: RuleContextDiffers, Given: in.Workspace, Has: wt.Name})
	}
	return out
}

// newWorkspaceOf is the workspace a new context of in works in: the one it
// joins, a new one it records, or none (the zero Workspace).
func newWorkspaceOf(ctx context.Context, tx *sql.Tx, in Delegate) (Workspace, error) {
	switch {
	case in.Join != "":
		return joinWorkspace(ctx, tx, in)
	case in.Worktree != nil:
		return recordWorkspace(ctx, tx, *in.Worktree, in.Originator)
	}
	return Workspace{}, nil
}

// executorContext opens a new executor context of in, with its session and
// roster entry, working in w (none when w.ID is "").
func (s *Store) executorContext(ctx context.Context, tx *sql.Tx, in Delegate, w Workspace) (Context, error) {
	c := Context{Originator: in.Originator, Profile: in.Profile, Provider: in.Provider, Options: in.Options, Cwd: in.Cwd, CreatedAt: now()}
	var config, keep any // NULL without a snapshot
	if sn := in.Snapshot; sn != nil {
		if !json.Valid(sn.Config) || (sn.Provider != "" && !profileName.MatchString(sn.Provider)) || (in.Provider != "" && sn.Provider != in.Provider) {
			return c, ErrInvalid
		}
		c.Provider, c.Config, config, keep = sn.Provider, sn.Config, string(sn.Config), sn.KeepSession
	}
	options, err := json.Marshal(c.Options)
	if err != nil {
		return c, err
	}
	if c.ID, err = identifier("ctx_"); err != nil {
		return c, err
	}
	// The executor session runs in the workspace, in the subdirectory of the
	// requested cwd (a new one) or the workspace's own (a joined one).
	cwd := c.Cwd
	var workspace any // NULL without one
	if w.ID != "" {
		cwd, workspace = filepath.Join(w.Path, w.Subdir), w.ID
	}
	if c.SessionID, err = identifier("ses_"); err != nil {
		return c, err
	}
	c.SessionID = c.SessionID[:24]
	if _, err := tx.ExecContext(ctx, `INSERT INTO contexts(id,originator,profile,provider,options,config,cwd,workspace_id,created_at,keep_session,origin_grant,origin_risky,origin_all_macs,origin_context,origin_revision)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.Originator, c.Profile, c.Provider, string(options), config, c.Cwd, workspace, c.CreatedAt, keep, in.Origin.Grant, in.Origin.Risky,
		in.Origin.Risky == "" || in.Origin.AllMacs, in.Origin.Context, in.Origin.Revision); err != nil {
		return c, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO sessions(id,context_id,profile,cwd,state,created_at) VALUES(?,?,?,?,'open',?)`,
		c.SessionID, c.ID, c.Profile, cwd, c.CreatedAt); err != nil {
		return c, err
	}
	return c, s.registerExecutor(ctx, tx, c, c.Provider, cwd, in.RosterRepository, in.notHandles)
}

// harnessSessionOf is a context's choice to keep its harness session and what
// became of it; nil for a context with neither (one from before the choice, or
// a peer context).
func harnessSessionOf(ctx context.Context, q querier, contextID string) (*HarnessSession, error) {
	var keep sql.NullBool
	var h HarnessSession
	err := q.QueryRowContext(ctx, `SELECT c.keep_session,COALESCE(s.cleanup,''),COALESCE(s.cleanup_detail,'') FROM contexts c
LEFT JOIN sessions s ON s.context_id=c.id WHERE c.id=?`, contextID).Scan(&keep, &h.Cleanup, &h.Detail)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case !keep.Valid && h.Cleanup == "":
		return nil, nil
	}
	if keep.Valid {
		h.Keep = &keep.Bool
	}
	return &h, nil
}

func contextByID(ctx context.Context, q querier, id string) (Context, error) {
	var c Context
	var adjust, pending, effective, unverified, sideEffects, unreachable, since, options, config, launch, leftOut string
	err := q.QueryRowContext(ctx, `SELECT c.id,COALESCE(c.route,c.originator),c.profile,c.cwd,c.adjust,c.adjust_pending,c.adjust_revision,c.adjust_answered,c.adjust_applied,
c.adjust_effective,c.adjust_unverified,c.adjust_side_effects,c.adjust_error,c.closed,COALESCE(s.id,''),COALESCE(s.unreachable,''),COALESCE(s.unreachable_since,''),c.created_at,
c.provider,c.options,COALESCE(c.config,''),COALESCE(c.launch,''),c.kind,COALESCE(c.assignee,''),
COALESCE((SELECT json_extract(x.config,'$.leftOut') FROM sessions x WHERE x.context_id=c.id AND json_valid(x.config)),'')
FROM contexts c LEFT JOIN sessions s ON s.context_id=c.id WHERE c.id=?`, id).Scan(&c.ID, &c.Originator, &c.Profile, &c.Cwd,
		&adjust, &pending, &c.AdjustRevision, &c.AdjustAnswered, &c.AdjustApplied, &effective, &unverified, &sideEffects, &c.AdjustError, &c.Closed,
		&c.SessionID, &unreachable, &since, &c.CreatedAt, &c.Provider, &options, &config, &launch, &c.Kind, &c.Assignee, &leftOut)
	if err != nil {
		return c, notFound(err)
	}
	c.LeftOut = rawOrNil(leftOut)
	if c.Options, c.Config, c.Launch, err = contextOptions(options, config, launch); err != nil {
		return c, err
	}
	c.HostUnreachable = hostCondition(unreachable, since)
	if c.HarnessSession, err = harnessSessionOf(ctx, q, c.ID); err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(adjust), &c.Adjust); err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(pending), &c.AdjustPending); err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(effective), &c.AdjustEffective); err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(unverified), &c.AdjustUnverified); err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(sideEffects), &c.AdjustSideEffects); err != nil {
		return c, err
	}
	if c.Workspace, err = workspaceOf(ctx, q, c.ID); err != nil {
		return c, err
	}
	return c, withOthers(ctx, q, c.Workspace, c.ID)
}

// optionFacts decodes a task's option records: its call's, its context's
// call options, snapshot, launch, adjustment and settings in effect with
// those unconfirmed, and the settings of the task's latest accepted turn.
func optionFacts(taskID, launchTask string, call Options, options, config, launch, adjust, effective, unverified, ran string) (f OptionFacts, err error) {
	f.TaskID, f.LaunchTaskID, f.Call = taskID, launchTask, call
	if f.Options, f.Config, f.Launch, err = contextOptions(options, config, launch); err != nil {
		return f, err
	}
	for _, d := range []struct {
		raw string
		dst any
	}{{adjust, &f.Adjust}, {effective, &f.InEffect}, {unverified, &f.Unverified}} {
		if err := json.Unmarshal([]byte(d.raw), d.dst); err != nil {
			return f, err
		}
	}
	// The latest turn's settings are that attempt's own fact: a value that
	// cannot be decoded is carried as RanErr, and every other fact of the task
	// stays readable.
	f.Ran, f.RanErr = turnSettings(ran)
	if f.RanErr != nil {
		f.Ran = nil
	}
	return f, nil
}

// contextOptions decodes a context's requested options, snapshot and launch.
func contextOptions(options, config, launch string) (o Options, cfg json.RawMessage, l *Launch, err error) {
	if err := json.Unmarshal([]byte(options), &o); err != nil {
		return o, nil, nil, err
	}
	if config != "" {
		cfg = json.RawMessage(config)
	}
	if launch != "" {
		l = &Launch{}
		err = json.Unmarshal([]byte(launch), l)
	}
	return o, cfg, l, err
}

// Context reads one context.
func (s *Store) Context(ctx context.Context, id string) (Context, error) {
	return contextByID(ctx, s.db, id)
}
