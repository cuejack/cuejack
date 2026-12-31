package mcp

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// providersNext is the compact list's pointer to a provider's full list.
const providersNext = "Call providers with provider for its models, efforts, speeds and modes."

// providersView is the compact `providers` result: what an orchestrator
// chooses with, without the catalogs.
type providersView struct {
	Providers []providerLine         `json:"providers"`
	Profiles  []profileLine          `json:"profiles"`
	Machines  []service.MachineReach `json:"machines,omitempty"`
	Machine   string                 `json:"machine,omitempty"`
	Projects  []string               `json:"projects,omitempty"`
	Next      string                 `json:"next"`
	// OfferedNote is said when a profile has offered values or had them
	// left out; OfferedLeftOut counts the profiles whose offered values
	// did not fit.
	OfferedNote    string `json:"offeredNote,omitempty"`
	OfferedLeftOut int    `json:"offeredLeftOut,omitempty"`
}

type providerLine struct {
	Name        string                 `json:"name"`
	Available   bool                   `json:"available"`
	Unavailable string                 `json:"unavailable,omitempty"`
	DefaultMode *service.ModeView      `json:"defaultMode,omitempty"`
	Allowed     *allowedValues         `json:"allowed,omitempty"`
	Speed       string                 `json:"speed,omitempty"`
	Steer       string                 `json:"steer"`
	Usage       *service.ProviderUsage `json:"usage,omitempty"`
	Limits      []service.LimitView    `json:"limits,omitempty"`
}

// allowedValues are the owner's nonempty limits on the values a call may
// name for a provider; delegate refuses others (host.Config.Envelope).
type allowedValues struct {
	Models  []string `json:"models,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
	Modes   []string `json:"modes,omitempty"`
}

// profileLine is a profile with the settings a delegation that names it
// and nothing else runs with. Model and effort are the profile's own;
// without one the harness default applies.
type profileLine struct {
	Name        string `json:"name"`
	Provider    string `json:"provider,omitempty"`
	Purpose     string `json:"purpose"`
	Available   bool   `json:"available"`
	Unavailable string `json:"unavailable,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Speed       string `json:"speed,omitempty"`
	Mode        string `json:"mode,omitempty"`
	// HighPermission marks a mode that skips the owner's approvals;
	// ModeError says why a call that names no mode is refused.
	HighPermission bool   `json:"highPermission,omitempty"`
	ModeError      string `json:"modeError,omitempty"`
	Steer          string `json:"steer"`
	// Offered, on a generic profile, is what its adapter offered the
	// profile's last session.
	Offered *offeredValues `json:"offered,omitempty"`
}

// offeredValues are a generic profile's values from its last session, in a
// fitted form: the model and mode in effect, the efforts of that model, and
// the first model and mode ids that fit, with the whole counts when a list is
// cut. At is when the session reported them; the result's offeredNote says
// what they are and how to read all.
type offeredValues struct {
	Model      string   `json:"model,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Efforts    []string `json:"efforts,omitempty"`
	Models     []string `json:"models,omitempty"`
	ModelCount int      `json:"modelCount,omitempty"`
	Modes      []string `json:"modes,omitempty"`
	ModeCount  int      `json:"modeCount,omitempty"`
	At         string   `json:"at"`
}

// offeredBudget bounds the bytes that the offered values of every profile,
// with offeredNote and offeredLeftOut, add to the compact result as its
// encoder writes it: the realistic five-profile list with a catalog stays
// within its 2,000 bytes.
const offeredBudget = 300

// offeredNote is said once in a result that has offered values or left
// some out.
const offeredNote = "offered: a profile's last session; can be old. All values: provider: PROFILE."

// fitOffered gives each generic profile with a catalog (catalogs[i] for
// v.Profiles[i]) its offered values, in profile order, while the encoded
// result grows by at most offeredBudget: first the smallest form
// (the model and mode in effect, the model's efforts, the counts, the
// time), then model ids, then mode ids, one at a time. A count stays only
// for a cut list. A profile whose smallest form does not fit has none and
// is counted in offeredLeftOut; offeredNote says how to read all values.
func fitOffered(v *providersView, catalogs []*service.AdapterCatalog) {
	if !slices.ContainsFunc(catalogs, func(c *service.AdapterCatalog) bool { return c != nil }) {
		return
	}
	size := func() int {
		b, _ := json.Marshal(v)
		return len(b)
	}
	// Room for the largest count of those left out is kept first, so a
	// later profile left out does not push out one that fitted.
	reserve := len(`,"offeredLeftOut":` + strconv.Itoa(len(catalogs)))
	limit := size() + offeredBudget - reserve
	v.OfferedNote = offeredNote
	for i, c := range catalogs {
		if c == nil {
			continue
		}
		o := &offeredValues{Model: c.DefaultModel, Mode: c.DefaultMode, At: seconds(c.ProbedAt)}
		var models, modes []string
		for _, m := range c.Models {
			models = append(models, m.ID)
			if m.ID == c.DefaultModel {
				o.Efforts = m.Efforts
			}
		}
		for _, m := range c.Modes {
			modes = append(modes, m.ID)
		}
		o.ModelCount, o.ModeCount = len(models), len(modes)
		v.Profiles[i].Offered = o
		if size() > limit {
			v.Profiles[i].Offered = nil
			v.OfferedLeftOut++
			continue
		}
		grow := func(list *[]string, count *int, ids []string) {
			whole := *count
			for _, id := range ids {
				*list = append(*list, id)
				if len(*list) == whole {
					*count = 0
				}
				if size() > limit {
					*list, *count = (*list)[:len(*list)-1], whole
					return
				}
			}
		}
		grow(&o.Models, &o.ModelCount, models)
		grow(&o.Modes, &o.ModeCount, modes)
	}
	// The note and the count of those left out are in the budget too.
	for i := len(v.Profiles) - 1; i >= 0 && size() > limit+reserve; i-- {
		if v.Profiles[i].Offered != nil {
			v.Profiles[i].Offered = nil
			v.OfferedLeftOut++
		}
	}
}

// agentList drops what helps the owner but not an agent choosing: how a
// provider was configured, a profile's raw adapter capabilities and its
// adapter command.
func agentList(list service.ProviderList) service.ProviderList {
	for i := range list.Providers {
		list.Providers[i].Configured, list.Providers[i].Derived = false, false
	}
	for i := range list.Profiles {
		list.Profiles[i].Capabilities, list.Profiles[i].Adapter = nil, nil
	}
	return list
}

// compactProviders is the default `providers` result.
func compactProviders(list service.ProviderList) providersView {
	out := providersView{Providers: []providerLine{}, Profiles: []profileLine{}, Machines: list.Machines,
		Machine: list.Machine, Projects: list.Projects, Next: providersNext}
	tiers := map[string]bool{}
	for _, p := range list.Providers {
		tiers[p.Name] = len(p.Speed.Tiers) > 0
		v := providerLine{Name: p.Name, Available: p.Available, Unavailable: p.Unavailable,
			DefaultMode: p.DefaultMode, Speed: p.Speed.Default, Steer: p.Steer, Usage: p.Usage, Limits: p.Limits}
		if o := p.Owner; len(o.Models)+len(o.Efforts)+len(o.Modes) > 0 {
			v.Allowed = &allowedValues{Models: o.Models, Efforts: o.Efforts, Modes: o.Modes}
		}
		// A default mode outside the owner's modes is refused when a call
		// names no mode (host.Config.Resolve): say so here.
		if m := p.DefaultMode; m != nil && len(p.Owner.Modes) > 0 && !slices.Contains(p.Owner.Modes, m.Mode) {
			refused := *m
			refused.Error = "Not allowed: name a mode from allowed.modes."
			v.DefaultMode = &refused
		}
		out.Providers = append(out.Providers, v)
	}
	var catalogs []*service.AdapterCatalog
	for _, p := range list.Profiles {
		v := profileLine{Name: p.Name, Provider: p.Provider, Purpose: p.Purpose, Available: p.Available && p.Enabled,
			Unavailable: p.Unavailable, Model: p.Prefill["model"], Effort: p.Prefill["effort"], Speed: p.Prefill["speed"],
			Steer: p.Steer}
		if m := p.ResolvedMode; m != nil {
			v.Mode, v.HighPermission, v.ModeError = m.Mode, m.HighPermission, m.Error
		}
		if !p.Enabled && v.Unavailable == "" {
			v.Unavailable = "The owner turned it off."
		}
		// A profile's session gets the normal tier when it names no speed
		// and its provider has tiers (host.Config.Resolve).
		if v.Speed == "" && tiers[p.Provider] {
			v.Speed = harness.SpeedNormal
		}
		out.Profiles = append(out.Profiles, v)
		catalogs = append(catalogs, p.Catalog)
	}
	fitOffered(&out, catalogs)
	return out
}

// providerDetail is one provider's full entry and its profiles, or, for the
// name of a profile without a provider, that profile in full with its whole
// offered catalog: the detail that a fitted offered form points to. A generic
// profile named like a provider is in that provider's detail.
func providerDetail(list service.ProviderList, name string) (service.ProviderList, error) {
	out := list
	out.Providers, out.Profiles = []service.ProviderView{}, []service.Profile{}
	if i := slices.IndexFunc(list.Providers, func(p service.ProviderView) bool { return p.Name == name }); i >= 0 {
		out.Providers = list.Providers[i : i+1]
	}
	for _, p := range list.Profiles {
		if p.Provider == name || (p.Provider == "" && p.Name == name) {
			out.Profiles = append(out.Profiles, p)
		}
	}
	if len(out.Providers) == 0 && len(out.Profiles) == 0 {
		var names []string
		for _, p := range list.Providers {
			names = append(names, p.Name)
		}
		return service.ProviderList{}, invalid("unknown provider " + name + ". Providers: " + strings.Join(names, ", ") + ". Or name a profile without a provider.")
	}
	return out, nil
}

// seconds is a ledger time cut to whole seconds (RFC 3339), or the text
// as given when it does not parse.
func seconds(at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return at
	}
	return t.UTC().Format(time.RFC3339)
}
