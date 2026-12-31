package harness

import (
	"encoding/json"
	"time"
)

// Token usage that a session reports itself:
// a joined session's turns, subagents and compactions, which no executor
// turn end holds. The session's integration (a Mod, a hook command) only
// forwards an observation's fields; the daemon keeps the values at the
// plugin's projection and the plugin's decoder maps them into one neutral
// item.

// A UsageReporter is a plugin whose own sessions report token usage items.
type UsageReporter interface {
	Plugin
	// ReportProjection is the projection the daemon keeps of each item an
	// integration forwards. It is the current one; a report states the
	// projection id its sender used, and the decoder reads by that.
	ReportProjection() UsageProjection
	// ReportDeclares is what the items hold, as data: the token kinds,
	// whether an item names its model, and the spend no item holds.
	ReportDeclares() UsageDeclaration
	// DecodeUsageReport reads one item's kept values. ok is false when the
	// item has no identity (no readable key): it is not stored. Values it
	// cannot read are unreadable in the item's usage, never 0.
	DecodeUsageReport(env ReportEnvelope, kept []UsageValue) (item UsageItem, ok bool)
}

// UsageReporterOf returns the plugin whose sessions the session key names
// (its prefix before ":") when it reports usage items.
func (r *Registry) UsageReporterOf(session string) (UsageReporter, bool) {
	p, ok := r.keyed(session).(UsageReporter)
	return p, ok
}

// Report bounds. The byte bounds are measured as the wire encodes the
// value (the service's wireSize).
const (
	// MaxReportBytes bounds a report's tokens body.
	MaxReportBytes = 16 << 10
	// MaxReportItems bounds the items of one report.
	MaxReportItems = 16
	// MaxReportItemBytes bounds one forwarded item. A larger observation
	// is counted as cut, without numbers.
	MaxReportItemBytes = 1 << 10
	// MaxReportKept bounds the values kept of one item.
	MaxReportKept = 64
	// MaxUsageKey bounds an item's key, agent and turn ids.
	MaxUsageKey = 128
)

// ReportEnvelope is what a report states beside its items: the native
// session the items were captured in, the integration that forwarded them
// (its name and version), the harness's version and the projection id
// the sender used.
type ReportEnvelope struct {
	Session        string
	Integration    string
	HarnessVersion string
	Projection     string
}

// UsageItem is one observation a session reported: a delta with its
// identity. Key is the observation's identity in its series (the session);
// a transport repeat of the same key counts once. Two observers of one
// upstream event may give two keys: the item is what was observed, not
// proof of one upstream event. Agent names the subagent ("" for the main
// loop), Turn the turn; At is when it was observed (zero when the item
// does not say). Usage holds its token rows; each row has its use.
type UsageItem struct {
	Key   string
	Agent string
	Turn  string
	At    time.Time
	Usage TurnUsage
}

// Valid reports whether the item's identity fields are within their
// bounds: a key of 1 to MaxUsageKey bytes, agent and turn ids of at most
// that. Its usage is checked apart (TurnUsage.Check).
func (i UsageItem) Valid() bool {
	return i.Key != "" && len(i.Key) <= MaxUsageKey && len(i.Agent) <= MaxUsageKey && len(i.Turn) <= MaxUsageKey
}

// A UsageHook is a UsageReporter whose integration is a hook command: each
// run reads one event from its standard input and publishes at most one
// spool file. The plugin reads the event; the command, which names no
// harness, publishes.
type UsageHook interface {
	UsageReporter
	// ReadUsageHook reads one event: input is what the command read, at
	// most MaxHookInput bytes; over says that there was more. nonce names
	// this run and is the item's key; at is when it ran. ok is false when
	// there is nothing to publish.
	ReadUsageHook(input []byte, over bool, nonce string, at time.Time) (r HookReport, ok bool)
}

// UsageHookCommand is the hidden cuejack command a UsageHook's hook runs,
// with --client and the plugin's name.
const UsageHookCommand = "__usage-hook"

// MaxHookInput bounds the event a hook command reads.
const MaxHookInput = 64 << 10

// HookReport is what one hook run publishes: the session key the event
// names, the integration, and either one forwarded item (at most
// MaxReportItemBytes as the wire encodes it) or, for an observation over
// a bound or one the integration could not keep, a cut with no item.
// Waiter is the load that captured it, for a harness whose sessions
// register waiters ("" for one without); HarnessVersion is the harness's
// version when the event states it. LostAny says the integration lost an
// observation whose session it cannot name: the report then has no
// session, no item and no cut, and the command publishes the spool's loss
// flag that names no series. Home is the harness home the session runs
// in as the event states it, "" when it states none.
type HookReport struct {
	Session        string
	Integration    string
	Waiter         string
	HarnessVersion string
	Home           string
	Item           json.RawMessage
	Cut            bool
	LostAny        bool
}
