package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Bounds of the session view.
const (
	SessionViewBytes = 512 << 10
	SessionViewIDs   = 100
	sessionNotices   = 20
	sessionTasks     = 100
)

// SessionViewRequest names the harness session ids to read; none reads
// every session the roster shows that has something to show.
type SessionViewRequest struct {
	Sessions []string `json:"sessions,omitempty"`
}

// SessionView is, per agent session, what Cuejack runs for it and which notices
// it was given.
type SessionView struct {
	Sessions []SessionEntry `json:"sessions"`
	// Omitted counts the sessions left out.
	Omitted int `json:"omitted,omitempty"`
	// RosterCut: the roster read, the listed and the untried sessions
	// together, stopped at its bound (task.MaxRoster), so older sessions
	// are not listed.
	RosterCut bool `json:"rosterCut,omitempty"`
	// TasksCut: a session has more open tasks than it shows
	// (tasksOmitted).
	TasksCut bool `json:"tasksCut,omitempty"`
	// NotCovered names what this read cannot see.
	NotCovered []string `json:"notCovered"`
}

// SessionEntry is one session. An asked id that the ledger does not know is
// Unknown with only its SessionID.
type SessionEntry struct {
	// SessionID is the harness's own session id: the asked one, or in a
	// listing the session that serves the role now. A joined client has
	// none: Kind says so.
	SessionID string `json:"sessionId,omitempty"`
	Unknown   bool   `json:"unknown,omitempty"`
	Harness   string `json:"harness,omitempty"`
	// Kind is the roster kind: session (a harness session) or joined (a
	// client that joined, with no harness session id).
	Kind   string `json:"kind,omitempty"`
	Handle string `json:"handle,omitempty"`
	Name   string `json:"name,omitempty"`
	// State is the roster's recorded state (active, left, gone); Stopped
	// says a gone session has end evidence.
	State   string `json:"state,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
	// Binding is the asked session's role binding: bound or retired.
	Binding   string `json:"binding,omitempty"`
	Successor string `json:"successor,omitempty"`
	// ServedBy is, for a retired session, the harness session id that
	// serves its role now (the end of the chain): Handle and Name are that
	// session's. Successor is the session that continued this one.
	ServedBy string `json:"servedBy,omitempty"`
	// Role is the stable originator id whose tasks and digests these are.
	Role string `json:"role,omitempty"`
	// Tasks are the role's open tasks, oldest first; TasksOmitted counts
	// those the bound left out.
	Tasks        []SessionTask `json:"tasks"`
	TasksOmitted int           `json:"tasksOmitted,omitempty"`
	// Notices are the notices handed to the role, newest first. NoticesOmitted
	// counts the older ones left out, a lower bound when NoticesOmittedAtLeast;
	// NoticesDeleted counts notices the read digests lost with their table.
	// NoticesUnreadable: the role's digests could not be read; nothing about
	// them is known.
	Notices               []SessionNotice `json:"notices"`
	NoticesOmitted        int             `json:"noticesOmitted,omitempty"`
	NoticesOmittedAtLeast bool            `json:"noticesOmittedAtLeast,omitempty"`
	NoticesDeleted        int             `json:"noticesDeleted,omitempty"`
	NoticesUnreadable     bool            `json:"noticesUnreadable,omitempty"`
}

// SessionTask is one open task of a session, from the task view.
type SessionTask struct {
	TaskID   string `json:"taskId"`
	Title    string `json:"title,omitempty"`
	Executor string `json:"executor,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	// Wait is whom the task waits for, as SwarmMember.Wait (WaitOwner,
	// WaitCaller, WaitUnknown; "" for no one), and WaitFor the kind of the
	// request it waits by (TaskWait.Reason). Reason is the task's state's, so
	// with several open requests it can name another one.
	Wait    string `json:"wait,omitempty"`
	WaitFor string `json:"waitFor,omitempty"`
	// Waiting says why a submitted task waits or what a working one
	// waits for; AskedAt is its oldest open ask to the originator.
	Waiting string `json:"waiting,omitempty"`
	AskedAt string `json:"askedAt,omitempty"`
	// Step is the current step of the task's latest plan, "" for none.
	Step      string `json:"step,omitempty"`
	CreatedAt string `json:"createdAt"`
	// Settings are what the task's current attempt runs with.
	Settings *WorkerSettings `json:"settings,omitempty"`
	// Swarm is a swarm parent's roster.
	Swarm *SwarmRoster `json:"swarm,omitempty"`
}

// WorkerSettings are the settings an attempt of a task runs with, from the task
// view's projection (wireOptions, attemptSettings).
type WorkerSettings struct {
	Basis     string `json:"basis"`
	Provider  string `json:"provider,omitempty"`
	Profile   string `json:"profile,omitempty"`
	Model     string `json:"model,omitempty"`
	ModelName string `json:"modelName,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

// Settings bases (WorkerSettings.Basis).
const (
	SettingsEffective  = "effective"
	SettingsRequested  = "requested"
	SettingsUnreadable = "unreadable"
)

// workerSettings projects an attempt's settings (turn; nil: none reported) for
// task view v with its option facts f.
func workerSettings(v Task, f task.OptionFacts, turn *task.TurnSettings, err error) *WorkerSettings {
	out := &WorkerSettings{Provider: v.Provider, Profile: v.Profile}
	switch {
	case err != nil:
		out.Basis = SettingsUnreadable
	case turn != nil:
		t := attemptSettings(f, turn)
		out.Basis, out.Model, out.Effort, out.ModelName = SettingsEffective, t.Effective["model"], t.Effective["effort"], t.ModelName
	default:
		out.Basis = SettingsRequested
		if o := v.Options; o != nil {
			src := o.Requested
			if o.Context != nil && o.Context.Resolved != nil {
				src = o.Context.Resolved
			}
			out.Model, out.Effort = src["model"], src["effort"]
		}
	}
	return out
}

// shownTitle is a task's title as the status view shows it: its title, else its
// brief's first line (Title).
func shownTitle(v Task) string {
	if v.Title != "" {
		return v.Title
	}
	return Title(v.Brief)
}

// SessionNotice is one notice handed to a session: an item of the digest read
// with the digest that carried it.
type SessionNotice struct {
	DigestID string `json:"digestId"`
	// Phase is the push send's state or handed; HandedAt is when a pull
	// read was first given the digest, "" for never. Handoff is the
	// evidence that the session was given it: delivered (a confirmed
	// receipt), handed (a pull read) or sent (the push transport answered,
	// no receipt yet).
	Phase    string `json:"phase"`
	Handoff  string `json:"handoff"`
	HandedAt string `json:"handedAt,omitempty"`
	// AcknowledgedAt is when the ledger recorded the notice acknowledged; ""
	// when it has not, or when the notice row could not be read (unknown).
	AcknowledgedAt string `json:"acknowledgedAt,omitempty"`
	CreatedAt      string `json:"createdAt"`
	DigestItem
}

// NotCoveredRemoteTasks: tasks a session delegated to a paired machine
// are on that machine's ledger.
const NotCoveredRemoteTasks = "tasks on paired machines"

var sessionMessages = messages{invalid: "give harness session ids, at most 100, each at most 256 bytes"}

// SessionViewBudget bounds the time of one session view on the server; the
// caller's own context still cancels it.
const SessionViewBudget = 3 * time.Second

// Handoff evidence of a session notice.
const (
	// HandoffDelivered: the session's receipt confirmed the push.
	HandoffDelivered = "delivered"
	// HandoffHanded: a pull read of the session was given the text.
	HandoffHanded = "handed"
	// HandoffSent: the push transport answered the send without an error;
	// no receipt confirms it yet.
	HandoffSent = "sent"
)

// SessionView reads, for each session, its open tasks and the notices handed to
// it. It writes nothing. Each role is read on its own, so the ledger is free
// between them.
func (s *Service) SessionView(ctx context.Context, role Role, in SessionViewRequest) (SessionView, error) {
	if err := require(role, Owner, "reading the session view"); err != nil {
		return SessionView{}, err
	}
	if len(in.Sessions) > SessionViewIDs {
		return SessionView{}, fail(InvalidArgument, sessionMessages.invalid)
	}
	for _, id := range in.Sessions {
		if id == "" || len(id) > 256 {
			return SessionView{}, fail(InvalidArgument, sessionMessages.invalid)
		}
	}
	// The budget ends at a deadline on the service's monotonic clock; the
	// context carries it to the ledger reads, and inBudget checks it at every
	// step after them, the fitting of the answer too.
	ctx, cancel, deadline := s.budget(ctx, SessionViewBudget)
	defer cancel()
	inBudget := func() error {
		if ctx.Err() != nil {
			return sessionViewError(ctx, ctx.Err())
		}
		if !s.monotonic().Before(deadline) {
			return budgetSpent()
		}
		return nil
	}
	out := SessionView{Sessions: []SessionEntry{}, NotCovered: []string{NotCoveredRemoteTasks}}
	var entries []SessionEntry
	var err error
	if len(in.Sessions) == 0 {
		entries, out.RosterCut, out.Omitted, err = s.rosterSessions(ctx)
	} else {
		entries, err = s.askedSessions(ctx, in.Sessions)
	}
	if err != nil {
		return SessionView{}, sessionViewError(ctx, err)
	}
	for _, e := range entries {
		if e.Role != "" {
			if err := s.fillSession(ctx, &e); err != nil {
				return SessionView{}, sessionViewError(ctx, err)
			}
			out.TasksCut = out.TasksCut || e.TasksOmitted > 0
		}
		out.Sessions = append(out.Sessions, e)
	}
	// An item read that the budget cut is unreadable, not absent: the
	// answer is refused rather than given with it.
	if err := inBudget(); err != nil {
		return SessionView{}, err
	}
	if s.beforeFit != nil {
		s.beforeFit()
	}
	if err := fitSessions(&out, inBudget); err != nil {
		return SessionView{}, err
	}
	return out, nil
}

// sessionViewError is err as the caller reads it: the budget's end is
// unavailable with what to do.
func sessionViewError(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return budgetSpent()
	}
	return translate(err, sessionMessages)
}

// fillSession reads one role's open tasks and handed notices. A failed notice
// read is kept as noticesUnreadable: unknown, not none.
func (s *Service) fillSession(ctx context.Context, e *SessionEntry) error {
	e.Tasks, e.Notices = []SessionTask{}, []SessionNotice{}
	open, err := s.store.OpenTasksOf(ctx, e.Role, sessionTasks)
	if err != nil {
		return err
	}
	e.TasksOmitted = open.Count - len(open.Tasks)
	for _, t := range open.Tasks {
		v := wireTask(t, Owner)
		st := SessionTask{TaskID: v.ID, Title: shownTitle(v), Executor: v.Executor, State: v.State, Reason: v.Reason, Waiting: v.Waiting, AskedAt: v.AskedAt, CreatedAt: v.CreatedAt,
			Settings: workerSettings(v, t.OptionFacts, open.Settings[t.ID], open.SettingsErr[t.ID])}
		if p := v.LatestPlan.Summary(); p != nil {
			st.Step = p.Current
		}
		e.Tasks = append(e.Tasks, st)
	}
	if err := s.sessionWaits(ctx, e.Tasks); err != nil {
		return err
	}
	n, err := s.store.RoleNoticesOf(ctx, e.Role, sessionNotices)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		e.NoticesUnreadable = true
		return nil
	}
	e.NoticesOmitted, e.NoticesOmittedAtLeast, e.NoticesDeleted = n.Omitted, n.OmittedAtLeast, n.Deleted
	read := make([]task.DigestEntry, 0, len(n.Items))
	for _, it := range n.Items {
		read = append(read, it.Entry)
	}
	items := s.digestItems(ctx, read)
	for i, it := range n.Items {
		d := it.Digest
		sn := SessionNotice{DigestID: d.ID, Phase: d.Phase, Handoff: handoff(d), HandedAt: d.HandedAt, CreatedAt: d.CreatedAt, DigestItem: items[i]}
		// The notice's own acked_at, read with it.
		if it.Entry.Notice != nil {
			sn.AcknowledgedAt = it.Entry.Notice.AckedAt
		}
		e.Notices = append(e.Notices, sn)
	}
	return nil
}

// handoff is a digest's strongest handoff evidence.
func handoff(d task.Digest) string {
	switch {
	case d.Phase == task.DigestDelivered:
		return HandoffDelivered
	case d.HandedAt != "":
		return HandoffHanded
	}
	return HandoffSent
}

// rosterSessions are the roster's sessions, also those that have run no turn,
// and joined clients, one entry per role (the role's newest entry). omitted
// counts the roles with something to show that are left out. A role whose check
// fails is kept: its read says what it could not see.
func (s *Service) rosterSessions(ctx context.Context) (_ []SessionEntry, cut bool, omitted int, _ error) {
	list, cut, err := s.store.SessionRoster(ctx)
	if err != nil {
		return nil, false, 0, err
	}
	seen := map[string]bool{}
	var out []SessionEntry
	for i := len(list) - 1; i >= 0; i-- {
		a := list[i]
		if a.Originator == "" || seen[a.Originator] {
			continue
		}
		seen[a.Originator] = true
		if shown, err := s.store.Shown(ctx, a.Originator); err == nil && !shown {
			continue
		} else if err != nil && ctx.Err() != nil {
			return nil, false, 0, err
		}
		if len(out) == SessionViewIDs {
			omitted++
			continue
		}
		e := rosterEntry(a)
		if a.Kind == task.KindSession {
			bound, err := s.store.BoundSession(ctx, a.Originator)
			if err != nil {
				return nil, false, 0, err
			}
			if e.SessionID = a.NativeKey; bound != "" {
				e.SessionID = harness.SessionNative(bound)
			}
		}
		out = append(out, e)
	}
	slices.Reverse(out)
	return out, cut, omitted, nil
}

// askedSessions resolves each asked id through the ledger's records; one it
// does not know is an unknown entry.
func (s *Service) askedSessions(ctx context.Context, ids []string) ([]SessionEntry, error) {
	var out []SessionEntry
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		matches, err := s.store.SessionsByNative(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			out = append(out, SessionEntry{SessionID: id, Unknown: true, Tasks: []SessionTask{}, Notices: []SessionNotice{}})
		}
		for _, m := range matches {
			e := SessionEntry{Harness: m.Harness, Kind: task.KindSession, Role: m.Role}
			if m.Agent != nil {
				e = rosterEntry(*m.Agent)
			}
			e.SessionID, e.Binding, e.Successor, e.ServedBy = id, m.Binding, m.Successor, m.ServedBy
			out = append(out, e)
		}
	}
	return out, nil
}

func rosterEntry(a task.Agent) SessionEntry {
	return SessionEntry{Harness: a.Harness, Kind: a.Kind, Handle: a.Handle, Name: string(shown(a.Name, a.Handle)), State: a.State, Stopped: a.Stopped(), Role: a.Originator}
}

// budgetSpent is the answer of a session view that used up its budget.
func budgetSpent() error {
	return fail(Unavailable, fmt.Sprintf("the session view did not finish within %s; ask for fewer sessions", SessionViewBudget))
}

// fitSessions makes the view fit SessionViewBytes as the route writes it. It
// checks inBudget at each pass and before it gives a fitting answer: a spent
// budget is the answer, never a late success.
func fitSessions(v *SessionView, inBudget func() error) error {
	for {
		if err := inBudget(); err != nil {
			return err
		}
		size, err := answerSize(v)
		if err != nil || size <= SessionViewBytes {
			if err == nil {
				err = inBudget()
			}
			return err
		}
		over := size - SessionViewBytes
		for over > 0 {
			most := -1
			for i, e := range v.Sessions {
				if len(e.Notices) > 0 && (most < 0 || len(e.Notices) > len(v.Sessions[most].Notices)) {
					most = i
				}
			}
			if most < 0 {
				break
			}
			e := &v.Sessions[most]
			n, err := answerSize(e.Notices[len(e.Notices)-1])
			if err != nil {
				return err
			}
			e.Notices = e.Notices[:len(e.Notices)-1]
			e.NoticesOmitted++
			over -= n + 1
		}
		if over > 0 {
			if len(v.Sessions) == 0 {
				return fail(Internal, "the session view does not fit one answer")
			}
			v.Sessions = v.Sessions[1:]
			v.Omitted++
		}
	}
}

// budget starts an operation budget of d on one clock: its deadline and a
// context for the ledger reads that ends at it. On the system's clock the
// context's timer is that clock's; a test's clock (budgetNow) has no timer, so
// its context ends only with the caller's and the budget ends only where the
// clock is read: a test decides expiry by moving its clock, never by the time a
// loaded machine takes.
func (s *Service) budget(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc, time.Time) {
	deadline := s.monotonic().Add(d)
	if s.budgetNow != nil {
		ctx, cancel := context.WithCancel(ctx)
		return ctx, cancel, deadline
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	return ctx, cancel, deadline
}

// monotonic is the clock of operation budgets: the system's, with its
// monotonic reading, unless a test set budgetNow.
func (s *Service) monotonic() time.Time {
	if s.budgetNow != nil {
		return s.budgetNow()
	}
	return time.Now()
}
