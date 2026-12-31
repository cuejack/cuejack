package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/display"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	planview "github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Bounds of a status read (status.md).
const (
	// MaxStatusWait bounds how long a status read waits for a change.
	MaxStatusWait = 30 * time.Second
	// StatusBuild bounds the live reads of a status read beyond its wait:
	// a read ends within Wait+StatusBuild, plus its ledger reads.
	StatusBuild = observeTimeout
	// readGap is the least time between two reads of the ledger by one
	// waiting call.
	readGap = 250 * time.Millisecond
	// statusRebuild is how often a waiting read builds the snapshot even
	// when the mark has not moved, for what the ledger does not record: a
	// waiter that fell silent, a session status or name that only a live
	// read sees, a task's latest activity line.
	statusRebuild = 5 * time.Second
	// statusTitle bounds a task's title, in runes.
	statusTitle = 80
	// statusLine bounds a task's latest activity line, in bytes.
	statusLine = 240
)

// Workspace kinds of a status snapshot.
const (
	WorkspaceWorktree  = "worktree"
	WorkspaceDirectory = "directory" // a recorded directory workspace
	WorkspaceLocal     = "local"
)

// FinishedUnlisted is StatusWorkspace.Finished when the holder has no session
// row: a session that ended, a one-off originator. No handle has this form.
const FinishedUnlisted = "unlisted"

// Repository kinds of a status snapshot.
const (
	RepositoryGit       = "git"
	RepositoryDirectory = "directory"
)

// StatusRequest asks for the machine's status. Closed adds closed
// contexts. With Since (the revision of a snapshot the caller has) and
// Wait, the read returns when the snapshot's revision differs from Since,
// or after Wait with the same revision.
type StatusRequest struct {
	Closed bool
	Since  string
	Wait   time.Duration
	// Usage adds each provider's usage, read again where the last reading is
	// older than UsageFresh; RefreshUsage reads every account at once (the
	// first snapshot only).
	Usage        bool
	RefreshUsage bool
	// Delivery compares Since with the snapshot's delivery cursor
	// (DeliveryCursor) instead of its revision.
	Delivery bool
	// forMachine builds the snapshot another machine views: without paired
	// devices or this machine's own views of machines, so its revision, and a
	// wait on it, follow only what is sent.
	forMachine bool
}

// Status is one snapshot of the machine, shaped as the dashboard's tree:
// repository, workspace, agent, task. States are A2A states; a client maps
// them to display words (internal/display). Revision names the snapshot's
// content: equal revisions are equal snapshots.
type Status struct {
	Revision string `json:"revision"`
	// Run names this run of the daemon, so that a reader knows an answer of an
	// earlier one; outside the revision, and not on another machine's view.
	Run string `json:"run,omitempty"`
	// Commits is the run's count of ledger changes (task.Store.Commits), read
	// before the build: while it stands, so do lists read after this
	// answer. Outside the revision, and not on another machine's view.
	Commits      int64              `json:"commits,omitempty"`
	Repositories []StatusRepository `json:"repositories"`
	Approvals    []StatusApproval   `json:"approvals"`
	// EndedApprovals are the approvals that ended lately, the newest first:
	// how a request that left Approvals was answered. Outside the revision:
	// an end changes Approvals, and an old one leaves here by itself.
	EndedApprovals []StatusEndedApproval `json:"endedApprovals,omitempty"`
	Questions      []StatusQuestion      `json:"questions"`
	Attention      StatusAttention       `json:"attention"`
	// Limits are every recorded provider limit, cleared ones with what cleared
	// them, newest first.
	Limits []LimitView `json:"limits"`
	// Devices are the devices paired within DeviceNew and not revoked, newest
	// first: the pairing notice.
	Devices []StatusDevice `json:"devices,omitempty"`
	// RelayKeys are the device relay keys that wait for the owner's
	// confirmation; like Devices, not on another machine's view.
	RelayKeys []RelayKeyRequest `json:"relayKeys,omitempty"`
	// Connections are the agents' connection requests that wait for
	// the owner (remote-oauth.md), oldest first; not on another machine's
	// view.
	Connections []Connection `json:"connections,omitempty"`
	// ConnectedHidden counts the connected agents' handles hidden from the
	// tree.
	ConnectedHidden int `json:"connectedHidden,omitempty"`
	// CloudURL is the connector URL an agent is given (the public
	// route's MCP endpoint) while the cloud ingress serves; not on
	// another machine's view.
	CloudURL string `json:"cloudURL,omitempty"`
	// Usage is each provider account's usage, only when the read asks for it.
	Usage []UsageView `json:"usage,omitempty"`
	// DoneToday counts the work done since this daemon's local midnight
	//; left out when none.
	DoneToday  int      `json:"doneToday,omitempty"`
	NotCovered []string `json:"notCovered,omitempty"`
	// TasksLeftOut counts the tasks this snapshot leaves out, also named in
	// NotCovered: past the task window, or live with no agent shown. A
	// reader that compares snapshots row by row treats a snapshot with any
	// as cut.
	TasksLeftOut int `json:"tasksLeftOut,omitempty"`
	// NotShown counts what a reader with a byte bound left out of this answer
	// to fit it (FitStatus); nil when nothing was left out, and always nil in
	// the owner's own status.
	NotShown *StatusNotShown `json:"notShown,omitempty"`
	// Complete says nothing was left out of this snapshot: no agent past
	// the roster's cap, no task past the task window or without its agent
	// (TasksLeftOut), and no byte-bound cut (FitStatus clears it). Absent
	// is not complete. A reader that claims something happened (a row
	// left, a task was canceled, an agent closed) from two snapshots
	// needs it on the later one.
	Complete bool `json:"complete,omitempty"`
	// Unlisted links each notCovered text that says a harness home could not be
	// listed to the shown sessions of that home whose status is unverifiable.
	Unlisted []StatusUnlisted `json:"unlisted,omitempty"`
	// Machines are the paired machines: agents never read them.
	Machines []MachineView `json:"machines,omitempty"`
	// KeepAwake is the keepAwake setting and whether it is in effect now; left
	// out without a keeper and on another machine's view.
	KeepAwake *awake.View `json:"keepAwake,omitempty"`
	// PortsTaken are the saved ports that another program has; left out on
	// another machine's view.
	PortsTaken []PortTaken `json:"portsTaken,omitempty"`
	// Prewakes counts this machine's pre-wakes by signal, and those work
	// followed within 5 minutes; left out on another machine's view.
	Prewakes map[string]host.PrewakeCount `json:"prewakes,omitempty"`
	// Tables are this Cuejack's tables; left out without the Tables runtime and
	// on another machine's view.
	Tables *StatusTables `json:"tables,omitempty"`
}

// StatusUnlisted is one notCovered line that says homes could not be listed, as
// typed data. The sentence is only in notCovered.
type StatusUnlisted struct {
	Line       int      `json:"line"`
	Harness    string   `json:"harness"`
	Places     []string `json:"places"`
	MorePlaces int      `json:"morePlaces,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Handles    []string `json:"handles"`
}

// StatusRepository is the git common dir its workspaces share (the roster's
// repository key); "" holds agents with no known directory.
type StatusRepository struct {
	Repository string `json:"repository"`
	// Kind is git when the repository key is a Git directory or a worktree
	// workspace is in it, directory for a plain directory, and left out with no
	// key.
	Kind       string            `json:"kind,omitempty"`
	Workspaces []StatusWorkspace `json:"workspaces"`
}

// StatusWorkspace is a worktree (the ledger's workspace record, which
// Cuejack created and cleans up) or a local directory (an existing checkout
// or directory where an agent works; Cuejack never creates or removes it).
type StatusWorkspace struct {
	Kind string `json:"kind"`
	// Lobby holds sessions outside git and explicit workspaces, and no
	// directory that is in the project of its tasks' originator.
	Lobby bool `json:"lobby,omitempty"`
	// ID, Name, State, Detail and UsedBy are a worktree's: UsedBy names the
	// executors whose open contexts work in it.
	ID    string `json:"workspaceId,omitempty"`
	Name  string `json:"name,omitempty"`
	Title string `json:"title,omitempty"`
	// Seq is a worktree's place in creation order (the ledger's row);
	// it never changes, and a removed worktree's is never reused.
	Seq    int64    `json:"seq,omitempty"`
	Path   string   `json:"path"`
	Branch string   `json:"branch,omitempty"`
	State  string   `json:"state,omitempty"`
	Detail string   `json:"detail,omitempty"`
	UsedBy []string `json:"usedBy,omitempty"`
	// Missing marks a local directory that does not exist now.
	Missing bool `json:"missing,omitempty"`
	// InMain is a local or directory row's place in its repository's main
	// checkout, read by this daemon on its own machine: "." for the checkout
	// itself, else the path below it; left out when the row is not in it.
	InMain string        `json:"inMain,omitempty"`
	Agents []StatusAgent `json:"agents"`
	// Chain is a worktree's or directory workspace's tasks in delegation order,
	// the newest task.ChainLimit (ChainMore counts the others), and Rounds
	// every report with a verdict of a task there. ChainVerdicts counts the
	// verdicts of the tasks ChainMore leaves out, so the retained tasks' round
	// labels stay absolute.
	Chain         []StatusLink `json:"chain,omitempty"`
	ChainMore     int          `json:"chainMore,omitempty"`
	ChainVerdicts int          `json:"chainVerdicts,omitempty"`
	Rounds        int          `json:"rounds,omitempty"`
	// AtRest says nothing goes on in a worktree or directory workspace. Read
	// before any cut, so a bounded view keeps it.
	AtRest bool `json:"atRest,omitempty"`
	// Finished is the handle of the listed session that holds a workspace
	// without an open task of its own (task.Store.IdleHolders), or
	// FinishedUnlisted. It says nothing about git: whether it can close is
	// Service.Finished.
	Finished string `json:"finished,omitempty"`
	// Swarms are the swarms whose members' executors are in this
	// workspace, each its parent's row with its roster.
	Swarms []StatusSwarm `json:"swarms,omitempty"`
}

// StatusLink is one task of a workspace's chain: Profile is its context's
// profile, the label the owner configured; Reported says its current attempt
// has a report, Verdict that report's verdict.
type StatusLink struct {
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId"`
	Profile   string `json:"profile,omitempty"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Accepted  bool   `json:"accepted,omitempty"`
	Reported  bool   `json:"reported,omitempty"`
	Verdict   string `json:"verdict,omitempty"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// StatusAgent is an attached session, a joined conversation or an
// executor, with its tasks. LastActive is set only when the status is not
// working or waiting-on-user: it is the last trusted observation of an
// agent not seen in a turn now.
type StatusAgent struct {
	InputTimings []string `json:"inputTimings,omitempty"`
	// InputFiles: an owner input to this session may carry files.
	InputFiles bool   `json:"inputFiles,omitempty"`
	Handle     string `json:"handle"`
	// RecordedName is the agent's recorded name and source ("name",
	// "nameSource"; empty without a name): paired machines resolve from this
	// view, so it never carries a shown name. Shown gives the name to show.
	task.RecordedName
	// TaskTitled: an executor's task name is the title its originator gave, not
	// the brief's first line.
	TaskTitled     bool   `json:"taskTitled,omitempty"`
	AutoName       string `json:"autoName,omitempty"`
	Kind           string `json:"kind"`
	Harness        string `json:"harness,omitempty"`
	Surface        string `json:"surface,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	DirectoryLabel string `json:"directoryLabel,omitempty"`
	// Launcher is the app a session was started from.
	Launcher string `json:"launcher,omitempty"`
	Status   string `json:"status"`
	// Holding marks a stopped session past its 24 hours shown only because it
	// holds a live task: agent lists and target lookups, a
	// paired machine's too, leave it out.
	Holding bool `json:"holding,omitempty"`
	// Dormant is a live not-loaded observation, never evidence that it ended.
	Dormant bool `json:"dormant,omitempty"`
	// Background marks an idle session whose host process has a newer load:
	// loaded, but not the one in front.
	Background bool `json:"background,omitempty"`
	// Asleep marks an idle executor whose adapter the host stopped.
	Asleep bool `json:"asleep,omitempty"`
	// Awake says why an idle executor past its sleep window stays awake; never
	// with Asleep.
	Awake *host.AwakeReason `json:"awake,omitempty"`
	// Unbound marks the row of a load before its session: no roster entry, so
	// nothing acts on it.
	Unbound    bool   `json:"unbound,omitempty"`
	Why        string `json:"why,omitempty"`
	LastActive string `json:"lastActive,omitempty"`
	// LastSeen is a session's or joined conversation's latest time the daemon
	// saw it. It says when, never that the session is idle.
	LastSeen string `json:"lastSeen,omitempty"`
	// Step is a working agent's current step, the title of its latest tool
	// call; outside the revision.
	Step string `json:"step,omitempty"`
	// Reply is the last reply, idle or at work. It is what an agent said, so no
	// status document has it: only the phone's view takes it.
	Reply *StatusReply `json:"-"`
	// An executor's context: what runs it and in which mode.
	ContextID      string `json:"contextId,omitempty"`
	Profile        string `json:"profile,omitempty"`
	Provider       string `json:"provider,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	Mode           string `json:"mode,omitempty"`
	HighPermission bool   `json:"highPermission,omitempty"`
	Closed         bool   `json:"closed,omitempty"`
	// Originator is the handle of the session row in this snapshot that
	// delegated an executor's context; empty when that session is not a row
	// here (remote, gone or unknown).
	Originator string `json:"originator,omitempty"`
	// MCP is the era of a session's last calls to the originator server.
	MCP   *StatusMCP   `json:"mcp,omitempty"`
	Tasks []StatusTask `json:"tasks"`
	// Prompts are a session's open prompts, oldest first: while one is open the
	// session waits on its user.
	Prompts []harness.Prompt `json:"prompts,omitempty"`
	// PromptsRevision is the prompt book's revision when Prompts were read, on
	// a session's node.
	PromptsRevision int64 `json:"promptsRevision,omitempty"`
	// PromptsNotShown counts the session's open prompts that a bounded answer
	// left out of Prompts; they stay open.
	PromptsNotShown int `json:"promptsNotShown,omitempty"`
	// OpenTasks counts a dormant, unverifiable or stopped session's originated or
	// executed work, also on a paired machine or outside the task window.
	OpenTasks int `json:"openTasks,omitempty"`
	// Hidden: the owner hid this session; a screen leaves its row out only
	// while nothing waits for it.
	Hidden bool `json:"hidden,omitempty"`
	// ProcessGone: this read saw the session's process gone; it can resume.
	ProcessGone bool `json:"processGone,omitempty"`
	// DaySilent: an unverifiable session's LastSeen is over 24 hours ago.
	DaySilent bool `json:"daySilent,omitempty"`
	// WaitingMessages wait for a dormant, unverifiable or stopped session.
	WaitingMessages int `json:"waitingMessages,omitempty"`
	// WorkUnknown: the read of OpenTasks and WaitingMessages failed.
	WorkUnknown bool `json:"workUnknown,omitempty"`
}

// StatusReply is an agent's last reply as the phone's Home shows it. ID
// is what the agent's conversation calls it: a session's turn, or an
// executor's item; "" when that is not known. At is only its age. Line is its
// first line, plain and at most replyLine characters; "" when the harness does
// not give it.
type StatusReply struct {
	ID   string `json:"id,omitempty"`
	At   string `json:"at,omitempty"`
	Line string `json:"line,omitempty"`
}

// replyLine bounds StatusReply.Line, in characters.
const replyLine = 120

// statusReply is a reply as Home shows it; nil when nothing is known of it.
func statusReply(id, at, text string) *StatusReply {
	r := StatusReply{ID: id, At: at, Line: display.PlainLine(clean(text, 4<<10), replyLine)}
	if r == (StatusReply{}) {
		return nil
	}
	return &r
}

// sessionReply is what a session's plugin says of its last reply.
func sessionReply(r harness.Reply) *StatusReply {
	at := ""
	if !r.At.IsZero() {
		at = r.At.UTC().Format(time.RFC3339Nano)
	}
	return statusReply(r.ID, at, r.Text)
}

// lastReplies keeps the last known reply of each conversation, for the time
// in which it works: in memory only, at most task.MaxRoster of them. The key is
// the conversation's own: the session that serves a row now
// (task.Agent.Session), or an executor's context. A row's handle and its
// originator can pass to another conversation.
type lastReplies struct {
	mu    sync.Mutex
	m     map[string]keptReply
	count int64
}

type keptReply struct {
	StatusReply
	order replyOrder
	count int64 // when it was kept, for the bound
}

// replyOrder is the report that gave a reply: its registration, then its seq.
type replyOrder struct {
	originator       string
	incarnation, seq int64
}

func (o replyOrder) before(p replyOrder) bool {
	return o.originator == p.originator && (o.incarnation < p.incarnation || o.incarnation == p.incarnation && o.seq < p.seq)
}

// keep records r, unless one of a later report is known, and returns the last
// known reply of key; nil for none.
func (l *lastReplies) keep(key string, r *StatusReply, order replyOrder) *StatusReply {
	l.mu.Lock()
	defer l.mu.Unlock()
	last, known := l.m[key]
	if r != nil && key != "" && !(known && order.before(last.order)) {
		if l.m == nil {
			l.m = map[string]keptReply{}
		}
		l.count++
		last, known = keptReply{*r, order, l.count}, true
		l.m[key] = last
		if len(l.m) > task.MaxRoster {
			oldest := key
			for k, v := range l.m {
				if v.count < l.m[oldest].count {
					oldest = k
				}
			}
			delete(l.m, oldest)
		}
	}
	if !known {
		return nil
	}
	return &last.StatusReply
}

// StatusMCP is an originator's MCP era without when it was seen, so a
// call does not change the snapshot.
type StatusMCP struct {
	Era      string `json:"era"`
	Protocol string `json:"protocol,omitempty"`
	Client   string `json:"client,omitempty"`
}

// StatusTask is one task in A2A terms. Title is the task's title, else the
// brief's first line, cut to 80 characters.
type StatusTask struct {
	Plan      *planview.Summary `json:"plan,omitempty"`
	TaskID    string            `json:"taskId"`
	State     string            `json:"state"`
	Reason    string            `json:"reason,omitempty"`
	Accepted  bool              `json:"accepted,omitempty"`
	Title     string            `json:"title"`
	CreatedAt string            `json:"createdAt"`
	UpdatedAt string            `json:"updatedAt"`
	Activity  *StatusLine       `json:"activity,omitempty"`
	// Waiting says why a submitted task waits for its workspace or a working
	// one for the executor's own background work (Background).
	Waiting    string      `json:"waiting,omitempty"`
	Background *Background `json:"background,omitempty"`
	// AskedAt is the time of the task's oldest open ask: the wait reason Home
	// shows with its age.
	AskedAt string `json:"askedAt,omitempty"`
	// Turn is task.TurnEnding while its report is in and its turn still runs.
	Turn string `json:"turn,omitempty"`
	// Sends counts the messages its executor sent with the bridge's send tool;
	// the task view lists them.
	Sends int `json:"sends,omitempty"`
	// Verdict is its current attempt's report's verdict.
	Verdict string `json:"verdict,omitempty"`
	// Wait is why it waits, from ledger facts; WaitKind and WaitOn say what
	// holds a workspace wait (task.WaitQueue and the rest, and the holding
	// task); Queued counts the messages for its next turn.
	Wait     string `json:"wait,omitempty"`
	WaitKind string `json:"waitKind,omitempty"`
	WaitOn   string `json:"waitOn,omitempty"`
	Queued   int    `json:"queued,omitempty"`
	// Unresolved: its current turn has no known end, also after its report:
	// the owner resolves it (OwnerNeeds).
	Unresolved bool `json:"unresolved,omitempty"`
	// Close is, on an unresolved task that was given to another session, its
	// context: no host can resolve it, and the owner's close of it ends it.
	Close string `json:"close,omitempty"`
	// Now is what its current attempt does now; outside the revision, as
	// Activity is.
	Now *StatusLine `json:"now,omitempty"`
	// Swarm, SwarmTitle and Member, on a swarm member's task, are its
	// parent task, the parent's title and the member's name: the group
	// the row belongs to.
	Swarm      string `json:"swarm,omitempty"`
	SwarmTitle string `json:"swarmTitle,omitempty"`
	Member     string `json:"member,omitempty"`
}

// Waits of a status task (StatusTask.Wait).
const (
	WaitWorkspace = "workspace"
	WaitQueued    = "queued"
	WaitStarting  = "starting"
	WaitApproval  = "approval"
	WaitQuestion  = "question"
	WaitInput     = "input"
)

// StatusLine is a task's latest activity line.
type StatusLine struct {
	At   string `json:"at,omitempty"`
	Text string `json:"text"`
}

// StatusApproval is a permission request that awaits a decision, with what
// the owner needs to answer it (approval decide).
type StatusApproval struct {
	ID      string `json:"approvalId"`
	TaskID  string `json:"taskId"`
	Agent   string `json:"agent,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Summary string `json:"summary"`
	// Detail is one line of what the tool call will do.
	Detail    string `json:"detail,omitempty"`
	Escalated bool   `json:"escalated,omitempty"`
	// OwnerOnly: no agent can decide it: escalated, or without both a
	// one-time allow and a one-time reject (the ledger's fact).
	OwnerOnly bool `json:"ownerOnly,omitempty"`
	// AgentAnswers: the agent that answers it (its task's originator) can
	// still do so: a loaded session row of that role has a trusted working,
	// idle or waiting-on-user observation, delivery to it is not held, and
	// the request has waited less than AgentWindow.
	AgentAnswers bool `json:"agentAnswers,omitempty"`
	// Caller is the agent that answers it, by its handle here: who holds its
	// task now. Left out when no row of this status is that agent.
	Caller string `json:"caller,omitempty"`
	// Options are the executor's options as offered.
	Options   []StatusOption `json:"options"`
	CreatedAt string         `json:"createdAt"`
}

// StatusEndedApproval is an approval that no longer waits, with how it stands
// as a digest says it (choice, by, end). Tool and Caller are as StatusApproval's;
// Decider is the agent that decided it, when By is agent and a row of this
// status is that agent.
type StatusEndedApproval struct {
	ID     string `json:"approvalId"`
	TaskID string `json:"taskId"`
	DigestRequest
	Tool    string `json:"tool,omitempty"`
	Caller  string `json:"caller,omitempty"`
	Decider string `json:"decider,omitempty"`
}

// StatusQuestion is an executor's question that awaits an answer (question
// answer); a client reads its form with Question.
type StatusQuestion struct {
	ID        string `json:"questionId"`
	TaskID    string `json:"taskId"`
	Agent     string `json:"agent,omitempty"`
	Mode      string `json:"mode"`
	Summary   string `json:"summary"`
	URL       string `json:"url,omitempty"`
	Escalated bool   `json:"escalated,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// StatusOption is one approval option.
type StatusOption struct {
	ID   string `json:"optionId"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// StatusAttention counts what waits for the owner: approvals to decide,
// tasks with no report, uncertain tasks (owner resolution) and delivered
// results not accepted.
type StatusAttention struct {
	Approvals int `json:"approvals"`
	Questions int `json:"questions"`
	NoReport  int `json:"noReport"`
	Uncertain int `json:"uncertain"`
	Delivered int `json:"delivered"`
	// Prompts counts the shown sessions' open prompts.
	Prompts int `json:"prompts"`
}

// Status reads the whole machine for the owner. With Since and Wait it is
// a long poll: after a commit or a change of memory (revision) it reads the
// mark and builds the snapshot again when that moved, and at least every 5 s for
// what only time or a live read changes; it returns when the revision differs from Since, or at the end
// of Wait with the same revision.
func (s *Service) Status(ctx context.Context, role Role, in StatusRequest) (Status, error) {
	if err := require(role, Owner, "reading the status"); err != nil {
		return Status{}, err
	}
	if in.Wait < 0 || in.Wait > MaxStatusWait {
		return Status{}, fail(InvalidArgument, "wait must be between 0s and 30s")
	}
	// One budget for the whole read: the wait counts from the start, and every
	// snapshot's live reads end by StatusBuild after the wait, so the read ends
	// within Wait+StatusBuild (and the ledger reads around them), inside the
	// route's write deadline.
	end := time.Now().Add(in.Wait + s.statusBuild)
	ctx = withLiveBudget(ctx, end, s.statusBuild)
	in.Usage = in.Usage || in.RefreshUsage
	var out Status
	var from *statusBuild
	st, err := task.Await(ctx, s.store, reads(in.Wait), func(l *task.Look) (Status, bool, error) {
		m, err := s.statusMark(ctx)
		// The last look builds only for a change: the next read builds anyway.
		if err == nil && (from == nil || m != from.mark || !l.Last && time.Since(from.at) >= s.statusRebuild) {
			look, cancel := ctx, context.CancelFunc(func() {})
			if from != nil {
				look, cancel = context.WithDeadline(ctx, end)
			}
			next, b, e := s.status(look, in, m, from == nil)
			late := e != nil && look.Err() != nil && ctx.Err() == nil
			cancel()
			if late {
				return out, true, nil // the read's time is over: its last answer
			}
			out, from, err = next, b, e
			in.RefreshUsage = false
		}
		if err != nil {
			return out, true, err
		}
		l.Again = from.at.Add(s.statusRebuild)
		ident := out.Revision
		if in.Delivery {
			ident = DeliveryCursor(out)
		}
		return out, in.Since == "" || ident != in.Since, nil
	})
	return st, translate(err, messages{})
}

// reads is a call's wait for a commit, at most wait long.
func reads(wait time.Duration) task.Wait {
	return task.Wait{Key: task.WakeCommit, Gap: readGap, Until: time.Now().Add(wait)}
}

func (s *Service) statusMark(ctx context.Context) (string, error) {
	mark, err := s.store.StatusMark(ctx)
	if err != nil {
		return "", translate(err, messages{})
	}
	return mark + "/" + strconv.FormatInt(s.memory.load(), 10) + "/" + strconv.FormatInt(s.prompts.rev.load(), 10), nil
}

// A memoryRevision counts the changes of what the status shows and only the
// daemon's memory holds (MCP uses, views of machines, loads, prompts,
// connection requests), and wakes the waits on the ledger at each.
type memoryRevision struct {
	n    atomic.Int64
	wake func()
}

func (r *memoryRevision) load() int64 {
	if r == nil {
		return 0
	}
	return r.n.Load()
}

// add is one change; a book made outside New has no revision.
func (r *memoryRevision) add() {
	if r != nil {
		r.n.Add(1)
		r.wake()
	}
}

// A statusBuild is one build of what every reader of the status sees: nothing
// that only the owner of this machine may see is in it (ownerStatus adds that
// for each caller).
type statusBuild struct {
	mark    string    // the ledger's and the memory's, read before the build
	commits int64     // the ledger's count, read before it too
	at      time.Time // its start
	done    chan struct{}
	// st is set when done closes. The answers of its scope share its slices, so
	// a reader copies what it changes.
	st  Status
	err error
	// callers wait for it (statusBuilds.mu); the last one that leaves ends it.
	callers int
	end     context.CancelFunc
}

// statusBuilds shares the newest build with the reads that wait in one scope:
// the owner's own, or the paired machines'. No build is in both, so what a
// reader writes into its answer does not reach the other scope.
type statusBuilds struct {
	mu   sync.Mutex
	last *statusBuild
}

// drop gives b to no new caller.
func (c *statusBuilds) drop(b *statusBuild) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == b {
		c.last = nil
	}
}

// leave ends b when its last caller leaves before it is done.
func (c *statusBuilds) leave(b *statusBuild) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b.callers--; b.callers > 0 {
		return
	}
	select {
	case <-b.done:
	default:
		b.end()
		if c.last == b {
			c.last = nil
		}
	}
}

// take gives the newest build when it is of mark and younger than the rebuild
// time, finished or not, else a new one; fresh asks for one that starts now, so
// a read's first answer is never older than the read. A failed or left build is
// given to nobody new. The build runs on no caller's context, with live reads of
// its own whole time, so a caller that leaves ends it only as its last one.
func (s *Service) take(ctx context.Context, c *statusBuilds, mark string, fresh, closed bool) (*statusBuild, error) {
	c.mu.Lock()
	b := c.last
	if fresh || closed || b == nil || b.mark != mark || time.Since(b.at) >= s.statusRebuild {
		b = &statusBuild{mark: mark, commits: s.store.Commits(), at: time.Now(), done: make(chan struct{})}
		if !closed {
			c.last = b
		}
		own, end := context.WithCancel(withLiveBudget(context.WithoutCancel(ctx), b.at.Add(s.statusBuild), s.statusBuild))
		b.end = end
		go func() {
			defer end()
			defer close(b.done)
			defer func() {
				if r := recover(); r != nil {
					b.err = fail(Internal, "Cuejack could not build the status.")
					s.logf("a build of the status panicked: %T: %s", r, strings.Join(strings.Fields(string(debug.Stack())), " "))
				}
				if b.err != nil {
					c.drop(b)
				}
			}()
			b.st, b.err = s.buildStatus(own, closed)
		}()
	}
	b.callers++
	c.mu.Unlock()
	defer c.leave(b)
	select {
	case <-b.done:
		return b, b.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// status is one snapshot as in asks for it, with the build it is of. The usage
// reads start first and run beside the build, within the same budget.
func (s *Service) status(ctx context.Context, in StatusRequest, mark string, fresh bool) (Status, *statusBuild, error) {
	var usage func() []UsageView
	if in.Usage {
		wait, cancel := live(ctx)
		defer cancel()
		views, err := s.readUsage(ctx, in.RefreshUsage)
		if err != nil {
			return Status{}, nil, translate(err, messages{})
		}
		usage = func() []UsageView { return views(wait) }
	}
	c := &s.builds
	if in.forMachine {
		c = &s.machineBuilds
	}
	b, err := s.take(ctx, c, mark, fresh, in.Closed)
	if err != nil {
		return Status{}, nil, err
	}
	out := b.st
	// Each caller's own list: a line that it adds is in no other answer.
	out.NotCovered = slices.Clip(out.NotCovered)
	if !in.forMachine {
		out.Commits = b.commits
		if err := s.ownerStatus(ctx, &out); err != nil {
			return Status{}, nil, err
		}
	}
	if usage != nil {
		out.Usage = usage()
	}
	if out.Revision, err = revision(out); err != nil {
		return Status{}, nil, translate(err, messages{})
	}
	return out, b, nil
}

// ownerStatus adds what only the owner of this machine sees: a paired machine's
// view has none of it.
func (s *Service) ownerStatus(ctx context.Context, out *Status) (err error) {
	if out.Devices, err = s.pairedDevices(ctx, time.Now()); err != nil {
		return err
	}
	if out.RelayKeys, err = s.RelayKeyRequests(ctx, Owner); err != nil {
		return err
	}
	if len(out.RelayKeys) == 0 {
		out.RelayKeys = nil
	}
	if out.Connections = s.waitingConnections(); len(out.Connections) == 0 {
		out.Connections = nil
	}
	out.CloudURL = s.cloudURL
	out.Run, out.Machines, out.PortsTaken = s.run, s.views.list(), s.takenPorts()
	if s.keepAwake != nil {
		v := s.keepAwake()
		out.KeepAwake = &v
	}
	if s.sleepers != nil {
		out.Prewakes = s.sleepers.Prewakes()
	}
	if out.Tables, err = s.statusTables(ctx); err != nil {
		out.NotCovered = append(out.NotCovered, "Cuejack could not read the tables now.")
	}
	return nil
}

// buildStatus builds what every reader sees (statusBuild).
func (s *Service) buildStatus(ctx context.Context, closed bool) (Status, error) {
	pass := harness.NewPass()
	defer pass.Close()
	// Every git read of the snapshot's checkouts (worktree.Checkout runs
	// one only off its plain case) shares one live deadline, from the
	// read's budget. A row whose read runs past it is unknown.
	gitCtx, cancelGit := live(ctx)
	defer cancelGit()
	// A stopped session stays past its 24 hours while it holds a live peer
	// task, also one outside the task window.
	holders, err := s.store.StatusStoppedHolders(ctx, closed)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	holds := map[string]bool{}
	for _, h := range holders {
		holds[h] = true
	}
	list, notCovered, homes, rosterCut, err := s.roster(ctx, pass, closed, holders)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	// An expired stopped session that holds no live task, a left or
	// forgotten session or a hidden connected agent's handle is never shown;
	// a closed context's executor only with closed.
	agents := list[:0:0]
	var contextIDs []string
	holding := map[string]bool{}
	for _, a := range list {
		if a.Kind == task.KindExecutor {
			if !closed && (a.Closed || a.State != task.AgentActive) {
				continue
			}
			contextIDs = append(contextIDs, a.NativeKey)
		} else if a.Kind == task.KindJoined && a.Hidden() {
			continue
		} else if a.State != task.AgentActive && !a.ShowStopped(time.Now()) {
			if !holds[a.Handle] || !a.EndEvidence() {
				continue
			}
			holding[a.Handle] = true
		}
		agents = append(agents, a)
	}
	// Sessions that ran no turn are observed on their own bounded path for
	// their end evidence and never shown.
	hidden, err := s.store.UntriedAgents(ctx, false)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	observed, named, err := s.observeNamed(ctx, pass, withUntried(agents, hidden), false)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	shown := agents[:0]
	for _, a := range agents {
		if fresh, ok := named[a.Handle]; ok {
			a.Name, a.Surface, a.MadeIn = fresh.Name, fresh.Surface, fresh.MadeIn
		}
		// A session this read found stopped stays; other gone entries are hidden.
		if a.Kind != task.KindExecutor && observed[a.Handle].Status == task.StatusGone {
			continue
		}
		shown = append(shown, a)
	}
	agents = shown
	s.watchWaiting(ctx, agents, observed)
	// Open loads: an unbound one shows as its own row, placed by its cwd; a
	// bound one's session may be in the background.
	// Not a load whose host process listed its sessions itself: each has its
	// own row, and one child or one host there serves several windows.
	loads := slices.DeleteFunc(s.loads.open(), func(l openLoad) bool { return l.plugin.ListsLoad(pass, l.address, l.process) })
	behind := background(loads)
	unbound := map[string]openLoad{}
	for _, l := range loads {
		if l.originator != "" {
			continue
		}
		h := loadHandle(l.harness, l.id)
		unbound[h] = l
		agents = append(agents, task.Agent{Handle: h, Kind: task.KindSession, Harness: l.harness, Surface: "cli",
			Cwd: l.cwd, Repository: l.repository, Launcher: l.launcher, Name: task.RecordedName{Name: l.name}, State: task.AgentActive})
		observed[h] = harness.Observation{Status: task.StatusUnverifiable, Why: l.why}
	}
	contexts, err := s.store.StatusContexts(ctx, contextIDs)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	var workspaceIDs []string
	for _, c := range contexts {
		if c.WorkspaceID != "" {
			workspaceIDs = append(workspaceIDs, c.WorkspaceID)
		}
	}
	// A kept workspace removed by hand is recorded as removed, so it is no
	// longer shown (it is only read and recorded, never removed here).
	if _, err := s.store.RecordVanished(ctx, func(w task.Workspace) bool { return worktree.Vanished(w.Repo, w.AdminDir, w.Path, w.Branch) }); err != nil {
		return Status{}, translate(err, messages{})
	}
	workspaces, err := s.store.StatusWorkspaces(ctx, workspaceIDs)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	var chainIDs []string
	for _, w := range workspaces {
		chainIDs = append(chainIDs, w.ID)
	}
	chains, err := s.store.StatusChains(ctx, chainIDs)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	// Without it the status is whole and no finished workspace folds.
	idle, _ := s.store.IdleHolders(ctx)
	tasks, cut, err := s.store.StatusTasks(ctx, closed)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	var live []string
	for _, t := range tasks {
		if t.State == task.Working || t.State == task.InputRequired {
			live = append(live, t.ID)
		}
	}
	nowLines, err := s.store.StatusNow(ctx, live)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	attention, err := s.store.StatusAttention(ctx)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	approvals, moreApprovals, endedApprovals, err := s.store.StatusApprovals(ctx)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	questions, moreQuestions, err := s.store.Questions(ctx, "", 0, false)
	if err != nil {
		return Status{}, translate(err, messages{})
	}

	// Agents, with their tasks: an executor's in its context, a session's
	// in the peer contexts assigned to it.
	replies, err := s.store.StatusReplies(ctx, idleContexts(agents, observed))
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	nodes := make([]StatusAgent, len(agents))
	byContext, byHandle := map[string]int{}, map[string]int{}
	var dormant []string
	for i, a := range agents {
		nodes[i] = s.statusAgent(a, observed[a.Handle], contexts)
		nodes[i].Holding = holding[a.Handle]
		if l, ok := unbound[a.Handle]; ok {
			// Not a roster entry: nothing to claim it may still run.
			nodes[i].Why, nodes[i].LastSeen, nodes[i].Unbound = oneLine(clean(l.why, 512)), l.opened.UTC().Format(time.RFC3339), true
			continue
		}
		nodes[i].Background = behind[a.Originator] && nodes[i].Status == task.StatusIdle
		nodes[i].Asleep = a.Kind == task.KindExecutor && nodes[i].Status == task.StatusIdle && s.sleepers != nil && s.sleepers.Asleep(a.NativeKey)
		nodes[i].Awake = s.awake(a, nodes[i].Status)
		if nodes[i].Asleep {
			nodes[i].Awake = nil
		}
		// Dormant sessions may be hidden, unverifiable and stopped ones fold:
		// all need open work outside the task window.
		if a.Kind == task.KindSession && (nodes[i].Dormant || nodes[i].Status == task.StatusUnverifiable || nodes[i].Status == task.StatusStopped) {
			dormant = append(dormant, a.Handle)
		}
		byHandle[a.Handle] = i
		if a.Kind == task.KindExecutor {
			byContext[a.NativeKey] = i
			var said *StatusReply
			if l, ok := replies[a.NativeKey]; ok {
				said = statusReply(lineItemID(l.Sequence), l.At, l.Text)
			}
			nodes[i].Reply = s.lastReply(a.NativeKey, nodes[i].Status, said, replyOrder{})
		} else {
			nodes[i].Reply = s.lastReply(a.Session, nodes[i].Status, sessionReply(observed[a.Handle].Reply), replyOrder{a.Originator, a.Incarnation, a.ReportSeq})
		}
	}
	// An executor's originator is the session row that delegated its context:
	// matched by binding, so a remote, gone or unknown originator matches no
	// row.
	sessions := map[string]string{}
	for _, a := range agents {
		if a.Kind != task.KindExecutor && a.Originator != "" {
			sessions[a.Originator] = a.Handle
		}
	}
	for i, a := range agents {
		if a.Kind == task.KindExecutor {
			nodes[i].Originator = sessions[contexts[a.NativeKey].Originator]
		}
	}
	// A failed read leaves this work unknown and the rest of the status whole.
	work, err := s.store.StatusWaitingWork(ctx, dormant)
	for _, handle := range dormant {
		nodes[byHandle[handle]].waits(work[handle], err != nil)
	}
	taskAgent := map[string]string{}
	unplaced := 0
	var parents []task.StatusTask
	for _, t := range tasks {
		i, ok := byContext[t.ContextID]
		if t.Assignee != "" {
			i, ok = byHandle[t.Assignee]
		}
		if !ok {
			// A swarm's parent has no agent: it is its own row in its
			// members' workspace (statusSwarms).
			if t.Parent {
				parents = append(parents, t)
				continue
			}
			// An ended task of an agent not shown is left out: the task
			// commands still read it.
			if t.Live {
				unplaced++
			}
			continue
		}
		st := statusTask(t)
		st.Now = nowLine(nowLines[t.ID])
		nodes[i].Tasks = append(nodes[i].Tasks, st)
		taskAgent[t.ID] = nodes[i].Handle
	}

	// Workspaces: an executor's worktree by its context; any other agent's
	// directory by the checkout that holds its cwd, which is a worktree when
	// that checkout is one.
	type place struct{ repository, key string }
	repoOf := map[place]*StatusWorkspace{}
	var order []place
	worktrees := map[string]place{}
	byPath := map[string]string{}
	explicitPaths := map[string]bool{}
	for _, w := range workspaces {
		k := place{key: "wsp:" + w.ID}
		kind := WorkspaceWorktree
		if w.Kind == task.DirectoryKind {
			kind = WorkspaceDirectory
		}
		node := &StatusWorkspace{Kind: kind, ID: w.ID, Name: w.Name, Seq: w.Seq, Path: w.Path, Branch: w.Branch, State: w.State,
			Title: w.Title, Detail: oneLine(clean(w.Detail, 512)), Agents: []StatusAgent{}, ChainMore: chains.More[w.ID],
			ChainVerdicts: chains.Before[w.ID], Rounds: chains.Rounds[w.ID]}
		for _, t := range chains.Tasks[w.ID] {
			node.Chain = append(node.Chain, statusLink(t))
		}
		if node.Title == "" {
			node.Title = w.FirstTitle
		}
		if node.Title == "" {
			node.Title = Title(w.Brief)
		}
		for _, c := range w.Contexts {
			if i, ok := byContext[c]; ok {
				node.UsedBy = append(node.UsedBy, nodes[i].Handle)
			}
		}
		repoOf[k], worktrees[w.ID] = node, k
		order = append(order, k)
		// A directory workspace is a directory others may use too: an agent
		// whose checkout is its path works in it, so the directory is one node.
		// The first record at a path keeps it.
		if w.State != task.WorkspaceRemoved {
			explicitPaths[w.Path] = true
			if _, taken := byPath[w.Path]; !taken {
				byPath[w.Path] = w.ID
			}
		}
	}
	// One observation per physical path for the whole snapshot, unknown
	// included: local rows, the directory row an agent joins and every
	// main-checkout mark read it, never a second look.
	checkouts := worktree.NewCheckouts(gitCtx)
	type checkout struct {
		path, branch, rel string
		missing, git      bool
		obs               worktree.Observation
	}
	localGit := map[place]bool{}
	localCheckout := map[place]checkout{}
	repository := map[place]string{}
	sessionPlace := map[string]place{}
	for i, a := range agents {
		var k place
		if c, ok := contexts[a.NativeKey]; ok && a.Kind == task.KindExecutor && c.WorkspaceID != "" {
			if wk, ok := worktrees[c.WorkspaceID]; ok {
				k = wk
			}
		}
		if k.key == "" {
			var co checkout
			if a.Cwd != "" {
				// A checkout git could not tell is no Git evidence and has
				// no branch, as a .git entry that cannot be read.
				co.obs = checkouts.Observe(a.Cwd)
				co.path, co.rel = co.obs.Spelled(a.Cwd)
				co.branch, co.missing = co.obs.Branch, co.obs.Missing
				co.git = co.obs.Err == nil && !co.missing && (worktree.IsGitCheckout(co.obs.Top) || worktree.IsGitDir(co.obs.Top))
			}
			if co.git || explicitPaths[co.path] || explicitPaths[a.Cwd] {
				nodes[i].DirectoryLabel = ""
			}
			if id, ok := byPath[co.path]; ok && co.path != "" {
				k = worktrees[id]
				if n := repoOf[k]; n.Kind == WorkspaceDirectory && n.Branch == "" {
					n.Branch = co.branch
				}
			} else {
				k = place{repository: a.Repository, key: "dir:" + co.path}
				if repoOf[k] == nil {
					repoOf[k] = &StatusWorkspace{Kind: WorkspaceLocal, Path: co.path, Branch: co.branch, Missing: co.missing,
						Lobby: !co.git && !explicitPaths[co.path] && !explicitPaths[a.Cwd], Agents: []StatusAgent{}}
					localGit[k], localCheckout[k] = co.git, co
					order = append(order, k)
				}
			}
		}
		if repoOf[k].Kind != WorkspaceLocal {
			nodes[i].DirectoryLabel = ""
		}
		if a.Kind != task.KindExecutor {
			sessionPlace[a.Handle] = k
		}
		if _, ok := repository[k]; !ok || repository[k] == "" {
			repository[k] = a.Repository
		}
		repoOf[k].Agents = append(repoOf[k].Agents, nodes[i])
	}
	for _, k := range order {
		if n := repoOf[k]; n.Kind == WorkspaceWorktree || n.Kind == WorkspaceDirectory {
			n.AtRest = atRest(n, chains.Open[n.ID])
			if holder, ok := idle[n.ID]; ok {
				n.Finished = cmp.Or(sessions[holder], FinishedUnlisted)
			}
		}
	}
	repoKey := map[place]string{}
	for _, k := range order {
		repo, ok := repository[k]
		if !ok {
			repo = k.repository
		}
		if repoOf[k].Kind != WorkspaceLocal && repo == "" {
			repo = s.repositoryOf(ctx, workspaceRepo(workspaces, repoOf[k].ID))
		}
		repoKey[k] = repo
	}
	parentIDs := make([]string, len(parents))
	for i, t := range parents {
		parentIDs[i] = t.ID
	}
	swarms, err := s.store.SwarmViews(ctx, parentIDs)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	callers := map[string]string{} // a swarm member's handle: its caller's binding
	for _, v := range swarms {
		for _, m := range v.Members {
			if m.Handle != "" {
				callers[m.Handle] = v.Originator
			}
		}
	}
	// A directory outside every repository belongs to the project of its
	// tasks' one originator with a row there, not in Lobby, named by its
	// directory. A swarm in a plain directory has no workspace record: its
	// directory is a Lobby one whose agents are all members.
	for _, k := range order {
		node, originator := repoOf[k], ""
		switch {
		case node.Kind == WorkspaceDirectory && repoKey[k] != "" && !worktree.IsGitDir(repoKey[k]):
			originator = soleOriginator(chains.Tasks[node.ID], func(t task.WorkspaceTask) string { return t.Originator })
		case node.Lobby:
			originator = soleOriginator(node.Agents, func(a StatusAgent) string { return callers[a.Handle] })
		}
		owner, ok := sessionPlace[sessions[originator]]
		if to := repoKey[owner]; ok && to != "" && to != repoKey[k] && !repoOf[owner].Lobby {
			repoKey[k], node.Title, node.Lobby = to, filepath.Base(node.Path), false
		}
	}
	byRepo := map[string]*StatusRepository{}
	for _, k := range order {
		node := repoOf[k]
		repo := repoKey[k]
		r := byRepo[repo]
		if r == nil {
			r = &StatusRepository{Repository: repo}
			if repo != "" {
				r.Kind = RepositoryDirectory
				if node.Kind != WorkspaceLocal && worktree.IsGitDir(repo) {
					r.Kind = RepositoryGit
				}
			}
			byRepo[repo] = r
		}
		if (node.Kind == WorkspaceWorktree || localGit[k]) && repo != "" {
			r.Kind = RepositoryGit
		}
		if node.Kind != WorkspaceWorktree && repo != "" {
			// A row's place comes from its path's one observation.
			if co, ok := localCheckout[k]; ok {
				if co.obs.Main(repo) {
					node.InMain = co.rel
				}
			} else {
				node.InMain = checkouts.InMain(repo, node.Path)
			}
		}
		r.Workspaces = append(r.Workspaces, *node)
	}
	out := Status{Repositories: []StatusRepository{}, Approvals: []StatusApproval{}, Questions: []StatusQuestion{}, NotCovered: notCovered,
		Attention: StatusAttention{Approvals: attention.Approvals, Questions: attention.Questions, NoReport: attention.NoReport, Uncertain: attention.Uncertain, Delivered: attention.Delivered}}
	for _, n := range nodes {
		out.Attention.Prompts += len(n.Prompts)
	}
	for _, r := range byRepo {
		sort.SliceStable(r.Workspaces, func(i, j int) bool {
			a, b := r.Workspaces[i], r.Workspaces[j]
			if a.Kind != b.Kind {
				return a.Kind == WorkspaceWorktree
			}
			return a.Name+"\x00"+a.Path < b.Name+"\x00"+b.Path
		})
		out.Repositories = append(out.Repositories, *r)
	}
	sort.Slice(out.Repositories, func(i, j int) bool {
		a, b := out.Repositories[i].Repository, out.Repositories[j].Repository
		if (a == "") != (b == "") {
			return b == ""
		}
		return a < b
	})
	// A role is live when a session row bound to it has a trusted live
	// observation (before an open prompt shows it waiting on its user) and
	// is loaded. Anything else (gone, stopped, unverifiable, dormant, a
	// connected agent, a machine's link handle, no row) is not evidence that
	// it can answer now.
	liveRoles := map[string]bool{}
	for i, a := range agents {
		if a.Kind == task.KindExecutor || a.Originator == "" || nodes[i].Unbound {
			continue
		}
		o := observed[a.Handle]
		if o.Dormant {
			continue
		}
		switch o.Status {
		case task.StatusWorking, task.StatusIdle, task.StatusWaitingOnUser:
			liveRoles[a.Originator] = true
		}
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	waiting := make([]pending, len(approvals))
	for i, a := range approvals {
		waiting[i] = pending{a.ID, a.CreatedAt}
	}
	ended := s.approvalsSeen.ended(waiting, s.now())
	for _, a := range approvals {
		sa := statusApproval(a, taskAgent[a.TaskID])
		sa.AgentAnswers, _ = s.agentAnswers(a.Originator, liveRoles, settings, ended[a.ID])
		sa.Caller = sessions[a.Originator]
		out.Approvals = append(out.Approvals, sa)
	}
	for _, a := range endedApprovals {
		e := StatusEndedApproval{ID: a.ID, TaskID: a.TaskID, DigestRequest: approvalStands(a), Tool: statusApproval(a, "").Tool, Caller: sessions[a.Originator]}
		if e.By == "agent" {
			e.Decider = sessions[a.DecidedRole]
		}
		out.EndedApprovals = append(out.EndedApprovals, e)
	}
	for _, q := range questions {
		out.Questions = append(out.Questions, StatusQuestion{ID: q.ID, TaskID: q.TaskID, Agent: taskAgent[q.TaskID], Mode: q.Mode,
			Summary: oneLine(clean(q.Message, 512)), URL: oneLine(clean(q.URL, 2048)), Escalated: q.Escalated, CreatedAt: q.CreatedAt})
	}
	members := map[string]StatusAgent{}
	for i, a := range agents {
		if a.Kind == task.KindExecutor {
			members[a.Handle] = nodes[i]
		}
	}
	unplaced += statusSwarms(&out, parents, swarms, sessions, members)
	if out.DoneToday, err = s.doneToday(ctx); err != nil {
		return Status{}, translate(err, messages{})
	}
	limits, err := s.store.Limits(ctx, "")
	if err != nil {
		return Status{}, translate(err, messages{})
	}
	out.Limits = make([]LimitView, len(limits))
	now := time.Now()
	for i, l := range limits {
		out.Limits[i] = wireLimit(l, now)
	}
	if out.ConnectedHidden, err = s.store.HiddenCount(ctx); err != nil {
		return Status{}, translate(err, messages{})
	}
	if cut > 0 {
		out.NotCovered = append(out.NotCovered, fmt.Sprintf("The snapshot shows %d tasks. %d more tasks are left out.", len(tasks), cut))
	}
	if unplaced > 0 {
		out.NotCovered = append(out.NotCovered, fmt.Sprintf("%d tasks are not shown because their agent is not in this snapshot.", unplaced))
	}
	out.TasksLeftOut = cut + unplaced
	out.Complete = out.TasksLeftOut == 0 && !rosterCut
	if moreApprovals {
		out.NotCovered = append(out.NotCovered, "More approvals wait. This snapshot shows the first 100.")
	}
	if moreQuestions {
		out.NotCovered = append(out.NotCovered, "More questions wait. This snapshot shows the first 100.")
	}
	out.Unlisted = unlistedSessions(homes, agents, nodes, s.plugins)
	return out, nil
}

// lastSeen is the latest of what the roster records of a session: its
// trusted observation's last activity, its waiter's last poll, its last
// Cuejack tool call and its registration; "" when none parses.
func lastSeen(a task.Agent, o harness.Observation, use *MCPUse) string {
	latest := o.LastActive
	times := []string{a.SeenAt, a.CreatedAt}
	if use != nil {
		times = append(times, use.SeenAt)
	}
	for _, raw := range times {
		if at, err := time.Parse(time.RFC3339Nano, raw); err == nil && at.After(latest) {
			latest = at
		}
	}
	if latest.IsZero() {
		return ""
	}
	return latest.UTC().Format(time.RFC3339)
}

// revision hashes what of a snapshot counts (counted).
func revision(st Status) (string, error) {
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(counted(st)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:12]), nil
}

// counted is st without what the revision leaves out, and the one place that
// says what that is; every other field counts. It copies each slice whose items
// it changes, so st stays whole. A hint refreshes with the next snapshot, and
// a streaming executor must not change the revision a client waits on.
func counted(st Status) Status {
	st.EndedApprovals, st.Run, st.Commits = nil, "", 0
	// A machine's view counts by its runtime id, revision and
	// reachability, never by its age or the backoff now.
	st.Machines = slices.Clone(st.Machines)
	for i, m := range st.Machines {
		st.Machines[i] = MachineView{Name: m.Name, MachineID: m.MachineID, PairingID: m.PairingID, RuntimeID: m.RuntimeID, Reachable: m.Reachable,
			Reconnecting: m.Reconnecting, Revision: m.Revision}
	}
	st.Repositories = slices.Clone(st.Repositories)
	for i := range st.Repositories {
		workspaces := slices.Clone(st.Repositories[i].Workspaces)
		st.Repositories[i].Workspaces = workspaces
		for j := range workspaces {
			w := &workspaces[j]
			w.Agents = slices.Clone(w.Agents)
			for k := range w.Agents {
				a := &w.Agents[k]
				a.Step = ""
				// lastSeen moves with every waiter poll. A connected agent's
				// is its handle's last contact, which its row shows and which
				// moves at most once a minute: it counts.
				if a.Status != task.StatusConnected {
					a.LastSeen = ""
				}
				a.Tasks = slices.Clone(a.Tasks)
				for l := range a.Tasks {
					a.Tasks[l].Activity, a.Tasks[l].Now = nil, nil
				}
			}
			w.Swarms = slices.Clone(w.Swarms)
			for k := range w.Swarms {
				members := slices.Clone(w.Swarms[k].Members)
				w.Swarms[k].Members = members
				for l := range members {
					members[l].Step = "" // its executor's step
				}
			}
		}
	}
	return st
}

// lastReply is the reply that an agent's row shows: said, what this snapshot
// read of an idle one, else the last known one; none in any other state than
// idle, working and waiting for its user.
func (s *Service) lastReply(key, status string, said *StatusReply, order replyOrder) *StatusReply {
	switch status {
	case task.StatusIdle:
		last := s.replies.keep(key, said, order)
		if said != nil {
			return said
		}
		if last != nil {
			// The newest turn said nothing: a reply without an id is never
			// new, for the conversation's newest turn is not the one that said it.
			last.ID = ""
		}
		return last
	case task.StatusWorking, task.StatusWaitingOnUser:
		return s.replies.keep(key, nil, order)
	}
	return nil
}

// idleContexts are the contexts of the idle executors among agents.
func idleContexts(agents []task.Agent, observed map[string]harness.Observation) []string {
	var out []string
	for _, a := range agents {
		if a.Kind == task.KindExecutor && observed[a.Handle].Status == task.StatusIdle {
			out = append(out, a.NativeKey)
		}
	}
	return out
}

// unlistedSessions links each home the roster read could not list to the shown
// sessions of that plugin and home whose status is unverifiable. agents and
// nodes are in the same order.
func unlistedSessions(homes []unlisted, agents []task.Agent, nodes []StatusAgent, plugins *harness.Registry) []StatusUnlisted {
	var out []StatusUnlisted
	for _, h := range homes {
		u := StatusUnlisted{Line: h.line, Harness: h.plugin, Places: h.places, MorePlaces: h.more, Reason: h.reason, Handles: []string{}}
		if u.Places == nil {
			u.Places = []string{}
		}
		for i, a := range agents {
			if a.Kind != task.KindSession || nodes[i].Status != task.StatusUnverifiable || nodes[i].Dormant {
				continue
			}
			p, ok := plugins.For(a.Originator)
			if !ok || p.Name() != h.plugin {
				continue
			}
			if at, ok := home(a.Address); ok && h.homes[string(at)] {
				u.Handles = append(u.Handles, a.Handle)
			}
		}
		out = append(out, u)
	}
	return out
}

// waits sets the work that waits; the reason of a gone process says it.
func (n *StatusAgent) waits(w task.WaitingWork, unknown bool) {
	n.OpenTasks, n.WaitingMessages, n.WorkUnknown = w.Tasks, w.Messages, unknown
	gone := n.ProcessGone && n.Status == task.StatusUnverifiable
	if gone && w.Tasks > 0 {
		n.Why += " It has " + count(w.Tasks, "open task", "open tasks") + "."
	}
	if gone && w.Messages > 0 {
		n.Why += " " + count(w.Messages, "message waits", "messages wait") + " for it."
	}
}

// whyShown is an observation's reason: an agent not seen now may still run,
// unless its process is gone.
func whyShown(o harness.Observation) string {
	why := oneLine(clean(o.Why, 512))
	if o.Status == task.StatusUnverifiable && !o.ProcessGone {
		why = strings.TrimSpace(why + " " + MayStillRun)
	}
	return why
}

// statusAgent is one agent's node, without its tasks.
func (s *Service) statusAgent(a task.Agent, o harness.Observation, contexts map[string]task.ContextSummary) StatusAgent {
	n := StatusAgent{Handle: a.Handle, AutoName: a.AutoName, Kind: a.Kind, Harness: a.Harness, Surface: a.Surface, Cwd: a.Cwd, Launcher: a.Launcher, Status: o.Status, Dormant: o.Dormant,
		ProcessGone: o.ProcessGone, Why: whyShown(o), Step: currentStep(o), Tasks: []StatusTask{}}
	if plugin, ok := s.plugins.Get(a.Harness); ok {
		if namer, ok := plugin.(harness.NoProjectNamer); ok {
			n.DirectoryLabel = namer.NoProjectLabel(n.Cwd)
		}
	}
	if a.Kind == task.KindSession && !a.Stopped() {
		n.InputTimings = o.InputTimings
		n.InputFiles = len(o.InputTimings) > 0 && s.inputFiles(a)
	}
	// The recorded name, never the shown one: paired machines resolve names
	// from this view; readers show it with Shown.
	n.RecordedName = a.Name
	n.TaskTitled = a.TaskTitled && a.Name.Source == task.NameTask
	// A working agent's last activity is now: it would change every snapshot,
	// and the status already says it. A connected agent's last request is its
	// lastSeen only: it moves with its calls.
	if !o.LastActive.IsZero() && o.Status != task.StatusWorking && o.Status != task.StatusWaitingOnUser && o.Status != task.StatusConnected {
		n.LastActive = o.LastActive.UTC().Format(time.RFC3339)
	}
	use := s.mcp.get(a.Originator)
	if use != nil {
		n.MCP = &StatusMCP{Era: use.Era, Protocol: use.Protocol, Client: use.Client}
	}
	if o.Status == task.StatusConnected {
		// Only its handle's last contact (written at most once a minute): its
		// row's line shows it, so the revision holds it.
		if !o.LastActive.IsZero() {
			n.LastSeen = o.LastActive.UTC().Format(time.RFC3339)
		}
		return n
	}
	if a.Kind != task.KindExecutor {
		n.LastSeen, n.Hidden = lastSeen(a, o, use), a.Hidden()
		// An open prompt is the plugin's own report that the session waits on
		// its user now.
		if a.Kind == task.KindSession && a.Originator != "" {
			n.Prompts, n.PromptsRevision = s.prompts.list(a.Originator)
			if len(n.Prompts) > 0 && n.Status != task.StatusWaitingOnUser {
				n.Status, n.Why, n.LastActive = task.StatusWaitingOnUser, n.Prompts[0].Title, ""
			}
		}
		if at, err := time.Parse(time.RFC3339, n.LastSeen); err == nil && a.Kind == task.KindSession && n.Status == task.StatusUnverifiable {
			n.DaySilent = time.Since(at) > 24*time.Hour
		}
		return n
	}
	n.ContextID, n.Profile, n.Closed = a.NativeKey, a.Profile, a.Closed
	if n.Harness == "" {
		if p, ok := s.profile(a.Profile); ok {
			n.Harness = p.Provider
		}
	}
	if c, ok := contexts[a.NativeKey]; ok {
		n.Provider = c.Provider
		n.Model, n.Effort, n.Mode = contextSetting(c, "model"), contextSetting(c, "thought_level"), contextSetting(c, "mode")
		n.HighPermission = highPermission(c)
	}
	return n
}

// highPermission is whether a context's session runs in a mode that its
// profile names high-permission: one path for the status and the roster.
func highPermission(c task.ContextSummary) bool {
	o := wireOptions(task.OptionFacts{Options: c.Options, Config: c.Config, Launch: c.Launch, InEffect: c.Effective})
	return o != nil && o.HighPermission
}

// contextSetting is a context's model, effort (category thought_level) or
// mode as its task view has it: the setting its session last reported in effect (after an
// adjustment), else the one its launch applied (a failed launch applied
// none), else what it asked for, else its profile's.
func contextSetting(c task.ContextSummary, key string) string {
	if v := c.Effective[key]; v != "" {
		return v
	}
	if l := c.Launch; l != nil && l.Error == "" && l.Effective[key] != "" {
		return l.Effective[key]
	}
	if v := host.Options(c.Options).Values()[key]; v != "" {
		return v
	}
	var p host.Profile
	if json.Unmarshal(c.Config, &p) == nil {
		return host.Options{Model: p.Model, Effort: p.Effort, Mode: p.Mode}.Values()[key]
	}
	return ""
}

func statusTask(t task.StatusTask) StatusTask {
	out := StatusTask{Plan: t.Plan, TaskID: t.ID, State: t.State, Reason: t.Reason, Accepted: t.Accepted, Title: t.Title,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Waiting: t.Waiting, AskedAt: t.AskedAt, Background: wireBackground(t.Background)}
	if line := oneLine(clean(t.Line, statusLine)); line != "" {
		out.Activity = &StatusLine{At: t.LineAt, Text: line}
	}
	if out.Title == "" {
		out.Title = Title(t.Brief)
	}
	out.Turn = t.Turn
	out.Sends = t.Sends
	out.Verdict, out.WaitKind, out.WaitOn, out.Queued = oneLine(clean(t.Verdict, 16)), t.WaitKind, t.WaitOn, t.Queued
	out.Wait = statusWait(t)
	if out.Unresolved = t.Unresolved; t.Unresolved && t.Assignee != "" {
		out.Close = t.ContextID
	}
	out.Swarm, out.Member = t.Swarm, t.Member
	if t.Swarm != "" {
		if out.SwarmTitle = t.SwarmTitle; out.SwarmTitle == "" {
			out.SwarmTitle = Title(t.SwarmBrief)
		}
	}
	return out
}

// statusWait is why a task waits, from its ledger facts.
func statusWait(t task.StatusTask) string {
	switch {
	case t.State == task.Submitted && t.WaitKind != "":
		return WaitWorkspace
	case t.State == task.Submitted:
		return WaitQueued
	case t.State == task.Working && t.Phase == task.PhasePending:
		return WaitStarting
	case t.State == task.InputRequired && t.Reason == task.ReasonApproval:
		return WaitApproval
	case t.State == task.InputRequired && t.Reason == task.ReasonQuestion:
		return WaitQuestion
	case t.Queued > 0 && t.State != task.Working:
		return WaitInput
	}
	return ""
}

// nowLine is a task's current activity from its newest lines.
func nowLine(lines []task.NowLine) *StatusLine {
	var tool *StatusLine
	for _, l := range lines {
		switch l.Kind {
		case "message":
			if text := oneLine(clean(display.FirstLine(l.Text), statusLine)); text != "" {
				return &StatusLine{At: l.At, Text: text}
			}
		case "tool":
			if tool == nil {
				tool = &StatusLine{At: l.At, Text: display.ToolActivity(l.Tool)}
			}
		}
	}
	return tool
}

// NowLines are a task's newest message lines for its page, newest first, else
// its newest tool call's label.
func NowLines(lines []task.NowLine) []StatusLine {
	var out []StatusLine
	for _, l := range lines {
		if l.Kind != "message" {
			continue
		}
		if text := oneLine(clean(display.FirstLine(l.Text), statusLine)); text != "" {
			out = append(out, StatusLine{At: l.At, Text: text})
		}
	}
	if len(out) == 0 {
		if l := nowLine(lines); l != nil {
			out = append(out, *l)
		}
	}
	return out
}

func statusLink(t task.WorkspaceTask) StatusLink {
	out := StatusLink{TaskID: t.ID, ContextID: t.ContextID, Profile: t.Profile, Title: t.Title, State: t.State, Reason: t.Reason,
		Accepted: t.Accepted, Reported: t.Reported, Verdict: oneLine(clean(t.Verdict, 16)), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
	if out.Title == "" {
		out.Title = Title(t.Brief)
	}
	return out
}

// Title is a brief's first line that is not blank, cut to 80 characters.
func Title(brief string) string {
	for _, line := range strings.Split(brief, "\n") {
		line = strings.TrimSpace(clean(line, len(line)))
		if line == "" {
			continue
		}
		if r := []rune(line); len(r) > statusTitle {
			return string(r[:statusTitle-1]) + "…"
		}
		return line
	}
	return ""
}

func statusApproval(a task.Approval, agent string) StatusApproval {
	var call struct {
		Title  string `json:"title"`
		Kind   string `json:"kind"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(a.ToolCall, &call)
	out := StatusApproval{ID: a.ID, TaskID: a.TaskID, Agent: agent, Tool: oneLine(clean(call.Kind, 64)), Summary: oneLine(clean(call.Title, 512)),
		Detail:    strings.TrimSpace(clean(call.Detail, 512)), // a line for each field
		Escalated: a.Escalated, OwnerOnly: a.OwnerOnly, Options: []StatusOption{}, CreatedAt: a.CreatedAt}
	var options []StatusOption
	if json.Unmarshal(a.Options, &options) == nil {
		for _, o := range options {
			out.Options = append(out.Options, StatusOption{ID: o.ID, Name: oneLine(clean(o.Name, 256)), Kind: o.Kind})
		}
	}
	return out
}

// soleOriginator is the originator that of gives every item; "" when there is
// none, several, or an item without one.
func soleOriginator[T any](items []T, of func(T) string) string {
	one := ""
	for i, item := range items {
		o := of(item)
		if i > 0 && o != one {
			return ""
		}
		one = o
	}
	return one
}

func workspaceRepo(list []task.WorkspaceUse, id string) string {
	for _, w := range list {
		if w.ID == id {
			return w.Repo
		}
	}
	return ""
}

// repositoryOf is the repository key (worktree.Repository) of a workspace's
// repository, for a worktree no agent works in now. A repository's key does
// not change, so it is kept for the daemon's lifetime.
func (s *Service) repositoryOf(ctx context.Context, repo string) string {
	if repo == "" {
		return ""
	}
	if key, ok := s.repositories.Load(repo); ok {
		return key.(string)
	}
	key := worktree.Repository(ctx, repo)
	s.repositories.Store(repo, key)
	return key
}

// TaskNow is a task's Now for its page, owner only: the first lines of the
// newest messages of its current attempt, newest first, else its newest tool
// call's neutral label; none for a task with neither.
func (s *Service) TaskNow(ctx context.Context, role Role, id string) ([]StatusLine, error) {
	if err := require(role, Owner, "reading a task's activity"); err != nil {
		return nil, err
	}
	if _, err := s.store.Get(ctx, id); err != nil {
		return nil, translate(err, taskMessages)
	}
	lines, err := s.store.StatusNow(ctx, []string{id})
	if err != nil {
		return nil, translate(err, messages{})
	}
	out := NowLines(lines[id])
	if out == nil {
		out = []StatusLine{}
	}
	return out, nil
}

// DeliveryCursor is what an owner view's stream compares: the revision, and for
// each working or input-required task, its now line (if any) and the minute of
// its latest activity of any kind, the clock source of its row's liveness (a
// thought moves it, though it is never a now line). The revision leaves both
// out, so streaming activity never moves the ledger's semantic revision. Equal
// cursors are equal for everything a Home row shows except the clock, which
// clients run.
func DeliveryCursor(st Status) string {
	h := sha256.New()
	live := false
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if r := a.Reply; r != nil {
					live = true
					fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", a.Handle, r.ID, r.At, r.Line)
				}
				for _, t := range a.Tasks {
					if t.State != task.Working && t.State != task.InputRequired {
						continue
					}
					now, minute := "", ""
					if t.Now != nil {
						now = t.Now.Text
					}
					if t.Activity != nil {
						if at, err := time.Parse(time.RFC3339Nano, t.Activity.At); err == nil {
							minute = at.UTC().Truncate(time.Minute).Format(time.RFC3339)
						}
					}
					if now == "" && minute == "" {
						continue
					}
					live = true
					fmt.Fprintf(h, "%s\x00%s\x00%s\x00", t.TaskID, now, minute)
				}
			}
		}
	}
	if !live {
		return st.Revision
	}
	return st.Revision + "." + hex.EncodeToString(h.Sum(nil)[:6])
}

// Shown is the name to show for the agent and its source.
func (a StatusAgent) Shown() (task.ShownName, string) {
	return task.Shown(a.RecordedName, a.Handle)
}

// shortTitle is the room a status reader with a byte bound gives a task's or a
// workspace's title, in characters: the title bound before titles took
// task.MaxTitle, so such a reader's worst case stays what it was.
const shortTitle = 80

// ShortTitles returns st with every copy of a task title cut to shortTitle
// characters, the last one an ellipsis, for a reader with a byte bound: the
// federation view and the phone. The copies are those the status fills from a
// task's title: the task's own (statusTask), a chain link's (statusLink), a
// workspace's (its delegation's title or first title) and an executor's
// recorded name of source task, which NextAttempt sets from the task's title
// (TaskNamed, up to 128). A name of another source (the owner's, the user's,
// the adapter's) is not a title copy and stays whole. It copies what it
// changes, so st and the ledger keep them whole.
func ShortTitles(st Status) Status {
	cut := func(s string) string {
		if r := []rune(s); len(r) > shortTitle {
			return string(r[:shortTitle-1]) + "…"
		}
		return s
	}
	st.Repositories = slices.Clone(st.Repositories)
	for i := range st.Repositories {
		ws := slices.Clone(st.Repositories[i].Workspaces)
		st.Repositories[i].Workspaces = ws
		for j := range ws {
			ws[j].Title = cut(ws[j].Title)
			ws[j].Chain = slices.Clone(ws[j].Chain)
			for k := range ws[j].Chain {
				ws[j].Chain[k].Title = cut(ws[j].Chain[k].Title)
			}
			ws[j].Agents = slices.Clone(ws[j].Agents)
			for k := range ws[j].Agents {
				if a := &ws[j].Agents[k]; a.RecordedName.Source == task.NameTask {
					a.RecordedName.Name = cut(a.RecordedName.Name)
				}
				tasks := slices.Clone(ws[j].Agents[k].Tasks)
				ws[j].Agents[k].Tasks = tasks
				for l := range tasks {
					tasks[l].Title = cut(tasks[l].Title)
				}
			}
			ws[j].Swarms = slices.Clone(ws[j].Swarms)
			for k := range ws[j].Swarms {
				ws[j].Swarms[k].Title = cut(ws[j].Swarms[k].Title)
			}
		}
	}
	return st
}

// atRest is a card workspace's rest: any other or unknown status of an agent is
// not rest.
func atRest(w *StatusWorkspace, open int) bool {
	if len(w.Chain)+w.ChainMore == 0 || open > 0 {
		return false
	}
	for _, a := range w.Agents {
		switch a.Status {
		case task.StatusIdle, task.StatusGone, task.StatusStopped:
		default:
			return false
		}
	}
	return true
}

// AgentWindow is how long a live originator has to answer a permission
// request it can answer once before the owner is alerted.
const AgentWindow = 3 * time.Minute

// delivers reports whether notices reach the originator: delivery is not
// held by the setting of its plugin, as a poll decides it.
func (s *Service) delivers(settings task.Settings, originator string) bool {
	p, ok := s.plugins.For(originator)
	return ok && settings.Delivers(p.Name())
}

// approvalsSeen keeps, in memory, the end of each pending approval's
// AgentWindow by the monotonic clock: the earliest end any reading gave.
type approvalsSeen struct {
	mu  sync.Mutex
	end map[string]time.Time
}

// pending is one pending approval: its id and the ledger's creation time.
type pending struct{ id, created string }

// ended reports, for each given approval, whether its window has ended at
// wall time now. A reading's end is the window's rest by the ledger age at
// now (0 to AgentWindow; all of it when the creation time cannot be read),
// counted from the monotonic now. The earlier of that and the end kept
// counts, and is kept: a restart starts from the ledger age, and a wall
// clock set back later cannot extend a window or open one that ended. Ids
// not given (no longer pending, or past the status's bounded list) are
// forgotten.
func (a *approvalsSeen) ended(list []pending, now time.Time) map[string]bool {
	return a.read(list, now, true)
}

// peek is ended without keeping anything: a read that must write nothing
// (the session view) sees the same ends and changes none.
func (a *approvalsSeen) peek(list []pending, now time.Time) map[string]bool {
	return a.read(list, now, false)
}

func (a *approvalsSeen) read(list []pending, now time.Time, keep bool) map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	mono := time.Now()
	next := make(map[string]time.Time, len(list))
	out := make(map[string]bool, len(list))
	for _, p := range list {
		rest := AgentWindow
		if at, err := time.Parse(time.RFC3339Nano, p.created); err == nil {
			rest = min(max(AgentWindow-now.Sub(at), 0), AgentWindow)
		}
		end := mono.Add(rest)
		if kept, ok := a.end[p.id]; ok && kept.Before(end) {
			end = kept
		}
		next[p.id] = end
		out[p.id] = !mono.Before(end)
	}
	if keep {
		a.end = next
	}
	return out
}
