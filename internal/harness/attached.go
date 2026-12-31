package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"time"
)

// The attached capability: the owner runs the session (a terminal or a
// desktop app); Cuejack binds its MCP calls (bind.go) and delivers notice
// digests to it. A plugin delivers in one of two ways. A push plugin
// delivers each digest into the session and confirms its receipt; the
// dispatcher (internal/delivery) drives it. A pull plugin's session runs its
// own waiter, which fetches digests and acknowledges them through the agent
// socket. Either way only an explicit acknowledgement, never a send, counts
// as delivery. An originator id "<name>:<native id>" belongs to the attached
// plugin of that name; an originator with no plugin (an explicit id) reads
// its notices itself. Push, turns and modes are the wake layer: optional per
// plugin and replaceable.

// Kind is how a plugin's digests reach a session.
type Kind string

const (
	// Push: the plugin delivers each digest into the session and confirms
	// its receipt.
	Push Kind = "push"
	// Pull: the session's own waiter fetches each digest and acknowledges it.
	Pull Kind = "pull"
)

// Attached is a plugin whose sessions the owner runs: it delivers to the
// originators bound under its name.
type Attached interface {
	Plugin
	Kind() Kind
	// CheckAddress validates the delivery address a session registers (a
	// JSON object); the error text is shown to the caller.
	CheckAddress(address json.RawMessage) error
}

// Target is one originator a push plugin delivers to.
type Target struct {
	// Originator is the full binding, such as "codex:<thread id>".
	Originator string
	// Native is the binding after the plugin's prefix.
	Native string
	// Address is what the session registered; empty when it never did.
	Address json.RawMessage
	// Report is what the session's own driver last reported of its turns
	// (a pull session's Mod), from its current connection only; empty
	// otherwise.
	Report json.RawMessage
	// Silent marks a pull session whose driver is not live (silent past
	// the waiter timeout, or released): Report is its last, not a current
	// state, and only the plugin's own observation can give a status.
	Silent bool
	// Sighting is what the plugin last returned as Observation.Sighting for
	// this session since its newest waiter registered; empty for none.
	Sighting json.RawMessage
	// Cwd is the session's working directory as it registered; empty when
	// unknown. A Continuations plugin may find the session's records by it.
	Cwd string
	// StateDir is Cuejack's state directory, where integrate installed the
	// plugin's files.
	StateDir string
	// Current, for a Loader's session with an open load, reports whether that
	// open still holds the session; nil without one. Work for the session
	// checks it again before it starts.
	Current func() bool
}

// Delivery is one digest as the session receives it.
type Delivery struct {
	// ID is deterministic for the digest's notices; the session keeps it
	// with the input so a receipt can be confirmed exactly.
	ID   string
	Text string
}

// A Pusher is a push plugin.
type Pusher interface {
	Attached
	// Open connects to the target's session. An error is shown as the
	// originator's status and its notices wait.
	Open(ctx context.Context, t Target) (Session, error)
}

// Session is one connection to a push target.
type Session interface {
	// Ready confirms that the session hosts the target and can take input
	// now; an error says why not, and the notices wait. idle reports that
	// no turn runs now: peer messages (queue delivery) wait for it, while
	// task notices go into a running turn.
	Ready(ctx context.Context) (idle bool, err error)
	// Send submits one delivery. An error wrapping ErrRejected proves the
	// session did not accept it; any other error leaves the outcome
	// unknown, and the digest is never sent again.
	Send(ctx context.Context, d Delivery) error
	// Received reports whether the session holds exactly this delivery.
	Received(ctx context.Context, id string) (bool, error)
	Close()
}

// Moder is a plugin whose sessions take peer messages in delivery modes
// beyond queue (task.DeliverySteer, task.DeliveryInterrupt), bound to a turn
// its Observer reports running. Any other plugin's sessions get queue only.
type Moder interface {
	Modes() []string
}

// Turns is a push Session that can act on one turn of its session, named by
// its id; each call fails with ErrRejected when that turn is not the running
// one, so a stale call never reaches a newer turn.
type Turns interface {
	// Steer puts the delivery into the running turn turnID.
	Steer(ctx context.Context, turnID string, d Delivery) error
	// Interrupt ends the running turn turnID.
	Interrupt(ctx context.Context, turnID string) error
	// TurnStatus reads that turn's status (inProgress, interrupted,
	// completed, ...), "" when the session no longer lists it.
	TurnStatus(ctx context.Context, turnID string) (string, error)
	// RecentTurns reads the statuses of the session's last RecentTurnsLimit
	// turns in one call. Turns are serial, so a turn that is not among them
	// is not in progress.
	RecentTurns(ctx context.Context) (map[string]string, error)
}

// RecentTurnsLimit bounds RecentTurns.
const RecentTurnsLimit = 50

// UserInput is one owner input as a session gets it. Text names every file of
// it by its read-only path. Images are the paths of the pictures among them
// that a harness with native image input also takes as images.
type UserInput struct {
	Text   string
	Images []string
}

// A FileInputter is an attached plugin whose sessions can open a file that an
// owner input's text names by its path. Without it an input takes no files.
type FileInputter interface {
	Attached
	InputFiles()
}

// An Inputter is a push Session that takes the owner's input as its user's
// own (docs/modules/inputs.md): the same structured user input the user's
// typing makes, never an answer to a dialog. The caller has checked Ready
// (no approval or question waits) and recorded that it gives the input,
// and never gives it again.
type Inputter interface {
	// Input gives in to the session as user input under client id id: a
	// new turn at idle, or into the turn that runs. nil means the session
	// took it; an error wrapping ErrRejected proves it did not; any other
	// error leaves the outcome unknown.
	Input(ctx context.Context, id string, in UserInput) error
}

// A Stopper is a push Session that can end its session's running turn for the
// owner, as Esc in its terminal. The caller has recorded that it asks, and
// never asks again.
type Stopper interface {
	// Stop ends turn turnID only if it is the running turn. nil means the
	// session ended it; an error wrapping ErrRejected proves the turn was
	// not stopped (ErrTurnMovedOn when it no longer runs); any other error
	// leaves the outcome unknown.
	Stop(ctx context.Context, turnID string) error
}

// ErrTurnMovedOn: the turn a stop names is not the session's running turn.
// It wraps ErrRejected.
var ErrTurnMovedOn = fmt.Errorf("the turn moved on: %w", ErrRejected)

// ErrOutOfReach: the session runs where Cuejack can neither start nor stop its
// turns, so Open or Ready refuses it. A plugin's error that wraps it says why,
// for agents.
var ErrOutOfReach = errors.New("the session runs where Cuejack cannot start or stop its turns")

// An InputQueuer is a push plugin whose harness keeps its own queue of user
// input, which runs when the session is idle.
type InputQueuer interface {
	Pusher
	// QueueInput adds in under client id id to the session's queue. nil
	// means the harness queued it; an error wrapping ErrRejected proves it
	// did not; any other error leaves the outcome unknown.
	QueueInput(ctx context.Context, t Target, id string, in UserInput) error
}

// ReceiptTurner is a push Session that knows the native turn holding a
// delivery it confirmed (Received): peer task attempts are bound to it.
type ReceiptTurner interface {
	ReceiptTurn(id string) string
}

// Observation is what a plugin observed of one session for the agent roster.
type Observation struct {
	// InputTimings lists owner-input timings this session supports now.
	InputTimings []string

	// Status is task.StatusIdle, StatusWorking, StatusWaitingOnUser or
	// StatusUnverifiable; a plugin never declares a session gone, it gives
	// end evidence (Ended).
	Status string
	// Ended is the harness's own evidence that a pull session ended; Why says
	// which. Absence or silence is never end evidence.
	Ended bool
	// ProcessGone is the plugin's check that the session's sighted process is
	// gone. Alone it ends only a session that has run no turn.
	ProcessGone bool
	// Sighting, when set, is what the plugin saw of the session's own
	// process, at most task.MaxSighting bytes of JSON; the daemon records
	// it and passes it back as Target.Sighting.
	Sighting json.RawMessage
	// Dormant means the harness reports the session is not loaded where
	// Cuejack can observe it. It is not end evidence; status stays unverifiable.
	Dormant bool
	// Why explains an unverifiable status, what the session waits on or, beside
	// idle, why messages do not wake it now. Agents read it too.
	Why string
	// Cwd is where the session runs, when the harness says.
	Cwd string
	// LastActive is when the session last started or ended a turn, as the
	// harness recorded it; zero when unknown. It is shown beside an
	// unverifiable status.
	LastActive time.Time
	// Reply is the session's last reply, while no turn runs; zero when the
	// status read does not have it (capability A22).
	Reply Reply
	// Activity is what the session is doing, when asked for and known.
	Activity *Activity
	// Step is the latest tool call of the turn that runs now, as its
	// activity line shows it, when the plugin has it from what the status
	// read gave (no other read); zero otherwise. A step that costs reads is
	// a Stepper's. It is display text only and never decides the status.
	Step Step
}

// Reply is what a session last said to its user. A plugin gives it only from
// what its status read has anyway (a driver's report, the turn it reads for
// LastActive): it never reads a transcript for it. The service makes the shown
// line of it; a plugin bounds nothing.
type Reply struct {
	// ID is the turn that said it, by the id that the session's conversation
	// gives it (Turn.ID); "" when that is not known.
	ID string
	// At is when that turn ended; zero when that is not known.
	At time.Time
	// Text is the reply; "" when the harness gives only that a turn ended.
	Text string
}

// Activity is what a session is doing: its current or last turn. Text is
// bounded by the plugin; the service bounds and sanitizes it again.
type Activity struct {
	TurnID string `json:"turnId,omitempty"`
	// Running reports a turn in progress; Ended says how the last one ended.
	Running bool   `json:"running"`
	Ended   string `json:"ended,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	// Steps are the turn's latest steps, oldest first, one short line each.
	Steps []string `json:"steps,omitempty"`
	// Text is the turn's last assistant text.
	Text string `json:"text,omitempty"`
	At   string `json:"at,omitempty"`
}

// An Observer reads its plugin's sessions for the agent roster, each from
// its harness's own source (a live read, or what the session reported).
type Observer interface {
	Attached
	// Observe reads the targets' sessions now, keyed by native id. A target
	// missing from the result was not observed. activity asks for what each
	// is doing, beyond its status.
	Observe(ctx context.Context, pass *Pass, targets []Target, activity bool) map[string]Observation
}

// Step is a current step as the session's activity shows it. Line is the very
// line the plugin gives in Activity.Steps for that tool call.
type Step struct {
	Line  string
	Label string
	Ends  []string
}

// A Stepper reads the current steps of working sessions, keyed by native
// id: optional reads the daemon makes only after every status read of a
// request, with what is left of its budget (Pass). A missing step changes
// nothing else.
type Stepper interface {
	Attached
	Steps(ctx context.Context, pass *Pass, targets []Target) map[string]Step
}

// An Enumerator lists the sessions an address hosts, including ones that
// never called Cuejack. Each returned id must have been read successfully at
// that address in this pass, even when a partial listing returns an error.
// For push plugins this proves a delivery address: the roster fills an empty
// originator address after ruling out multiple addresses for that id.
// The daemon is the one whose roster asks.
type Enumerator interface {
	Attached
	Enumerate(ctx context.Context, pass *Pass, address json.RawMessage, daemon Daemon) ([]string, error)
	// Place is where an address lists sessions, as a person reads it: a path,
	// not the address's JSON. A text that says a place could not be listed
	// names it so.
	Place(address json.RawMessage) string
}

// A Gap is an Enumerate error that also gives a short reason, at most 80
// bytes, for a list a person reads.
type Gap interface {
	error
	Short() string
}

// Daemon is what a plugin knows of the daemon that reads it: its state
// directory and its binary, absolute; empty when unknown.
type Daemon struct {
	StateDir, Binary string
}

// SameBinary reports whether two command paths name the same cuejack
// binary: equal as written, or equal once their links are resolved, so a
// ~/.local/bin/cuejack link and the executable it leads to are one binary.
// Only clean absolute paths are resolved; any other path, and one that
// does not resolve, compares as written.
func SameBinary(a, b string) bool {
	if a == b {
		return true
	}
	for _, p := range []string{a, b} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return false
		}
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// A Namer reads the display name a harness gives a session and where it
// came from; a zero Name for none. A name is shown, never used as an
// identity.
type Namer interface {
	Attached
	SessionName(ctx context.Context, pass *Pass, t Target) (Name, error)
}

// MadeIn is where a session was made, from the harness's own record of the
// client that made it: Raw is that record as the harness keeps it, Surface the
// integration (a Surfaced surface name) it maps to. It is not where the session
// runs now: a session can move between the surfaces of its harness.
type MadeIn struct {
	Surface string
	Raw     string
}

// A MadeInReader reads where a session was made, for a plugin whose sessions do
// not report their surface at registration. The daemon asks until it recorded
// an answer, then never again; an error records nothing.
type MadeInReader interface {
	Attached
	MadeIn(ctx context.Context, pass *Pass, t Target) (MadeIn, error)
}

// A TurnGate's sessions are listed only after they run a turn: Turned says
// whether a report of its driver shows a turn the session ran, or a name that
// the user gave this session, which counts as one, and what the session said
// last when no turn runs (zero without an answer).
type TurnGate interface {
	Attached
	Turned(report json.RawMessage) (bool, Reply)
}

// Sources of a session's name, best first: the user named the session
// (NameUser), the harness titled it on its own (NameAuto), or the name is
// a preview of its first prompt (NamePreview). A UI may dim a name that is
// not the user's; it never makes one up.
const (
	NameUser    = "user"
	NameAuto    = "auto"
	NamePreview = "preview"
)

// Name is a session's display name and its source; both empty for none.
type Name struct {
	Text   string
	Source string
}

// OpenedNamePrefix starts the launch name Cuejack gave the sessions it ran
// in hosted terminals (removed). Such sessions outlive the
// removal, and that name is not the agent's: the roster never records it.
const OpenedNamePrefix = "cuejack · "

// A Pass is one roster request's shared state across the calls it makes
// to plugins (Enumerate, Observe, SessionName): a plugin keeps there what
// it reads, and its budget for the request, so one request never reads a
// session twice nor beyond its bound. Close releases what plugins opened.
type Pass struct {
	mu     sync.Mutex
	values map[string]any
}

func NewPass() *Pass { return &Pass{values: map[string]any{}} }

// Get returns the value under key, made by create on first use.
func (p *Pass) Get(key string, create func() any) any {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.values[key]
	if !ok {
		v = create()
		p.values[key] = v
	}
	return v
}

// Close closes every value that is an io.Closer.
func (p *Pass) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range p.values {
		if c, ok := v.(io.Closer); ok {
			c.Close()
		}
	}
	p.values = map[string]any{}
}

// ErrRejected marks a send the session proved it did not accept.
var ErrRejected = errors.New("the session rejected the delivery")

// A ClientRecognizer knows the MCP clients of its harness that join without
// binding on their own (the join mode), by the name in their clientInfo.
type ClientRecognizer interface {
	Attached
	// RecognizeClient returns the client part of a joined handle and whether
	// the client is a desktop app, for a clientInfo name of its harness; ok
	// is false for any other name.
	RecognizeClient(name string) (client string, desktop, ok bool)
}

// Hook events a session's own hooks report: a turn start, a turn's end and a
// finished tool call hand notices; the others report state only.
const (
	HookPromptSubmit = "UserPromptSubmit"
	HookStop         = "Stop"
	HookSessionStart = "SessionStart"
	HookInterrupt    = "Interrupt"
	HookPermission   = "PermissionRequest"
	// HookPostToolUse runs after each tool call of a turn.
	HookPostToolUse = "PostToolUse"
)

// A Ringer is a push plugin that can wake a session it cannot push into, so
// that the session's own hooks take the pending notices in the turn the
// wake starts (codex: one fixed thread/queue/add text). The dispatcher calls
// Ring only while notices are pending and delivery is allowed, with the
// Open or Ready error and the sequence of the newest pending notice. Ring
// decides whether that error is a case it wakes, wakes at most once for the
// same newest notice, and returns the status to show in place of the error.
type Ringer interface {
	Pusher
	Ring(ctx context.Context, t Target, cause error, newest int64) string
}

// A Withdrawer is an attached plugin that takes back its own queued wake after
// the session's hook took the notices, or the agent acknowledged the last
// unsent ones itself, so the wake starts no empty turn. The service calls it
// once per handoff or such ack, after the ledger committed it, off the answer
// path; it is best effort and retries nothing.
type Withdrawer interface {
	Attached
	Withdraw(ctx context.Context, t Target) error
}

// NoProjectNamer identifies a harness-owned chat directory without a project.
// Its label is a display hint, used only without Git or explicit-workspace evidence.
type NoProjectNamer interface {
	NoProjectLabel(cwd string) string
}

// TimedInputter gives one persisted owner input with its selected timing.
// It must not change another turn when turnID is no longer current.
type TimedInputter interface {
	InputAt(ctx context.Context, id string, in UserInput, timing, turnID string) error
}

// PullInputModes reads the current driver's declared owner-input support.
// Old drivers expose queue only and never receive a timed control.
type PullInputModes interface {
	InputTimings(t Target) []string
}

// A ToolNamer spells Cuejack's originator tools as its sessions' models call
// them: the name in the harness's own MCP namespace.
type ToolNamer interface {
	// ToolName is the model-visible name of the originator tool tool.
	ToolName(tool string) string
}
