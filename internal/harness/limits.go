package harness

import (
	"encoding/json"
	"time"
)

// Limits and failures a hosted adapter reports when it ends a turn on its
// own side (limits.md). The host keeps the turn's evidence and journals one
// neutral Limit; only the plugin knows its adapter's error data and texts.

// Limit kinds. A usage limit lasts until the account's window resets or
// the owner lifts it; a rate limit and a capacity limit are short and end
// on their own.
const (
	LimitUsage    = "usage"
	LimitRate     = "rate"
	LimitCapacity = "capacity"
)

// Limit scopes: the whole account, or only the model in effect.
const (
	ScopeAccount = "account"
	ScopeModel   = "model"
)

// Limit is a usage, rate or capacity limit the harness reported when it
// ended a turn on its own side. ResetsAt (RFC 3339, UTC) is the harness's
// reset time when it gave one; Source names the typed data the kind came
// from (the plugin's word, such as an error field's name). Name is the
// harness's name for the window or limit.
type Limit struct {
	Kind     string `json:"kind"`
	Scope    string `json:"scope"`
	ResetsAt string `json:"resetsAt,omitempty"`
	Source   string `json:"source"`
	Name     string `json:"name,omitempty"`
	// Detail is the turn's harness error line (harnessError); the host
	// sets it.
	Detail string `json:"detail,omitempty"`
	// ObservedAt is when the adapter answered the prompt with the error,
	// RFC 3339: for display; evidence is ordered by the ledger. The host
	// sets it.
	ObservedAt string `json:"observedAt,omitempty"`
}

// LimitReader is a hosted plugin whose adapter reports usage, rate and
// capacity limits in typed data.
type LimitReader interface {
	// TurnLimits returns a reader for one turn. Its state starts empty
	// with the turn.
	TurnLimits() TurnLimits
}

// TurnLimits reads one turn's limit evidence.
type TurnLimits interface {
	// Update reads one session/update of the turn (kind is its
	// sessionUpdate). It returns the limit window the update reports on
	// and that part of the update as the adapter sent it, which the host
	// journals for the usage table; window "" when it reports on no
	// window.
	Update(kind string, update json.RawMessage) (window string, raw json.RawMessage)
	// Classify maps the turn's prompt error, its RPC code, message and
	// data, to a Limit, or nil. It reads only typed error data and the turn's
	// updates, never text the agent may have written: a missed limit is
	// acceptable, a false one is not. zone is the zone the adapter formats
	// local times in, nil when unknown; now, in it, anchors a time given
	// without a date.
	Classify(code int, message string, data json.RawMessage, now time.Time, zone *time.Location) *Limit
}

// AgentRecognizer is a hosted plugin that knows its adapter by the
// identity the agent declares in its ACP initialize answer (agentInfo),
// so a session of a generic profile (no provider) that runs that adapter
// gets the plugin's reading of its failures.
type AgentRecognizer interface {
	// RecognizesAgent reports whether name, the agent's declared
	// agentInfo.name, is the plugin's adapter.
	RecognizesAgent(name string) bool
}

// ErrorStreamer is a hosted plugin whose adapter streams its own failures
// as the turn's agent message, without a messageId, when it cannot report
// them in a typed way.
type ErrorStreamer interface {
	// StreamedError reports whether message, the turn's last plain agent
	// message, trimmed, is one of the adapter's own failure texts: a
	// known one as a whole, or one whose first line has a known fixed
	// start. Prose that mentions a failure never is.
	StreamedError(message string) bool
}

// RefusalReader is an ErrorStreamer whose adapter fails the prompt of a
// turn the provider refused (a content filter) with a typed RPC error, not
// ACP's stopReason "refusal".
type RefusalReader interface {
	// Refusal decides, once per turn, from the prompt's RPC error (code
	// and data) whether the provider refused the turn, never from text.
	Refusal(code int, data json.RawMessage) bool
}

// LossReader is a hosted plugin whose adapter lives on after its agent
// process ended, and says so in a prompt's RPC error.
type LossReader interface {
	// AgentLost decides from the prompt's RPC error whether the session's
	// agent process is gone, so that this adapter can serve the session no
	// more.
	AgentLost(code int, message string, data json.RawMessage) bool
}

// A LimitModeler is a hosted plugin whose adapter names one model in more
// than one way, such as an alias and a resolved id.
type LimitModeler interface {
	// LimitModel is the name a limit and a model response of model are
	// kept under: the same for each name of the model's limits.
	LimitModel(model string) string
}

// LimitModel is the name provider's limits and model responses keep model
// under: its plugin's LimitModel, else model itself.
func (r *Registry) LimitModel(provider, model string) string {
	if p, ok := r.Hosted(provider); ok {
		if m, ok := p.(LimitModeler); ok {
			return m.LimitModel(model)
		}
	}
	return model
}

// A HomeResolver is a hosted plugin that knows the home directory its
// adapter uses.
type HomeResolver interface {
	// HomeOf is the clean absolute home that a process with this
	// environment uses, "" when it cannot say.
	HomeOf(getenv func(string) string) string
}
