package task

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Agent kinds: a native session (a Claude Code or Codex TUI), an executor
// (a Cuejack-hosted ACP session in a context), or a client that joined.
const (
	KindSession  = "session"
	KindExecutor = "executor"
	KindJoined   = "joined"
)

// Agent states, as recorded. End evidence or an explicit owner decision makes a session gone.
const (
	AgentActive = "active"
	AgentLeft   = "left"
	AgentGone   = "gone"
)

// Agent statuses, from trusted observations only. Unverifiable is never
// read as gone: absence is not death.
const (
	StatusIdle          = "idle"
	StatusWorking       = "working"
	StatusWaitingOnUser = "waiting-on-user"
	StatusUnverifiable  = "unverifiable"
	StatusGone          = "gone"
	StatusStopped       = "stopped"
	// StatusConnected is a connected agent's handle (a joined handle of an
	// app grant): it works only through its own calls, so it has no turn to
	// observe; its last request is its activity.
	StatusConnected = "connected"
)

// MaxObservation bounds a recorded observation, in bytes of JSON.
const MaxObservation = 16 << 10

// Agent is one roster entry: the stable handle the daemon assigned to a
// native session or executor, and the facts its status is derived from.
type Agent struct {
	Handle  string
	Kind    string
	Harness string
	// Surface is the session's integration of its harness ("cli", "desktop"):
	// as it registered, or as its plugin read where the session was made
	// (MadeIn).
	Surface   string
	NativeKey string
	// MadeIn is the harness's own record of the client that made the session,
	// raw (Codex's thread originator: "codex-tui", "Codex Desktop"); "" until
	// its plugin read it.
	MadeIn string
	// Originator is a session's binding, "<harness>:<native key>"; empty for
	// an executor.
	Originator string
	// Session is the native session that serves the binding now, as
	// "<harness>:<native id>": a handoff or a continuation changes it, never
	// Originator. It is read with the row; empty for an executor.
	Session    string
	Repository string
	Cwd        string
	// Launcher is the app the session was started from, read at its last
	// waiter registration; "" is unknown.
	Launcher string
	// Name is the recorded display name (never an identity), selected by
	// source: owner, user, task, auto, preview. Shown makes the name to show.
	Name RecordedName
	// TaskTitled: the executor's task name is the title its originator gave,
	// not the brief's first line.
	TaskTitled   bool
	AutoName     string // the adapter title, shown in detail below the task name
	State        string
	Forgotten    bool   // by owner decision, until the next contact: gone, or hidden while active (Hidden)
	ForgetReason string // most recent owner decision, kept after revival
	ForgotAt     string
	// Address is where the harness's plugin observes the session (plugin
	// JSON; "{}" for none).
	Address json.RawMessage
	// Observation is the last trusted observation recorded, Generation the
	// connection generation it came from (a Claude waiter id) and ObservedAt
	// when it was recorded.
	Observation json.RawMessage
	Generation  string
	// ReportSeq is the seq of the report kept, within Generation.
	ReportSeq  int64
	ObservedAt string
	// Sighting is what the session's plugin last saw of the session's own
	// process (plugin JSON), kept until the next waiter registration.
	Sighting  json.RawMessage
	CreatedAt string
	UpdatedAt string
	// Grant is the remote grant a joined handle belongs to; "" for every
	// other entry and for a handle a local caller joined.
	Grant string
	// ContactAt is a joined handle's last contact: its last bound call,
	// within a minute, its join, revival or unhide.
	ContactAt string
	// Turned is false only for a session registered untried that has not run
	// a turn yet: the views leave it out.
	Turned bool

	// Waiter, SeenAt and ReleasedAt are a pull session's waiter (Originator).
	Waiter     string
	SeenAt     string
	ReleasedAt string
	// Incarnation is the daemon's count of the binding's waiter
	// registrations and releases: a write derived from an observation
	// requires the incarnation it observed.
	Incarnation int64
	// Registered is the newest registration of the binding's entries: a
	// session without a waiter ends only while it stands (ReleaseRead).
	Registered int64
	// Executor facts: the context's profile and whether it closed, the
	// session's host condition, its latest attempt's phase and whether a
	// permission request of that attempt waits.
	Profile     string
	Closed      bool
	Unreachable string
	Phase       string
	Approval    bool
	Question    bool
	// Waiting: a task of its context waits for the executor's own
	// background work (task-background.md).
	Waiting bool
}

// Stopped reports end evidence for an attached session, not an owner forget.
func (a Agent) Stopped() bool {
	return a.Kind == KindSession && a.State == AgentGone && !a.Forgotten && a.ReleasedAt != ""
}

// ShowStopped keeps a stopped session in its place for less than 24 hours.
func (a Agent) ShowStopped(at time.Time) bool {
	ended, ok := a.stoppedAt()
	return ok && at.Before(ended.Add(24*time.Hour))
}

// EndEvidence reports a stopped session whose release time parses.
func (a Agent) EndEvidence() bool {
	_, ok := a.stoppedAt()
	return ok
}

func (a Agent) stoppedAt() (time.Time, bool) {
	ended, err := time.Parse(time.RFC3339Nano, a.ReleasedAt)
	return ended, a.Stopped() && err == nil
}

// WaiterLive reports whether a pull session's newest waiter is live
// (Originator.Live).
func (a Agent) WaiterLive(now time.Time) bool {
	return Originator{Waiter: a.Waiter, SeenAt: a.SeenAt, ReleasedAt: a.ReleasedAt}.Live(now)
}

// ExecutorStatus derives an executor's status from what its host journaled
// into the ledger: a closed context is gone; a host the driver cannot reach
// or an uncertain turn is unverifiable; a turn in flight is working, or
// waiting-on-user while its permission request waits; otherwise idle (the
// next task starts the host again).
func (a Agent) ExecutorStatus() (status, why string) {
	switch {
	case a.Closed || a.State == AgentGone:
		return StatusGone, "Its context is closed."
	case a.Unreachable != "":
		return StatusUnverifiable, "Cuejack cannot reach its host: " + a.Unreachable
	case a.Phase == "uncertain":
		return StatusUnverifiable, "The result of its last turn is not known. The owner must resolve it."
	case a.Approval:
		return StatusWaitingOnUser, "A permission request waits for a decision."
	case a.Question:
		return StatusWaitingOnUser, "A question waits for an answer."
	case a.Phase == "pending" || a.Phase == "running" || a.Phase == "cancelling" || a.Phase == "draining":
		return StatusWorking, ""
	case a.Waiting:
		return StatusWorking, "It waits for its own background work."
	}
	return StatusIdle, ""
}

// AgentRegistration names a native session the daemon learned of, with what
// it knows of it now.
type AgentRegistration struct {
	// Enumerated: the harness at Address listed the session as loaded. It
	// inserts a new identity, or brings back one that is still ended as the
	// caller read it before the list (Ended, its incarnation) and that has no
	// other address; every other entry stays as it is.
	Enumerated bool
	Ended      int64
	Harness    string
	// Surface is the session's integration as it reports it; "" when the
	// session does not know it (its plugin reads it later): the registration
	// then finds the session under any surface, and a new one is recorded as
	// "cli" until the read.
	Surface   string
	NativeKey string
	// Originator is the role the session serves; empty is the session's own
	// key, Harness:NativeKey.
	Originator string
	// Cwd and Repository replace the recorded ones when Cwd is given.
	Cwd        string
	Repository string
	// Address replaces the recorded one when given.
	Address json.RawMessage
	// Launcher, when set, replaces the recorded launcher, also with ""
	// (unknown): an older reading is not this process's.
	Launcher *string
	// Untried makes a new entry one that has run no turn, listed only after
	// MarkTurned. An existing entry keeps its own.
	Untried bool
}

// originator is the role a session entry is stored under.
func (r AgentRegistration) originator() string {
	if r.Originator != "" {
		return r.Originator
	}
	return r.Harness + ":" + r.NativeKey
}

var rosterName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (r AgentRegistration) check() error {
	if !rosterName.MatchString(r.Harness) || (r.Surface != "" && !rosterName.MatchString(r.Surface)) || !short(r.NativeKey) ||
		(r.Cwd != "" && !cleanAbs(r.Cwd)) || (r.Repository != "" && !cleanAbs(r.Repository)) || (r.Cwd == "") != (r.Repository == "") {
		return ErrInvalid
	}
	if r.Launcher != nil && (len(*r.Launcher) > 32 || strings.ContainsAny(*r.Launcher, "\x00\n")) {
		return ErrInvalid
	}
	if len(r.Address) > 0 {
		var probe map[string]any
		if len(r.Address) > 4096 || json.Unmarshal(r.Address, &probe) != nil || probe == nil {
			return ErrInvalid
		}
	}
	return nil
}

func cleanAbs(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p && len(p) <= 4096 }

// ForgetAgent ends only an attached session's roster entry. Tasks, results,
// routes, waiters and pending delivery stay intact. Repeating while gone
// keeps the first decision; a later contact can revive the same handle. A
// connected agent's handle (a joined handle of an app grant) is hidden
// instead: it stays active (hideJoined).
func (s *Store) ForgetAgent(ctx context.Context, handle, reason string) (Agent, error) {
	if strings.TrimSpace(reason) == "" || len(reason) > 4096 || strings.ContainsRune(reason, 0) {
		return Agent{}, ErrInvalid
	}
	var out Agent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		a, err := agentByHandle(ctx, tx, handle)
		if err != nil {
			return err
		}
		switch {
		case a.Kind == KindJoined && a.Grant != "":
			if err := hideJoined(ctx, tx, a, reason); err != nil {
				return err
			}
		case a.Kind != KindSession:
			return ErrNotTarget
		case a.State != AgentGone || a.Stopped():
			at := now()
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET state='gone',forgotten=1,forget_reason=?,forgot_at=?,updated_at=? WHERE handle=?`, reason, at, at, handle); err != nil {
				return err
			}
		}
		out, err = agentByHandle(ctx, tx, handle)
		return err
	})
	return out, err
}

// ContactAgent revives owner-forgotten sessions only when the reported call
// began after the owner decision. Queued and undated reports are not new contact.
// Contact proves existence, not working or idle status.
func (s *Store) ContactAgent(ctx context.Context, originator string, calledAt time.Time) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT handle,forgot_at FROM agents WHERE originator=? AND kind='session' AND forgotten=1`, originator)
		if err != nil {
			return err
		}
		defer rows.Close()
		var revive []string
		for rows.Next() {
			var handle, raw string
			if err := rows.Scan(&handle, &raw); err != nil {
				return err
			}
			forgottenAt, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return err
			}
			if calledAt.After(forgottenAt) {
				revive = append(revive, handle)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := endForgottenInputs(ctx, tx, time.Now()); err != nil {
			return err
		}
		// One originator can have multiple surface entries with different decisions.
		// Each entry must pass its own time guard under the same transaction lock.
		for _, handle := range revive {
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET state='active',forgotten=0,updated_at=? WHERE handle=? AND forgotten=1`, now(), handle); err != nil {
				return err
			}
		}
		return nil
	})
}

func contactAgent(ctx context.Context, tx *sql.Tx, originator string) error {
	if err := endForgottenInputs(ctx, tx, time.Now()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE agents SET state='active',forgotten=0,updated_at=?
WHERE originator=? AND kind='session' AND forgotten=1`, now(), originator)
	return err
}

// RegisterAgent records a native session on the roster, or finds it: the same
// (harness, surface, native key) keeps its handle across reloads, resumes,
// reconnects and daemon restarts, and a registration revives a gone handle
// (a resumed session). A new native key, as after /clear or a fork, gets a
// new handle that inherits nothing.
func (s *Store) RegisterAgent(ctx context.Context, r AgentRegistration) (Agent, error) {
	if err := r.check(); err != nil {
		return Agent{}, err
	}
	var out Agent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		handle, err := s.registerSession(ctx, tx, r)
		if err != nil {
			return err
		}
		out, err = agentByHandle(ctx, tx, handle)
		return err
	})
	return out, err
}

// currentAgentSQL selects columns of an originator's current agent: of the
// roster entries of its binding (one per surface), the one registered last
// (agents.registered), with active the last active one.
// originator is an SQL expression. A binding's entries are the surfaces of
// one native session, or one joined handle; an executor has no originator.
func currentAgentSQL(columns, originator string, active bool) string {
	filter := ""
	if active {
		filter = " AND ca.state='active'"
	}
	return `SELECT ` + columns + ` FROM agents ca WHERE ca.originator=` + originator + filter + ` ORDER BY ca.registered DESC LIMIT 1`
}

// nextRegistrationSQL is the place of a registration that commits now among
// those of its originator, an SQL expression.
func nextRegistrationSQL(originator string) string {
	return `(SELECT COALESCE(max(ra.registered),0)+1 FROM agents ra WHERE ra.originator=` + originator + `)`
}

// CurrentAgent is an originator's current roster entry in any state, nil for
// none.
func (s *Store) CurrentAgent(ctx context.Context, originator string) (*Agent, error) {
	return currentAgent(ctx, s.db, originator)
}

func currentAgent(ctx context.Context, q querier, originator string) (*Agent, error) {
	a, err := scanAgent(q.QueryRowContext(ctx, `SELECT `+agentColumns+` WHERE a.handle=(`+currentAgentSQL("ca.handle", "?", false)+`)`, originator))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// activeHandle is the handle that reaches an originator now: its current
// active entry's, sql.ErrNoRows for none.
func activeHandle(ctx context.Context, q querier, originator string) (handle string, err error) {
	err = q.QueryRowContext(ctx, currentAgentSQL("ca.handle", "?", true), originator).Scan(&handle)
	return handle, err
}

func (s *Store) registerSession(ctx context.Context, tx *sql.Tx, r AgentRegistration) (string, error) {
	at := now()
	var handle string
	var err error
	if bound := r.originator() != r.Harness+":"+r.NativeKey; bound || r.Surface == "" {
		// A session bound to a role registers on the role's entry, which
		// keeps its handle and key; the native session that serves the role
		// is its binding. A session that does not know its surface finds its
		// own entry: the surface its plugin recorded (SetMadeIn) is its own.
		// The entry of the surface it names comes before the current one.
		err = tx.QueryRowContext(ctx, `SELECT handle FROM agents WHERE originator=? AND surface=? AND kind=?`, r.originator(), r.Surface, KindSession).Scan(&handle)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, currentAgentSQL("ca.handle", "?", false), r.originator()).Scan(&handle)
		}
		if bound && errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
	} else {
		err = tx.QueryRowContext(ctx, `SELECT handle FROM agents WHERE harness=? AND surface=? AND native_key=?`, r.Harness, r.Surface, r.NativeKey).Scan(&handle)
	}
	if err == nil {
		// Enumeration can race a registration and its release or forget.
		// Under the write lock it finds that identity without changing it.
		if r.Enumerated {
			// The release stays: an active session with one lives by the list
			// alone, until a waiter registers.
			res, err := tx.ExecContext(ctx, `UPDATE originators SET waiter=NULL,updated_at=? WHERE id=? AND incarnation=?3 AND released_at IS NOT NULL AND address IN ('{}',?4)
AND EXISTS(SELECT 1 FROM agents WHERE handle=?5 AND state='gone' AND forgotten=0 AND address IN ('{}',?4))`, at, r.originator(), r.Ended, compactJSON(r.Address), handle)
			if err != nil {
				return "", err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return handle, err
			}
		}
		var address any
		if len(r.Address) > 0 {
			address = compactJSON(r.Address)
		}
		if err := endForgottenInputs(ctx, tx, time.Now()); err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, `UPDATE agents SET state='active',forgotten=0,
cwd=CASE WHEN ?1<>'' THEN ?1 ELSE cwd END,repository=CASE WHEN ?1<>'' THEN ?2 ELSE repository END,
address=COALESCE(?3,address),launcher=COALESCE(?6,launcher),updated_at=?4,registered=`+nextRegistrationSQL("agents.originator")+` WHERE handle=?5`, r.Cwd, r.Repository, address, at, handle, r.Launcher)
		if err != nil {
			return "", err
		}
		return handle, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	address := "{}"
	if len(r.Address) > 0 {
		address = compactJSON(r.Address)
	}
	surface := r.Surface
	if surface == "" {
		surface = "cli"
	}
	if handle, err = s.mintHandle(ctx, tx, r.Harness+"-"+surface); err != nil {
		return "", err
	}
	launcher := ""
	if r.Launcher != nil {
		launcher = *r.Launcher
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agents(handle,kind,harness,surface,native_key,originator,repository,cwd,launcher,state,address,created_at,updated_at,turned,registered)
VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,'active',?10,?11,?12,?13,`+nextRegistrationSQL("?6")+`)`, handle, KindSession, r.Harness, surface, r.NativeKey, r.originator(),
		r.Repository, r.Cwd, launcher, address, at, at, !r.Untried)
	if err != nil {
		return "", err
	}
	return handle, nil
}

func compactJSON(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// SetHandleRandom makes r this store's source of new roster handles, for a
// test that must force a handle (a test never replaces a process-wide global
// such as crypto/rand.Reader). Call it before the store is shared.
func (s *Store) SetHandleRandom(r io.Reader) { s.handleRandom = r }

var handleForm = regexp.MustCompile(`^\S+-[0-9a-f]{6}$`)

// IsHandle reports whether s has the form of a handle that mintHandle gives.
func IsHandle(s string) bool { return handleForm.MatchString(s) }

var taskIDForm = regexp.MustCompile(`^task_[0-9a-f]{32}$`)

// IsTaskID reports whether s has the form of a task id. An address of that
// form is a task, never an agent's name.
func IsTaskID(s string) bool { return taskIDForm.MatchString(s) }

// mintHandle returns prefix-<6 hex> that no agent holds and that equals
// none of notNames in any case.
func (s *Store) mintHandle(ctx context.Context, tx *sql.Tx, prefix string, notNames ...string) (string, error) {
	random := s.handleRandom
	if random == nil {
		random = rand.Reader
	}
	for {
		b := make([]byte, 3)
		if _, err := io.ReadFull(random, b); err != nil {
			return "", err
		}
		handle := prefix + "-" + hex.EncodeToString(b)
		if slices.ContainsFunc(notNames, func(n string) bool { return strings.EqualFold(n, handle) }) {
			continue
		}
		var taken bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agents WHERE handle=?)`, handle).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			// A handle never equals an originator the ledger knows: an
			// explicit originator keeps its meaning.
			known, err := knownOriginator(ctx, tx, handle)
			if err != nil || !known {
				return handle, err
			}
		}
	}
}

// knownOriginator reports whether the ledger records id as an originator:
// a delivery record, a roster entry's originator, a task's originator or
// route, a message's, or a schedule's route or key owner.
func knownOriginator(ctx context.Context, q querier, id string) (bool, error) {
	var known bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM originators WHERE id=?1)
OR EXISTS(SELECT 1 FROM agents WHERE originator=?1)
OR EXISTS(SELECT 1 FROM tasks WHERE originator=?1) OR EXISTS(SELECT 1 FROM tasks WHERE COALESCE(route,originator)=?1)
OR EXISTS(SELECT 1 FROM messages WHERE originator=?1)
OR EXISTS(SELECT 1 FROM schedules WHERE route=?1 OR key_owner=?1)`, id).Scan(&known)
	return known, err
}

// KnownOriginator reports whether the ledger records id as an originator
// (knownOriginator).
func (s *Store) KnownOriginator(ctx context.Context, id string) (bool, error) {
	return knownOriginator(ctx, s.db, id)
}

// registerExecutor puts a new context's executor on the roster, in the
// transaction that opens the context.
func (s *Store) registerExecutor(ctx context.Context, tx *sql.Tx, c Context, harness, cwd, repository string, notNames []string) error {
	name := c.Profile // an executor's handle is <profile or provider>-<6hex>
	if name == "" {
		name = c.Provider
	}
	handle, err := s.mintHandle(ctx, tx, name, notNames...)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agents(handle,kind,harness,surface,native_key,repository,cwd,state,created_at,updated_at)
VALUES(?,?,?,'',?,?,?,'active',?,?)`, handle, KindExecutor, harness, c.ID, repository, cwd, c.CreatedAt, c.CreatedAt)
	return err
}

// ErrStaleReport rejects a report whose sequence is not above the highest
// one accepted from the same waiter: a newer report already landed.
var ErrStaleReport = errors.New("a newer report from this waiter was already recorded")

// ObserveSession records what a pull session's driver reports (its turns),
// fenced by its waiter: only the newest, unreleased waiter's report is kept,
// so an old connection never overrides a newer one (ErrSuperseded,
// ErrNotFound as for TouchWaiter). Within one waiter generation the reports
// are ordered by seq, which the driver raises for each report it takes: a
// report whose seq is not above the highest accepted one is ErrStaleReport
// and changes nothing. The daemon, not the driver's timing, orders them.
// The report also counts as a poll.
//
// turned records, in the same transaction, that the report shows a turn the
// session ran. An exact repeat of the newest report (the same waiter, seq and
// body) returns the recorded result, nil, and makes a mark it carries that is
// missing; any other report not newer than the newest is ErrStaleReport.
//
// It returns the session that reported (Agent.Session) and the registration
// that took the report, read in the same transaction.
func (s *Store) ObserveSession(ctx context.Context, originator, waiter string, seq int64, observation json.RawMessage, turned bool) (session string, at Observed, _ error) {
	return s.observeSession(ctx, originator, waiter, nil, seq, observation, turned)
}

// ObserveRegistration is ObserveSession fenced by one registration: the
// waiter and its incarnation must still be current and unreleased in the
// transaction, so a report of a registration that a newer one (a reopened
// load with the same waiter id) replaced is ErrSuperseded and changes
// nothing.
func (s *Store) ObserveRegistration(ctx context.Context, originator string, at Observed, seq int64, observation json.RawMessage) error {
	_, _, err := s.observeSession(ctx, originator, at.Waiter, &at.Incarnation, seq, observation, false)
	return err
}

func (s *Store) observeSession(ctx context.Context, originator, waiter string, incarnation *int64, seq int64, observation json.RawMessage, turned bool) (session string, by Observed, _ error) {
	if !short(originator) || !short(waiter) || seq < 1 || len(observation) > MaxObservation || !json.Valid(observation) {
		return "", by, ErrInvalid
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		o, err := originatorByID(ctx, tx, originator)
		switch {
		case err != nil:
			return err
		case o.Waiter == "" || o.ReleasedAt != "":
			return ErrNotFound
		case o.Waiter != waiter || (incarnation != nil && o.Incarnation != *incarnation):
			return ErrSuperseded
		}
		by = Observed{Waiter: waiter, Incarnation: o.Incarnation}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT session FROM session_roles WHERE role=?1 AND state='bound'),?1)`, originator).Scan(&session); err != nil {
			return err
		}
		var highest int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(report_seq),0) FROM agents WHERE originator=? AND generation=?`,
			originator, waiter).Scan(&highest); err != nil {
			return err
		}
		if seq < highest {
			return ErrStaleReport
		}
		if seq == highest {
			var same bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agents WHERE originator=? AND generation=? AND report_seq=? AND observation=?)`,
				originator, waiter, seq, compactJSON(observation)).Scan(&same); err != nil {
				return err
			}
			if !same {
				return ErrStaleReport
			}
			// An exact repeat: the recorded result, and its mark.
			return markTurned(ctx, tx, originator, turned)
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `UPDATE originators SET seen_at=? WHERE id=?`, at, originator); err != nil {
			return err
		}
		if err := endForgottenInputs(ctx, tx, time.Now()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET state=CASE WHEN forgotten=1 THEN 'active' ELSE state END,forgotten=0,
observation=?,generation=?,report_seq=?,observed_at=? WHERE originator=?`,
			compactJSON(observation), waiter, seq, at, originator); err != nil {
			return err
		}
		if err := markTurned(ctx, tx, originator, turned); err != nil {
			return err
		}
		// The session's driver saw its turns: peer task turns that ended.
		return observedTurns(ctx, tx, originator, observation)
	})
	return session, by, err
}

// RecordObservation keeps an observation the daemon made of a session (a
// Codex thread/read) unless a later one is already recorded. The one that
// is recorded already is no write, so a poll of an idle session commits nothing.
func (s *Store) RecordObservation(ctx context.Context, handle string, observation json.RawMessage, at time.Time) error {
	if len(observation) > MaxObservation || !json.Valid(observation) {
		return ErrInvalid
	}
	stamp := Stamp(at)
	_, err := s.exec(ctx, `UPDATE agents SET observation=?,generation='',observed_at=?
WHERE handle=? AND (observed_at IS NULL OR julianday(observed_at)<julianday(?)) AND (observation IS NOT ?1 OR generation<>'')`, compactJSON(observation), stamp, handle, stamp)
	return err
}

// Observed is the registration an observation of a pull session was made
// under: its waiter and the binding's incarnation then.
type Observed struct {
	Waiter      string
	Incarnation int64
}

// Observed is the registration the entry was read under.
func (a Agent) Observed() Observed { return Observed{Waiter: a.Waiter, Incarnation: a.Incarnation} }

// MaxSighting bounds a recorded sighting, in bytes of JSON.
const MaxSighting = 1024

// RecordSighting keeps what a session's plugin saw of the session's own
// process, for every roster entry of the binding, only while the
// registration observed (Observed) is still current: an observation made
// under an older registration never lands under a newer one. It reports
// whether it recorded.
func (s *Store) RecordSighting(ctx context.Context, originator string, at Observed, sighting json.RawMessage) (bool, error) {
	if !short(originator) || !short(at.Waiter) || len(sighting) > MaxSighting || !json.Valid(sighting) {
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE agents SET sighting=? WHERE originator=?
AND EXISTS(SELECT 1 FROM originators o WHERE o.id=? AND o.waiter=? AND o.incarnation=? AND o.released_at IS NULL)`,
		compactJSON(sighting), originator, originator, at.Waiter, at.Incarnation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MaxMadeIn bounds a recorded MadeIn value.
const MaxMadeIn = 128

// SetMadeIn records where a session was made, once: madeIn is the harness's
// raw value and surface the integration its plugin maps it to. It lands only
// on a session entry that has none yet, together with the surface, and only
// when no other entry of the same harness and native key holds that surface
// (the identity stays unique); else nothing changes. It reports whether it
// recorded. The handle keeps the surface it was minted with.
func (s *Store) SetMadeIn(ctx context.Context, handle, surface, madeIn string) (bool, error) {
	if !rosterName.MatchString(surface) || madeIn == "" || len(madeIn) > MaxMadeIn || !utf8.ValidString(madeIn) ||
		strings.IndexFunc(madeIn, unicode.IsControl) >= 0 {
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE agents SET surface=?1,made_in=?2 WHERE handle=?3 AND kind='session' AND made_in=''
AND NOT EXISTS(SELECT 1 FROM agents b WHERE b.harness=agents.harness AND b.surface=?1 AND b.native_key=agents.native_key AND b.handle<>agents.handle)`,
		surface, madeIn, handle)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// setHarnessName records a harness-source name (name, source, handle):
// lower sources never replace a name the human set.
const setHarnessName = `UPDATE agents SET name=?,name_source=? WHERE handle=?
AND (name<>?1 OR name_source<>?2) AND (name_source<>'user' OR ?2='user')
AND (name_source<>'auto' OR ?2 IN ('user','auto'))`

// SetAgentName records a name from its source. Lower sources cannot
// replace a name the human set. An empty owner name removes the override.
func (s *Store) SetAgentName(ctx context.Context, handle, name, source string) error {
	if utf8.RuneCountInString(name) > 128 || strings.ContainsAny(name, "\n\r") {
		return ErrInvalid
	}
	switch source {
	case NameOwner, NameTask:
		column := "owner_name"
		if source == NameTask {
			column = "task_name"
		}
		// A task name set here has no known provenance: it is not titled. The
		// provenance is part of the write and of its condition, so the same
		// text set here also ends an earlier "titled".
		set, changed := "", column+`<>?1`
		if source == NameTask {
			set, changed = ",task_titled=0", `(task_name<>?1 OR task_titled<>0)`
		}
		_, err := s.exec(ctx, `UPDATE agents SET `+column+`=?`+set+`,updated_at=? WHERE handle=? AND `+changed, name, now(), handle)
		return err
	case "", NameUser, NameAuto, NamePreview:
		if (name == "") != (source == "") {
			return ErrInvalid
		}
		_, err := s.exec(ctx, setHarnessName, name, source, handle)
		return err
	default:
		return ErrInvalid
	}
}

// SetObservedName records a harness name read during an observation of a
// pull session, as SetAgentName does for a harness source, only while what
// was observed is still current: the registration observed (waiter and
// incarnation) is current and unreleased, and the entry still keeps the
// report it had then
// (generation and seq; empty and 0 for none). A read made before a newer
// load or report never overwrites the newer name; owner and task names
// keep their precedence. It reports whether the fence held.
func (s *Store) SetObservedName(ctx context.Context, handle, name, source string, at Observed, generation string, seq int64) (bool, error) {
	if utf8.RuneCountInString(name) > 128 || strings.ContainsAny(name, "\n\r") || !short(at.Waiter) || seq < 0 || (name == "") != (source == "") {
		return false, ErrInvalid
	}
	switch source {
	case "", NameUser, NameAuto, NamePreview:
	default:
		return false, ErrInvalid
	}
	var held bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agents a JOIN originators o ON o.id=a.originator
WHERE a.handle=? AND a.generation=? AND a.report_seq=? AND o.waiter=? AND o.incarnation=? AND o.released_at IS NULL)`,
			handle, generation, seq, at.Waiter, at.Incarnation).Scan(&held)
		if err != nil || !held {
			return err
		}
		_, err = tx.ExecContext(ctx, setHarnessName, name, source, handle)
		return err
	})
	return held, err
}

const (
	NameOwner   = "owner"
	NameUser    = "user"
	NameTask    = "task"
	NameAuto    = "auto"
	NamePreview = "preview"
)

// AgentName bounds a display name to one safe line and 128 characters.
func AgentName(text string) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if runes := []rune(text); len(runes) > 128 {
		text = string(runes[:127]) + "…"
	}
	return text
}

// TaskName is the task title, else the brief's first non-empty line.
func TaskName(t Task) string {
	name, _ := TaskNamed(t)
	return name
}

// TaskNamed is TaskName with its provenance: titled is true only when the
// name is the title that the task's originator gave. A name taken from the
// brief is the brief's text; it stays on this machine.
func TaskNamed(t Task) (name string, titled bool) {
	if name := AgentName(t.Title); name != "" {
		return name, true
	}
	for _, line := range strings.Split(t.Brief, "\n") {
		if name := AgentName(line); name != "" {
			return name, false
		}
	}
	return "", false
}

// agentNameSQL selects the recorded display name, the one a name resolves by.
func agentNameSQL(alias string) string {
	return strings.ReplaceAll(`COALESCE(NULLIF(a.owner_name,''),CASE WHEN a.name_source='user' THEN NULLIF(a.name,'') END,
NULLIF(a.task_name,''),NULLIF(a.auto_name,''),NULLIF(a.name,''),'')`, "a.", alias+".")
}

// SetAgentPlace records where a session runs (cwd and repository key), when
// it was registered without one.
func (s *Store) SetAgentPlace(ctx context.Context, handle, cwd, repository string) error {
	if !cleanAbs(cwd) || !cleanAbs(repository) {
		return ErrInvalid
	}
	_, err := s.exec(ctx, `UPDATE agents SET cwd=?,repository=?,updated_at=? WHERE handle=?`, cwd, repository, now(), handle)
	return err
}

// recordedNameSQL selects an agent's recorded name and its source, two
// columns, ” for both when the row is missing (RecordedName).
func recordedNameSQL(alias string) string {
	return "COALESCE(" + agentNameSQL(alias) + ",''),COALESCE(" + agentSourceSQL(alias) + ",'')"
}

// agentRecordSQL selects the recorded name of the agent with handle (an SQL
// expression) as one JSON column, NULL when no agent has it; agentRecord
// scans it.
func agentRecordSQL(handle string) string {
	return `(SELECT json_object('name',` + agentNameSQL("ar") + `,'nameSource',` + agentSourceSQL("ar") + `) FROM agents ar WHERE ar.handle=` + handle + `)`
}

// agentRecord scans agentRecordSQL into a recorded name, nil for none.
type agentRecord struct{ to **RecordedName }

func (r agentRecord) Scan(v any) error {
	*r.to = nil
	var b []byte
	switch v := v.(type) {
	case nil:
		return nil
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		return fmt.Errorf("agent record: unexpected %T", v)
	}
	var n RecordedName
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*r.to = &n
	return nil
}

// agentSourceSQL selects the source of agentNameSQL's name.
func agentSourceSQL(alias string) string {
	return strings.ReplaceAll(`CASE WHEN a.owner_name<>'' THEN 'owner' WHEN a.name<>'' AND a.name_source='user' THEN 'user'
WHEN a.task_name<>'' THEN 'task' WHEN a.auto_name<>'' THEN 'auto' ELSE a.name_source END`, "a.", alias+".")
}

var agentColumns = `a.handle,a.kind,a.harness,a.surface,a.made_in,a.native_key,COALESCE(a.originator,''),COALESCE((SELECT session FROM session_roles r WHERE r.role=a.originator AND r.state='bound'),a.originator,''),a.repository,a.cwd,a.launcher,` + agentNameSQL("a") + `,
` + agentSourceSQL("a") + `,a.task_titled,a.auto_name,a.state,a.forgotten,a.forget_reason,a.forgot_at,a.address,
COALESCE(a.observation,''),a.generation,a.report_seq,COALESCE(a.observed_at,''),a.sighting,a.created_at,a.updated_at,a.grant_id,a.contact_at,a.turned,
COALESCE(o.waiter,''),COALESCE(o.seen_at,''),COALESCE(o.released_at,''),COALESCE(o.incarnation,0),
COALESCE((SELECT max(registered) FROM agents ra WHERE ra.originator=a.originator),0),
COALESCE(c.profile,''),COALESCE(c.closed,0),COALESCE(s.unreachable,''),
COALESCE((SELECT phase FROM attempts WHERE session_id=s.id ORDER BY sequence DESC LIMIT 1),''),
EXISTS(SELECT 1 FROM approvals p WHERE p.session_id=s.id AND p.state='pending' AND p.attempt_id=
  (SELECT id FROM attempts WHERE session_id=s.id ORDER BY sequence DESC LIMIT 1)),
EXISTS(SELECT 1 FROM questions q WHERE q.session_id=s.id AND q.state='pending' AND q.action IS NULL AND q.attempt_id=
  (SELECT id FROM attempts WHERE session_id=s.id ORDER BY sequence DESC LIMIT 1)),
EXISTS(SELECT 1 FROM tasks t JOIN attempts a ON a.id=t.current_attempt WHERE t.context_id=c.id AND ` + heldSQL + `)
FROM agents a LEFT JOIN originators o ON o.id=a.originator
LEFT JOIN contexts c ON a.kind='executor' AND c.id=a.native_key LEFT JOIN sessions s ON s.context_id=c.id`

func scanAgent(row scanner) (Agent, error) {
	var a Agent
	var address, observation, sighting string
	err := row.Scan(&a.Handle, &a.Kind, &a.Harness, &a.Surface, &a.MadeIn, &a.NativeKey, &a.Originator, &a.Session, &a.Repository, &a.Cwd, &a.Launcher, &a.Name.Name, &a.Name.Source, &a.TaskTitled, &a.AutoName, &a.State, &a.Forgotten, &a.ForgetReason, &a.ForgotAt, &address,
		&observation, &a.Generation, &a.ReportSeq, &a.ObservedAt, &sighting, &a.CreatedAt, &a.UpdatedAt, &a.Grant, &a.ContactAt, &a.Turned, &a.Waiter, &a.SeenAt, &a.ReleasedAt, &a.Incarnation, &a.Registered,
		&a.Profile, &a.Closed, &a.Unreachable, &a.Phase, &a.Approval, &a.Question, &a.Waiting)
	a.Address = json.RawMessage(address)
	if observation != "" {
		a.Observation = json.RawMessage(observation)
	}
	if sighting != "" {
		a.Sighting = json.RawMessage(sighting)
	}
	return a, notFound(err)
}

func agentByHandle(ctx context.Context, q querier, handle string) (Agent, error) {
	return scanAgent(q.QueryRowContext(ctx, `SELECT `+agentColumns+` WHERE a.handle=?`, handle))
}

// AgentByHandle reads one roster entry.
func (s *Store) AgentByHandle(ctx context.Context, handle string) (Agent, error) {
	return agentByHandle(ctx, s.db, handle)
}

// AgentsOf returns the roster entries of a session binding (one per surface).
func (s *Store) AgentsOf(ctx context.Context, originator string) ([]Agent, error) {
	return s.agents(ctx, `SELECT `+agentColumns+` WHERE a.originator=? ORDER BY a.rowid`, originator)
}

// MaxRoster bounds one roster read.
const MaxRoster = 500

// AgentOriginators is discovery's durable identity set, independent of the
// visible roster's retention window and size limit. A session that ended and
// that the owner did not forget has its incarnation, any other 0.
func (s *Store) AgentOriginators(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.originator,min(a.kind='session' AND a.state='gone' AND a.forgotten=0)*COALESCE(max(o.incarnation),0)
FROM agents a LEFT JOIN originators o ON o.id=a.originator WHERE a.originator<>'' GROUP BY a.originator`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var originator string
		var ended int64
		if err := rows.Scan(&originator, &ended); err != nil {
			return nil, err
		}
		out[originator] = ended
	}
	return out, rows.Err()
}

// Agents lists the roster, the MaxRoster most recently registered in
// registration order. Stopped sessions stay for 24 hours after release. Other
// gone agents, executors of closed contexts and hidden connected handles are
// left out unless gone is set. Sessions that have run no turn are never in
// it, so they take no place under the bound: UntriedAgents reads them. more
// reports cuts.
func (s *Store) Agents(ctx context.Context, gone bool) (_ []Agent, more bool, _ error) {
	return s.StatusAgents(ctx, gone, nil)
}

// OpenSessions reads every entry of a session or a joined client that has not
// ended and has a directory, with no cut, also those that have run no turn: a
// caller decides from it that none is in a directory. One that the owner hid is
// as open as any other. A connected agent works in none.
func (s *Store) OpenSessions(ctx context.Context) ([]Agent, error) {
	return s.agents(ctx, `SELECT `+agentColumns+` WHERE a.kind<>'executor' AND a.state='active' AND a.cwd<>'' ORDER BY a.rowid`)
}

// StatusAgents is Agents that also keeps, past their 24 hours, the stopped
// sessions named in holders (StatusStoppedHolders).
func (s *Store) StatusAgents(ctx context.Context, gone bool, holders []string) (_ []Agent, more bool, _ error) {
	list, err := s.agents(ctx, `SELECT `+agentColumns+` WHERE (a.kind<>'session' OR a.turned=1) AND (`+listedAgent+`
OR (a.kind='session' AND a.state='gone' AND a.forgotten=0 AND COALESCE(o.released_at,'')<>'' AND a.handle IN (SELECT value FROM json_each(?4))))
ORDER BY a.rowid DESC LIMIT ?2`, gone, MaxRoster+1, Stamp(time.Now().Add(-24*time.Hour)), jsonList(holders))
	if more = len(list) > MaxRoster; more {
		list = list[:MaxRoster]
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, more, err
}

// listedAgent is the roster's visibility (Agents), with ?1 gone and ?3
// the start of the stopped window: an active entry but an executor of a
// closed context and a forgotten joined handle, or a stopped session
// within the window; everything with gone.
const listedAgent = `(?1 OR (a.state='active' AND NOT (a.kind='executor' AND COALESCE(c.closed,0)=1)
AND NOT (a.kind='joined' AND a.forgotten=1))
OR (a.kind='session' AND a.state='gone' AND a.forgotten=0 AND COALESCE(o.released_at,'')> ?3))`

// SessionRoster lists the sessions and joined handles that the roster shows
// (Agents) together with the sessions that have run no turn (UntriedAgents),
// in registration order, the MaxRoster most recently registered of them in
// one read; more reports a cut.
func (s *Store) SessionRoster(ctx context.Context) (_ []Agent, more bool, _ error) {
	list, err := s.agents(ctx, `SELECT `+agentColumns+` WHERE a.kind IN ('session','joined') AND (((a.kind<>'session' OR a.turned=1) AND `+listedAgent+`)
OR (a.kind='session' AND a.turned=0 AND a.state='active'))
ORDER BY a.rowid DESC LIMIT ?2`, false, MaxRoster+1, Stamp(time.Now().Add(-24*time.Hour)))
	if more = len(list) > MaxRoster; more {
		list = list[:MaxRoster]
	}
	slices.Reverse(list)
	return list, more, err
}

func (s *Store) agents(ctx context.Context, query string, args ...any) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AgentTasks lists an agent's open tasks (not ended), oldest first, at most
// 100: an executor's tasks in its context, or the tasks a session holds the
// originator role of or is assigned as a peer under any of its handles. Holder names who holds each.
func (s *Store) AgentTasks(ctx context.Context, a Agent) ([]AgentTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.state,COALESCE(t.reason,''),COALESCE(t.route,t.originator),
a.id IS NOT NULL,COALESCE(a.background,0),COALESCE(a.background_unknown,0),COALESCE(a.harness_error,''),COALESCE(a.tools_failed,0),COALESCE(a.refused,0),COALESCE(a.after_idle,0),COALESCE(a.after_idle_at,''),CASE WHEN a.id IS NULL THEN '' ELSE `+waitEndedSQL+` END FROM tasks t
LEFT JOIN attempts a ON a.id=t.current_attempt AND a.idle=1 AND t.state='input-required' AND t.reason='no-report'
WHERE ((?1='executor' AND t.context_id=?2) OR (?1<>'executor' AND ?3<>'' AND COALESCE(t.route,t.originator)=?3)
  OR (?1<>'executor' AND t.context_id IN (SELECT id FROM contexts WHERE assignee IN (SELECT handle FROM agents WHERE originator=?3))))
AND t.state IN ('submitted','working','input-required') ORDER BY t.sequence LIMIT ?4`, a.Kind, a.NativeKey, a.Originator, pageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentTask{}
	for rows.Next() {
		var t AgentTask
		var idle bool
		var v IdleView
		if err := rows.Scan(&t.ID, &t.State, &t.Reason, &t.Holder, &idle, &v.Background, &v.BackgroundUnknown, &v.HarnessError, &v.ToolsFailed, &v.Refused, &v.AfterIdle, &v.AfterIdleAt, &v.WaitEnded); err != nil {
			return nil, err
		}
		if idle {
			t.Idle = &v
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AgentTask is one open task of an agent.
type AgentTask struct {
	ID, State, Reason, Holder string
	Idle                      *IdleView // as Task.Idle
}

// JoinedPrefix starts a joined handle's originator binding,
// "joined:<handle>". No originator plugin has this name, so nothing pushes
// to a joined client or observes it: it reads its notices by pull.
const JoinedPrefix = "joined:"

var (
	// ErrLeft: the joined handle left; it takes no more calls.
	ErrLeft = fmt.Errorf("the handle left: %w", ErrConflict)
	// ErrBoundElsewhere: the joined handle was bound to a newer MCP
	// connection; an older connection's calls change nothing.
	ErrBoundElsewhere = fmt.Errorf("the handle is bound to another connection: %w", ErrConflict)
	// ErrJoinKeyReused: a join key repeated on its connection with another
	// name or place, which is another conversation.
	ErrJoinKeyReused = fmt.Errorf("the join key belongs to another conversation: %w", ErrConflict)
	// ErrNotJoined: the handle is on the roster but did not join.
	ErrNotJoined = fmt.Errorf("the handle did not join: %w", ErrInvalid)
)

// HandleRefusal is a refusal of a joined handle's check (the fence, or
// BindJoined): the handle or its grant no longer allows the call. Err is
// the cause: ErrGrantRevoked, ErrNotFound, ErrNotJoined, ErrOtherGrant,
// ErrLeft, ErrBoundElsewhere, or ErrInvalid for a malformed handle.
type HandleRefusal struct{ Err error }

func (e *HandleRefusal) Error() string { return e.Err.Error() }
func (e *HandleRefusal) Unwrap() error { return e.Err }

// handleRefusal marks a handle check's refusal as one; any other error
// (a failed read) stays as it is.
func handleRefusal(err error) error {
	var r *HandleRefusal
	if err == nil || errors.As(err, &r) {
		return err
	}
	for _, cause := range []error{ErrGrantRevoked, ErrNotFound, ErrNotJoined, ErrOtherGrant, ErrLeft, ErrBoundElsewhere} {
		if errors.Is(err, cause) {
			return &HandleRefusal{Err: err}
		}
	}
	return err
}

// JoinIn is one join of an MCP conversation that cannot bind on its own (a
// desktop or generic client). Client and Surface come from the MCP
// clientInfo; Connection names the MCP connection (the server process),
// which is the handle's connection generation. Key is the conversation's
// key on that connection; "" makes a new handle.
type JoinIn struct {
	Client     string
	Surface    string
	Connection string
	Key        string
	Name       string
	// Cwd and Repository are both given or both empty (machine scope only).
	Cwd        string
	Repository string
	// Grant is the remote grant of the call ("" for a local caller): the
	// handle belongs to it, and the grant must be active.
	Grant string
}

// JoinAgent puts a joined conversation on the roster. With a key it is
// idempotent: a repeat returns the same handle, created false, and a repeat
// with another name or place is ErrJoinKeyReused. Without one, every call
// makes a new handle. A local join is identified by (client, surface,
// connection, key). A remote join is identified by its authenticated grant
// and key alone (native key "grant:<id>/<key>"): the client and surface come
// from the self-reported clientInfo, which never identifies a conversation.
// The handle's originator binding is JoinedPrefix + handle.
func (s *Store) JoinAgent(ctx context.Context, in JoinIn) (_ Agent, created bool, _ error) {
	key := in.Key
	if key == "" {
		var err error
		if key, err = identifier("new_"); err != nil {
			return Agent{}, false, err
		}
	}
	native := in.Connection + "/" + key
	if in.Grant != "" {
		native = "grant:" + in.Grant + "/" + key
	}
	r := AgentRegistration{Harness: in.Client, Surface: in.Surface, NativeKey: native, Cwd: in.Cwd, Repository: in.Repository}
	if err := r.check(); err != nil || r.Surface == "" || !short(in.Connection) || len(in.Key) > 128 || len(in.Name) > 128 || strings.ContainsAny(in.Name, "\n\r") {
		return Agent{}, false, ErrInvalid
	}
	var out Agent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkGrant(ctx, tx, in.Grant); err != nil {
			return err
		}
		var handle string
		var err error
		if in.Grant != "" {
			err = tx.QueryRowContext(ctx, `SELECT handle FROM agents WHERE kind='joined' AND grant_id=? AND native_key=?`, in.Grant, r.NativeKey).Scan(&handle)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT handle FROM agents WHERE harness=? AND surface=? AND native_key=?`, r.Harness, r.Surface, r.NativeKey).Scan(&handle)
		}
		if errors.Is(err, sql.ErrNoRows) {
			if handle, err = s.mintHandle(ctx, tx, r.Harness+"-"+r.Surface); err != nil {
				return err
			}
			at := now()
			if _, err := tx.ExecContext(ctx, `INSERT INTO agents(handle,kind,harness,surface,native_key,originator,repository,cwd,name,name_source,state,generation,created_at,updated_at,grant_id,contact_at)
VALUES(?,?,?,?,?,?,?,?,?,CASE WHEN ?9<>'' THEN 'user' ELSE '' END,'active',?,?,?,?,?)`, handle, KindJoined, r.Harness, r.Surface, r.NativeKey,
				JoinedPrefix+handle, r.Repository, r.Cwd, in.Name, in.Connection, at, at, in.Grant, at); err != nil {
				return err
			}
			created = true
		} else if err != nil {
			return err
		}
		if out, err = agentByHandle(ctx, tx, handle); err != nil {
			return err
		}
		switch {
		case out.Grant != in.Grant:
			return ErrOtherGrant
		case out.State != AgentActive:
			return ErrLeft
		case !created && (out.Name.Name != in.Name || out.Cwd != in.Cwd):
			return ErrJoinKeyReused
		}
		// A join with the same key is contact.
		return contactJoined(ctx, tx, &out)
	})
	return out, created, err
}

// BindJoined checks that a joined handle may serve a call from connection: it
// joined, has not left (ErrLeft), and its connection generation is this
// connection (ErrBoundElsewhere). With rebind, it first moves the generation
// to this connection, as a reconnect does: the newer connection wins, and the
// older one's calls are refused from then on. The handle must belong to
// grant, the caller's ("" for a local caller), which must be active: a handle
// of another grant is ErrOtherGrant, and no rebind moves it across grants.
// With contact, a hidden handle is shown again in the same transaction.
func (s *Store) BindJoined(ctx context.Context, handle, connection, grant string, rebind, contact bool) (Agent, error) {
	if !short(handle) || !short(connection) {
		return Agent{}, &HandleRefusal{Err: ErrInvalid}
	}
	var out Agent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkGrant(ctx, tx, grant); err != nil {
			return handleRefusal(err)
		}
		a, err := agentByHandle(ctx, tx, handle)
		switch {
		case err != nil:
			return handleRefusal(err)
		case a.Kind != KindJoined:
			return &HandleRefusal{Err: ErrNotJoined}
		case a.Grant != grant:
			return &HandleRefusal{Err: ErrOtherGrant}
		case a.State != AgentActive:
			return &HandleRefusal{Err: ErrLeft}
		case rebind && a.Generation != connection:
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET generation=?,updated_at=? WHERE handle=?`, connection, now(), handle); err != nil {
				return err
			}
			a.Generation = connection
		case a.Generation != connection:
			return &HandleRefusal{Err: ErrBoundElsewhere}
		}
		if contact {
			if err := contactJoined(ctx, tx, &a); err != nil {
				return err
			}
		}
		out = a
		return nil
	})
	return out, err
}

// LeaveAgent marks a joined handle left, from the connection it is bound
// to, by a caller of its grant. In the same transaction, the messages it
// did not acknowledge become undeliverable and their senders are told once
// (undeliverable). Leaving again is not an error: it returns the handle as
// it is.
func (s *Store) LeaveAgent(ctx context.Context, handle, connection, grant string) (Agent, error) {
	if !short(handle) || !short(connection) {
		return Agent{}, ErrInvalid
	}
	var out Agent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkGrant(ctx, tx, grant); err != nil {
			return err
		}
		a, err := agentByHandle(ctx, tx, handle)
		switch {
		case err != nil:
			return err
		case a.Kind != KindJoined:
			return ErrNotJoined
		case a.Grant != grant:
			return ErrOtherGrant
		case a.State != AgentActive:
			out = a
			return nil
		case a.Generation != connection:
			return ErrBoundElsewhere
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET state='left',updated_at=? WHERE handle=?`, now(), handle); err != nil {
			return err
		}
		if err := undeliverable(ctx, tx, a.Originator); err != nil {
			return err
		}
		out, err = agentByHandle(ctx, tx, handle)
		return err
	})
	return out, err
}

// Fence names a joined handle, the MCP connection a call came from and the
// call's remote grant ("" for a local caller). An operation made under it
// commits only while the handle has not left, belongs to that grant, the
// grant is active and the handle's connection generation is that
// connection (inTx).
type Fence struct {
	Handle     string
	Connection string
	Grant      string
}

type fenceKey struct{}

// WithFence makes every ledger transaction under ctx check f first.
func WithFence(ctx context.Context, f Fence) context.Context {
	return context.WithValue(ctx, fenceKey{}, f)
}

// FenceFrom returns the fence ctx carries.
func FenceFrom(ctx context.Context) (Fence, bool) {
	f, ok := ctx.Value(fenceKey{}).(Fence)
	return f, ok
}

// CheckFence checks the fence ctx carries, if any, outside a write: a
// long poll calls it before each re-read.
func (s *Store) CheckFence(ctx context.Context) error {
	f, ok := FenceFrom(ctx)
	if !ok {
		return nil
	}
	return checkFence(ctx, s.db, f)
}

func checkFence(ctx context.Context, q querier, f Fence) error {
	return handleRefusal(fenceCause(ctx, q, f))
}

func fenceCause(ctx context.Context, q querier, f Fence) error {
	if err := checkGrant(ctx, q, f.Grant); err != nil {
		return err
	}
	var kind, state, generation, grant string
	err := q.QueryRowContext(ctx, `SELECT kind,state,generation,grant_id FROM agents WHERE handle=?`, f.Handle).Scan(&kind, &state, &generation, &grant)
	switch {
	case err != nil:
		return notFound(err)
	case kind != KindJoined:
		return ErrNotJoined
	case grant != f.Grant:
		return ErrOtherGrant
	case state != AgentActive:
		return ErrLeft
	case generation != f.Connection:
		return ErrBoundElsewhere
	}
	return nil
}

// UntriedAgents reads the sessions that have run no turn, the MaxRoster most
// recently registered in registration order: active ones, and gone ones too
// when gone is set. A roster pass observes them (their sighting and end
// evidence) on this path of their own, so they never take a place in the
// bounded list of Agents.
func (s *Store) UntriedAgents(ctx context.Context, gone bool) ([]Agent, error) {
	list, err := s.agents(ctx, `SELECT `+agentColumns+` WHERE a.kind='session' AND a.turned=0 AND (?1 OR a.state='active')
ORDER BY a.rowid DESC LIMIT ?2`, gone, MaxRoster)
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, err
}

// Untried reports whether a is a session that has run no turn yet: roster
// passes observe it, the lists leave it out.
func (a Agent) Untried() bool { return a.Kind == KindSession && !a.Turned }

// markTurned marks the session entries of originator turned when turned is
// set, in the caller's transaction.
func markTurned(ctx context.Context, tx *sql.Tx, originator string, turned bool) error {
	if !turned {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE agents SET turned=1 WHERE originator=? AND kind='session' AND turned=0`, originator)
	return err
}

// MarkTurned records, once, that the session entries of originator have run a
// turn: they are listed from now on and never left out again for it. It
// reports whether an entry changed.
func (s *Store) MarkTurned(ctx context.Context, originator string) (bool, error) {
	if !short(originator) {
		return false, ErrInvalid
	}
	res, err := s.exec(ctx, `UPDATE agents SET turned=1 WHERE originator=? AND kind='session' AND turned=0`, originator)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
