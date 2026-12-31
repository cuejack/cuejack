// Package task is the durable ledger: contexts, tasks with their attempts,
// results, messages, executor sessions, approvals, notices and events. Task
// states use A2A TaskState names; attempts, generations, receipts and
// acceptance are Cuejack extensions.
package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/plan"
)

// A2A task states.
const (
	Submitted     = "submitted"
	Working       = "working"
	InputRequired = "input-required"
	Completed     = "completed"
	Failed        = "failed"
	Canceled      = "canceled"
	Rejected      = "rejected" // a peer assignee declined the task
)

// Reasons an input-required task waits.
const (
	ReasonApproval        = "approval"
	ReasonQuestion        = "question"
	ReasonNoReport        = "no-report"
	ReasonOwnerResolution = "owner-resolution"
)

// Message modes for input to a busy task. Steer (the default) goes into
// the task's running turn where its adapter supports steering, else waits
// like followUp.
const (
	FollowUp = "followUp"
	Steer    = "steer"
	Reject   = "reject"
	// Interrupt ends the task's running turn through the host (as a cancel
	// of that attempt only), then the message is the next attempt.
	Interrupt = "interrupt"
)

// When a task starts (Delegate.Start). StartNow is as soon as its
// context's session takes it; StartWorkspaceIdle also waits until no turn
// runs in the context's workspace and no task delegated before it waits
// so.
const (
	StartNow           = "now"
	StartWorkspaceIdle = "workspaceIdle"
)

// Attempt phases. pending and unsent are the ledger's own; the rest mirror the
// host's turn phases as imported from its journal.
const (
	PhasePending     = "pending" // intent committed, not yet acknowledged by the host
	PhaseRunning     = "running"
	PhaseCancelling  = "cancelling"
	PhaseDraining    = "draining"
	PhaseEnded       = "ended"
	PhaseCancelled   = "cancelled"
	PhaseInterrupted = "interrupted"
	PhaseUncertain   = "uncertain"
	PhaseResolved    = "resolved"
	PhaseUnsent      = "unsent" // the host refused the prompt before its intent
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInvalid  = errors.New("invalid")
	ErrDenied   = errors.New("denied")
	// ErrBusy: a reject-mode message found the task's session busy.
	ErrBusy = errors.New("busy")
	// ErrOwnerOnly: an agent picked an approval option only the owner may
	// pick (OneTime).
	ErrOwnerOnly = fmt.Errorf("owner-only approval option: %w", ErrDenied)
	// ErrMovedOn: a cancel's fence names an attempt or generation the task
	// no longer has.
	ErrMovedOn = fmt.Errorf("the task moved on: %w", ErrConflict)
)

// Option is an approval option: its id and its ACP kind.
type Option struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// OneTime reports whether an approval option of this ACP kind answers only
// the request at hand. allow_always and reject_always persist a rule or grant
// beyond it (a "don't ask again" rule, a session-wide grant), and an unknown
// or missing kind may; those options are the owner's.
func OneTime(kind string) bool {
	return kind == "allow_once" || kind == "reject_once"
}

// Terminal reports whether a task state accepts no further input.
func Terminal(state string) bool {
	switch state {
	case Completed, Failed, Canceled, Rejected:
		return true
	}
	return false
}

type Delegate struct {
	Originator string
	Key        string
	// Files are the brief's files, in order (files.md); each gets a use of
	// the new task, bound to its context.
	Files []File
	// Recent, when set, makes a request without a caller's key return an
	// identical request of the originator recorded within this window.
	Recent time.Duration
	// Profile and Provider name what runs the context's session (at least
	// one, for a new context), and Options the settings the call requests;
	// all are part of the digest. A continued context must match the
	// profile and provider; its options are Adjust.
	Profile  string
	Provider string
	Options  Options
	// Targets, on a continued context whose call names options, are the
	// targets of the context's snapshot, resolved by the service (not
	// digested): the named options are compared with them and the
	// context's adjustment in the delegation's transaction.
	Targets *Adjustment
	// Start is StartNow ("" too) or StartWorkspaceIdle (part of the digest
	// when not now).
	Start string
	Brief string
	// Title is the task's short title (CheckTitle), "" for none.
	Title            string
	Cwd              string
	ContextID        string
	ReferenceTaskIDs []string
	// WorktreeOption, Base, Branch, Name and Workspace are the request's
	// workspace choice as given (nil and empty: the default), part of its
	// digest: a new worktree or not, its base, branch and name, or an existing workspace to
	// join (a name or an id). A continued context must match them. Worktree
	// is the resolved plan of a new workspace, nil for none; Join is the id
	// of the workspace to join, resolved by the service, and Owner lets the
	// caller join any workspace.
	WorktreeOption *bool
	Base           string
	Branch         string
	// DefaultBase makes Base the default base of the repository at Cwd,
	// in the delegation's transaction: a new context with a new
	// worktree only. It is part of the digest; DefaultRepository, the
	// repository key resolved by the service, is not.
	DefaultBase       bool
	DefaultRepository string
	Name              string
	Workspace         string
	Worktree          *WorkspacePlan
	Join              string
	Owner             bool
	// RosterRepository goes on a new context's roster entry: the repository key of
	// Cwd (not digested). Its harness is the snapshot's.
	RosterRepository string
	// Snapshot is a new context's resolved configuration, recorded with it:
	// its session starts from it, never from a later read of the owner's
	// files. Nil records none (the session's profile is looked up by name).
	Snapshot *Snapshot
	// Origin is a new context's scope origin (service-grants.md), recorded
	// with it; not digested.
	Origin Origin
	// KeepSession is the call's own choice to keep the harness session,
	// as given (part of the digest); the resolved one is the snapshot's.
	KeepSession *bool
	// To is a peer delegation's target as written (a handle or a name; part
	// of the digest) and Assignee the handle it resolved to: the task goes
	// to that live session in a peer context, with no executor.
	To       string
	Assignee string
	// From and FromName, for a peer task another machine delegates (with
	// Receipt only), are its delegating session: the handle qualified with
	// this machine's name for that machine, and the session's name. The new
	// peer context keeps them.
	From, FromName string
	// Receipt, for a machine grant's request, is checked first in the
	// transaction and committed with the task.
	Receipt *ReceiptIn
	// Routine makes the task a routine with its schedule, in the same
	// transaction; its Given text is part of the digest.
	Routine *RoutineIn
	// notHandles are names a new executor's handle never equals in any
	// case: a swarm's member names (swarm.go). Not part of the digest.
	notHandles []string
}

// Snapshot is a new context's resolved configuration: the harness its
// session runs and the session configuration (the host's profile format).
type Snapshot struct {
	Provider string
	Config   json.RawMessage
	// KeepSession is the resolved choice to keep the harness session when
	// the context closes (call > profile > owner setting).
	KeepSession bool
}

// Options are the settings a delegation requests by name; empty is not
// requested. Effort is the ACP thought level; Speed a speed tier.
type Options struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Speed  string `json:"speed,omitempty"`
}

// Launch is what a context's session reported in effect when it first
// applied its configuration, before its first turn: the settings in effect
// by ACP category, those its adapter could not confirm, and each setting
// the setup changed without targeting it, mapped to the targeted categories
// (as AdjustSideEffects).
//
// A failed setup records Error and the targets not in effect (Unmet); the
// targets in Unverified are unknown and the rest held. ACP settings are not
// transactional: nothing is rolled back, and no work prompt was sent. A
// later setup that succeeds replaces a failed launch.
type Launch struct {
	Targets     map[string]string `json:"targets,omitempty"`
	Effective   map[string]string `json:"effective"`
	Unverified  []string          `json:"unverified,omitempty"`
	SideEffects map[string]string `json:"sideEffects,omitempty"`
	Unmet       []string          `json:"unmet,omitempty"`
	Error       string            `json:"error,omitempty"`
	At          string            `json:"at"`
	// Cleared maps the speed the setup cleared to the normal tier because
	// the model does not offer the snapshot's.
	Cleared map[string]string `json:"cleared,omitempty"`
}

// ObservedLaunch is a session setup's settings as journaled: what the
// adapter reported before, what is in effect after, unconfirmed, and the
// targets the setup held the session to.
type ObservedLaunch struct {
	Before, Applied, Targets, Cleared map[string]string
	Unverified, Unmet                 []string
	Error                             string
}

// WorkspacePlan is a new workspace as resolved by the service. A worktree's
// name (a slug, NormalizeName) names its directory under Root and the
// repository's directory Dir, and its branch unless the creator named one
// (GivenBranch). A directory workspace is Directory itself.
type WorkspacePlan struct {
	ID          string // "" mints one (NewWorkspaceID)
	Kind        string // WorktreeKind ("" too) or DirectoryKind
	Title       string // display name in any language, "" for none
	Root        string // directory that holds the worktrees
	Dir         string // the repository's directory under Root, a slug
	Name        string
	GivenBranch string
	Directory   string
	Repo        string
	Subdir      string
	Base        string
	BaseRef     string
	Commit      string
	// BaseSource says where Base came from, for the caller's result only;
	// the ledger does not record it.
	BaseSource string
	// DirectoryWhy says why a directory workspace is not a worktree when
	// the creator did not choose it; not recorded either.
	DirectoryWhy string
}

// Workspace kinds: a git worktree Cuejack creates and cleans up, or a
// directory used as it is, which Cuejack never changes.
const (
	WorktreeKind  = "worktree"
	DirectoryKind = "directory"
)

// Branch is the branch Cuejack creates for a worktree.
func (p WorkspacePlan) Branch() string {
	switch {
	case p.Kind == DirectoryKind:
		return ""
	case p.GivenBranch != "":
		return p.GivenBranch
	}
	return BranchPrefix + p.Name
}

// Path is the workspace's directory.
func (p WorkspacePlan) Path() string {
	if p.Kind == DirectoryKind {
		return p.Directory
	}
	return filepath.Join(p.Root, p.Dir, p.Name)
}

// Workspace states.
const (
	WorkspacePending  = "pending" // recorded; the driver creates it before the session starts
	WorkspaceReady    = "ready"
	WorkspaceCleaning = "cleaning" // its last context closed; cleanup runs
	WorkspaceRemoved  = "removed"
	WorkspaceKept     = "kept"
	// WorkspaceClosed: closed with nothing removed: a directory workspace,
	// or a worktree closed before it was created.
	WorkspaceClosed = "closed"
)

// Workspace is where one or more contexts work: a git worktree, or a
// directory used as it is (Kind). A worktree's cleanup runs when the last
// of them closes, or when its creator closes it empty, and deletes its
// branch only when the base contains it.
type Workspace struct {
	ID   string
	Kind string
	// Name is the slug (the directory, and the branch unless one was
	// given); Title the display name, "" for none (Display).
	Name    string
	Title   string
	Repo    string
	Subdir  string
	Base    string
	BaseRef string
	Commit  string
	Branch  string
	Root    string
	Path    string
	State   string
	Detail  string
	// Include is what the worktree's .worktreeinclude copied and skipped
	// when it was created, "" for nothing.
	Include string
	// Setup is the outcome of the worktree's setup script.
	Setup Setup
	// AdminDir, AdminInode (its inode) and AdminMark (the mark Cuejack wrote
	// into it, "" before ledger step 129) are the worktree's identity once
	// created: the administrative directory git links to Path. Use and
	// cleanup verify it.
	AdminDir   string
	AdminInode uint64
	AdminMark  string
	// CreatedBy is the originator that created it; "" is the owner.
	CreatedBy string
	// Force: the owner asked to remove the kept worktree with its work.
	Force bool
	// Kept is the branch a removal kept for a later look, zero when none
	// waits.
	Kept      KeptBranch
	CreatedAt string
	UpdatedAt string
	// Others are the other open contexts that use the workspace, on a
	// context read (Context, CloseContext); nil elsewhere.
	Others []string
	// TurnOf, on the same reads, is the task whose turn has not ended in a
	// session of a context of the workspace; the cleanup waits for its end.
	// TurnNote is its TurnNote.
	TurnOf   string
	TurnNote string
}

// Setup states of a worktree's setup script. A worktree that was not
// created by its first session (a directory, one
// found after a crash) has none: "".
const (
	SetupNone        = "none" // the commit has no script
	SetupRunning     = "running"
	SetupOK          = "ok"
	SetupFailed      = "failed"
	SetupTimedOut    = "timed_out"
	SetupStopped     = "stopped"     // asked to stop: no task wanted it
	SetupInterrupted = "interrupted" // its supervisor died; it never runs again
)

// Where a setup script came from: the base commit, or the main checkout's
// copy that git ignores. "" with no script.
const (
	SetupFromCommit       = "commit"
	SetupFromMainCheckout = "main_checkout"
)

// Setup is the outcome of a worktree's setup script.
type Setup struct {
	State string
	// Source is where the script came from: SetupFromCommit,
	// SetupFromMainCheckout or "".
	Source string
	// Detail is the exit status, or why it did not run or ended.
	Detail string
	Millis int64
	// Log is the output file; Tail its last lines, when it did not succeed.
	Log  string
	Tail string
}

// Summary is the setup outcome in one line, "" when there is none.
func (s Setup) Summary() string {
	took := (time.Duration(s.Millis) * time.Millisecond).Round(time.Second / 10).String()
	var out string
	switch s.State {
	case "":
		return ""
	case SetupNone:
		return s.State
	case SetupRunning:
		out = s.State
		if s.Detail != "" {
			out += ": " + s.Detail
		}
		return out + s.sourceText()
	case SetupOK:
		out = "ok in " + took
	case SetupTimedOut:
		out = "timed out after " + took
	default: // failed, stopped, interrupted
		out = s.State
		if s.Detail != "" {
			out += ": " + s.Detail
		}
		if s.Millis > 0 {
			out += " after " + took
		}
	}
	return out + s.sourceText() + s.logText()
}

func (s Setup) sourceText() string {
	switch s.Source {
	case SetupFromCommit:
		return "; from the commit"
	case SetupFromMainCheckout:
		return "; from the main checkout"
	}
	return ""
}

func (s Setup) logText() string {
	if s.Log != "" && s.State != SetupOK {
		return "; log " + s.Log
	}
	return ""
}

type Task struct {
	LatestPlan *plan.Snapshot
	Sequence   int64
	// Version only grows: every change of the task, its attempts or its
	// results raises it.
	Version   int64
	ID        string
	ContextID string
	// Originator holds the task's originator role: the delegating originator
	// until a claim moves the role (see Claim). Key stays in the namespace of
	// the originator that delegated it.
	Originator       string
	Key              string
	Profile          string
	Cwd              string
	Brief            string
	Title            string
	ReferenceTaskIDs []string
	// Accepted names the tasks whose reports the delegation that created
	// this task accepted; only that call sets it.
	Accepted []string
	// NewerOpen is set only by the delegation that created this task
	// (newerOpen).
	NewerOpen *NewerOpen
	// Swarm is a swarm parent's members and publication; nil for any
	// other task (swarm.md).
	Swarm *SwarmFacts
	// Provider and OptionFacts are the context's, with Call the task's own.
	Provider string
	OptionFacts
	// Start is when the task starts; Waiting, while it waits for its
	// workspace or, working, for its own background work (Background), says
	// why.
	Start      string
	Waiting    string
	Background *Background
	// AskedAt is the time of the task's oldest open ask, ""
	// for none.
	AskedAt string
	State   string
	Reason  string
	// EndUnknown: the current turn has no known end, also after the report;
	// only NoticeTask reads it.
	EndUnknown      bool
	CancelRequested bool
	Generation      int64
	AttemptID       string
	Result          *Result
	Workspace       *Workspace
	// HostUnreachable is the context session's condition, on a task that
	// is not terminal; nil otherwise.
	HostUnreachable *HostCondition
	// HarnessSession is the context's choice to keep its executor's
	// harness session and what became of it.
	HarnessSession *HarnessSession
	// Assignee is the peer handle of a task in a peer context ("" for an
	// executor's task). CancelBasis says why a canceled peer task is
	// canceled: confirmed by the peer, or closed-without-stop-evidence.
	Assignee    string
	CancelBasis string
	// CancelBy is the originator that asked for the cancel ("" for the
	// owner or none); CancelClose the reason of its cancel with close
	// (that request); CancelClosed the close's outcome once the cancel
	// completed after the request returned (CloseOutcome), "" until then.
	CancelBy, CancelClose string
	CancelClosed          CloseOutcome
	// Executor is the handle of the executor agent of the task's context,
	// "" when it has none (a peer task, or no executor yet). Views show
	// its nickname (Nickname); it resolves nothing.
	Executor string
	// Idle is what the current attempt showed after its idle turn end,
	// while the task waits with reason no-report.
	Idle *IdleView
	// Turn is the TurnNote of its current attempt.
	Turn string
	// Routine is the task's routine, nil for none.
	Routine   *Routine
	CreatedAt string
	UpdatedAt string
}

// IdleView is what the host saw at an idle turn end (Background, the
// processes outside the adapter's group, or BackgroundUnknown when it could
// not list them) and after it (AfterIdle activity lines, the latest at
// AfterIdleAt). It does not say that work resumed or ended: the task stays
// input-required(no-report).
type IdleView struct {
	Background        int
	BackgroundUnknown bool
	HarnessError      string
	// ToolsFailed counts the turn's tool calls when every one ended
	// failed; 0 otherwise.
	ToolsFailed int
	// Refused: the provider refused the turn (a content filter); its
	// message, when it gave one, is HarnessError.
	Refused bool
	// WaitEnded is the detail of the latest end of the attempt's own
	// background wait (attempt.wait.ended), the event that then
	// made the task no-report; "" when the prompt end did.
	WaitEnded   string
	AfterIdle   int64
	AfterIdleAt string
}

// TurnSettings are the settings a session reported in effect when it
// accepted a turn, those it could not confirm, and the context's applied
// override (adjust_good) the session held then.
type TurnSettings struct {
	Effective  map[string]string `json:"effective"`
	Unverified []string          `json:"unverified,omitempty"`
	Adjust     Adjustment        `json:"adjust"`
	// AdjustUnknown: the turn applied a revision whose override the ledger
	// does not have (one from before the upgrade); who chose each value is
	// unknown.
	AdjustUnknown bool `json:"adjustUnknown,omitempty"`
	// ByHarness lists the settings the adapter changed by itself before the
	// turn (ObservedSettings.ByHarness).
	ByHarness []string `json:"byHarness,omitempty"`
	// ModelName is the display name the session gave its model then
	// (ObservedSettings.ModelName); "" for a turn from before it was kept.
	ModelName string `json:"modelName,omitempty"`
	// Adapter is the adapter's name@version from the session's initialize
	// answer, and Harness the provider's harness version as discovery last
	// read it, both when the turn started; "" is unknown (a turn from
	// before they were kept, or none known then).
	Adapter string `json:"adapter,omitempty"`
	Harness string `json:"harness,omitempty"`
	// Origins maps each setting the session held as its target then to
	// the request that set it, whatever value the adapter runs
	// for it; a setting not targeted, or not at its target, has none. Nil
	// for a turn from before origins were kept.
	Origins map[string]TargetOrigin `json:"origins"`
}

// TargetOrigin is the request that set a target: the launch
// (OriginLaunch), the adjustment revision Revision (OriginRevision), or the
// adapter, for an effort it moved as a side effect that became the target
// (OriginAdapter);
// Request "" for one no record names. Cleared: the speed was cleared to
// the normal tier for the model.
type TargetOrigin struct {
	Request  string `json:"request,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Cleared  bool   `json:"cleared,omitempty"`
}

// Origin requests, as the host journals them.
const (
	OriginLaunch   = "launch"
	OriginRevision = "revision"
	OriginAdapter  = "adapter" // an effort the adapter moved, adopted
)

// Detail is the text of the idle notice that made the task no-report:
// the end of its wait when one did, else the prompt end's (IdleDetail).
func (v *IdleView) Detail() string {
	if v == nil {
		return ""
	}
	if v.WaitEnded != "" {
		return v.WaitEnded
	}
	return IdleDetail(*v)
}

type Result struct {
	AttemptID string
	Source    string // executor or daemon
	Outcome   string
	Summary   string
	Branch    string
	Commits   []string
	Checks    []string
	Questions []string
	// Outputs are the report's typed fields; empty for none (unknown).
	Outputs    outputs.Typed
	Late       bool
	CreatedAt  string
	AcceptedAt string
}

type Attempt struct {
	ID         string
	TaskID     string
	Generation int64
	SessionID  string
	Nonce      string
	Text       string
	MessageID  string
	Phase      string
	HostTurn   int
	StopReason string
	Error      string
	Idle       bool
	Resolution string
	// ResolutionError is the host's refusal of the owner's resolution.
	ResolutionError string
	// ResolutionAsserted: the owner asserted the stop for processes the host
	// could not observe. ResolutionBasis is what the host confirmed with:
	// "verified" (host checked) or "owner-asserted" (owner evidence only).
	ResolutionAsserted bool
	ResolutionBasis    string
	CreatedAt          string
	EndedAt            string
	// InterruptRequested: the originator asked to end this turn so that its
	// message runs next (a message with whenBusy interrupt).
	InterruptRequested bool
	// Delivery is a peer attempt's delivery state (peer.go), "" for an
	// executor's; TurnID the peer's native turn that carried it.
	Delivery string
	TurnID   string
	// Background counts the processes the host saw outside the adapter's
	// group when the idle turn ended, of those the turn started
	// (BackgroundUnknown: it could not list them), and HarnessError the
	// harness's own error it saw then. AfterIdle counts the activity lines
	// that arrived after that end, the latest at AfterIdleAt.
	Background        int
	BackgroundUnknown bool
	HarnessError      string
	AfterIdle         int64
	AfterIdleAt       string
	// ToolsFailed counts the idle turn's tool calls when every one ended
	// failed.
	ToolsFailed int
	// Refused: the provider refused the idle turn; its message, when it
	// gave one, is HarnessError.
	Refused bool
	// Settings are what the session reported in effect when it accepted
	// this turn; nil before that, or for a turn it never took.
	Settings *TurnSettings
}

// Settled reports whether an attempt's turn no longer occupies its session.
func (a Attempt) Settled() bool {
	switch a.Phase {
	case PhaseEnded, PhaseCancelled, PhaseInterrupted, PhaseResolved, PhaseUnsent:
		return true
	}
	return false
}

type MessageIn struct {
	Originator string
	TaskID     string
	Key        string
	Text       string
	// Files are the message's files, in order: part of its identity.
	Files    []File
	WhenBusy string
	// Recent, as in Delegate: the same task and text within the window.
	Recent time.Duration
	// Peer is how a steer to a peer task goes, as the service observed the
	// peer's session (nil: not observed, queue).
	Peer *PeerDelivery
	// Receipt makes it a link's control: checked first in its transaction
	// and committed with the message; its key is Key, and it needs the
	// fence, AttemptID and Generation.
	Receipt    *ReceiptIn
	AttemptID  string
	Generation *int64
}

// PeerDelivery is the observed delivery of a steer to a peer task: Mode
// steer bound to TurnID, the peer's running turn, or queue with Note.
// AttemptID is the task's current attempt when the service observed it;
// the ledger steers only if it is still current, delivered and bound to
// TurnID.
type PeerDelivery struct {
	Mode, TurnID, Note, AttemptID string
}

type Message struct {
	ID        string
	TaskID    string
	Key       string
	Text      string
	WhenBusy  string
	State     string
	AttemptID string
	// Sender is the sibling executor's handle that sent it; "" is the
	// originator.
	Sender string
	// SenderMember is the sender's member name when sender and recipient
	// are members of one swarm; "" otherwise.
	SenderMember string
	// FromCuejack marks a message Cuejack itself wrote (a refused send told
	// to its sender); Sender is "" then.
	FromCuejack bool
	// Thread and Hop place a sibling's message on its pair's thread (the
	// loop guard); empty and zero for the originator's.
	Thread    string
	Hop       int64
	CreatedAt string
	// Delivery is the mode in effect (queue, steer or interrupt) and DeliveryNote why, or what became of it. A steer is bound
	// to SteerAttempt and Steer is its state (SteerPending until the host
	// answers, then steered, new_turn, queued or unknown).
	Delivery     string
	DeliveryNote string
	SteerAttempt string
	Steer        string
	// ToParent marks the receipt of a message the caller sent to a swarm's
	// parent: TaskID names the parent and the message is its finalizer's.
	// The ledger lookup that found the finalizer sets it.
	ToParent bool
}

type Context struct {
	ID string
	// Originator may delegate follow-up work in the context: the originator
	// that opened it until a claim of one of its tasks moves it.
	Originator string
	Profile    string
	Cwd        string
	// Provider is what runs the session ("" for a context recorded before
	// harnesses or a generic agent's profile). Options are the settings the
	// delegation requested, Config the resolved configuration snapshot (nil
	// before snapshots: such a context does not start) and Launch the
	// settings once the session applied it.
	Provider string
	Options  Options
	Config   json.RawMessage
	Launch   *Launch
	// LeftOut is what the session's last adapter start did with the
	// owner's leave-out list, a harness.LeftOut as the host journaled it;
	// nil before one.
	LeftOut json.RawMessage
	// Adjust is the standing next-turn override; AdjustRevision counts its
	// changes and AdjustApplied is the last revision applied successfully.
	// AdjustError is the failure of revision AdjustAnswered, if it failed. AdjustEffective is what the session
	// last reported in effect, AdjustUnverified the part its adapter could
	// not confirm. AdjustSideEffects maps each setting the last applied
	// adjustment changed without requesting it to the categories that were
	// requested (such as "model").
	// AdjustAnswered is the last revision the session answered, applied or
	// failed; a failed answered revision blocks new turns (AdjustBlocked).
	// AdjustPending holds the values requested since the last applied
	// revision: what the next turn applies.
	Adjust            Adjustment
	AdjustPending     Adjustment
	AdjustRevision    int64
	AdjustAnswered    int64
	AdjustApplied     int64
	AdjustEffective   map[string]string
	AdjustUnverified  []string
	AdjustSideEffects map[string]string
	AdjustError       string
	Closed            bool
	SessionID         string
	// Kind is "executor" or ContextPeer; Assignee is a peer context's
	// roster handle, the live session its tasks are assigned to.
	Kind            string
	Assignee        string
	Workspace       *Workspace
	HostUnreachable *HostCondition
	// HarnessSession is the choice to keep the executor's harness session
	// and what became of it; nil when none was recorded.
	HarnessSession *HarnessSession
	CreatedAt      string
}

// HostCondition records that a session's host could not be reached while
// work waited on it: the last reason, and since when. It is visibility only.
type HostCondition struct {
	Reason string
	Since  string
}

// Adjustment is a next-turn change within the context's profile.
// OptionFacts are what a view of a task's options reads: the
// options the task's own call named (Call), the context's call (Options),
// configuration snapshot and launch, its standing adjustment, the settings
// its session reported in effect with its latest accepted turn and those
// it could not confirm, and the settings the task's own latest accepted
// turn ran with (Ran).
type OptionFacts struct {
	// TaskID is the task the view is of: an adjustment its own call made
	// is its call's. LaunchTaskID is the task that launched
	// its context (its first, created with the context): the launch's
	// requested values are that task's call.
	TaskID       string
	LaunchTaskID string
	Call         Options
	Options      Options
	Config       json.RawMessage
	Launch       *Launch
	Adjust       Adjustment
	InEffect     map[string]string
	Unverified   []string
	Ran          *TurnSettings
	// RanErr is the failure to decode Ran's recorded value; Ran is nil then.
	RanErr error
	// LeftOut is what the context's last adapter start did with the
	// owner's leave-out list, a harness.LeftOut as the host journaled it;
	// nil before one.
	LeftOut json.RawMessage
}

type Adjustment struct {
	Mode   string `json:"mode,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Speed  string `json:"speed,omitempty"`
	// SpeedCleared: the session cleared Speed to the normal tier because
	// the revision's model does not offer the speed before it.
	SpeedCleared bool `json:"speedCleared,omitempty"`
	// By names, per category, the request that named its value;
	// a merged revision keeps each category's own.
	By AdjustBy `json:"by,omitzero"`
}

// AdjustBy is, per category, the request that named an adjustment's value:
// AdjustByRequest (an adjust) or the id of the
// task whose delegate call named it; "" for a value from before it was
// kept.
type AdjustBy struct {
	Mode   string `json:"mode,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Speed  string `json:"speed,omitempty"`
}

// AdjustByRequest is the request of a value an adjust named.
const AdjustByRequest = "adjust"

// Session is one executor session: the host that serves a context.
type Session struct {
	ID            string
	ContextID     string
	Profile       string
	Cwd           string
	Incarnation   string
	State         string // open, closing, closed
	JournalCursor int64
	Capabilities  []byte
	// Config is the configuration the adapter last offered for the session
	// ({"configOptions": [...], "modes": {...}}), or nil before any.
	Config []byte
	// Unreachable is set while work waited longer than the driver's bound
	// for a host it could not reach (HostUnreachable), nil otherwise.
	Unreachable *HostCondition
	// KeepSession is its context's recorded choice (nil: none recorded);
	// Cleanup and CleanupDetail what became of the harness session after
	// close; Retired that the closed session's host directory
	// was retired.
	KeepSession   *bool
	Cleanup       string
	CleanupDetail string
	// CleanupTries counts the automatic delete tries that ended; nil while
	// it is unknown (an older Cuejack did not record it) until the
	// session's journal is read.
	CleanupTries *int
	// HarnessSeen is what the imports recorded of the harness session:
	// "" none so far, HarnessSeenCreated, or HarnessSeenNone
	// once the closed record came without one; nil while unknown (an
	// older Cuejack did not record it) until the journal says.
	HarnessSeen *string
	Retired     bool
}

// The cleanup state of a session's harness session: "" until its host says,
// pending while an automatic delete is still due, then deleted or kept.
// Only the import of the host's typed record (ObsCleanup) and a close
// without a host set it; CleanupDetail is display text that nothing
// compares.
const (
	CleanupPending = "pending"
	CleanupDeleted = "deleted"
	CleanupKept    = "kept"
)

// What the imports recorded of a session's harness session.
const (
	HarnessSeenCreated = "created"
	HarnessSeenNone    = "none"
)

// AutoDeleteTries bounds the automatic delete tries that end without a
// delete: a pending outcome after the last one is kept and waits for the
// owner's purge.
const AutoDeleteTries = 2

// Outcome is what every view shows of a cleanup state: deleted, kept, or
// pending while work that can still finish has not said (pending, or
// nothing recorded yet).
func Outcome(cleanup string) string {
	switch cleanup {
	case CleanupDeleted, CleanupKept:
		return cleanup
	}
	return CleanupPending
}

// NoHarnessSession is the kept detail of a session whose host never ran,
// so no harness session was created. It is host.KeptNoSession's
// text, which the host journals when its adapter never made one.
const NoHarnessSession = "no harness session was created"

// NoHostSpec is the kept detail of a closing session for which the driver
// found no host spec (MarkNeverStarted): Cuejack ran no delete, and a
// missing file says nothing of the harness session.
const NoHostSpec = "the host spec was missing at close; Cuejack deleted nothing"

// HarnessSession is a context's choice to keep its executor's harness
// session (nil Keep: none recorded, a context from before the choice) and,
// after close, what became of it.
type HarnessSession struct {
	Keep    *bool
	Cleanup string
	Detail  string
}

// ReportParts are a report's findings, without evidence, cause and fix, and
// how many questions and checks not run it has. Partial marks a report
// that came from a paired machine with parts left out.
type ReportParts struct {
	Findings  []outputs.Finding `json:"findings"`
	Questions int               `json:"questions"`
	NotRun    int               `json:"notRun"`
	Partial   bool              `json:"partial"`
}

type Notice struct {
	Sequence   int64
	ID         string
	Kind       string
	TaskID     string
	ContextID  string
	AttemptID  string
	ApprovalID string
	QuestionID string
	State      string
	Reason     string
	Outcome    string
	// Summary is a result's summary, a question notice's question, or an
	// approval notice's tool call detail, else its title.
	Summary string
	// Options are an approval notice's one-time options (OneTime), in the
	// adapter's order: what an agent may answer with.
	Options []Option
	// Form is a form question notice's requestedSchema (acp.ParseForm),
	// nil for none.
	Form json.RawMessage
	// Verdict and Head are a result's typed verdict and head ("" unknown);
	// HeadUnverified says why its head is not verified.
	Verdict, Head, HeadUnverified string
	// ReportParts are what a result's notice shows of its report's lists.
	ReportParts
	// RouteVersion is the task's notice routing version when the notice was
	// routed; a claim bumps it (see Claim).
	RouteVersion int64
	CreatedAt    string
	AckedAt      string
	// Detail is what a sibling notice says happened (siblings.go), or why a
	// peer task was declined or closed.
	Detail string
	// For a peer task's assigned and cancelling notices: the attempt's text
	// (the brief or the originator's message) and the delegating agent.
	// Text is also the whole message of a dropped notice, "" for a message
	// to another machine's task, which the ledger no longer has.
	Text, From string
	FromName   RecordedName
	// Executor and Profile: for a notice about a task of this ledger, the
	// handle of the executor agent of the task's context ("" for none) and
	// the task's profile, which the notice view carries. A digest shows the
	// executor's nickname beside the task id; neither resolves anything.
	Executor, Profile string
	// Provider runs the work the notice is about, "" unknown, and Finalizer
	// says a swarm's finalizer did it: for the result of a swarm the two are
	// its finalizer's, whose report it is.
	Provider  string
	Finalizer bool
	// LocalTaskID is the notice's own task relation (notices.task_id):
	// the task of this ledger it is about, "" for an imported notice
	// (whose TaskID is its machine's) and a notice without a task. It,
	// not Machine, says which ledger has the task.
	LocalTaskID string
	// Message is set for a notice about a peer message (kinds message and
	// undeliverable), which has no task.
	Message *PeerMessage
	// Machine names the paired machine whose task the notice is about,
	// for a notice imported from it, or the other machine of a message
	// across machines ("" for a local one).
	Machine string
	// ScheduleID and ScheduleName: a schedule notice's schedule;
	// its Detail says what happened.
	ScheduleID, ScheduleName string
	// CarriesReport says the notice carries its task's report:
	// a result or update of the attempt whose result the task's report
	// is, read in the notice's query. Only such a notice offers accept;
	// every other result or update is history (delivery.Guided).
	CarriesReport bool
	// Files are the files of what the notice carries: a result's report, a
	// peer message, an assigned task's brief or message. Sent marks the
	// sender's own view (an undeliverable message): names, no paths.
	Files []FileUse
	Sent  bool
}

// Payload names what a notice is about: a task, a peer message or a
// schedule.
func (n Notice) Payload() string {
	switch {
	case n.Message != nil:
		return PayloadMessage
	case n.ScheduleID != "":
		return PayloadSchedule
	}
	return PayloadTask
}

// Notice payloads.
const (
	PayloadTask     = "task"
	PayloadMessage  = "message"
	PayloadSchedule = "schedule"
)

type Approval struct {
	Sequence         int64
	ID               string
	SessionID        string
	HostID           string
	TaskID           string
	AttemptID        string
	Originator       string
	ToolCall         []byte
	Options          []byte
	Request          []byte // empty in a list
	RequestBytes     int
	State            string // pending, resolved, withdrawn, lost
	Escalated        bool
	EscalationReason string
	Decision         string
	DecidedBy        string
	DecidedRole      string // the agent's identity, when an agent decided
	DeviceID         string // the owner web listener's device that decided
	Reason           string
	Relayed          bool
	Outcome          string
	OutcomeBy        string
	CreatedAt        string
	// OwnerOnly: no agent can decide it (noAgentDecides): escalated, or
	// without both a one-time allow and a one-time reject.
	OwnerOnly bool
	// Parent is the swarm parent a member's request shows on, else "".
	Parent string
}

// Decision is a review of a pending approval. Option names an offered option;
// Escalate hands the request to the owner instead.
type Decision struct {
	ID         string
	Originator string // the agent's identity; empty for the owner
	Owner      bool
	Option     string
	Escalate   bool
	Reason     string
	// DeviceID names the owner web listener's device that decides; a
	// device picks only one-time options.
	DeviceID string
}

type Event struct {
	Sequence   int64
	TaskID     string
	AttemptID  string
	Generation int64
	Kind       string
	Detail     string
	// DeviceID names the owner web listener's device whose cancel this
	// event records.
	DeviceID  string
	CreatedAt string
}

// AdjustBlocked reports whether the context's latest adjustment failed: new
// turns wait until a new adjustment replaces it.
// AdjustHeld says, in the report of a turn whose adjustment failed and on
// a task read while the context is blocked, that the context's next turns
// wait (AdjustBlocked) and how to go on.
const AdjustHeld = "New turns in this context wait for new settings: delegate with its contextId and a mode, model, effort or speed."

func (c Context) AdjustBlocked() bool {
	return c.AdjustError != "" && c.AdjustAnswered == c.AdjustRevision
}
