package executor

import (
	"encoding/json"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// tokenUsage decodes the token usage of a turn_end record for the ledger:
// the host's envelope as it stands, and the kept values through the
// decoder of the provider's plugin. It runs in observe, so every import
// path decodes alike, with the decoders of this daemon: a decoder fix
// needs no host restart. nil means that the host captured none. A record
// is reported only when it passes harness.TurnUsage.Check,
// the validation the ledger uses too; else the turn is unreadable with the
// reason. The envelope is the host's own record, read as every journal field
// is; what the adapter sent and cannot be read is a state, never an error.
func tokenUsage(plugins *harness.Registry, data json.RawMessage) (*task.ObservedUsage, error) {
	u, err := host.DecodeTurnUsage(data)
	if err != nil || u == nil {
		return nil, err
	}
	out := &task.ObservedUsage{Provider: u.Provider, Account: u.Account, Adapter: u.Adapter, AdapterVersion: u.AdapterVersion, Projection: u.Projection}
	// What the reader declares now goes with the row, by value: a later
	// plugin does not describe this turn again. The reader is the provider's
	// plugin, or the ACP standard reader for a session that no plugin's
	// projector reads.
	p := plugins.TurnUsageReader(u.Provider)
	declared := p.UsageReports().Recorded()
	out.Declared = &declared
	switch {
	case u.Projection == "":
		out.State = task.UsageNotCaptured
	case u.Seen == host.UsageCut:
		out.State = task.UsageCut
	case u.Seen == host.UsageNone:
		out.State = task.UsageAbsent
	case u.Seen != host.UsageKept:
		out.State, out.Reason = task.UsageUnreadable, harness.ReasonInvalidRow
	default:
		// Kept values: the reader's decoder for this adapter and
		// projection reads them, or says why it cannot.
		env := harness.TurnEnvelope{Adapter: u.Adapter, AdapterVersion: u.AdapterVersion, Projection: u.Projection, Model: u.Model, AfterStart: u.AfterStart}
		if u.ModelUnknown {
			env.Model = ""
		}
		decoded := p.DecodeTurnUsage(env, u.Values)
		out.Decoder, out.State = decoded.Decoder, task.UsageUnreadable
		if out.Reason = decoded.Check(); out.Reason == "" {
			out.State, out.TurnUsage = task.UsageReported, decoded
		}
	}
	return out, nil
}
