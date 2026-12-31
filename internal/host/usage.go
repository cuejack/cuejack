package host

import (
	"encoding/json"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// The token usage of a turn's end. The
// host keeps of the adapter's prompt result only the values at the paths of
// the spec's projection, which the provider's plugin owns; it reads no
// meaning into them. The daemon decodes them at import.

// What a projection found in a prompt result (turnUsage.Seen).
const (
	UsageKept = "kept"
	UsageNone = "none"
	UsageCut  = "cut"
)

// Bounds of what one turn end keeps.
const (
	maxUsageValues = 256
	maxUsageBytes  = 8 << 10 // of the values, with the journal's encoder
)

// turnUsage is the usage part of a turn_end: the host's own statement of
// what answered (the envelope) and the projected values. A turn_end without
// it comes from a host that did not capture usage.
type turnUsage struct {
	// Seen is UsageKept with Values, UsageNone when the result held no
	// value at a projected path (or the spec has no projection), UsageCut
	// when the values passed a bound and none was kept.
	Seen string `json:"seen"`
	// Dropped counts the members of the result that were not kept.
	Dropped int `json:"dropped,omitempty"`
	// Provider and Account are the profile's; Adapter and AdapterVersion
	// the adapter's own name and version (adapter_ready's agentInfo).
	Provider       string `json:"provider,omitempty"`
	Account        string `json:"account,omitempty"`
	Adapter        string `json:"adapter,omitempty"`
	AdapterVersion string `json:"adapterVersion,omitempty"`
	// Projection is the id of the spec's projection, "" without one.
	Projection string `json:"projection,omitempty"`
	// Model is the model in effect at the end as the adapter's options
	// reported it; ModelUnknown says that the host knew none.
	Model        string `json:"model,omitempty"`
	ModelUnknown bool   `json:"modelUnknown,omitempty"`
	// AfterStart is harness.AfterLoad or AfterResume on the first end
	// after the adapter loaded or resumed the session.
	AfterStart string               `json:"afterStart,omitempty"`
	Values     []harness.UsageValue `json:"values,omitempty"`
}

// TurnUsage is a turn_end's usage part, for the daemon's import.
type TurnUsage = turnUsage

// DecodeTurnUsage reads the usage part of a turn_end record's data; nil
// when the record has none (an older host).
func DecodeTurnUsage(data json.RawMessage) (*TurnUsage, error) {
	var v struct {
		Usage *turnUsage `json:"usage"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return v.Usage, nil
}

// projectUsage keeps the values of a prompt result at the projection's
// slots (harness.UsageProjection.Keep): a number at a number slot, a short
// string at a string slot; every other member is dropped and counted, so
// no text outside a named string slot is kept. Over maxUsageValues values,
// or maxUsageBytes of them as the journal encodes them, nothing is kept
// and seen is UsageCut.
func projectUsage(p *harness.UsageProjection, result json.RawMessage) (values []harness.UsageValue, dropped int, seen string) {
	if p == nil || len(result) == 0 {
		return nil, 0, UsageNone
	}
	values, dropped, cut := p.Keep(result, maxUsageValues)
	if !cut && len(values) > 0 {
		b, err := encode(values)
		cut = err != nil || len(b) > maxUsageBytes
	}
	switch {
	case cut:
		return nil, dropped, UsageCut
	case len(values) == 0:
		return nil, dropped, UsageNone
	}
	return values, dropped, UsageKept
}

// usageOfLocked is the usage part of a turn's end: the projected values of the
// adapter's answer under the envelope the host states itself. The caller
// holds h.mu.
func (h *Host) usageOfLocked(resp acp.PromptResponse) *turnUsage {
	u := &turnUsage{Provider: h.prof.Provider, Account: h.prof.Account(h.plugins), AfterStart: h.st.AfterStart}
	if info := h.st.AgentInfo; info != nil {
		u.Adapter, u.AdapterVersion = clip(info.Name, 128), clip(info.Version, 64)
	}
	if u.Model = current(h.st.ConfigOptions, h.st.Modes, nil)["model"]; u.Model == "" {
		u.ModelUnknown = true
	}
	if p := h.spec.UsageProjection; p != nil {
		u.Projection = p.ID
	}
	u.Values, u.Dropped, u.Seen = projectUsage(h.spec.UsageProjection, resp.Raw)
	return u
}
