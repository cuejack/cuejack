package host

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/plan"
)

// Journal record types.
const (
	RecHostStarted    = "host_started"
	RecHostStopped    = "host_stopped"
	RecAdapterStarted = "adapter_started"
	RecAdapterReady   = "adapter_ready"
	RecAdapterExited  = "adapter_exited"
	// RecAdapterSleep: the host stops its idle adapter (host-sleep.md);
	// RecSleepStoppedWork: work the adapter began during that stop ended with
	// it.
	RecAdapterSleep     = "adapter_sleep"
	RecSleepStoppedWork = "sleep_stopped_work"
	// RecSleepAborted: a frame came before the sleep's first write; nothing
	// was written and the adapter runs on.
	RecSleepAborted = "sleep_aborted"
	// RecAdapterPrewake: the host starts a sleeping session's adapter before
	// work comes.
	RecAdapterPrewake    = "adapter_prewake"
	RecAdapterOutput     = "adapter_output"
	RecAdapterProcesses  = "adapter_processes"
	RecStopSnapshot      = "stop_snapshot"
	RecSessionCreated    = "session_created"
	RecSessionLoaded     = "session_loaded"
	RecSettingsApplied   = "settings_applied"
	RecSettingsAdjusted  = "settings_adjusted"
	RecSettingsChanged   = "settings_changed"
	RecPromptIntent      = "prompt_intent"
	RecActivity          = "activity"
	RecApprovalRequested = "approval_requested"
	RecApprovalDecided   = "approval_decided"
	RecApprovalWithdrawn = "approval_withdrawn"
	RecApprovalLost      = "approval_lost"
	RecQuestionRequested = "question_requested"
	RecQuestionRefused   = "question_refused"
	RecQuestionAnswered  = "question_answered"
	RecQuestionWithdrawn = "question_withdrawn"
	RecQuestionCompleted = "question_completed"
	RecQuestionLost      = "question_lost"
	RecCancelRequested   = "cancel_requested"
	RecTurnEnd           = "turn_end"
	RecStopEvidence      = "stop_evidence"
	RecIdle              = "idle"
	RecReport            = "report"
	RecRecovery          = "recovery"
	RecClosed            = "closed"
	// RecSessionDeleted and RecSessionKept say what became of the harness
	// session after close: SessionCleanup.
	RecSessionDeleted = "session_deleted"
	RecSessionKept    = "session_kept"
	RecResolved       = "resolved"
	// RecProcessesSettled is the owner's confirmation, at a purge, that the
	// recorded processes no reading can compare stopped.
	RecProcessesSettled = "processes_settled"
	RecPromptCancelled  = "prompt_cancelled"
	RecSend             = "send"
	RecSteerIntent      = "steer_intent"
	RecSteerResult      = "steer_result"
	RecSteerOverdue     = "steer_overdue"
	// RecFollowUpHeld is a followUp the daemon handed over for a running
	// turn; RecFollowUpShown names those a refused report showed.
	RecFollowUpHeld  = "followup_held"
	RecFollowUpShown = "followup_shown"
	RecWakes         = "wakes"
	// RecReportProcesses follows a report: the processes its turn started
	// that still ran.
	RecReportProcesses = "report_processes"
)

// Class says what recovery may do with a step after a crash.
type Class string

const (
	// Observation records a fact; recovery only re-derives state from it.
	Observation Class = "observation"
	// Safe steps may run again: journal read, history load, report import,
	// session setup, settings and cancel.
	Safe Class = "safe"
	// Never steps are not replayed after their intent is durable: prompt send
	// and approval decision. Recovery only observes their outcome.
	Never Class = "never"
)

// Step is one host operation and the record that makes it durable.
type Step struct {
	Name   string
	Class  Class
	Record string // "" for steps that write no record
}

// Steps is the replay-class table, after Pi Durable's per-step replay policy.
var Steps = []Step{
	{"journal read", Safe, ""},
	{"history load", Safe, RecSessionLoaded},
	{"report import", Safe, RecReport},
	{"session setup", Safe, RecSessionCreated},
	{"settings", Safe, RecSettingsApplied},
	{"next-turn adjustment", Safe, RecSettingsAdjusted},
	{"cancel", Safe, RecCancelRequested},
	{"owner resolution", Safe, RecResolved},
	{"owner settlement", Safe, RecProcessesSettled},
	{"cancel before receipt", Safe, RecPromptCancelled},
	{"sibling send", Safe, RecSend},
	{"session delete", Safe, RecSessionDeleted},
	{"prompt send", Never, RecPromptIntent},
	{"approval decision", Never, RecApprovalDecided},
	{"question answer", Never, RecQuestionAnswered},
	{"steer send", Never, RecSteerIntent},
	{"followUp hold", Safe, RecFollowUpHeld},
}

// RecordClasses maps every record type to its class. A record type missing
// here is a programming error (see TestEveryRecordHasAReplayClass).
var RecordClasses = func() map[string]Class {
	m := map[string]Class{}
	for _, r := range []string{RecHostStarted, RecHostStopped, RecAdapterStarted, RecAdapterReady,
		RecAdapterExited, RecAdapterOutput, RecAdapterProcesses, RecStopSnapshot, RecActivity, RecApprovalRequested, RecApprovalWithdrawn,
		RecApprovalLost, RecQuestionRequested, RecQuestionRefused, RecQuestionWithdrawn, RecQuestionCompleted, RecQuestionLost, RecTurnEnd, RecStopEvidence, RecIdle, RecRecovery, RecClosed, RecSteerResult, RecSteerOverdue, RecSettingsChanged, RecWakes, RecReportProcesses, RecSessionKept, RecFollowUpShown, RecAdapterSleep, RecSleepStoppedWork, RecSleepAborted, RecAdapterPrewake} {
		m[r] = Observation
	}
	for _, s := range Steps {
		if s.Record != "" {
			m[s.Record] = s.Class
		}
	}
	return m
}()

// Payloads.
type hostStarted struct {
	Generation int `json:"generation"`
	PID        int `json:"pid"`
	// The host's own group and start time, read by itself at start (empty
	// when ps failed), so a cleanup tool can signal it by verified identity.
	PGID  int    `json:"pgid,omitempty"`
	Start string `json:"start,omitempty"`
}

type adapterStarted struct {
	PID  int      `json:"pid"`
	PGID int      `json:"pgid"`
	Argv []string `json:"argv"`
	// The leader's start (leaderStart), read while it is the host's
	// unreaped child; empty when that failed, and in older journals.
	StartUTC   string `json:"startUtc,omitempty"` // macOS, RFC 3339
	BootID     string `json:"bootId,omitempty"`   // Linux
	StartTicks uint64 `json:"startTicks,omitempty"`
}

func (v *adapterStarted) setStart(s leaderStart) {
	v.BootID, v.StartTicks = s.Boot, s.Ticks
	if !s.UTC.IsZero() {
		v.StartUTC = s.UTC.UTC().Format(time.RFC3339)
	}
}

// adapterLeader is what the journal says of the last adapter's leader.
type adapterLeader struct {
	Start leaderStart // as recorded; zero in older journals
	At    time.Time   // the record's time; zero when the recorded start is unusable
}

// replacedBy reports whether now, the start of the process that has the
// leader's pid, shows another process. A new process cannot get a pid that
// is still a group's id, so then the leader's group ended. Only readings
// that cannot drift are compared: the boot id and start ticks on Linux, the
// UTC start on macOS (with a margin for whole seconds and small clock steps).
// A record without a start compares with its own time (the adapter started
// just before it) on macOS only; else, and on a mismatch, it is the leader.
func (l adapterLeader) replacedBy(now leaderStart) bool {
	switch {
	case l.Start.Boot != "":
		return now.Boot != "" && (now.Boot != l.Start.Boot || now.Ticks != l.Start.Ticks)
	case !l.Start.UTC.IsZero():
		return !now.UTC.IsZero() && now.UTC.After(l.Start.UTC.Add(reuseMargin))
	case !l.At.IsZero():
		return !now.UTC.IsZero() && now.UTC.After(l.At.Add(reuseMargin))
	}
	return false
}

// adapterProcesses records descendants of the running adapter as they appear.
type adapterProcesses struct {
	AdapterPID int    `json:"adapterPid"`
	Procs      []Proc `json:"procs"`
}

// stopSnapshot is the adapter's descendant set taken before a stop signals
// anything, or the fact that the stop cannot verify everything.
type stopSnapshot struct {
	AdapterPID   int    `json:"adapterPid"`
	Procs        []Proc `json:"procs,omitempty"`
	Unverifiable bool   `json:"unverifiable,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

type adapterReady struct {
	ProtocolVersion int                 `json:"protocolVersion"`
	AgentInfo       *acp.Implementation `json:"agentInfo,omitempty"`
	Capabilities    json.RawMessage     `json:"capabilities"`
}

type adapterExited struct {
	PID      int    `json:"pid"`
	Observed string `json:"observed"` // "reaped" by this host or "group-gone" at startup
	Error    string `json:"error,omitempty"`
}

type sessionRecord struct {
	SessionID     string             `json:"sessionId"`
	ConfigOptions []acp.ConfigOption `json:"configOptions,omitempty"`
	Modes         *acp.ModeState     `json:"modes,omitempty"`
	Purpose       string             `json:"purpose,omitempty"`
	// Method is "session/resume" for a session the adapter resumed without a
	// replay; empty for session/load. ResumeError is why a resume failed
	// before the load that followed it.
	Method      string `json:"method,omitempty"`
	ResumeError string `json:"resumeError,omitempty"`
	// LeaveOut is the owner's leave-out list the adapter started with, and
	// LeftOut what its plugin applied of it, each entry it did not apply with
	// the reason; both nil for a provider that takes none. A record from
	// before LeftOut has LeaveOut only.
	LeaveOut *harness.LeaveOut `json:"leaveOut,omitempty"`
	LeftOut  *harness.LeftOut  `json:"leftOut,omitempty"`
}

// sleepStoppedWork is work an adapter began while a sleep stopped it: what
// began first.
type sleepStoppedWork struct {
	Began string `json:"began"`
}

// adapterSleep is the stop of an idle adapter: its pid and since when the
// journal had been still. adapterPrewake is a pre-wake: the signal that asked
// for it.
type adapterPrewake struct {
	Signal string `json:"signal"`
}

type adapterSleep struct {
	PID        int    `json:"pid"`
	QuietSince string `json:"quietSince"`
}

// settingsRecord is a session setup's settings: Applied is what the adapter
// reports in effect afterwards, by category.
type settingsRecord struct {
	// Before is what the adapter reported in effect before the setup set
	// anything (session/new or session/load), so the ledger can tell the
	// settings the setup changed without targeting them.
	Before  map[string]string `json:"before,omitempty"`
	Applied map[string]string `json:"applied"`
	// Unverified lists categories applied without a read-back (set_mode).
	Unverified []string `json:"unverified,omitempty"`
	// TargetSet: the settings the session must hold (the profile's plus
	// adjustments applied so far, with models the adapter resolved) and the
	// origin of each. A failed setup's are not applied.
	TargetSet
	// Deferred lists the targets this setup left to the prompt's pending
	// revision: they are in Targets, not set.
	Deferred []string `json:"deferred,omitempty"`
	// ConfigOptions is the adapter's last answer to set_config_option, when
	// it sent one: a change may alter what else is offered.
	ConfigOptions []acp.ConfigOption `json:"configOptions,omitempty"`
	// Error is why the setup failed; Unmet lists the targets not in effect
	// (those in Unverified are unknown, the rest of Targets held). A failed
	// setup replays only the settings in effect, the baseline its adapter's
	// later state is compared with; its adapter is stopped and no work
	// prompt follows.
	Error string   `json:"error,omitempty"`
	Unmet []string `json:"unmet,omitempty"`
	// Cleared, on success only, maps the speed the setup cleared to the
	// normal tier because the model in effect does not offer the targeted
	// one (setSettings); Targets hold the cleared value.
	Cleared map[string]string `json:"cleared,omitempty"`
}

// settingsAdjusted is a next-turn adjustment applied before a prompt: what
// was requested, the settings the adapter reports in effect afterwards (also
// after a failure, which may have changed some), and why it failed.
type settingsAdjusted struct {
	Revision   int64             `json:"revision"`
	AttemptID  string            `json:"attemptId"`
	Requested  map[string]string `json:"requested"`
	Effective  map[string]string `json:"effective,omitempty"`
	Unverified []string          `json:"unverified,omitempty"`
	Error      string            `json:"error,omitempty"`
	// TargetSet, on success only: the settings the session must hold from
	// now, with their origins.
	TargetSet
	ConfigOptions []acp.ConfigOption `json:"configOptions,omitempty"`
	// Cleared, on success only, as in settingsRecord.
	Cleared map[string]string `json:"cleared,omitempty"`
	// Before is the settings in effect when the host started to apply the
	// revision: the baseline of its side effects.
	Before map[string]string `json:"before,omitempty"`
}

// settingsChanged is a setting the adapter changed by itself (By "harness"):
// the value it reports (Changed), the settings in effect after and those
// unverified, and the options it reported.
type settingsChanged struct {
	By            string             `json:"by"`
	Changed       map[string]string  `json:"changed"`
	Settings      map[string]string  `json:"settings"`
	Unverified    []string           `json:"unverified,omitempty"`
	ConfigOptions []acp.ConfigOption `json:"configOptions,omitempty"`
}

type promptIntent struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	Nonce     string `json:"nonce"`
	Text      string `json:"text"`
	Sent      string `json:"sent"` // the text written to the adapter, with the attempt footer
	// HandInTo is the prompt's (PromptParams.HandInTo).
	HandInTo string `json:"handInTo,omitempty"`
	// Images name the files given natively with the text, in order.
	Images []string `json:"images,omitempty"`
}

type activity struct {
	Plan  *plan.Snapshot `json:"plan,omitempty"`
	Kind  string         `json:"kind"`
	Title *string        `json:"title,omitempty"`
	Text  string         `json:"text,omitempty"`
	// Cont: this text continues the previous record's message.
	Cont     bool             `json:"cont,omitempty"`
	ToolCall *acp.ToolCallRef `json:"toolCall,omitempty"`
	// Input and Output are a tool call's input and output as bounded
	// display text; the Cut counts are the bytes left out.
	Input    string `json:"input,omitempty"`
	InputCut int    `json:"inputCut,omitempty"`
	// Words, Command and CommandCut are as in EntryTool.
	Words      string `json:"words,omitempty"`
	Command    string `json:"command,omitempty"`
	CommandCut int    `json:"commandCut,omitempty"`
	Output     string `json:"output,omitempty"`
	OutputCut  int    `json:"outputCut,omitempty"`
	// OutputCont: Output continues the call's earlier output.
	OutputCont bool `json:"outputCont,omitempty"`
	// OutputDiff is how many bytes at the start of Output are diffs.
	OutputDiff int `json:"outputDiff,omitempty"`
	// Edit is what an edit call changed, on an update of a completed call.
	Edit      *harness.Edit   `json:"edit,omitempty"`
	Raw       json.RawMessage `json:"raw,omitempty"`
	Bytes     int             `json:"bytes,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

type approvalRequested struct {
	ApprovalID string                 `json:"approvalId"`
	RPCID      json.RawMessage        `json:"rpcId"`
	Request    json.RawMessage        `json:"request"` // the request params verbatim
	ToolCall   ApprovalTool           `json:"toolCall"`
	Options    []acp.PermissionOption `json:"options"`
}

type approvalDecided struct {
	ApprovalID string `json:"approvalId"`
	Outcome    string `json:"outcome"`
	OptionID   string `json:"optionId,omitempty"`
	By         string `json:"by"` // link, cancel or policy
}

type approvalRef struct {
	ApprovalID string `json:"approvalId"`
	Reason     string `json:"reason,omitempty"`
}

// questionRequested is a held question (elicitation/create): its params
// verbatim, with the parts the host reads. Secret lists the form's secret
// fields, whose answers are never journaled. OutsideTurn: no turn of this
// adapter was running when it came.
type questionRequested struct {
	QuestionID    string          `json:"questionId"`
	RPCID         json.RawMessage `json:"rpcId"`
	Mode          string          `json:"mode"`
	Message       string          `json:"message"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	URL           string          `json:"url,omitempty"`
	ElicitationID string          `json:"elicitationId,omitempty"`
	Secret        []string        `json:"secret,omitempty"`
	OutsideTurn   bool            `json:"outsideTurn,omitempty"`
	Request       json.RawMessage `json:"request"`
}

// questionRefused is a question outside the ACP form rules or over the size
// bound, answered with a protocol error (invalid params), never held.
type questionRefused struct {
	QuestionID string          `json:"questionId"`
	RPCID      json.RawMessage `json:"rpcId"`
	Mode       string          `json:"mode,omitempty"`
	Message    string          `json:"message,omitempty"`
	Bytes      int             `json:"bytes"`
	Reason     string          `json:"reason"`
}

// questionAnswered is an answer made durable before it is written: by the
// link (an agent or the owner), or cancel. Content has secret values
// replaced (redact.Mark).
type questionAnswered struct {
	QuestionID string          `json:"questionId"`
	Action     string          `json:"action"`
	Content    json.RawMessage `json:"content,omitempty"`
	By         string          `json:"by"`
	// Digest is redact.Digest of the whole answer, so a repeat with
	// another secret value is told apart without keeping the value.
	Digest string `json:"digest,omitempty"`
}

// questionRef ends a question without an answer: withdrawn (by the
// adapter's $/cancel_request) or lost.
// AfterMillis is how long it waited.
type questionRef struct {
	QuestionID  string `json:"questionId"`
	By          string `json:"by,omitempty"`
	Reason      string `json:"reason,omitempty"`
	AfterMillis int64  `json:"afterMillis,omitempty"`
}

type controlIDs struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
}

type turnEnd struct {
	StopReason string `json:"stopReason,omitempty"`
	Error      string `json:"error,omitempty"`
	// HarnessError is the turn's harness error (harnessError), classified
	// before the journal holds the end, so an idle recovered after a restart
	// carries it too. Classified says the host did classify: a turn_end
	// without it (an older host) has no known class.
	HarnessError string `json:"harnessError,omitempty"`
	Classified   bool   `json:"classified,omitempty"`
	// Refused: the provider refused the turn (turnOutcome), with its message
	// as HarnessError when it gave one.
	Refused bool `json:"refused,omitempty"`
	// ToolsFailed counts the tool calls the turn started when every one ended
	// with ACP status failed; 0 otherwise.
	ToolsFailed int `json:"toolsFailed,omitempty"`
	// Limit is the usage, rate or capacity limit the harness ended the turn
	// with (limitOf); RespondedAt, without one, is when the turn last got a
	// model response (respondedAt), RFC 3339. With either, Provider, Account
	// and Model name what it applies to: the profile's provider and harness
	// account (Profile.Account) and the model the adapter reported in effect.
	Limit       *harness.Limit `json:"limit,omitempty"`
	RespondedAt string         `json:"respondedAt,omitempty"`
	// RateLimits are the last rate limit of each type the turn's usage
	// updates carried (the Claude adapter's "_claude/rateLimit", as sent),
	// and RateLimitsAt when the last came, RFC 3339: for the usage table,
	// with Provider and Account.
	RateLimits   json.RawMessage `json:"rateLimits,omitempty"`
	RateLimitsAt string          `json:"rateLimitsAt,omitempty"`
	Provider     string          `json:"provider,omitempty"`
	Account      string          `json:"account,omitempty"`
	Model        string          `json:"model,omitempty"`
	// Home is the home directory the adapter uses: the account's identity,
	// also when Account is the default "".
	Home string `json:"home,omitempty"`
	// Usage is the turn's token usage as the adapter's answer gave it,
	// projected; every end a capturing host writes has it.
	Usage *turnUsage `json:"usage,omitempty"`
}

type stopEvidence struct {
	Kind string `json:"kind"`
}

type idleRecord struct {
	TaskID     string `json:"taskId"`
	AttemptID  string `json:"attemptId"`
	StopReason string `json:"stopReason,omitempty"`
	Error      string `json:"error,omitempty"`
	// Background are the adapter's processes outside its group that ran
	// at the turn end and not at its start; BackgroundUnknown says why
	// they could not be read.
	Background        []Proc `json:"background,omitempty"`
	BackgroundUnknown string `json:"backgroundUnknown,omitempty"`
	// HarnessError is the turn's error, or its last agent message, when it
	// reads as the harness's own (harnessError), as one line.
	HarnessError string `json:"harnessError,omitempty"`
	// Refused is the turn_end's: the provider refused the turn.
	Refused bool `json:"refused,omitempty"`
	// ToolsFailed is the turn_end's.
	ToolsFailed int `json:"toolsFailed,omitempty"`
}

// Report is the executor's structured task_done report, with its optional
// typed fields (outputs.Typed) at the top level.
type Report struct {
	AttemptID string   `json:"attemptId"`
	Outcome   string   `json:"outcome"`
	Summary   string   `json:"summary"`
	Branch    string   `json:"branch,omitempty"`
	Commits   []string `json:"commits,omitempty"`
	Checks    []string `json:"checks,omitempty"`
	Questions []string `json:"questions,omitempty"`
	// Files are the report's files in the session's spool: descriptors
	// only, never bytes.
	Files []files.Spooled `json:"files,omitempty"`
	outputs.Typed
}

// sendRecord is a message the executor sent with the bridge's send tool,
// attributed to the turn that ran when it called. The daemon binds it at
// import; the host only keeps it.
type sendRecord struct {
	Ask       bool   `json:"ask,omitempty"`
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	SendID    string `json:"sendId"`
	To        string `json:"to"`
	Text      string `json:"text"`
	// Files are the send's files in the session's spool (descriptors).
	Files []files.Spooled `json:"files,omitempty"`
}

// steerIntent is a message the host is about to steer into a running turn
// (`_session/steering`), durable before the first byte reaches the adapter.
type steerIntent struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

// steerResult is how a steer ended: SteerSteered, SteerNewTurn,
// SteerQueued (not delivered, with the reason) or SteerUnknown.
type steerResult struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	MessageID string `json:"messageId"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
}

// steerOverdueRecord says that a steer is still open after its turn ended:
// Stage waiting (new turns wait until Deadline, when the host stops the
// adapter) or stopping (the host stops the adapter now).
type steerOverdueRecord struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	MessageID string `json:"messageId"`
	Stage     string `json:"stage"`
	Deadline  string `json:"deadline,omitempty"`
}

// Steer outcomes.
const (
	// SteerPending: the intent is durable and the adapter has not answered.
	SteerPending = "pending"
	// SteerSteered: the adapter took the message into the running turn.
	SteerSteered = "steered"
	// SteerNewTurn: the turn ended before the steer landed, and the adapter
	// started a new turn with the message that no prompt owns.
	SteerNewTurn = "new_turn"
	// SteerQueued: the message was not delivered; it waits for a next turn.
	SteerQueued = "queued"
	// SteerUnknown: the adapter may have taken it; it is never sent again.
	SteerUnknown = "unknown"
)

// followUpHeld is a followUp message the host holds for a running turn. Text
// is the message as the daemon framed it.
type followUpHeld struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

// followUpShown names the held followUps a refused report showed to the
// executor; each is shown once.
type followUpShown struct {
	TaskID     string   `json:"taskId"`
	AttemptID  string   `json:"attemptId"`
	MessageIDs []string `json:"messageIds"`
}

// heldFollowUp is a held followUp and whether a refused report showed it.
type heldFollowUp struct {
	followUpHeld
	Shown bool
}

// reportRecord is a journaled report. Its head mark is the host's own: the
// host replaced whatever the executor sent.
type reportRecord struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	Late      bool   `json:"late"`
	Report    Report `json:"report"`
}

// reportProcesses are the adapter's processes outside its group that ran
// after a report and not at its turn's start.
type reportProcesses struct {
	TaskID     string `json:"taskId"`
	AttemptID  string `json:"attemptId"`
	Background []Proc `json:"background"`
}

// promptCancelled is cancellation evidence for a prompt this host never
// received: that attempt and nonce are refused from then on.
type promptCancelled struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	Nonce     string `json:"nonce"`
}

// resolvedRecord is the owner's verification that an uncertain turn stopped.
type resolvedRecord struct {
	TaskID    string `json:"taskId"`
	AttemptID string `json:"attemptId"`
	Reason    string `json:"reason"`
	// Basis is "verified" when the host checked the turn's processes gone,
	// or "owner-asserted" when they could not all be observed and the owner
	// asserted the stop: owner evidence, not host verification.
	Basis string `json:"basis"`
	// Settled are the turn's recorded processes whose start no reading can
	// compare (Proc.known) and that the owner asserted stopped; the adapter
	// fence no longer waits for them.
	Settled []Proc `json:"settled,omitempty"`
	Group   int    `json:"group,omitempty"` // the adapter group they belong to
}

// processesSettled is RecProcessesSettled: the owner's confirmation that
// Procs, recorded for adapter group Group, stopped.
type processesSettled struct {
	Group  int    `json:"group"`
	Procs  []Proc `json:"procs"`
	Reason string `json:"reason"`
}

// settle drops from the last adapter's recorded descendants each of procs
// that has no comparable start: the owner asserted it stopped. A process
// with a current-form start is never dropped; the fence reads it again.
func (s *State) settle(group int, procs []Proc) {
	if group == 0 || group != s.LastPGID || len(procs) == 0 {
		return
	}
	type id struct {
		pid   int
		start string
	}
	drop := map[id]bool{}
	for _, p := range procs {
		if !p.known() {
			drop[id{p.PID, p.Start}] = true
		}
	}
	var kept []Proc
	for _, p := range s.AdapterProcs {
		if !drop[id{p.PID, p.Start}] {
			kept = append(kept, p)
		}
	}
	s.AdapterProcs = kept
}

// Resolution bases.
const (
	BasisVerified      = "verified"
	BasisOwnerAsserted = "owner-asserted"
)

type recoveryRecord struct {
	Verdict    string   `json:"verdict"` // interrupted or uncertain
	NonceFound bool     `json:"nonceFound"`
	Terminated bool     `json:"terminated"`
	Reason     string   `json:"reason"`
	Activity   []string `json:"activity,omitempty"`
}

// Turn phases.
const (
	PhaseRunning     = "running"
	PhaseCancelling  = "cancelling"
	PhaseDraining    = "draining" // ended after a cancel; awaiting stop evidence
	PhaseEnded       = "ended"
	PhaseCancelled   = "cancelled"
	PhaseInterrupted = "interrupted"
	PhaseUncertain   = "uncertain"
	// PhaseResolved is an uncertain turn the owner verified as stopped.
	PhaseResolved = "resolved"
	// PhaseNeverSent answers a cancel for a prompt this host never received.
	PhaseNeverSent = "never_sent"
)

type Turn struct {
	N         int
	TaskID    string
	AttemptID string
	Nonce     string
	Text      string
	// HandInTo: a swarm member that is not the finalizer; its task_done
	// is refused (PromptParams.HandInTo).
	HandInTo        string
	CancelRequested bool
	Ended           bool
	StopReason      string
	Error           string
	// HarnessError and Classified are the turn_end's (turnEnd).
	HarnessError string
	Classified   bool
	Refused      bool
	ToolsFailed  int
	Terminated   bool
	Verdict      string
	Idle         bool
	ReportSeq    int64
	Activity     []string // bounded tail of summarized activity
	// ExecGroup and ExecProcs are the processes that ran an uncertain turn
	// without termination evidence; owner resolution requires them gone.
	ExecGroup  int
	ExecLeader adapterLeader // as State.LastLeader
	ExecProcs  []Proc
	// ExecUnverifiable: a stop of that adapter could not see or check all of
	// its processes, so an empty or partial ExecProcs proves nothing.
	ExecUnverifiable bool
}

func (t *Turn) Phase() string {
	switch {
	case t.Verdict != "":
		return t.Verdict
	case !t.Ended && t.CancelRequested:
		return PhaseCancelling
	case !t.Ended:
		return PhaseRunning
	case t.CancelRequested && !t.Terminated:
		return PhaseDraining
	case t.CancelRequested:
		return PhaseCancelled
	}
	return PhaseEnded
}

// Blocking reports whether the turn keeps the session from starting another.
func (t *Turn) Blocking() bool {
	switch t.Phase() {
	case PhaseRunning, PhaseCancelling, PhaseDraining, PhaseUncertain:
		return true
	}
	return false
}

type Approval struct {
	ID       string
	Turn     int
	RPCID    json.RawMessage
	ToolCall ApprovalTool
	Options  []acp.PermissionOption
	Request  json.RawMessage
	State    string // pending, decided, withdrawn, lost
	Outcome  string
	OptionID string
	By       string
}

// Question is a held question. State is pending, answered, withdrawn,
// completed (a URL question the adapter said finished), lost or refused.
type Question struct {
	ID            string
	Turn          int
	RPCID         json.RawMessage
	Mode          string
	Message       string
	ToolCallID    string
	URL           string
	ElicitationID string
	Secret        []string
	OutsideTurn   bool
	Request       json.RawMessage
	At            string
	State         string
	Action        string
	Content       json.RawMessage
	Digest        string
	By            string
	Reason        string
}

// State is derived from the journal alone.
type State struct {
	Generation   int
	AdapterPID   int // last started adapter not yet observed gone
	LastPGID     int // process group of the last started adapter
	LastLeader   adapterLeader
	AdapterProcs []Proc // descendants seen of the last started adapter
	// AdapterUnverifiable: a stop of the last adapter could not see or check
	// all of its processes, so its termination can never be proven.
	AdapterUnverifiable bool
	// Asleep: the host stopped its last adapter because it was idle; the next
	// adapter clears it, and so does work the stop ended
	// (RecSleepStoppedWork).
	Asleep bool
	// Prewakes counts the pre-wakes by signal, and those a prompt followed
	// within PrewakeWindow; Prewoke is the last pre-wake while no prompt and
	// no sleep followed it.
	Prewakes map[string]PrewakeCount
	Prewoke  prewoke
	// sleepPrewoke is Prewoke as adapter_sleep found it: a sleep_aborted
	// leaves the same adapter running, so it restores the marker.
	sleepPrewoke prewoke
	ACPSessionID string
	// SessionDeleted: the adapter deleted the harness session.
	SessionDeleted bool
	Capabilities   json.RawMessage
	// AgentInfo is the name and version the adapter last gave at initialize,
	// and AfterStart how it took the session up since the last turn end
	// (harness.AfterLoad, AfterResume; "" for a new session): the next turn
	// end's usage states both.
	AgentInfo  *acp.Implementation
	AfterStart string
	// LeaveOut is the leave-out list of the last session setup; nil when none
	// was journaled.
	LeaveOut      *harness.LeaveOut
	ConfigOptions []acp.ConfigOption
	Modes         *acp.ModeState
	// Settings are those in effect as the adapter last reported them, by
	// config option category; Unverified marks those it could not confirm.
	// Targets are those the session must hold (profile plus applied
	// adjustments), which a new adapter restores; side effects never are.
	Settings   map[string]string
	Unverified map[string]bool
	Targets    TargetSet
	// AdjustRevision is the last next-turn adjustment answered, with
	// AdjustError when it failed and AdjustCleared the speed it cleared
	// for its model.
	AdjustRevision int64
	AdjustError    string
	AdjustCleared  map[string]string
	Turns          []*Turn
	Approvals      map[string]*Approval
	ApprovalOrder  []string
	Questions      map[string]*Question
	QuestionOrder  []string
	Reports        map[string]reportRecord
	// Sends are the journal seqs of the executor's sends, by send id.
	Sends map[string]int64
	// Spooled are the spool files records name, with the record's seq.
	Spooled map[string]int64
	// Steers are the steers of messages, by message id.
	Steers map[string]*steerResult
	// FollowUps are the held followUps, in the order they were held.
	FollowUps []*heldFollowUp
	// CancelledPrompts holds prompts cancelled before receipt, by attempt.
	CancelledPrompts map[string]promptCancelled
	Closed           bool
	// Wakes is the last wakes record (host-wakes.md).
	Wakes SessionWakes
}

func NewState() *State {
	return &State{Approvals: map[string]*Approval{}, Questions: map[string]*Question{}, Reports: map[string]reportRecord{}, CancelledPrompts: map[string]promptCancelled{},
		Unverified: map[string]bool{}, Sends: map[string]int64{}, Spooled: map[string]int64{}, Steers: map[string]*steerResult{}}
}

// FollowUp is the held followUp of message id, or nil.
func (s *State) FollowUp(id string) *heldFollowUp {
	for _, f := range s.FollowUps {
		if f.MessageID == id {
			return f
		}
	}
	return nil
}

func (s *State) Last() *Turn {
	if len(s.Turns) == 0 {
		return nil
	}
	return s.Turns[len(s.Turns)-1]
}

func (s *State) Turn(n int) *Turn {
	if n < 1 || n > len(s.Turns) {
		return nil
	}
	return s.Turns[n-1]
}

func (s *State) ByNonce(nonce string) *Turn {
	for _, t := range s.Turns {
		if t.Nonce == nonce {
			return t
		}
	}
	return nil
}

func (s *State) ByAttempt(attempt string) *Turn {
	for _, t := range s.Turns {
		if t.AttemptID == attempt {
			return t
		}
	}
	return nil
}

// CancelledNonce reports whether a prompt with this nonce was cancelled
// before receipt.
func (s *State) CancelledNonce(nonce string) bool {
	for _, c := range s.CancelledPrompts {
		if c.Nonce == nonce {
			return true
		}
	}
	return false
}

func (s *State) Pending(turn int) []*Approval {
	var out []*Approval
	for _, id := range s.ApprovalOrder {
		if a := s.Approvals[id]; a.State == "pending" && (turn == 0 || a.Turn == turn) {
			out = append(out, a)
		}
	}
	return out
}

// PendingQuestions lists the questions still held, of one turn (0: all).
func (s *State) PendingQuestions(turn int) []*Question {
	var out []*Question
	for _, id := range s.QuestionOrder {
		if q := s.Questions[id]; q.State == "pending" && (turn == 0 || q.Turn == turn) {
			out = append(out, q)
		}
	}
	return out
}

const activityTail = 20

// Apply folds one record into the state. Live appends and startup replay use
// this same function.
func (s *State) Apply(r Record) error {
	if _, ok := RecordClasses[r.Type]; !ok {
		return fmt.Errorf("journal seq %d: unknown record type %q", r.Seq, r.Type)
	}
	decode := func(v any) error {
		if len(r.Data) == 0 {
			return nil
		}
		if err := json.Unmarshal(r.Data, v); err != nil {
			return fmt.Errorf("journal seq %d (%s): %w", r.Seq, r.Type, err)
		}
		return nil
	}
	t := s.Turn(r.Turn)
	switch r.Type {
	case RecHostStarted:
		var v hostStarted
		if err := decode(&v); err != nil {
			return err
		}
		s.Generation = v.Generation
	case RecAdapterStarted:
		var v adapterStarted
		if err := decode(&v); err != nil {
			return err
		}
		s.AdapterPID, s.LastPGID, s.AdapterProcs, s.AdapterUnverifiable = v.PID, v.PGID, nil, false
		s.Asleep = false
		s.LastLeader = adapterLeader{Start: leaderStart{Boot: v.BootID, Ticks: v.StartTicks}}
		if v.StartUTC != "" {
			s.LastLeader.Start.UTC, _ = time.Parse(time.RFC3339, v.StartUTC) // unparsable: nothing to compare
		} else if v.BootID == "" {
			s.LastLeader.At, _ = time.Parse(time.RFC3339Nano, r.At)
		}
	case RecAdapterProcesses:
		var v adapterProcesses
		if err := decode(&v); err != nil {
			return err
		}
		if v.AdapterPID == s.LastPGID {
			s.AdapterProcs = append(s.AdapterProcs, seenAt(v.Procs, r.At)...)
		}
	case RecStopSnapshot:
		var v stopSnapshot
		if err := decode(&v); err != nil {
			return err
		}
		if v.AdapterPID == s.LastPGID {
			s.AdapterProcs = append(s.AdapterProcs, seenAt(v.Procs, r.At)...)
			s.AdapterUnverifiable = s.AdapterUnverifiable || v.Unverifiable
		}
	case RecAdapterSleep:
		s.Asleep, s.sleepPrewoke, s.Prewoke = true, s.Prewoke, prewoke{}
	case RecAdapterPrewake:
		var v adapterPrewake
		if err := decode(&v); err != nil {
			return err
		}
		if s.Prewakes == nil {
			s.Prewakes = map[string]PrewakeCount{}
		}
		c := s.Prewakes[v.Signal]
		c.Count++
		s.Prewakes[v.Signal] = c
		s.Prewoke.Signal = v.Signal
		s.Prewoke.At, _ = time.Parse(time.RFC3339Nano, r.At)
	case RecSleepAborted:
		// Nothing reached the adapter: its pre-wake still stands.
		s.Asleep, s.Prewoke = false, s.sleepPrewoke
	case RecSleepStoppedWork:
		s.Asleep = false
	case RecAdapterExited:
		var v adapterExited
		if err := decode(&v); err != nil {
			return err
		}
		if v.PID == s.AdapterPID {
			s.AdapterPID = 0
		}
	case RecWakes:
		var v SessionWakes
		if err := decode(&v); err != nil {
			return err
		}
		s.Wakes = v
	case RecAdapterReady:
		var v adapterReady
		if err := decode(&v); err != nil {
			return err
		}
		s.Capabilities, s.AgentInfo = v.Capabilities, v.AgentInfo
	case RecSessionCreated, RecSessionLoaded:
		var v sessionRecord
		if err := decode(&v); err != nil {
			return err
		}
		s.ACPSessionID = v.SessionID
		if v.LeaveOut != nil {
			s.LeaveOut = v.LeaveOut
		}
		if r.Type == RecSessionLoaded {
			s.AfterStart = harness.AfterLoad
			if v.Method == acp.MethodSessionResume {
				s.AfterStart = harness.AfterResume
			}
		}
		if v.ConfigOptions != nil {
			s.ConfigOptions = v.ConfigOptions
		}
		if v.Modes != nil {
			s.Modes = v.Modes
		}
	case RecSettingsApplied:
		var v settingsRecord
		if err := decode(&v); err != nil {
			return err
		}
		// A failed setup leaves what the adapter reported in effect, as a
		// failed adjustment does, but no target.
		s.Settings, s.Unverified = v.Applied, map[string]bool{}
		for _, c := range v.Unverified {
			s.Unverified[c] = true
		}
		if v.Error != "" {
			break
		}
		if v.Values != nil {
			s.Targets = v.TargetSet
		}
		if v.ConfigOptions != nil {
			s.ConfigOptions = v.ConfigOptions
		}
	case RecSettingsAdjusted:
		var v settingsAdjusted
		if err := decode(&v); err != nil {
			return err
		}
		if v.Effective != nil {
			s.Settings, s.Unverified = v.Effective, map[string]bool{}
			for _, c := range v.Unverified {
				s.Unverified[c] = true
			}
		}
		if v.Values != nil {
			s.Targets = v.TargetSet
		}
		s.AdjustRevision, s.AdjustError, s.AdjustCleared = v.Revision, v.Error, v.Cleared
		if v.ConfigOptions != nil {
			s.ConfigOptions = v.ConfigOptions
		}
	case RecSettingsChanged:
		var v settingsChanged
		if err := decode(&v); err != nil {
			return err
		}
		s.Settings, s.Unverified = v.Settings, map[string]bool{}
		for _, c := range v.Unverified {
			s.Unverified[c] = true
		}
		if v.ConfigOptions != nil {
			s.ConfigOptions = v.ConfigOptions
		}
	case RecPromptIntent:
		var v promptIntent
		if err := decode(&v); err != nil {
			return err
		}
		if r.Turn != len(s.Turns)+1 {
			return fmt.Errorf("journal seq %d: prompt for turn %d out of order", r.Seq, r.Turn)
		}
		s.Turns = append(s.Turns, &Turn{N: r.Turn, TaskID: v.TaskID, AttemptID: v.AttemptID, Nonce: v.Nonce, Text: v.Text, HandInTo: v.HandInTo})
		if p := s.Prewoke; !p.At.IsZero() {
			if at, err := time.Parse(time.RFC3339Nano, r.At); err == nil && at.Sub(p.At) <= PrewakeWindow {
				c := s.Prewakes[p.Signal]
				c.Used++
				s.Prewakes[p.Signal] = c
			}
			s.Prewoke = prewoke{}
		}
	case RecActivity:
		var v activity
		if err := decode(&v); err != nil {
			return err
		}
		if t != nil {
			t.Activity = append(t.Activity, summarize(v))
			if len(t.Activity) > activityTail {
				t.Activity = t.Activity[len(t.Activity)-activityTail:]
			}
		}
	case RecApprovalRequested:
		var v approvalRequested
		if err := decode(&v); err != nil {
			return err
		}
		s.Approvals[v.ApprovalID] = &Approval{ID: v.ApprovalID, Turn: r.Turn, RPCID: v.RPCID, ToolCall: v.ToolCall, Options: v.Options, Request: v.Request, State: "pending"}
		s.ApprovalOrder = append(s.ApprovalOrder, v.ApprovalID)
	case RecApprovalDecided:
		var v approvalDecided
		if err := decode(&v); err != nil {
			return err
		}
		if a := s.Approvals[v.ApprovalID]; a != nil {
			a.State, a.Outcome, a.OptionID, a.By = "decided", v.Outcome, v.OptionID, v.By
		}
	case RecApprovalWithdrawn, RecApprovalLost:
		var v approvalRef
		if err := decode(&v); err != nil {
			return err
		}
		if a := s.Approvals[v.ApprovalID]; a != nil {
			a.State = map[string]string{RecApprovalWithdrawn: "withdrawn", RecApprovalLost: "lost"}[r.Type]
		}
	case RecQuestionRequested:
		var v questionRequested
		if err := decode(&v); err != nil {
			return err
		}
		s.Questions[v.QuestionID] = &Question{ID: v.QuestionID, Turn: r.Turn, RPCID: v.RPCID, Mode: v.Mode, Message: v.Message, ToolCallID: v.ToolCallID,
			URL: v.URL, ElicitationID: v.ElicitationID, Secret: v.Secret, OutsideTurn: v.OutsideTurn, Request: v.Request, At: r.At, State: "pending"}
		s.QuestionOrder = append(s.QuestionOrder, v.QuestionID)
	case RecQuestionRefused:
		var v questionRefused
		if err := decode(&v); err != nil {
			return err
		}
		s.Questions[v.QuestionID] = &Question{ID: v.QuestionID, Turn: r.Turn, RPCID: v.RPCID, Mode: v.Mode, Message: v.Message, At: r.At,
			State: "refused", Reason: v.Reason}
		s.QuestionOrder = append(s.QuestionOrder, v.QuestionID)
	case RecQuestionAnswered:
		var v questionAnswered
		if err := decode(&v); err != nil {
			return err
		}
		if q := s.Questions[v.QuestionID]; q != nil {
			q.State, q.Action, q.Content, q.By, q.Digest = "answered", v.Action, v.Content, v.By, v.Digest
		}
	case RecQuestionWithdrawn, RecQuestionLost:
		var v questionRef
		if err := decode(&v); err != nil {
			return err
		}
		if q := s.Questions[v.QuestionID]; q != nil {
			q.State = map[string]string{RecQuestionWithdrawn: "withdrawn", RecQuestionLost: "lost"}[r.Type]
			q.By, q.Reason = v.By, v.Reason
		}
	case RecQuestionCompleted:
		var v questionRef
		if err := decode(&v); err != nil {
			return err
		}
		if q := s.Questions[v.QuestionID]; q != nil {
			q.State = "completed"
		}
	case RecCancelRequested:
		if t != nil {
			t.CancelRequested = true
		}
	case RecTurnEnd:
		var v turnEnd
		if err := decode(&v); err != nil {
			return err
		}
		s.AfterStart = "" // the first end after a load or resume is written
		if t != nil {
			t.Ended, t.StopReason, t.Error = true, v.StopReason, v.Error
			t.HarnessError, t.Classified, t.Refused = v.HarnessError, v.Classified, v.Refused
			t.ToolsFailed = v.ToolsFailed
		}
	case RecStopEvidence:
		if t != nil {
			t.Terminated = true
		}
	case RecIdle:
		if t != nil {
			t.Idle = true
		}
	case RecReport:
		var v reportRecord
		if err := decode(&v); err != nil {
			return err
		}
		s.Reports[v.AttemptID] = v
		if t := s.ByAttempt(v.AttemptID); t != nil {
			t.ReportSeq = r.Seq
		}
		for _, f := range v.Report.Files {
			s.Spooled[f.ID] = r.Seq
		}
	case RecSend:
		var v sendRecord
		if err := decode(&v); err != nil {
			return err
		}
		s.Sends[v.SendID] = r.Seq
		for _, f := range v.Files {
			s.Spooled[f.ID] = r.Seq
		}
	case RecSteerIntent:
		var v steerIntent
		if err := decode(&v); err != nil {
			return err
		}
		s.Steers[v.MessageID] = &steerResult{TaskID: v.TaskID, AttemptID: v.AttemptID, MessageID: v.MessageID, Outcome: SteerPending}
	case RecSteerResult:
		var v steerResult
		if err := decode(&v); err != nil {
			return err
		}
		s.Steers[v.MessageID] = &v
	case RecFollowUpHeld:
		var v followUpHeld
		if err := decode(&v); err != nil {
			return err
		}
		s.FollowUps = append(s.FollowUps, &heldFollowUp{followUpHeld: v})
	case RecFollowUpShown:
		var v followUpShown
		if err := decode(&v); err != nil {
			return err
		}
		for _, id := range v.MessageIDs {
			if f := s.FollowUp(id); f != nil && f.AttemptID == v.AttemptID {
				f.Shown = true
			}
		}
	case RecRecovery:
		var v recoveryRecord
		if err := decode(&v); err != nil {
			return err
		}
		if t != nil {
			t.Verdict, t.Terminated = v.Verdict, v.Terminated
			if !v.Terminated {
				// The turn's own adapter: recovery starts another only after
				// termination is proven, so the last adapter ran this turn.
				t.ExecGroup, t.ExecLeader, t.ExecProcs = s.LastPGID, s.LastLeader, append([]Proc(nil), s.AdapterProcs...)
				t.ExecUnverifiable = s.AdapterUnverifiable
			}
		}
	case RecClosed:
		s.Closed = true
	case RecSessionDeleted:
		s.SessionDeleted = true
	case RecPromptCancelled:
		var v promptCancelled
		if err := decode(&v); err != nil {
			return err
		}
		s.CancelledPrompts[v.AttemptID] = v
	case RecResolved:
		var v resolvedRecord
		if err := decode(&v); err != nil {
			return err
		}
		if t != nil && t.Verdict == PhaseUncertain {
			t.Verdict = PhaseResolved
		}
		s.settle(v.Group, v.Settled)
	case RecProcessesSettled:
		var v processesSettled
		if err := decode(&v); err != nil {
			return err
		}
		s.settle(v.Group, v.Procs)
	}
	return nil
}

// seenAt sets Seen of each of procs to the time of the record that holds
// them (an unreadable time leaves it zero: no evidence from it).
func seenAt(procs []Proc, at string) []Proc {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return procs
	}
	out := make([]Proc, len(procs))
	for i, p := range procs {
		p.Seen = t
		out[i] = p
	}
	return out
}
