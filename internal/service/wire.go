package service

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
	planview "github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Requests and responses are defined here, so the ledger's storage structs
// can change without changing the wire. Caller identity (originator) is
// same-account routing metadata, not an authenticated principal, bound from
// the MCP client or the harness's hooks.

type DelegateRequest struct {
	Originator string `json:"originator"`
	// Key makes a lost reply safe to repeat; mint it before the first send. The
	// service generates and returns one when it is omitted, which protects only
	// a caller that keeps the returned key.
	Key string `json:"key,omitempty"`
	// Provider or Profile names what runs a new context's session: a
	// profile pre-fills the provider and options; Model, Effort, Mode and
	// Speed override it, within the owner's envelope.
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Speed    string `json:"speed,omitempty"`
	// Files are upload tokens (Upload), in order: the brief's files.
	Files []string `json:"files,omitempty"`
	Brief string   `json:"brief"`
	// Title is a one-line title for the task, shown by the dashboard and
	// cuejack status (task.CheckTitle); "" shows the brief's first line.
	Title            string   `json:"title,omitempty"`
	Cwd              string   `json:"cwd,omitempty"`
	ContextID        string   `json:"contextId,omitempty"`
	ReferenceTaskIDs []string `json:"referenceTaskIds,omitempty"`
	// Worktree runs a new context in its own git worktree; omitted means on.
	// Base is the branch or commit to start from; omitted means the
	// repository's default base, else the current branch of the repository at
	// cwd. Branch is a new worktree's branch, a new git branch name; omitted
	// means cuejack/<name>.
	Worktree *bool  `json:"worktree,omitempty"`
	Base     string `json:"base,omitempty"`
	Branch   string `json:"branch,omitempty"`
	// DefaultBase makes Base the default base of the repository at cwd for
	// later new worktrees that name no base.
	DefaultBase bool `json:"defaultBase,omitempty"`
	// Name is the agent's (task's) name, and the display name of a workspace
	// the delegation creates; with Title too, Title is the task's. Workspace,
	// a workspace's id, name or display name, makes a new context work in
	// that existing workspace instead.
	Name      string `json:"name,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	// To assigns the task to a live peer session, by handle or name, in a
	// peer context; it takes no profile, options or directory.
	To string `json:"to,omitempty"`
	// Start is when the task starts: now (default), or workspaceIdle, once no
	// turn runs in its workspace.
	Start string `json:"start,omitempty"`
	// Machine runs the task on that paired machine: a new context there, from
	// a provider or profile, cwd and brief.
	Machine string `json:"machine,omitempty"`
	// KeepSession keeps a new context's harness session when the context
	// closes (true) or deletes it (false); omitted, the profile's choice,
	// else the owner's setting.
	KeepSession *bool `json:"keepSession,omitempty"`
	// Routine makes the task a routine with its schedule: the CLI's task
	// delegate --every or --cron; no MCP tool sets it.
	Routine *RoutineRequest `json:"routine,omitempty"`
	// Members makes the call a swarm (swarm.md): one parent task, and per
	// member a new context with its own executor, all working on Brief.
	// Finalizer names the member that hands in the swarm's result; default
	// the first.
	Members   MemberList    `json:"members,omitzero"`
	Finalizer Given[string] `json:"finalizer,omitzero"`
	// receipt, set only by a machine grant's delegate, commits the request's
	// receipt with its task; linked are its files, which this machine holds
	// (linkFiles).
	receipt *task.ReceiptIn
	linked  []task.File
}

// MessageRequest is a message to a task.
type MessageRequest struct {
	Originator string `json:"originator"`
	Key        string `json:"key,omitempty"`
	Text       string `json:"text"`
	// Files are upload tokens (Upload), in order: files.md.
	Files []string `json:"files,omitempty"`
	// Delivery is what a busy task does with the text, as a send's
	// (task.DeliverySteer, the default; DeliveryQueue: its next turn;
	// DeliveryInterrupt; reject: refused while busy, owner CLI only).
	Delivery string `json:"delivery,omitempty"`
	// receipt and fence make it a link's control, set only in process by
	// LinkControl; linked are its files, which this machine holds
	// (linkFiles).
	receipt *task.ReceiptIn
	fence   *fence
	linked  []task.File
}

// fence is the attempt and generation a link's control expects of its task.
type fence struct {
	attempt    string
	generation int64
}

// TasksQuery selects a page of tasks. Cursor is a NextCursor from the
// previous page; All includes ended tasks whose report was accepted or that
// have none.
type TasksQuery struct {
	Originator string
	State      string
	Reason     string
	All        bool
	Cursor     string
	// Assigned lists the peer tasks assigned to the caller's session.
	Assigned bool
	// View "branches" lists the caller's open branches instead of tasks
	// (ViewBranches); it takes no other field but Originator.
	View string
	// Limit is the page size, 1 to 100; 0 is 100. The originator MCP server
	// asks for a smaller page.
	Limit int
	// Asking, on the default list, also lists a task with a signed report
	// while a request of it waits for the owner alone: the Claude Code pane
	// shows it.
	Asking bool
}

// TaskRequest is the open request a listed task is shown by, as the task's
// caller knows it: a swarm's parent has its members'.
type TaskRequest struct {
	// Kind is approval, question or uncertain (the owner's resolution).
	Kind string `json:"kind"`
	// ID reads what it asks (/v1/approvals, /v1/questions); none for
	// uncertain work.
	ID string `json:"id,omitempty"`
	// CreatedAt is since when it waits, "" when the read does not know.
	CreatedAt string `json:"createdAt,omitempty"`
}

// TaskQuery reads one task. Head asks for the workspace's branch head
// now (Workspace.Head), which runs git; only a reader that shows it asks.
type TaskQuery struct {
	Originator string
	// ExecutorIncarnation limits a bridge read to the executor's current
	// originator and workspace on this machine. It grants no control.
	ExecutorIncarnation string
	Activity            int
	Head                bool
	// ApprovalID names the request a task read shows in full in place of the
	// first one that waits: one of the task's for this originator.
	ApprovalID string
	// Prewake marks a read by the task's originator or the owner through the
	// task tool or task show: a follow-up is likely, so a sleeping executor
	// of the context is pre-woken.
	Prewake bool
}

// CancelRequest cancels a task; Close then closes its context when no task in
// it is open.
//
// Generation, when given, fences the cancel: the task must still be at
// AttemptID ("" before its first attempt) and Generation, else Conflict "The
// task moved on." and nothing changes. DeviceID is set only in process by the
// owner web listener, never from a request.
type CancelRequest struct {
	Originator string `json:"originator,omitempty"`
	Reason     string `json:"reason"`
	Close      bool   `json:"close,omitempty"`
	AttemptID  string `json:"attemptId,omitempty"`
	Generation *int64 `json:"generation,omitempty"`
	DeviceID   string `json:"-"`
}

type OriginatorRequest struct {
	Originator string `json:"originator,omitempty"`
}

// ResolveRequest requires an explicit generation; a missing one is never zero.
// ConfirmStopped is the owner's assertion that the work stopped, needed only
// when the host could not observe all of the turn's processes; it is recorded
// as owner evidence.
type ResolveRequest struct {
	Generation     *int64 `json:"generation"`
	ConfirmStopped bool   `json:"confirmStopped,omitempty"`
	Reason         string `json:"reason"`
}

// ReleaseDigestRequest carries the owner's confirmation that a push digest
// never reached its session.
type ReleaseDigestRequest struct {
	Reason string `json:"reason"`
}

// HookRequest is one call from a session's own turn hook (harness.Hook):
// its event and the native turn it belongs to.
type HookRequest struct {
	Originator string `json:"originator"`
	Event      string `json:"event"`
	TurnID     string `json:"turnId,omitempty"`
}

// HookAnswer is what a turn hook gets: the digest it takes into its turn,
// or none.
type HookAnswer struct {
	Digest string `json:"digest,omitempty"`
	Text   string `json:"text,omitempty"`
}

type NoticesRequest struct {
	Originator string        `json:"originator"`
	Ack        []string      `json:"ack,omitempty"`
	Wait       time.Duration `json:"-"`
}

// AckRequest acknowledges notices by id under their current routing, and by
// ref when the caller carries the routing version it read (a stale version is
// a conflict).
type AckRequest struct {
	Originator string      `json:"originator"`
	IDs        []string    `json:"ids,omitempty"`
	Refs       []NoticeRef `json:"refs,omitempty"`
}

type NoticeRef struct {
	ID           string `json:"id"`
	RouteVersion int64  `json:"routeVersion"`
	// TurnID is the native turn that showed the notice, when the reader
	// knows it; a peer task's attempt is bound to it. TurnRunning is the
	// reader's own evidence of that turn: false says it already ended.
	TurnID      string `json:"turnId,omitempty"`
	TurnRunning *bool  `json:"turnRunning,omitempty"`
}

// ClaimRequest takes over the originator role of tasks the caller presents
// by id: their notices, reads, control and follow-up delegation.
type ClaimRequest struct {
	Originator string   `json:"originator"`
	TaskIDs    []string `json:"taskIds"`
}

// AcceptRequest accepts the reports of 1 to 100 tasks. With Close, each of
// their contexts is then closed if no task in it is open.
type AcceptRequest struct {
	Originator string   `json:"originator,omitempty"`
	TaskIDs    []string `json:"taskIds"`
	Close      bool     `json:"close,omitempty"`
}

// Acceptances is the outcome of each task id, in the request's order, then,
// with Close, of each of their contexts, in order of first appearance.
type Acceptances struct {
	Tasks    []Acceptance   `json:"tasks"`
	Contexts []ContextClose `json:"contexts,omitempty"`
}

// Acceptance is one id's outcome: accepted or alreadyAccepted, or Error.
type Acceptance struct {
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId,omitempty"`
	// Machine names the paired machine of a remote task.
	Machine string `json:"machine,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Error   *Error `json:"error,omitempty"`
}

// Acceptance outcomes.
const (
	Accepted        = "accepted"
	AlreadyAccepted = "alreadyAccepted"
)

// ContextClose is one context's close: Context.Closed, or the open tasks
// that keep it open (at most 10), or Error with only Context.ID set.
type ContextClose struct {
	Context     Context  `json:"context"`
	OpenTaskIDs []string `json:"openTaskIds,omitempty"`
	// WorkspaceWith is the context whose line in the same result gives the
	// closed context's workspace, which both used.
	WorkspaceWith string `json:"workspaceWith,omitempty"`
	Error         *Error `json:"error,omitempty"`
	// Recorded marks the answer to an exact repeat of a cancel with close
	// whose close ran when the cancel completed: Context has only its id
	// and that close's Closed, and Kept the reason it kept the context
	// open (task.CloseOutcome); nothing in it is read now.
	Recorded bool   `json:"recorded,omitempty"`
	Kept     string `json:"kept,omitempty"`
}

// RegisterRequest records where the caller's session takes push deliveries;
// the address is a JSON object that the plugin of the originator's prefix
// interprets, such as {"codexHome": "/abs"}.
type RegisterRequest struct {
	Originator string          `json:"originator"`
	Address    json.RawMessage `json:"address"`
}

// WaiterRequest names the caller's session and its pull waiter, an id the
// waiter picks for each load (the newest registration wins).
type WaiterRequest struct {
	Originator string `json:"originator"`
	Waiter     string `json:"waiter"`
	// Cwd and Surface, on registration, place the session on the roster:
	// where it runs and what it runs in (cli by default).
	Cwd     string `json:"cwd,omitempty"`
	Surface string `json:"surface,omitempty"`
	// Address, on registration, is where the session's plugin reads it (its
	// JSON, checked by the plugin): a Claude Code session's transcript. It
	// replaces the recorded one when given.
	Address json.RawMessage `json:"address,omitempty"`
	// Reclaim, on registration, registers the waiter only while the
	// session's waiter is this one, released or none (checked in the
	// registration's transaction); else a conflict. A load sends it after a
	// not-found poll, which another load's registration may have overtaken.
	Reclaim bool `json:"reclaim,omitempty"`
	// Inputs, on a poll, says the driver takes owner inputs (inputs.md):
	// only then does a poll hand one over, and return at once for it.
	Inputs      bool `json:"inputs,omitempty"`
	TimedInputs bool `json:"timedInputs,omitempty"`
	// Stops, on a poll, says the driver takes owner stops: only then does a
	// poll hand one over, and return at once for it.
	Stops bool `json:"stops,omitempty"`
	// Refused, on a poll, says that the harness takes no notice now (a person
	// stopped the session): the poll hands none over and counts them. Waiting
	// is the count that the driver has: another one returns at once.
	Refused bool `json:"refused,omitempty"`
	Waiting int  `json:"waiting,omitempty"`
	// Previewed, on a poll, is the plugin's record of the notices an early
	// preview of the session showed, at most delivery.MaxPreviewed: the
	// digest text names them in a note inside its fit.
	Previewed []PreviewMark `json:"previewed,omitempty"`
}

// PreviewMark is one notice an early preview showed, and when.
type PreviewMark struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// DecideRequest has no human field: the caller's socket decides that.
type DecideRequest struct {
	Originator string `json:"originator,omitempty"`
	Option     string `json:"option,omitempty"`
	Escalate   bool   `json:"escalate,omitempty"`
	Reason     string `json:"reason"`
	// DeviceID is set only in process by the owner web listener, never from a
	// request.
	DeviceID string `json:"-"`
}

// ErrInput is an answer's input that is not one position with one entry.
var ErrInput = acp.ErrInput

// AnswerRequest answers a question: Content (one value per form field),
// Decline, or Escalate. A URL question's accept has none of them.
type AnswerRequest struct {
	Originator string          `json:"originator,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
	// Inputs are an answer by the positions of the question's Controls, in
	// the place of Content; an empty list is an answer too.
	Inputs   []acp.Input `json:"inputs,omitzero"`
	Decline  bool        `json:"decline,omitempty"`
	Escalate bool        `json:"escalate,omitempty"`
	Reason   string      `json:"reason"`
	// DeviceID is set only in process by the owner web listener, never from a
	// request.
	DeviceID string `json:"-"`
}

type AdjustRequest struct {
	Originator string `json:"originator,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Speed      string `json:"speed,omitempty"`
}

type SettingsPatch struct {
	PriceRefresh     *bool           `json:"priceRefresh,omitempty"`
	Revision         *int64          `json:"revision"`
	Profiles         map[string]bool `json:"profiles,omitempty"`
	Originators      map[string]bool `json:"originators,omitempty"`
	NestedDelegation *bool           `json:"nestedDelegation,omitempty"`
	// KeepExecutorSessions keeps executors' harness sessions when their
	// contexts close.
	KeepExecutorSessions *bool `json:"keepExecutorSessions,omitempty"`
	// ExecutorSleepAfter sets the minutes an idle executor with nothing owed
	// keeps its adapter running, 0 (off) to 10080.
	ExecutorSleepAfter *int `json:"executorSleepAfter,omitempty"`
	// ActivityRetentionDays sets the days a closed context keeps its
	// activity, 0 (forever) to 3650.
	ActivityRetentionDays *int `json:"activityRetentionDays,omitempty"`
	// KeepAwake sets whether the daemon keeps the Mac awake on power:
	// "onPower" or "off".
	KeepAwake *string `json:"keepAwake,omitempty"`
	// Orbit turns the menu bar's orbit on or off.
	Orbit *bool `json:"orbit,omitempty"`
	// MenuBarMotion sets the menu bar icon motion: "island", "strip" or
	// "off".
	MenuBarMotion *string `json:"menuBarMotion,omitempty"`
	// DefaultModes sets a provider's default mode; "" returns it to the
	// Cuejack default.
	DefaultModes map[string]string `json:"defaultModes,omitempty"`
	// HostedLeaveOut replaces a provider's leave-out list; an empty list
	// removes it. A change applies at each session's next adapter start.
	HostedLeaveOut map[string]harness.LeaveOut `json:"hostedLeaveOut,omitempty"`
	// RemoteMCPPort sets the remote MCP endpoint's loopback port, 1024 to
	// 65535, or 0 for off; the daemon reads it when it starts.
	RemoteMCPPort *int `json:"remoteMCPPort,omitempty"`
	// OwnerWebPort sets the owner web listener's loopback port (rc.md),
	// 1024 to 65535, or 0 for off; OwnerWebHosts replaces the Host names
	// it accepts. The daemon reads both when it starts.
	OwnerWebPort  *int      `json:"ownerWebPort,omitempty"`
	OwnerWebHosts *[]string `json:"ownerWebHosts,omitempty"`
	// RelayURL sets the owner's relay ("" restores the default). The rooms
	// move to it at once, the ingress when the daemon starts.
	RelayURL *string `json:"relayURL,omitempty"`
	// CloudIngress turns the Mac's ingress at the relay on or off. The daemon
	// reads it when it starts.
	CloudIngress *bool `json:"cloudIngress,omitempty"`
}

// ReferenceCut is a referenced report that a brief carries only in part:
// its size and the bytes of it that go with the brief.
type ReferenceCut struct {
	TaskID string `json:"taskId"`
	Bytes  int    `json:"bytes"`
	Sent   int    `json:"sent"`
}

// ReferenceLines says a delegate answer's reference cuts, one line each and
// with no end stop, the same in the MCP answer and the CLI: each cut, the
// referenced tasks without a report yet, and on a repeat that it names none.
// nil when there is nothing to say.
func ReferenceLines(t Task) []string {
	var out []string
	for _, c := range t.ReferenceCuts {
		out = append(out, fmt.Sprintf("%s: its report has %d bytes; the brief carries the first %d", c.TaskID, c.Bytes, c.Sent))
	}
	if len(t.ReferencesWaiting) > 0 {
		out = append(out, "No report yet from "+strings.Join(t.ReferencesWaiting, ", ")+
			": its cut is not known, and the shares named here can get smaller when it comes")
	}
	if t.ReferenceCutsNotRepeated {
		out = append(out, "A repeat does not name the cut references; the first answer did")
	}
	return out
}

// NewerTask is an open task in a workspace that is newer than every task
// a delegation references: the work its references may predate.
type NewerTask struct {
	TaskID string `json:"taskId"`
	State  string `json:"state"`
}

// newerTask is the one check whether a task that starts once its
// workspace is idle references only tasks older than one still open there.
// The delegation's transaction read the facts (task.NewerOpen).
func newerTask(n *task.NewerOpen) *NewerTask {
	if n == nil || n.Sequence <= n.NewestReference {
		return nil
	}
	return &NewerTask{TaskID: n.TaskID, State: n.State}
}

// NewerTaskLine says a delegate answer's NewerTask, with no end stop, the
// same in the MCP answer and the CLI but for how each names a reference
// (ref, a format of the task id); "" when there is none.
func NewerTaskLine(t Task, ref string) string {
	if t.NewerTask == nil {
		return ""
	}
	id := t.NewerTask.TaskID
	return "To review " + id + " (" + t.NewerTask.State + " in this workspace, newer than every task you reference), cancel " +
		t.ID + " and delegate again " + fmt.Sprintf(ref, id)
}

// Task is a task's A2A-shaped status plus Cuejack's extensions (generation,
// attempt, report, acceptance).
type Task struct {
	LatestPlan *planview.Snapshot `json:"latestPlan,omitempty"`
	ID         string             `json:"taskId"`
	ContextID  string             `json:"contextId"`
	// Originator appears only on the owner socket: agent views are scoped to
	// the caller and never carry another session's binding.
	Originator string `json:"originator,omitempty"`
	Key        string `json:"key"`
	Profile    string `json:"profile"`
	// Provider runs the task's session (also under a profile); Options are
	// requested and effective settings (nil for a task from before them).
	Provider string       `json:"provider,omitempty"`
	Options  *TaskOptions `json:"options,omitempty"`
	// HighPermission: the task's session runs in a mode that skips the
	// owner's approvals (Options.HighPermission).
	HighPermission   bool     `json:"highPermission,omitempty"`
	Cwd              string   `json:"cwd"`
	Brief            string   `json:"brief"`
	Title            string   `json:"title,omitempty"`
	ReferenceTaskIDs []string `json:"referenceTaskIds"`
	State            string   `json:"state"`
	Reason           string   `json:"reason,omitempty"`
	// Start is workspaceIdle for a task that starts once no turn runs in
	// its workspace; Waiting says why a submitted task waits, or what a
	// working one waits for (Background).
	Start   string `json:"start,omitempty"`
	Waiting string `json:"waiting,omitempty"`
	// Background is, on a working task whose turn ended, the executor's
	// own background work it waits for; Waiting says it in one line.
	Background *Background `json:"background,omitempty"`
	// AskedAt is the time of the task's oldest open ask.
	AskedAt string `json:"askedAt,omitempty"`
	// LastActivityAgo, AskedAgo, ApprovalAgo and QuestionAgo are ages ("3m
	// ago") at the read, on the originator's own reads only (withAges): of
	// the newest activity of a working task, of AskedAt, and of the
	// approval and question that wait for it. Facts, never a judgment.
	LastActivityAgo string `json:"lastActivityAgo,omitempty"`
	AskedAgo        string `json:"askedAgo,omitempty"`
	ApprovalAgo     string `json:"approvalAgo,omitempty"`
	QuestionAgo     string `json:"questionAgo,omitempty"`
	// Cursor, on a row of a task list of this machine, is the nextCursor
	// that lists the tasks after it: a client that shows fewer rows than a
	// page continues from the last one it shows.
	Cursor string `json:"cursor,omitempty"`
	// Routine is the task's routine, nil for none.
	Routine *RoutineView `json:"routine,omitempty"`
	// Turn is the read model's task.TurnNote: task.TurnEnding on a task that
	// ended with its report while its turn still runs.
	Turn string `json:"turn,omitempty"`
	// ReasonDetail states, for a no-report wait after an idle turn end,
	// what the host saw then and what a message does (task.IdleText).
	ReasonDetail string `json:"reasonDetail,omitempty"`
	// Refused: in that wait, the provider refused the idle turn (a content
	// filter), not an agent that ended without a report; ReasonDetail has
	// the provider's message when it gave one.
	Refused bool `json:"refused,omitempty"`
	// ActivityAfterIdle is activity that arrived after the idle turn end.
	// The state stays input-required(no-report): it is shown, not judged.
	ActivityAfterIdle *AfterIdle `json:"activityAfterIdle,omitempty"`
	CancelRequested   bool       `json:"cancelRequested,omitempty"`
	Generation        int64      `json:"generation"`
	AttemptID         string     `json:"attemptId,omitempty"`
	Report            *Report    `json:"report,omitempty"`
	Workspace         *Workspace `json:"workspace,omitempty"`
	// Closing is, on a cancel with close, the close of its context.
	Closing *ContextClose `json:"closing,omitempty"`
	// HarnessSession is the context's choice to keep its executor's harness
	// session and what became of it.
	HarnessSession *HarnessSession `json:"harnessSession,omitempty"`
	// HostUnreachable is set while the task is not terminal and its
	// context's executor session has had work waiting for longer than the
	// daemon's bound on a host it cannot reach.
	HostUnreachable *HostCondition `json:"hostUnreachable,omitempty"`
	// Wait is whom a task that waits on an approval, a question or a
	// resolution waits for, on a task list of this machine: owner, caller
	// or unknown (WaitOwner), by the rule that alerts the owner.
	Wait string `json:"wait,omitempty"`
	// Request is, on a task list, the oldest open request that Wait is of;
	// RequestsMore counts the task's other open requests.
	Request      *TaskRequest `json:"request,omitempty"`
	RequestsMore int          `json:"requestsMore,omitempty"`
	// Assignee is a peer task's peer handle; CancelBasis why a canceled one
	// is canceled (confirmed, or closed-without-stop-evidence).
	Assignee    string `json:"assignee,omitempty"`
	CancelBasis string `json:"cancelBasis,omitempty"`
	// Executor is the nickname of the task's executor, "" for a peer task, a
	// task with no executor yet and a task on another machine. Display only:
	// it resolves nothing and never crosses a machine wire.
	Executor string `json:"executor,omitempty"`
	// ApprovalID is set in a task list on a task that waits for an approval:
	// its first permission request that waits for the caller's decision.
	// QuestionID likewise names its first question that waits for an
	// answer; both are set when both wait.
	ApprovalID string `json:"approvalId,omitempty"`
	QuestionID string `json:"questionId,omitempty"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	// Deduplicated marks a delegate without a key answered with an identical
	// earlier task (KeylessWindow) instead of new work.
	Deduplicated bool `json:"deduplicated,omitempty"`
	// Accepted, on a delegate's answer, names the caller's tasks whose
	// reports this delegation accepted: it referenced them or continued their
	// context.
	Accepted []string `json:"accepted,omitempty"`
	// ReferenceCuts, on a delegate's answer, names each referenced report
	// that the brief will not carry whole.
	ReferenceCuts []ReferenceCut `json:"referenceCuts,omitempty"`
	// IdleWorkspaces, on the answer to a delegate that made a workspace,
	// counts the caller's workspaces with an open context and no open task;
	// 0 below idleLeast.
	IdleWorkspaces int `json:"idleWorkspaces,omitempty"`
	// ReferencesWaiting names the referenced tasks without a report at the
	// call that may still report; ReferenceCutsNotRepeated marks a repeat,
	// which names no cuts.
	ReferencesWaiting        []string `json:"referencesWaiting,omitempty"`
	ReferenceCutsNotRepeated bool     `json:"referenceCutsNotRepeated,omitempty"`
	// NewerTask, on the answer of a new task that starts once its workspace
	// is idle, names an open task in that workspace that is newer than every
	// task it references.
	NewerTask *NewerTask `json:"newerTask,omitempty"`
	// Limit, on a delegate's answer, warns that the task's provider, account
	// and model have an active limit.
	Limit string `json:"limit,omitempty"`
	// Machine names the paired machine a remote task runs on. Reachable says
	// whether that machine answered this read; ConfirmedAt is when it last
	// confirmed what is shown. Note names an effect of the request that is
	// not done (yet).
	Machine     string `json:"machine,omitempty"`
	Reachable   *bool  `json:"reachable,omitempty"`
	ConfirmedAt string `json:"confirmedAt,omitempty"`
	Note        string `json:"note,omitempty"`
	// Version is a remote task's version on its machine.
	Version int64 `json:"version,omitempty"`
	// Members is a swarm parent's roster in order (wireMembers).
	Members []SwarmMember `json:"members,omitempty"`
}

// AfterIdle counts the activity lines that arrived after an idle turn end,
// with the latest one's journal time.
type AfterIdle struct {
	Count    int64  `json:"count"`
	LatestAt string `json:"latestAt"`
}

// wireIdle is a no-report task's reason detail, whether the provider
// refused its turn, and its activity after idle.
func wireIdle(v *task.IdleView) (string, bool, *AfterIdle) {
	if v == nil {
		return "", false, nil
	}
	var after *AfterIdle
	if v.AfterIdle > 0 {
		after = &AfterIdle{Count: v.AfterIdle, LatestAt: v.AfterIdleAt}
	}
	return task.IdleText(v.Detail()), v.Refused, after
}

// TaskPage is one page of a task list; NextCursor is set when more follow.
type TaskPage struct {
	// Closable, in the branches view, sums up the entries one accept with
	// close can close; it comes first.
	Closable   *Closable `json:"closable,omitempty"`
	Tasks      []Task    `json:"tasks"`
	NextCursor string    `json:"nextCursor,omitempty"`
	// LocalStart, on a first page with this machine's rows, is the cursor
	// that lists them from the first, without the other machines' lines: a
	// client that shows none of them continues there.
	LocalStart string `json:"localStart,omitempty"`
	// RemoteMore says that more of the other machines' lines exist than the
	// page has.
	RemoteMore bool `json:"remoteMore,omitempty"`
	// Branches is the branches view (TasksQuery.View); Omitted counts the
	// branches left out by its bound, and More says the read stopped
	// before the caller's last task.
	Branches []Branch `json:"branches,omitempty"`
	Omitted  int      `json:"omitted,omitempty"`
	More     bool     `json:"more,omitempty"`
}

// Workspace is the git worktree a context works in, which other contexts
// may share: pending until its first executor session starts, then ready;
// after the last context that uses it closes, cleaning, then removed, or
// kept with the reason in detail. The detail of a removal says whether its
// branch was deleted (the base contains it) or kept, and why. Others lists,
// on a context, the other open contexts that use it.
type Workspace struct {
	ID string `json:"id"`
	// Kind is worktree or directory.
	Kind string `json:"kind"`
	// Name is the slug (directory and, unless one was given, branch); Title
	// the display name in any language, omitted when it has none.
	Name       string `json:"name"`
	Title      string `json:"title,omitempty"`
	Repo       string `json:"repo"`
	Path       string `json:"path"`
	Subdir     string `json:"subdir,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Base       string `json:"base,omitempty"`
	BaseCommit string `json:"baseCommit,omitempty"`
	// BaseSource says where a new worktree's base came from (BaseGiven,
	// BaseRepoDefault, BaseCurrent), only in the result of the call that
	// created it.
	BaseSource string `json:"baseSource,omitempty"`
	// DirectoryWhy says why a new workspace is a directory, not a worktree,
	// when worktree was not given (NotInGit), only in the result of the call
	// that created it.
	DirectoryWhy string `json:"directoryWhy,omitempty"`
	State        string `json:"state"`
	Detail       string `json:"detail,omitempty"`
	// Include is what the worktree's .worktreeinclude copied and skipped when
	// it was created.
	Include string `json:"include,omitempty"`
	// Setup is the outcome of the worktree's setup script when it was
	// created: none, running, ok in 12s, failed: exit 2 after 3s; log <path>,
	// timed out, interrupted.
	Setup string `json:"setup,omitempty"`
	// Head is, on a task read that asks for it (TaskQuery.Head), the branch's
	// commit now, as in the branches view: HeadUnknown is git's error, and
	// HeadFrom says a directory's checkout gave it.
	Head        string   `json:"head,omitempty"`
	HeadUnknown string   `json:"headUnknown,omitempty"`
	HeadFrom    string   `json:"headFrom,omitempty"`
	Others      []string `json:"usedBy,omitempty"`
	// Contexts is how many contexts ever used it, on workspace reads.
	Contexts int `json:"contexts,omitempty"`
	// Force: the owner asked to remove it with the work it keeps.
	Force bool `json:"force,omitempty"`
	// CleanupNow, on cancel and close, says what the cleanup would do now.
	CleanupNow *Cleanup `json:"cleanupNow,omitempty"`
	// CreatedBy is the originator that created it, for the owner only.
	CreatedBy string `json:"createdBy,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// Cleanup is what closing a workspace's last context would do to it now,
// from the cleanup's own checks (worktree.Preview): removed, or kept with
// why. OwnerForce: the cleanup keeps it, and only the owner's forced close
// would remove it, with its work (worktree.Remove).
type Cleanup struct {
	Removed    bool   `json:"removed"`
	Detail     string `json:"detail"`
	OwnerForce bool   `json:"ownerForce,omitempty"`
	// BranchKept is why the branch of a removed worktree stays.
	BranchKept string `json:"branchKept,omitempty"`
	// Kept is why a kept worktree stays, typed.
	Kept *worktree.Kept `json:"kept,omitempty"`
	// Sessions are open in it (worktree.RefusedSession); while one is, no close
	// removes it, the owner's force neither.
	Sessions []worktree.OpenSession `json:"sessions,omitempty"`
}

// WorkspaceCreateRequest creates a workspace before any agent works in it.
// Name is its display name in any language; Branch an explicit git branch
// (default cuejack/<slug>); Base the branch or commit to start from; Cwd the
// repository, or with Worktree false the directory itself.
type WorkspaceCreateRequest struct {
	Originator string `json:"originator,omitempty"`
	Key        string `json:"key,omitempty"`
	Name       string `json:"name"`
	Branch     string `json:"branch,omitempty"`
	Base       string `json:"base,omitempty"`
	Cwd        string `json:"cwd"`
	Worktree   *bool  `json:"worktree,omitempty"`
}

// CreatedWorkspace is a created workspace with the key that identifies
// the request.
type CreatedWorkspace struct {
	Workspace    Workspace `json:"workspace"`
	Key          string    `json:"key"`
	Deduplicated bool      `json:"deduplicated,omitempty"`
}

// WorkspacesQuery lists workspaces; All adds those removed or closed.
type WorkspacesQuery struct {
	Originator string `json:"originator,omitempty"`
	All        bool   `json:"all,omitempty"`
}

type WorkspaceList struct {
	Workspaces []Workspace `json:"workspaces"`
	// Untracked, for the owner only, are the entries under known
	// repositories' worktree directories that no workspace names;
	// UntrackedCut says why entries may be missing.
	Untracked    []Untracked `json:"untracked,omitempty"`
	UntrackedCut string      `json:"untrackedCut,omitempty"`
}

// WorkspaceCloseRequest closes a workspace. Force is the owner's: remove a
// kept worktree with its work.
type WorkspaceCloseRequest struct {
	Originator string `json:"originator,omitempty"`
	Force      bool   `json:"force,omitempty"`
}

// HostCondition says why an executor session's host could not be reached
// (the last error) and since when. It is visibility only: work is never
// re-executed because of it, and it clears once the host answers.
type HostCondition struct {
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

func wireHostCondition(c *task.HostCondition) *HostCondition {
	if c == nil {
		return nil
	}
	return &HostCondition{Reason: c.Reason, Since: c.Since}
}

type Report struct {
	AttemptID string   `json:"attemptId"`
	Source    string   `json:"source"`
	Outcome   string   `json:"outcome"`
	Summary   string   `json:"summary"`
	Branch    string   `json:"branch,omitempty"`
	Commits   []string `json:"commits"`
	Checks    []string `json:"checks"`
	Questions []string `json:"questions"`
	// Typed are the report's typed fields; a field left out is unknown.
	outputs.Typed
	Late       bool   `json:"late,omitempty"`
	CreatedAt  string `json:"createdAt"`
	AcceptedAt string `json:"acceptedAt,omitempty"`
	// Partial marks a report a notice carried from a paired machine with
	// parts left out: task reads it whole from there.
	Partial bool `json:"partial,omitempty"`
	// Files are the report's files.
	Files *FileList `json:"files,omitempty"`
	// attempt is the result's attempt, kept when AttemptID is hidden (a
	// swarm's member): the files are looked up by it.
	attempt string
}

// TaskDetail is one task with its attempts, messages and recent activity, and
// its context's next-turn adjustment once there is one. On the agent socket,
// Approval and Question are the first permission request and question of the
// task that wait for the caller, or the request TaskQuery.ApprovalID names,
// read in full, so the caller can respond without another read;
// Task.ApprovalID is the id of that Approval.
type TaskDetail struct {
	Task
	// BriefFiles are the brief's files.
	BriefFiles *FileList `json:"briefFiles,omitempty"`
	Attempts   []Attempt `json:"attempts"`
	Messages   []Message `json:"messages"`
	// Sends are the newest messages the task's executor sent with the
	// bridge's send tool, and SendCount how many it sent.
	Sends     []Send `json:"sends,omitempty"`
	SendCount int    `json:"sendCount,omitempty"`
	// Activity is the task's newest lines as text. When the retention deleted
	// lines of the task's closed context, its first line is the cut's
	// statement and DeletedActivity is set: the type that this text form
	// cannot carry on the line itself.
	Activity        []string         `json:"activity"`
	DeletedActivity *DeletedActivity `json:"deletedActivity,omitempty"`
	Adjustment      *Adjustment      `json:"adjustment,omitempty"`
	Approval        *Approval        `json:"approval,omitempty"`
	// OtherApprovals are the ids of the task's other requests that wait for
	// the caller, oldest first (at most task.MaxWaiting), and
	// OtherApprovalsOmitted how many more wait.
	OtherApprovals        []string  `json:"otherApprovals,omitempty"`
	OtherApprovalsOmitted int       `json:"otherApprovalsOmitted,omitempty"`
	Question              *Question `json:"question,omitempty"`
	// Cut marks a task read from a paired machine whose message bodies or
	// activity were cut to fit the answer; the whole text stays on that
	// machine.
	Cut bool `json:"cut,omitempty"`
	// Usage is the task's token usage on this machine, in the originator's
	// view of a task it holds; other views have none.
	Usage *UsageAnswer `json:"usage,omitempty"`
	// Page is on the owner's view only.
	Page *PageFacts `json:"page,omitempty"`
}

// Send is a message a task's executor sent with the bridge's send tool,
// listed under the task: when the import bound it, the attempt it bound to,
// its target (`sibling` for a sibling executor, else the originator), its
// text as one line within the timeline's line limit and the delivery state of
// its message now.
type Send struct {
	MessageID string `json:"messageId"`
	AttemptID string `json:"attemptId"`
	To        string `json:"to"`
	Sibling   bool   `json:"sibling,omitempty"`
	Text      string `json:"text"`
	State     string `json:"state"`
	At        string `json:"at"`
}

func wireSends(list []task.Send) []Send {
	if len(list) == 0 {
		return nil
	}
	out := make([]Send, 0, len(list))
	for _, v := range list {
		out = append(out, Send{MessageID: v.MessageID, AttemptID: v.AttemptID, To: v.To, Sibling: v.Sibling,
			Text: host.OneLine(v.Text, host.LineLimit), State: v.State, At: v.At})
	}
	return out
}

type Attempt struct {
	ID         string `json:"attemptId"`
	Generation int64  `json:"generation"`
	MessageID  string `json:"messageId,omitempty"`
	Phase      string `json:"phase"`
	// Note is task.TurnEnding on the task's attempt whose turn still runs
	// after the task ended with its report; Phase stays as it is.
	Note       string `json:"note,omitempty"`
	StopReason string `json:"stopReason,omitempty"`
	Error      string `json:"error,omitempty"`
	Idle       bool   `json:"idle,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	// ResolutionRefused is the host's refusal of the owner's resolution.
	ResolutionRefused string `json:"resolutionRefused,omitempty"`
	// ResolutionBasis is "verified" (the host checked the processes gone) or
	// "owner-asserted" (owner evidence for processes the host could not see).
	ResolutionBasis string `json:"resolutionBasis,omitempty"`
	// Report is this attempt's own structured report when it is not the
	// task's (Task.Report), as when it arrived late for an attempt that no
	// longer governs the task.
	Report *Report `json:"report,omitempty"`
	// Settings are what the session reported in effect when it accepted this
	// turn, with their sources.
	Settings *TurnSettings `json:"settings,omitempty"`
	// Usage is the token usage of each turn end of this attempt, in the
	// owner's view: tokens by model and kind, each kind with its state. A
	// kind without `tokens` was not reported; it is never 0.
	Usage     []task.TurnUsage `json:"usage,omitempty"`
	CreatedAt string           `json:"createdAt"`
	EndedAt   string           `json:"endedAt,omitempty"`
}

type Message struct {
	// Files are the message's files.
	Files     *FileList `json:"files,omitempty"`
	ID        string    `json:"messageId"`
	TaskID    string    `json:"taskId"`
	Key       string    `json:"key,omitempty"`
	Text      string    `json:"text"`
	State     string    `json:"state"`
	AttemptID string    `json:"attemptId,omitempty"`
	// Sender is the sibling executor's handle that sent it; empty for the
	// originator.
	Sender string `json:"sender,omitempty"`
	// FromCuejack marks a message Cuejack itself wrote: a send of this
	// task's executor that was refused, told to it.
	FromCuejack bool `json:"fromCuejack,omitempty"`
	// Thread and Hop are a sibling message's place on its pair's thread.
	Thread    string `json:"thread,omitempty"`
	Hop       int64  `json:"hop,omitempty"`
	CreatedAt string `json:"createdAt"`
	// Delivery is the mode used: steer (into the task's running turn),
	// queue (its next turn) or interrupt. DeliveryNote says why, or what
	// became of a steer. Steer is a steer's state: pending until the
	// executor's host answers, then steered, new_turn, queued or unknown.
	Delivery     string `json:"delivery,omitempty"`
	DeliveryNote string `json:"deliveryNote,omitempty"`
	Steer        string `json:"steer,omitempty"`
	// Deduplicated is as on Task.
	Deduplicated bool `json:"deduplicated,omitempty"`
}

// Notice is one fact for an originator. Its payload is a task (taskId and
// the task's state) or a peer message (message; contextId is its thread).
type Notice struct {
	// Files are the files of the report or the assigned task's text; a
	// message's are its file parts.
	Files      *FileList    `json:"files,omitempty"`
	ID         string       `json:"id"`
	Kind       string       `json:"kind"`
	Payload    string       `json:"payload"`
	TaskID     string       `json:"taskId,omitempty"`
	ContextID  string       `json:"contextId"`
	Message    *PeerMessage `json:"message,omitempty"`
	AttemptID  string       `json:"attemptId,omitempty"`
	ApprovalID string       `json:"approvalId,omitempty"`
	QuestionID string       `json:"questionId,omitempty"`
	State      string       `json:"state,omitempty"`
	Reason     string       `json:"reason,omitempty"`
	Outcome    string       `json:"outcome,omitempty"`
	// MessageEnd says how the message of a dropped or undeliverable notice
	// ended (task.Notice.MessageEnd): not-delivered or not-acknowledged.
	MessageEnd string `json:"messageEnd,omitempty"`
	// CarriesReport says this result or update carries the task's report, the
	// one accept acts on (task.Notice.CarriesReport).
	CarriesReport bool `json:"carriesReport,omitempty"`
	// Verdict and Head are a result's typed verdict and head, when given.
	Verdict string `json:"verdict,omitempty"`
	Head    string `json:"head,omitempty"`
	// HeadUnverified says why the head is not verified.
	HeadUnverified string `json:"headUnverified,omitempty"`
	Summary        string `json:"summary,omitempty"`
	// Findings are a report's findings, one line each, and InTask says what
	// only the task read shows, as a digest says them.
	Findings []string `json:"findings,omitempty"`
	InTask   string   `json:"inTask,omitempty"`
	// Options names an approval's one-time options, and Form a form
	// question's fields, as a digest does, within its bounds.
	Options string `json:"options,omitempty"`
	Form    string `json:"form,omitempty"`
	// Detail says what a sibling or dropped notice reports, why a peer
	// declined, or what a cancelling notice asks.
	Detail string `json:"detail,omitempty"`
	// Machine names the paired machine that runs the task, for a notice
	// imported from it (task reads it), or the other machine of a message
	// across machines.
	Machine string `json:"machine,omitempty"`
	// For a peer task given to the reader (assigned, cancelling): the task's
	// text and the agent that delegated it. In a digest read, Text is also the
	// message of a dropped notice.
	Text     string         `json:"text,omitempty"`
	From     string         `json:"from,omitempty"`
	FromName task.ShownName `json:"fromName,omitempty"`
	// Executor is the nickname of the task's executor and Profile the task's
	// profile, for a notice about a task of this machine with an executor.
	// Display only.
	Executor string `json:"executor,omitempty"`
	Profile  string `json:"profile,omitempty"`
	// ScheduleID and ScheduleName: a schedule notice's schedule; Detail says
	// what happened and what to do.
	ScheduleID   string `json:"scheduleId,omitempty"`
	ScheduleName string `json:"scheduleName,omitempty"`
	// RouteVersion is the task's notice routing version; an ack may carry it.
	RouteVersion int64  `json:"routeVersion"`
	CreatedAt    string `json:"createdAt"`
}

// Notices is one digest of everything pending for an originator.
type Notices struct {
	Notices []Notice `json:"notices"`
	// Tools spells the reader's originator tools, for the next calls a
	// presentation renders. It is not on the wire.
	Tools delivery.Tools `json:"-"`
}

type Approval struct {
	ID         string          `json:"approvalId"`
	TaskID     string          `json:"taskId"`
	AttemptID  string          `json:"attemptId"`
	Originator string          `json:"originator,omitempty"` // owner socket only
	ToolCall   json.RawMessage `json:"toolCall"`
	Options    json.RawMessage `json:"options"`
	// Request is the executor's request verbatim, in a single approval's
	// read; a list carries only its size.
	Request          json.RawMessage `json:"request,omitempty"`
	RequestBytes     int             `json:"requestBytes"`
	State            string          `json:"state"`
	Escalated        bool            `json:"escalated,omitempty"`
	EscalationReason string          `json:"escalationReason,omitempty"`
	Decision         string          `json:"decision,omitempty"`
	DecidedBy        string          `json:"decidedBy,omitempty"`
	DeviceID         string          `json:"deviceId,omitempty"` // owner socket only
	Reason           string          `json:"reason,omitempty"`
	Relayed          bool            `json:"relayed,omitempty"`
	Outcome          string          `json:"outcome,omitempty"`
	OutcomeBy        string          `json:"outcomeBy,omitempty"`
	CreatedAt        string          `json:"createdAt"`
}

// Question is an executor's question. A single read carries its form
// field by field (Fields) and the request verbatim; a list carries
// neither. Content is the answer with secret values as redact.Mark.
type Question struct {
	ID         string          `json:"questionId"`
	TaskID     string          `json:"taskId"`
	AttemptID  string          `json:"attemptId"`
	Originator string          `json:"originator,omitempty"` // owner socket only
	Mode       string          `json:"mode"`
	Message    string          `json:"message"`
	URL        string          `json:"url,omitempty"`
	Scope      string          `json:"scope,omitempty"` // the executor's sessionId or requestId, in a single read
	Fields     []QuestionField `json:"fields,omitempty"`
	// Controls are the form as a surface shows it, by position, in the
	// owner's single read; null for a form that controls cannot show, which
	// is answered with content by field names.
	Controls []acp.Control `json:"controls,omitzero"`
	// Answered is the recorded Content as words, in the owner's single read
	// and the reply to an answer.
	Answered         []acp.Answered  `json:"answered,omitempty"`
	Request          json.RawMessage `json:"request,omitempty"`
	RequestBytes     int             `json:"requestBytes"`
	State            string          `json:"state"`
	Refusal          string          `json:"refusal,omitempty"`
	OutsideTurn      bool            `json:"outsideTurn,omitempty"`
	Escalated        bool            `json:"escalated,omitempty"`
	EscalationReason string          `json:"escalationReason,omitempty"`
	Action           string          `json:"action,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	AnsweredBy       string          `json:"answeredBy,omitempty"`
	DeviceID         string          `json:"deviceId,omitempty"` // owner socket only
	Reason           string          `json:"reason,omitempty"`
	Relayed          bool            `json:"relayed,omitempty"`
	Outcome          string          `json:"outcome,omitempty"`
	OutcomeBy        string          `json:"outcomeBy,omitempty"`
	WaitedMillis     int64           `json:"waitedMillis,omitempty"`
	CreatedAt        string          `json:"createdAt"`
}

// QuestionField is one form field: Hint says what it accepts.
type QuestionField struct {
	Name        string       `json:"name"`
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Type        string       `json:"type"`
	Hint        string       `json:"hint"`
	Required    bool         `json:"required,omitempty"`
	Secret      bool         `json:"secret,omitempty"`
	Choices     []acp.Choice `json:"choices,omitempty"`
}

// QuestionPage is one page of a question list.
type QuestionPage struct {
	Questions  []Question `json:"questions"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

// ApprovalPage is one page of an approval list.
type ApprovalPage struct {
	Approvals  []Approval `json:"approvals"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

type Context struct {
	ID       string       `json:"contextId"`
	Profile  string       `json:"profile"`
	Provider string       `json:"provider,omitempty"`
	Options  *TaskOptions `json:"options,omitempty"`
	Cwd      string       `json:"cwd"`
	// Adjust is the standing next-turn override; Adjustment says whether the
	// executor session has applied it. AdjustStatus, on an adjust reply, says
	// what happens next (AdjustPending).
	Adjust          task.Adjustment `json:"adjust"`
	AdjustStatus    string          `json:"adjustStatus,omitempty"`
	Adjustment      Adjustment      `json:"adjustment"`
	Closed          bool            `json:"closed"`
	SessionID       string          `json:"sessionId"`
	Workspace       *Workspace      `json:"workspace,omitempty"`
	HostUnreachable *HostCondition  `json:"hostUnreachable,omitempty"`
	HarnessSession  *HarnessSession `json:"harnessSession,omitempty"`
}

// Adjustment is the state of a context's next-turn override. Applied (the
// last revision applied successfully) below Revision means the next turn
// applies it first. Answered is the last revision the session answered;
// Error is why it could not be applied, which failed the turn it was meant
// for, and Blocking says new turns wait until a new adjust replaces it.
// Effective holds the settings the session last reported in effect (mode,
// model, effort), and Unverified those its adapter applied without being
// able to confirm them.
type Adjustment struct {
	Revision   int64             `json:"revision"`
	Answered   int64             `json:"answered"`
	Applied    int64             `json:"applied"`
	Blocking   bool              `json:"blocking,omitempty"`
	Effective  map[string]string `json:"effective"`
	Unverified []string          `json:"unverified,omitempty"`
	// SideEffects names each setting in effect that the last applied
	// adjustment changed without requesting it, such as
	// "effort: xhigh (changed by model switch)".
	SideEffects []string `json:"sideEffects,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// Profile is a named bundle that pre-fills a delegation: its provider and
// options (Prefill: model, effort, mode), which the call's own fields
// override. ResolvedMode is the mode a delegation with the profile and no
// mode of its own runs in. Permissions is relay (the executor's permission
// requests reach the originator as approvals) or reject (refused at once),
// for the requests the profile's AutoAllow did not answer.
type Profile struct {
	Name        string            `json:"name"`
	Purpose     string            `json:"purpose"`
	Provider    string            `json:"provider,omitempty"`
	Prefill     map[string]string `json:"prefill"`
	Permissions string            `json:"permissions"`
	Enabled     bool              `json:"enabled"`
	Available   bool              `json:"available"`
	Unavailable string            `json:"unavailable,omitempty"`
	// Without names the harness capabilities the profile turns off on
	// purpose, such as "advisor".
	Without      []string        `json:"without,omitempty"`
	Capabilities json.RawMessage `json:"capabilities,omitempty"`
	// Steer is supported, unsupported or unknown: whether the adapter of
	// the profile's last session advertised steering (unknown before any).
	Steer        string    `json:"steer"`
	ResolvedMode *ModeView `json:"resolvedMode,omitempty"`
	// Speed is set only for a generic profile, which has no speed setting;
	// a provider's profile has its provider's.
	Speed *SpeedView `json:"speed,omitempty"`
	// KeepSession is the profile's choice for its contexts' harness
	// sessions at close; nil leaves it to the call or the owner's setting.
	KeepSession *bool `json:"keepSession,omitempty"`
	// AutoAllow are the tool names whose permission requests the profile's
	// sessions answer allow_once without asking.
	AutoAllow []string `json:"autoAllow,omitempty"`
	// Adapter is how a delegation with the profile and no options starts its
	// adapter: the command and the names of the env variables the profile
	// sets, never their values.
	Adapter *AdapterView `json:"adapter,omitempty"`
	// Catalog, on a generic profile only, is what the adapter offered the
	// profile's last session (source session, probedAt the time it was
	// recorded); absent before any session.
	Catalog *AdapterCatalog `json:"catalog,omitempty"`
}

// AdapterView is a profile's adapter start: its command and the names of its
// env variables.
type AdapterView struct {
	Command []string `json:"command"`
	Env     []string `json:"env,omitempty"`
}

// ProviderList is what a delegation can name: providers, then profiles.
type ProviderList struct {
	Providers []ProviderView `json:"providers"`
	Profiles  []Profile      `json:"profiles"`
	// Machines are the paired machines, with whether each answered now;
	// Machine and Projects, on another machine's list, name it and the
	// directories it granted.
	Machines []MachineReach `json:"machines,omitempty"`
	Machine  string         `json:"machine,omitempty"`
	Projects []string       `json:"projects,omitempty"`
	// ProfilesError says why the profiles file as it is now does not load;
	// the daemon runs with the profiles it loaded last.
	ProfilesError string `json:"profilesError,omitempty"`
}

// Sources of listed values.
const (
	SourceOwner   = "owner"   // the owner's profiles.json
	SourceAdapter = "adapter" // the provider's adapter, read by discovery at probedAt
	SourceSeed    = "seed"    // the provider plugin's own catalog, until discovery reads the adapter
	SourceUnknown = "unknown" // never read, and no seed
	SourceSession = "session" // a generic profile's last session, recorded at probedAt
)

// ProviderView is one provider. Configured: it has a launch configuration,
// from a providers entry or Derived from its profiles (then without defaults
// or limits). Owner holds the owner's optional defaults and limits; Adapter
// the catalog: what discovery read from the adapter, else the plugin's
// seed. A listed value can still fail when the session starts (stage 2).
type ProviderView struct {
	Name        string         `json:"name"`
	Configured  bool           `json:"configured,omitempty"`
	Derived     bool           `json:"derived,omitempty"`
	Available   bool           `json:"available"`
	Unavailable string         `json:"unavailable,omitempty"`
	Owner       OwnerLimits    `json:"owner"`
	DefaultMode *ModeView      `json:"defaultMode,omitempty"`
	Adapter     AdapterCatalog `json:"adapter"`
	// Steer is supported, unsupported or unknown: whether the adapter of
	// the provider's last session advertised steering (unknown before any).
	Steer string `json:"steer"`
	// Limits are the usage, rate and capacity limits its harness reported
	// that no model response has cleared. They do not make the provider
	// unavailable.
	Limits []LimitView `json:"limits,omitempty"`
	// Usage is its fullest usage window as last read, beside its limits; a
	// reading never clears a limit.
	Usage *ProviderUsage `json:"usage,omitempty"`
	Speed SpeedView      `json:"speed"`
}

// SpeedView is a provider's speed setting: the tiers a call may name, the
// default a session gets when nothing names one, or why it has none. Each
// catalog model lists the tiers it offers (speeds) once discovery read them.
type SpeedView struct {
	Tiers       []string `json:"tiers,omitempty"`
	Default     string   `json:"default,omitempty"`
	Source      string   `json:"source,omitempty"`
	Unsupported string   `json:"unsupported,omitempty"`
}

// OwnerLimits are the owner's optional defaults and allowed values. An
// empty list does not restrict a call.
type OwnerLimits struct {
	Source   string            `json:"source"`
	Defaults map[string]string `json:"defaults,omitempty"`
	Models   []string          `json:"models,omitempty"`
	Efforts  []string          `json:"efforts,omitempty"`
	Modes    []string          `json:"modes,omitempty"`
}

// AdapterCatalog is the provider's catalog: its default model and models
// with their descriptions and efforts, and its modes, with highPermission on
// a mode that skips the owner's approvals. Source adapter: as discovery last
// read it; seed: the provider plugin's own catalog, before any good read.
// Stale: older than a day, or from another adapter or binary than installed
// now; Refreshing: a new read runs now; Error: the last read failed (the
// data shown is the last good read, else the seed). Note, with any of them,
// says what that means for the caller (CatalogNote).
type AdapterCatalog struct {
	Source         string `json:"source"`
	ProbedAt       string `json:"probedAt,omitempty"`
	Stale          bool   `json:"stale,omitempty"`
	Refreshing     bool   `json:"refreshing,omitempty"`
	Error          string `json:"error,omitempty"`
	Note           string `json:"note,omitempty"`
	AdapterVersion string `json:"adapterVersion,omitempty"`
	HarnessVersion string `json:"harnessVersion,omitempty"`
	DefaultModel   string `json:"defaultModel,omitempty"`
	// DefaultMode is the mode in effect at a generic profile's last
	// session (source session only).
	DefaultMode string           `json:"defaultMode,omitempty"`
	Models      []ModelView      `json:"models,omitempty"`
	Modes       []harness.Choice `json:"modes,omitempty"`
	// SessionModelsLeftOut counts the models the last session offered
	// beyond MaxSessionModels, which the listing leaves out.
	SessionModelsLeftOut int `json:"sessionModelsLeftOut,omitempty"`
	// catalogNote is Note without SessionModelsNote: what an answer that
	// keeps none of the added models says.
	catalogNote string
}

// ModelView is one listed model. Source and OfferedAt are set only on a
// model that the provider's last session offered and its catalog lacks:
// source session, at that session's time.
type ModelView struct {
	harness.CatalogModel
	Source    string `json:"source,omitempty"`
	OfferedAt string `json:"offeredAt,omitempty"`
}

// ModeView is the mode a delegation runs in when the call names none, and
// who chose it: for a provider, the owner's setting, else the Cuejack
// default; for a profile, also the profile itself. Cuejack sets it
// explicitly; the harness's own default never applies. Error, on a profile
// only, says why a call that names no mode is refused.
type ModeView struct {
	Mode           string `json:"mode,omitempty"`
	Source         string `json:"source,omitempty"` // "profile", "owner setting" or "Cuejack default"
	HighPermission bool   `json:"highPermission,omitempty"`
	Error          string `json:"error,omitempty"`
}

// TaskOptions is a task's options: what its own call requested, which never
// changes; the settings its latest accepted turn ran with (Ran; each attempt
// has its own); and its context's settings now (Context), which later turns
// of the context run with unless they name others. Keys are model, effort and
// mode.
type TaskOptions struct {
	// Requested is the task's call (a context's: its first call).
	Requested map[string]string `json:"requested"`
	Ran       *TurnSettings     `json:"ran,omitempty"`
	// RanUnreadable: the latest accepted turn's recorded settings could not
	// be decoded, so Ran is unknown, not absent.
	RanUnreadable bool            `json:"ranUnreadable,omitempty"`
	Context       *ContextOptions `json:"context,omitempty"`
	// HighPermission: the session's mode now skips the owner's approvals
	// (the provider plugin marks such modes): the mode in effect once the
	// session reported it, else the resolved one. It governs the task's
	// turns that have not ended.
	HighPermission bool `json:"highPermission,omitempty"`
}

// TurnSettings are the settings a session reported in effect when it
// accepted a turn, those it could not confirm, and who chose each.
// ModelName is the display name the session gave its model then ("Opus
// 5.5" for "opus"), so an alias that later means another model does not
// rename the turn; absent for a turn from before it was kept.
type TurnSettings struct {
	Effective  map[string]string `json:"effective"`
	Unverified []string          `json:"unverified,omitempty"`
	Sources    map[string]string `json:"sources,omitempty"`
	ModelName  string            `json:"modelName,omitempty"`
}

// ContextOptions are a context's settings now: the targets of its
// configuration (provider defaults < profile < the context's call, then
// its adjustments) and, once the session applied them before its first
// turn, the settings it reported in effect with its latest accepted turn
// and those it could not confirm, from the same report. A failed
// application says which targets are unmet (and which are unknown); its
// task failed before any work. Sources says who chose each.
type ContextOptions struct {
	Resolved    map[string]string `json:"resolved,omitempty"`
	Sources     map[string]string `json:"sources,omitempty"`
	Status      string            `json:"status"`
	Effective   map[string]string `json:"effective,omitempty"`
	Unverified  []string          `json:"unverified,omitempty"`
	Unmet       []string          `json:"unmet,omitempty"`
	SideEffects []string          `json:"sideEffects,omitempty"`
	Error       string            `json:"error,omitempty"`
	// LeftOut is what the session's last adapter start did with the owner's
	// leave-out list: the plugins and MCP servers it does not load (applied),
	// and each listed entry it could not leave out, with the reason
	// (notApplied). A change of the owner's list applies at the next adapter
	// start only.
	LeftOut *harness.LeftOut `json:"leftOut,omitempty"`
}

// Option sources (TurnSettings.Sources, ContextOptions.Sources) besides a snapshot's mode sources
// (host.ModeFromProfile, ModeFromOwner, ModeFromCuejack).
const (
	// SourceCall: the task's own delegate named it.
	SourceCall = "call"
	// SourceAdjust: adjust, or a later delegate in the context, named it.
	SourceAdjust = "adjust"
	// SourceContext: the delegate that started the context named it.
	SourceContext = "context"
	// SourceHarness: nothing named it; the session reported it in effect.
	SourceHarness = "harness default"
	// SourceNotRecorded: no record says which request set it: a turn or a
	// target from before origins were kept, or a turn that applied an
	// adjustment whose values the ledger does not have.
	SourceNotRecorded = "unknown"
	// SourceSpeedCleared: the session cleared the speed to the normal tier
	// because the model does not offer the speed chosen before.
	SourceSpeedCleared = "model change: the model does not offer that speed"
	// SourceChangedByHarness: the adapter changed the setting by itself after
	// Cuejack applied it; unverified until applied again.
	SourceChangedByHarness = "changed by the harness"
)

// Options statuses.
const (
	OptionsPending = "pending: the session applies and checks them before the first turn"
	OptionsApplied = "applied"
	OptionsFailed  = "failed: the session could not apply them. No work started"
)

type Settings struct {
	// PriceRefresh controls daily public reference-price checks. Nil is true. Read at start.
	PriceRefresh *bool           `json:"priceRefresh,omitempty"`
	Revision     int64           `json:"revision"`
	Profiles     map[string]bool `json:"profiles"`
	Originators  map[string]bool `json:"originators"`
	// NestedDelegation lets executor sessions use the originator tools.
	NestedDelegation bool `json:"nestedDelegation"`
	// KeepExecutorSessions keeps executors' harness sessions when their
	// contexts close; off deletes them.
	KeepExecutorSessions bool `json:"keepExecutorSessions,omitempty"`
	// ExecutorSleepAfter is the minutes an idle executor with nothing owed
	// keeps its adapter running; absent is 30, 0 is off.
	ExecutorSleepAfter *int `json:"executorSleepAfter,omitempty"`
	// ActivityRetentionDays is the days a closed context keeps its activity;
	// absent is 30, 0 is forever.
	ActivityRetentionDays *int `json:"activityRetentionDays,omitempty"`
	// KeepAwake is "onPower" (also when absent) or "off"; only the owner
	// reads it.
	KeepAwake string `json:"keepAwake,omitempty"`
	// Orbit is whether this Mac's menu bar draws the orbit; absent is
	// true. Only the owner reads it.
	Orbit *bool `json:"orbit,omitempty"`
	// MenuBarMotion is this Mac's menu bar icon motion: "island" (also
	// when absent or the removed "panel"), "strip" or "off". Only the
	// owner reads it.
	MenuBarMotion string `json:"menuBarMotion,omitempty"`
	// DefaultModes is the owner's default mode per provider.
	DefaultModes map[string]string `json:"defaultModes"`
	// HostedLeaveOut is the owner's leave-out list per provider, each a
	// harness.LeaveOut as stored; the owner's read only.
	HostedLeaveOut map[string]json.RawMessage `json:"hostedLeaveOut,omitempty"`
	// LeaveOutNotApplied is, per provider, each entry of the list that the
	// last adapter start of an open session on this Mac did not apply, with
	// its reason; the owner's read only.
	LeaveOutNotApplied map[string][]harness.NotApplied `json:"leaveOutNotApplied,omitempty"`
	// RemoteMCPPort is the remote MCP endpoint's loopback port; 0 is off.
	RemoteMCPPort int `json:"remoteMCPPort,omitempty"`
	// OwnerWebPort is the owner web listener's loopback port; 0 is off.
	// OwnerWebHosts are the Host names it accepts besides loopback.
	OwnerWebPort  int      `json:"ownerWebPort,omitempty"`
	OwnerWebHosts []string `json:"ownerWebHosts,omitempty"`
	// RelayURL is the owner's relay, "" the default.
	RelayURL string `json:"relayURL,omitempty"`
	// DefaultRelay is the daemon's default for RelayURL; Relay of
	// task.Settings reads it.
	DefaultRelay string `json:"defaultRelay,omitempty"`
	// CloudIngress turns on the Mac's ingress at the relay.
	CloudIngress bool `json:"cloudIngress,omitempty"`
	// MachineNames are the owner's display names by machine id; only the
	// owner reads them.
	MachineNames map[string]string `json:"machineNames,omitempty"`
}

type Claimed struct {
	TaskID       string `json:"taskId"`
	RouteVersion int64  `json:"routeVersion"`
	// Moved counts pending notices that now come to the caller.
	Moved int `json:"moved"`
}

type Claims struct {
	Claimed []Claimed `json:"claimed"`
}

// Poll is one read by a pull waiter: the pending notices as one digest, with
// its deterministic id (the notices at their routing versions) and the text
// to show the session, or why delivery is held.
type Poll struct {
	Notices []Notice `json:"notices"`
	// Control is set when the poll hands over one steer or interrupt
	// message (Notices holds just it): what to do with it, bound to TurnID.
	Control *PollControl `json:"control,omitempty"`
	Digest  string       `json:"digest,omitempty"`
	Text    string       `json:"text,omitempty"`
	Held    string       `json:"held,omitempty"`
	// Waiting counts the notices that wait, on a poll that said Refused.
	Waiting int `json:"waiting,omitempty"`
	// Report asks the session to report its activity now (an agent read it);
	// the poll returns at once when one is asked.
	Report bool `json:"report,omitempty"`
	// Input is the oldest owner input the session has not been given, for
	// a driver that takes them (WaiterRequest.Inputs); the poll returns at
	// once when there is one. It goes before any notice.
	Input *PollInput `json:"input,omitempty"`
	// Stop is the oldest owner stop of the session not acted on yet, for a
	// driver that takes them (WaiterRequest.Stops); the poll returns at
	// once when there is one.
	Stop *PollStop `json:"stop,omitempty"`
}

// PollControl is a steer or interrupt message for the session's driver.
// Mode steer: put the text into turn TurnID if it runs, else report stale.
// Mode interrupt, State pending or sending: end turn TurnID if it runs
// (report sending first, then ended), else report stale. State ended: the
// turn ended; show the text alone when the session is idle.
type PollControl struct {
	MessageID string `json:"messageId"`
	Mode      string `json:"mode"`
	TurnID    string `json:"turnId"`
	State     string `json:"state,omitempty"`
}

// DeliveryReportRequest is a pull driver's report on a PollControl.
type DeliveryReportRequest struct {
	Originator string `json:"originator"`
	Waiter     string `json:"waiter"`
	MessageID  string `json:"messageId"`
	Outcome    string `json:"outcome"`
}

// Liveness says whether an originator's session has a live pull waiter, and
// why not.
type Liveness struct {
	Live   bool   `json:"live"`
	Reason string `json:"reason,omitempty"`
	// Registered: a waiter registered for the session, so a Mod ran in it;
	// not live, it is late or was released.
	Registered bool `json:"registered,omitempty"`
	// Originator is the role the session serves: the originator its calls and
	// its waiter's later requests give.
	Originator string `json:"originator,omitempty"`
}

// Offer is a task a forked session may claim: it is still running or has
// unacknowledged notices, and its session has no live waiter.
type Offer struct {
	TaskID string `json:"taskId"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type Offers struct {
	Tasks []Offer `json:"tasks"`
}

// Registration is an originator's delivery record; Digest a push delivery
// whose receipt is not yet confirmed. The harness package defines them, so an
// integration plugin reads them without the service.
type (
	Registration = harness.Registration
	Digest       = harness.Digest
)

// ReleasedDigest is a digest the owner released: its pending notices go into
// the next digest.
type ReleasedDigest struct {
	ID         string `json:"id"`
	Originator string `json:"originator"`
	Notices    int    `json:"notices"`
}

type RegistrationPage struct {
	Originators []Registration `json:"originators"`
	NextCursor  string         `json:"nextCursor,omitempty"`
}

type Event struct {
	Sequence   int64  `json:"sequence"`
	TaskID     string `json:"taskId"`
	AttemptID  string `json:"attemptId,omitempty"`
	Generation int64  `json:"generation"`
	Kind       string `json:"kind"`
	Detail     string `json:"detail,omitempty"`
	// DeviceID names the owner web listener's device behind it.
	DeviceID  string `json:"deviceId,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// wireTask converts a ledger task for a caller of role. Agent views omit the
// originator binding; the owner socket keeps full detail.
func wireTask(t task.Task, role Role) Task {
	out := Task{LatestPlan: t.LatestPlan, ID: t.ID, ContextID: t.ContextID, Originator: ownerOnly(role, t.Originator), Key: t.Key, Profile: t.Profile, Cwd: t.Cwd,
		Brief: t.Brief, Title: t.Title, ReferenceTaskIDs: t.ReferenceTaskIDs, State: t.State, Reason: t.Reason, CancelRequested: t.CancelRequested,
		Generation: t.Generation, AttemptID: t.AttemptID, Waiting: t.Waiting, AskedAt: t.AskedAt, Workspace: wireWorkspace(t.Workspace, role), HostUnreachable: wireHostCondition(t.HostUnreachable),
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Provider: t.Provider, Options: wireOptions(t.OptionFacts),
		Assignee: t.Assignee, CancelBasis: t.CancelBasis, HarnessSession: wireHarnessSession(t.HarnessSession)}
	if t.Start == task.StartWorkspaceIdle {
		out.Start = t.Start
	}
	if t.Executor != "" {
		out.Executor = task.Nickname(t.Executor)
	}
	out.ReasonDetail, out.Refused, out.ActivityAfterIdle = wireIdle(t.Idle)
	out.Background = wireBackground(t.Background)
	out.Routine = wireRoutine(t.Routine)
	out.Turn = t.Turn
	out.Accepted = t.Accepted
	out.NewerTask = newerTask(t.NewerOpen)
	if out.ReferenceTaskIDs == nil {
		out.ReferenceTaskIDs = []string{}
	}
	out.HighPermission = out.Options != nil && out.Options.HighPermission
	if r := t.Result; r != nil {
		out.Report = wireReport(*r)
		if t.Swarm != nil && role != Owner {
			out.Report.AttemptID = "" // a member's attempt stays inside
		}
	}
	out.Members = wireMembers(t.Swarm, role)
	return out
}

// wireOptions is a task's options view: requested by its own call; the
// settings its latest accepted turn ran with; and its context's settings now:
// resolved from the snapshot with the adjustment on top, effective and
// unverified only from the session's own reports (its latest accepted turn,
// else its launch), each with its source; and whether the session's mode is
// high-permission.
func wireOptions(f task.OptionFacts) *TaskOptions {
	if f.Config == nil && f.Launch == nil && f.Options == (task.Options{}) && f.Call == (task.Options{}) {
		return nil
	}
	var p host.Profile
	if f.Config != nil {
		_ = json.Unmarshal(f.Config, &p)
	}
	out := &TaskOptions{Requested: optionNames(host.Options(f.Call).Values())}
	if f.Ran != nil {
		out.Ran = wireTurn(f, p, *f.Ran)
	}
	out.RanUnreadable = f.RanErr != nil
	c := &ContextOptions{Status: OptionsPending, LeftOut: leftOut(f.LeftOut)}
	out.Context = c
	if f.Config != nil {
		c.Resolved = optionNames(snapshotOptions(f, p).Values())
	}
	if adjusted := optionNames(f.Adjust.Settings()); len(adjusted) > 0 {
		if c.Resolved == nil {
			c.Resolved = map[string]string{}
		}
		maps.Copy(c.Resolved, adjusted)
	}
	mode := p.Mode
	defer func() {
		out.HighPermission = p.HighPermission(mode)
		c.Sources = optionSources(f, p, f.Adjust, c.Resolved, c.Effective)
	}()
	if f.Launch == nil {
		return out
	}
	c.Status, c.Effective, c.Unverified, c.Unmet = OptionsApplied, optionNames(f.Launch.Effective), names(f.Launch.Unverified), names(f.Launch.Unmet)
	c.SideEffects = describeSideEffects(f.Launch.SideEffects, f.Launch.Effective)
	if f.Launch.Error != "" {
		c.Status, c.Error = OptionsFailed, f.Launch.Error
		return out
	}
	// A later turn's report replaces the launch's, effective and unverified
	// together. The launch's side effects stand while nothing changed since
	// (the context's adjustment carries its own).
	if len(f.InEffect) > 0 {
		if !maps.Equal(f.InEffect, f.Launch.Effective) {
			c.SideEffects = nil
		}
		c.Effective, c.Unverified = optionNames(f.InEffect), names(f.Unverified)
	}
	if m := c.Effective["mode"]; m != "" {
		mode = m
	}
	return out
}

// attemptSettings is an attempt's recorded settings for its view; nil for
// none.
func attemptSettings(f task.OptionFacts, t *task.TurnSettings) *TurnSettings {
	if t == nil {
		return nil
	}
	var p host.Profile
	if f.Config != nil {
		_ = json.Unmarshal(f.Config, &p)
	}
	return wireTurn(f, p, *t)
}

// wireTurn is the settings a turn ran with, with the source of each: the
// request that set its target (turnSource).
func wireTurn(f task.OptionFacts, p host.Profile, t task.TurnSettings) *TurnSettings {
	out := &TurnSettings{Effective: optionNames(t.Effective), Unverified: names(t.Unverified), ModelName: t.ModelName}
	for k := range t.Effective {
		if out.Sources == nil {
			out.Sources = map[string]string{}
		}
		out.Sources[optionName(k)] = turnSource(f, p, t, k)
	}
	if t.AdjustUnknown {
		for k := range out.Sources {
			out.Sources[k] = SourceNotRecorded
		}
	}
	for _, c := range names(t.ByHarness) {
		if _, ok := out.Sources[c]; ok {
			out.Sources[c] = SourceChangedByHarness
		}
	}
	return out
}

// turnSource is the source of category k on turn t: the request that set its
// target, read from that request's own record, never from the value that ran
// (the adapter may run a listed value for the one asked). A setting with no
// origin was not targeted or not at its target: the harness's. A turn from
// before origins, or a target whose request no record names, is unknown.
func turnSource(f task.OptionFacts, p host.Profile, t task.TurnSettings, k string) string {
	if t.Origins == nil {
		return SourceNotRecorded
	}
	o, ok := t.Origins[k]
	switch {
	case !ok || o.Request == task.OriginAdapter:
		return SourceHarness
	case o.Cleared:
		return SourceSpeedCleared
	case o.Request == task.OriginRevision:
		switch by := t.Adjust.By.Of(k); by {
		case "":
			return SourceNotRecorded
		case f.TaskID:
			return SourceCall
		default:
			return SourceAdjust
		}
	case o.Request == task.OriginLaunch:
		return launchSource(f, p, k)
	}
	return SourceNotRecorded
}

// launchSource is the source of category k as the context's launch set it:
// the launching call (`call` for the task that launched the context,
// `context` for every later one, whatever its own call names), else the
// snapshot (the mode's and the speed's own sources, else the profile).
func launchSource(f task.OptionFacts, p host.Profile, k string) string {
	switch {
	case host.Options(f.Options).Values()[k] != "" && f.TaskID == f.LaunchTaskID:
		return SourceCall
	case host.Options(f.Options).Values()[k] != "":
		return SourceContext
	case f.Config == nil || snapshotOptions(f, p).Values()[k] == "":
		return SourceNotRecorded
	case k == "mode" && p.ModeSource != "":
		return p.ModeSource
	case k == "speed":
		return cmp.Or(p.SpeedSource, host.ModeFromCuejack)
	}
	return host.ModeFromProfile
}

// optionSources says who chose each value of a context's targets, then of
// the settings in effect that are not targets: the task's call, the
// adjustment, the context's first call, the snapshot (the mode's own
// source, else the profile), else nothing (harness default). The targets
// are the values the requests named. Nil when there are none.
func optionSources(f task.OptionFacts, p host.Profile, adjust task.Adjustment, targets, effective map[string]string) map[string]string {
	call, first, adjusted := optionNames(host.Options(f.Call).Values()), optionNames(host.Options(f.Options).Values()), optionNames(adjust.Settings())
	snapshot := map[string]string{}
	if f.Config != nil {
		snapshot = optionNames(snapshotOptions(f, p).Values())
	}
	launchCleared := f.Launch != nil && f.Launch.Cleared["speed"] != "" && adjust.Speed == ""
	out := map[string]string{}
	for _, values := range []map[string]string{targets, effective} {
		for k, v := range values {
			if _, done := out[k]; done {
				continue
			}
			switch {
			case call[k] == v:
				out[k] = SourceCall
			case k == "speed" && adjusted[k] == v && adjust.SpeedCleared:
				out[k] = SourceSpeedCleared
			case adjusted[k] == v:
				out[k] = SourceAdjust
			case k == "speed" && snapshot[k] == v && launchCleared:
				out[k] = SourceSpeedCleared
			case first[k] == v:
				out[k] = SourceContext
			case snapshot[k] == v && k == "mode" && p.ModeSource != "":
				out[k] = p.ModeSource
			case snapshot[k] == v && k == "speed":
				out[k] = cmp.Or(p.SpeedSource, host.ModeFromCuejack)
			case snapshot[k] == v:
				out[k] = host.ModeFromProfile
			default:
				out[k] = SourceHarness
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// snapshotOptions are the targets of the context's snapshot p, with the speed
// its first setup cleared for the model.
func snapshotOptions(f task.OptionFacts, p host.Profile) host.Options {
	o := host.Options{Model: p.Model, Effort: p.Effort, Mode: p.Mode, Speed: p.Speed}
	if f.Launch != nil && f.Launch.Cleared["speed"] != "" {
		o.Speed = f.Launch.Cleared["speed"]
	}
	return o
}

// OptionsLine is a task's options in one line, such as "requested model
// fake-b; ran mode default, model fake-b, effort low", or "" for none. The
// context's settings follow when they differ from what the task ran with
// ("context now ..."). A high-permission mode puts "HIGH-PERMISSION MODE; "
// first.
func OptionsLine(o *TaskOptions) string {
	if o == nil {
		return ""
	}
	list := func(m map[string]string) string {
		var parts []string
		for _, k := range []string{"mode", "model", "effort", "speed"} {
			if v, ok := m[k]; ok {
				parts = append(parts, k+" "+v)
			}
		}
		if len(parts) == 0 {
			return "none"
		}
		return strings.Join(parts, ", ")
	}
	out := "requested " + list(o.Requested)
	if o.HighPermission {
		out = "HIGH-PERMISSION MODE; " + out
	}
	if r := o.Ran; r != nil {
		out += "; ran " + list(r.Effective)
		if len(r.Unverified) > 0 {
			out += " (unverified: " + strings.Join(r.Unverified, ", ") + ")"
		}
	}
	c := o.Context
	if c == nil {
		return out
	}
	switch c.Status {
	case OptionsApplied:
		if o.Ran == nil || differs(c.Effective, o.Ran.Effective) || differs(o.Ran.Effective, c.Effective) {
			out += "; context now " + list(c.Effective)
		}
		if len(c.SideEffects) > 0 {
			out += "; side effects: " + strings.Join(c.SideEffects, ", ")
		}
	case OptionsFailed:
		out += "; failed, unmet: " + strings.Join(c.Unmet, ", ")
	default:
		out += "; effective pending"
		if m := c.Resolved["mode"]; m != "" {
			out += "; mode " + m
			if src := c.Sources["mode"]; src != "" {
				out += " (" + src + ")"
			}
		}
	}
	if c.LeftOut != nil {
		if !c.LeftOut.Applied.Empty() {
			out += "; left out by the owner: " + strings.Join(c.LeftOut.Applied.Entries(), ", ")
		}
		for _, n := range c.LeftOut.NotApplied {
			out += "; not left out: " + n.Text()
		}
	}
	return out
}

// differs reports whether some value in a is not the same in b.
func differs(a, b map[string]string) bool {
	for k, v := range a {
		if b[k] != v {
			return true
		}
	}
	return false
}

// names renames ACP categories to option names.
func names(categories []string) []string {
	var out []string
	for _, c := range categories {
		if c == "thought_level" {
			c = "effort"
		}
		out = append(out, c)
	}
	return out
}

// describeSideEffects names each setting changed without being requested,
// such as "effort: xhigh (changed by model switch)".
func describeSideEffects(fx map[string]string, effective map[string]string) []string {
	var out []string
	for k, cause := range fx {
		causes := names(strings.Split(cause, "+"))
		out = append(out, names([]string{k})[0]+": "+effective[k]+" (changed by "+strings.Join(causes, " and ")+" switch)")
	}
	sort.Strings(out)
	return out
}

func wireReport(r task.Result) *Report {
	return &Report{AttemptID: r.AttemptID, attempt: r.AttemptID, Source: r.Source, Outcome: r.Outcome, Summary: r.Summary, Branch: r.Branch,
		Commits: nonNil(r.Commits), Checks: nonNil(r.Checks), Questions: nonNil(r.Questions), Typed: r.Outputs, Late: r.Late,
		CreatedAt: r.CreatedAt, AcceptedAt: r.AcceptedAt}
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func wireMessage(m task.Message) Message {
	return Message{ID: m.ID, TaskID: m.TaskID, Key: m.Key, Text: m.Text, State: m.State, AttemptID: m.AttemptID, Sender: m.Sender, FromCuejack: m.FromCuejack, Thread: m.Thread, Hop: m.Hop, CreatedAt: m.CreatedAt,
		Delivery: m.Delivery, DeliveryNote: m.DeliveryNote, Steer: m.Steer}
}

func ownerOnly(role Role, v string) string {
	if role == Owner {
		return v
	}
	return ""
}

func wireApproval(a task.Approval, role Role) Approval {
	options := json.RawMessage(a.Options)
	if role != Owner {
		options = markOwnerOnly(options)
	}
	taskID, attemptID := publicRequest(role, a.TaskID, a.AttemptID, a.Parent)
	return Approval{ID: a.ID, TaskID: taskID, AttemptID: attemptID, Originator: ownerOnly(role, a.Originator), ToolCall: a.ToolCall, Options: options,
		Request: body(a.Request), RequestBytes: a.RequestBytes, State: a.State, Escalated: a.Escalated, EscalationReason: a.EscalationReason, Decision: a.Decision,
		DecidedBy: a.DecidedBy, DeviceID: ownerOnly(role, a.DeviceID), Reason: a.Reason, Relayed: a.Relayed, Outcome: a.Outcome, OutcomeBy: a.OutcomeBy, CreatedAt: a.CreatedAt}
}

// publicRequest is the task and attempt an approval or question names for
// role: an agent sees a swarm member's request on its parent (parent) with
// no member attempt; the owner sees the member's own.
func publicRequest(role Role, taskID, attemptID, parent string) (string, string) {
	if role != Owner && parent != "" {
		return parent, ""
	}
	return taskID, attemptID
}

// markOwnerOnly adds "ownerOnly": true to each option an agent may not pick
// (task.OneTime), so the agent sees it and can escalate. The owner reads the
// executor's options verbatim; options that do not parse are left as they
// are (the decision itself still refuses).
func markOwnerOnly(options json.RawMessage) json.RawMessage {
	var list []map[string]json.RawMessage
	if json.Unmarshal(options, &list) != nil {
		return options
	}
	for _, o := range list {
		var kind string
		_ = json.Unmarshal(o["kind"], &kind)
		if !task.OneTime(kind) {
			o["ownerOnly"] = json.RawMessage("true")
		}
	}
	out, err := json.Marshal(list)
	if err != nil {
		return options
	}
	return out
}

// body is a request body, or nothing in a list.
func body(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return b
}

// HarnessSession is a context's choice to keep its executor's harness session
// when it closes (Keep; omitted for a context from before the choice) and,
// after close, what became of it: Cleanup is the ledger's cleanup state,
// pending, deleted or kept, with Detail as display text.
type HarnessSession struct {
	Keep    *bool  `json:"keep,omitempty"`
	Cleanup string `json:"cleanup,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Outcome is what every view shows: task.Outcome of the recorded state,
// deleted, kept (Detail says why) or pending.
func (h HarnessSession) Outcome() string { return task.Outcome(h.Cleanup) }

func wireHarnessSession(h *task.HarnessSession) *HarnessSession {
	if h == nil {
		return nil
	}
	return &HarnessSession{Keep: h.Keep, Cleanup: h.Cleanup, Detail: h.Detail}
}

func wireContext(c task.Context) Context {
	name := func(category string) string {
		if category == "thought_level" {
			return "effort"
		}
		return category
	}
	effective := map[string]string{}
	for k, v := range c.AdjustEffective {
		effective[name(k)] = v
	}
	var unverified []string
	for _, k := range c.AdjustUnverified {
		unverified = append(unverified, name(k))
	}
	var sideEffects []string
	for k, cause := range c.AdjustSideEffects {
		causes := strings.Split(cause, "+")
		for i := range causes {
			causes[i] = name(causes[i])
		}
		sideEffects = append(sideEffects, name(k)+": "+c.AdjustEffective[k]+" (changed by "+strings.Join(causes, " and ")+" switch)")
	}
	sort.Strings(sideEffects)
	return Context{ID: c.ID, Profile: c.Profile, Provider: c.Provider, Options: wireOptions(task.OptionFacts{Call: c.Options, Options: c.Options, Config: c.Config, Launch: c.Launch, Adjust: c.Adjust, InEffect: c.AdjustEffective, LeftOut: c.LeftOut}), Cwd: c.Cwd, Adjust: c.Adjust, Closed: c.Closed, SessionID: c.SessionID,
		Adjustment: Adjustment{Revision: c.AdjustRevision, Answered: c.AdjustAnswered, Applied: c.AdjustApplied, Blocking: c.AdjustBlocked(),
			Effective: effective, Unverified: unverified, SideEffects: sideEffects, Error: c.AdjustError},
		Workspace: wireWorkspace(c.Workspace, Agent), HostUnreachable: wireHostCondition(c.HostUnreachable), HarnessSession: wireHarnessSession(c.HarnessSession)}
}

// Background is a working task's wait for the executor's own background
// work (task-background.md): since when it waits (the oldest wake, or the
// cycle the session started by itself), since when that cycle runs, and
// each wake the harness reported, with how many the host left out.
type Background struct {
	Since        string `json:"since"`
	RunningSince string `json:"runningSince,omitempty"`
	Wakes        []Wake `json:"wakes"`
	Omitted      int    `json:"omitted,omitempty"`
}

// Wake is one record that the executor session will be woken: its kind
// (shell, monitor, agent, workflow, task, wakeup), label, when it was
// first seen, the end the agent declared, and whether the work ended and
// its notification is still owed.
type Wake struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	Since string `json:"since"`
	Due   string `json:"due,omitempty"`
	Ended bool   `json:"ended,omitempty"`
}

func wireBackground(b *task.Background) *Background {
	if b == nil {
		return nil
	}
	out := &Background{Since: b.Since, RunningSince: b.RunningSince, Wakes: make([]Wake, len(b.Wakes)), Omitted: b.Omitted}
	for i, w := range b.Wakes {
		out.Wakes[i] = Wake(w)
	}
	return out
}
