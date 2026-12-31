package host

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// The speed tier is Cuejack's own settings category "speed". ACP's
// category "speed" marks such an option but does not say which value is
// which tier, so the provider's plugin names the config option and its
// values (harness.SpeedOption); settings see the option as category "speed" with tier names as values (present).
// An adapter lists the option only for a model with more than the
// standard tier, so a session of such a provider without the option runs
// at harness.SpeedNormal.

// speedOption is the provider's speed setting, or nil (a generic agent, or
// a plugin without one).
func speedOption(plugins *harness.Registry, provider string) *harness.SpeedOption {
	if provider == "" {
		return nil
	}
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil
	}
	return h.Speed()
}

// SpeedTiers lists the provider's speed tiers, normal first, or nil when
// it has no speed setting.
func SpeedTiers(plugins *harness.Registry, provider string) []string {
	o := speedOption(plugins, provider)
	if o == nil {
		return nil
	}
	out := []string{harness.SpeedNormal}
	for tier := range o.Values {
		if tier != harness.SpeedNormal {
			out = append(out, tier)
		}
	}
	slices.Sort(out[1:])
	return out
}

// SpeedError refuses a speed for a provider without a speed setting, or a
// value that is not one of its tiers.
func SpeedError(plugins *harness.Registry, provider, speed string) error {
	return checkSpeed(plugins, provider, speed)
}

func checkSpeed(plugins *harness.Registry, provider, speed string) error {
	if speed == "" {
		return nil
	}
	tiers := SpeedTiers(plugins, provider)
	switch {
	case tiers == nil && provider == "":
		return fmt.Errorf("speed is not supported: a generic ACP agent has no speed setting")
	case tiers == nil:
		return fmt.Errorf("speed is not supported for provider %s: its adapter has no speed setting", provider)
	case !slices.Contains(tiers, speed):
		return fmt.Errorf("speed %q is not a speed tier. The tiers are: %s", speed, strings.Join(tiers, ", "))
	}
	return nil
}

// present shows the adapter's speed option as category "speed" with tier
// names as values; values without a tier are left out of the choices. A
// current value without a tier (or none) is harness.SpeedUnknown: only an
// absent option means the normal tier. Other options and the caller's
// slice are unchanged.
func present(options []acp.ConfigOption, speed *harness.SpeedOption) []acp.ConfigOption {
	if speed == nil {
		return options
	}
	out := slices.Clone(options)
	for i, o := range out {
		if o.ID != speed.ConfigID {
			continue
		}
		o.Category = "speed"
		var v string
		tier := ""
		if json.Unmarshal(o.CurrentValue, &v) == nil {
			tier = speed.Tier(v)
		}
		if tier == "" {
			tier = harness.SpeedUnknown
		}
		o.CurrentValue, _ = json.Marshal(tier)
		var items []map[string]any
		if json.Unmarshal(o.Options, &items) == nil {
			var kept []map[string]any
			for _, it := range items {
				value, _ := it["value"].(string)
				if tier := speed.Tier(value); tier != "" {
					it["value"] = tier
					kept = append(kept, it)
				}
			}
			o.Options, _ = json.Marshal(kept)
		}
		out[i] = o
	}
	return out
}

// adapterValue is the value set_config_option takes for a category's value.
func adapterValue(speed *harness.SpeedOption, category, value string) string {
	if category == "speed" && speed != nil {
		return speed.Values[value]
	}
	return value
}

// OfferedSpeeds lists the speed tiers the session's model offers, from
// session configuration as journaled (Offered), or nil when nothing is
// known or the provider has no speed setting. Without the option the model
// offers only the normal tier.
func OfferedSpeeds(plugins *harness.Registry, provider string, config []byte) []string {
	speed := speedOption(plugins, provider)
	var v struct {
		ConfigOptions []acp.ConfigOption `json:"configOptions"`
	}
	if speed == nil || len(config) == 0 || json.Unmarshal(config, &v) != nil || v.ConfigOptions == nil {
		return nil
	}
	for _, o := range present(v.ConfigOptions, speed) {
		if o.Category == "speed" {
			return o.Values()
		}
	}
	return []string{harness.SpeedNormal}
}

// cleared lists the speed setSettings cleared for the model in effect:
// required held one speed and the result holds another. Nil when none.
// An unknown speed is not cleared but unmet: the targets keep theirs.
func cleared(required, result map[string]string) map[string]string {
	if v, ok := required["speed"]; ok && result["speed"] != v && result["speed"] != harness.SpeedUnknown {
		return map[string]string{"speed": result["speed"]}
	}
	return nil
}

// The host follows the speed the adapter runs at. Each adapter instance keeps
// the latest configuration it showed, in the order its one reader passes
// frames: a config_option_update, and the read-back of a successful
// set_config_option answer that carries configOptions (an error or an answer
// without them shows nothing). That read-back is the adapter's state also
// when it differs from the value set. Frames of an adapter that is no longer
// the current one are ignored.
//
// When Cuejack commits settings (a setup, restore or adjustment, applied
// or failed), what it commits as in effect is compared with that latest
// state; once committed, so is each later update. A different speed is
// journaled as changed by the harness (settings_changed), unverified until
// a setup or adjustment reads it back. The target is not applied again
// here: that would fight the adapter (Claude's adapter turns fast mode off
// when the SDK cannot serve it, syncFastModeState, claude-agent-acp 0.107.0
// dist/v1/acp-agent.js:7174-7197); the next adjustment or restore applies it.

// harnessSettingsLocked observes a config_option_update from p.
func (h *Host) harnessSettingsLocked(p *adapterProc, u acp.Update) error {
	if u.Kind != "config_option_update" || speedOption(h.plugins, h.prof.Provider) == nil {
		return nil
	}
	var v struct {
		ConfigOptions []acp.ConfigOption `json:"configOptions"`
	}
	if json.Unmarshal(u.Raw, &v) != nil {
		return nil
	}
	return h.observeLocked(p, v.ConfigOptions)
}

// answerObserver observes the read-back of p's successful set_config_option
// answers; the connection's reader runs it (acp.Client.SetConfigOption).
func (h *Host) answerObserver(p *adapterProc) func(json.RawMessage) {
	return func(result json.RawMessage) {
		var v struct {
			ConfigOptions []acp.ConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(result, &v) != nil {
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		_ = h.observeLocked(p, v.ConfigOptions) // a journal failure stops the host
	}
}

// observeLocked keeps options as the latest configuration p showed and,
// once p's settings are committed and none are being applied, journals a
// speed that differs from the one in effect.
func (h *Host) observeLocked(p *adapterProc, options []acp.ConfigOption) error {
	if p != h.ad || options == nil {
		return nil
	}
	p.observed = options
	if !p.settled || p.applying {
		return nil
	}
	return h.speedChangedLocked(p)
}

// settledLocked ends an application of settings by p. Committed, p's
// settings count as applied, and the latest configuration p showed is
// compared with what was committed.
func (h *Host) settledLocked(p *adapterProc, committed bool) error {
	p.applying = false
	if !committed {
		return nil
	}
	p.settled = true
	if p != h.ad {
		return nil
	}
	return h.speedChangedLocked(p)
}

// speedChangedLocked journals the speed of the latest configuration p
// showed when it differs from the speed in effect.
func (h *Host) speedChangedLocked(p *adapterProc) error {
	speed := speedOption(h.plugins, h.prof.Provider)
	if speed == nil || p.observed == nil {
		return nil
	}
	now := current(p.observed, nil, speed)["speed"]
	was, ok := h.st.Settings["speed"]
	if !ok || now == "" || now == was {
		return nil
	}
	settings := maps.Clone(h.st.Settings)
	settings["speed"] = now
	unverified := append(sortedKeys(h.st.Unverified), "speed")
	slices.Sort(unverified)
	unverified = slices.Compact(unverified)
	return h.commitLocked(RecSettingsChanged, h.turnForActivityLocked(p), settingsChanged{By: "harness", Changed: map[string]string{"speed": now},
		Settings: settings, Unverified: unverified, ConfigOptions: p.observed})
}
