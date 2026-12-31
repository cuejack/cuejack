package host

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// Settings asks a prompt to apply a next-turn adjustment before the turn
// starts. Values are by config option category (mode, model, thought_level)
// and speed (speedOption).
// Revision orders adjustments: the host applies each revision once.
type Settings struct {
	Revision int64             `json:"revision"`
	Values   map[string]string `json:"values"`
}

// settingOrder is the order settings are applied in: a model change may
// change the thought levels and speeds offered.
var settingOrder = []string{"mode", "model", "thought_level", "speed"}

func (s *Settings) valid() bool {
	if s.Revision < 1 || len(s.Values) == 0 {
		return false
	}
	for k, v := range s.Values {
		if !contains(settingOrder, k) || v == "" || len(v) > 256 {
			return false
		}
	}
	return true
}

// Offered maps each config option category to the values the session
// offers, from session configuration as journaled ({"configOptions": [...],
// "modes": {...}}). The mode falls back to the session modes. It returns nil
// when nothing is known.
func Offered(config []byte) map[string][]string {
	var v struct {
		ConfigOptions []acp.ConfigOption `json:"configOptions"`
		Modes         *acp.ModeState     `json:"modes"`
	}
	if len(config) == 0 || json.Unmarshal(config, &v) != nil || (v.ConfigOptions == nil && v.Modes == nil) {
		return nil
	}
	out := map[string][]string{}
	for _, o := range v.ConfigOptions {
		if o.Category != "" {
			out[o.Category] = append(out[o.Category], o.Values()...)
		}
	}
	if _, ok := out["mode"]; !ok && v.Modes != nil {
		for _, m := range v.Modes.AvailableModes {
			out["mode"] = append(out["mode"], m.ID)
		}
	}
	return out
}

// current is what an adapter reports in effect by category: each config
// option's current value, the session mode when no option is a mode, and
// for a provider with a speed setting the normal tier when the model lists
// no speed option.
func current(options []acp.ConfigOption, modes *acp.ModeState, speed *harness.SpeedOption) map[string]string {
	options = present(options, speed)
	out := map[string]string{}
	for _, o := range options {
		var v string
		if contains(settingOrder, o.Category) && json.Unmarshal(o.CurrentValue, &v) == nil && v != "" {
			if _, ok := out[o.Category]; !ok {
				out[o.Category] = v
			}
		}
	}
	if _, ok := out["mode"]; !ok && modes != nil && modes.CurrentModeID != "" {
		out["mode"] = modes.CurrentModeID
	}
	if _, ok := out["speed"]; !ok && speed != nil && options != nil {
		out["speed"] = harness.SpeedNormal
	}
	return out
}

// settle classifies the targets against the settings in effect: met (in
// effect as targeted and read back), unknown (applied without a read-back)
// and unmet (another value, or none, in effect).
func settle(targets, inEffect map[string]string, unverified []string) (met map[string]string, unknown, unmet []string) {
	met = map[string]string{}
	for _, category := range settingOrder {
		want, ok := targets[category]
		switch {
		case !ok:
		case contains(unverified, category):
			unknown = append(unknown, category)
		case inEffect[category] == want:
			met[category] = want
		default:
			unmet = append(unmet, category)
		}
	}
	return met, unknown, unmet
}

// describeSettle says which targets were applied, are unknown or unmet.
func describeSettle(met map[string]string, unknown, unmet []string, targets map[string]string) string {
	var parts []string
	for _, category := range settingOrder {
		if v, ok := met[category]; ok {
			parts = append(parts, fmt.Sprintf("%s %q applied", category, short(v)))
		}
	}
	for _, category := range unknown {
		parts = append(parts, fmt.Sprintf("%s %q unknown", category, short(targets[category])))
	}
	for _, category := range unmet {
		parts = append(parts, fmt.Sprintf("%s %q unmet", category, short(targets[category])))
	}
	if len(parts) == 0 {
		return "no settings targeted"
	}
	return strings.Join(parts, ", ")
}

// holding is the targets a successful settings call leaves: the required
// ones, with the effort as the adapter has it in effect, or none when the
// model in effect offers none. The efforts offered depend on the model, so
// an effort a model change moved is the target from then on, as a cleared
// speed is; a side effect on any other category never is.
func holding(required, inEffect map[string]string) map[string]string {
	out := maps.Clone(required)
	if _, ok := out["thought_level"]; ok {
		if v := inEffect["thought_level"]; v != "" {
			out["thought_level"] = v
		} else {
			delete(out, "thought_level")
		}
	}
	return out
}

// settingsCall is one application of settings to an adapter session.
type settingsCall struct {
	// set is applied now, by category, in order: mode, model, thought level.
	set map[string]string
	// required must all hold at the end: the profile's settings plus the
	// adjustments applied so far (and set). strict marks those the
	// originator asks for in this call; any other required value that a
	// later step changes (a model switch resetting the mode) is a side
	// effect, accepted only when the profile lists the resulting value.
	required map[string]string
	strict   map[string]bool
	// ceiling, when set, lists the modes the mode in effect must be one of
	// at the end, whatever was set (the owner's mode ceiling).
	ceiling []string
	allowed func(category, value string) bool
	// resolves is the provider's declaration that its adapter resolves a
	// model value the session does not list (harness.Hosted.ResolvesModels).
	resolves bool
	// prev and prevUnverified carry a mode set through session/set_mode,
	// which has no read-back, between calls to the same adapter; a new
	// adapter's setup leaves them empty.
	prev           map[string]string
	prevUnverified map[string]bool
	// speed is the provider's speed setting, or nil.
	speed *harness.SpeedOption
	// observe, when set, runs on the connection's reader with each
	// successful set_config_option answer, before any later frame
	// (acp.Client.SetConfigOption; speed.go).
	observe func(result json.RawMessage)
	// launch is the launch mode the adapter process started in, or none.
	launch launchMode
}

// setSettings is setSettingsACP under the adapter's launch mode: the launch
// mode goes to the adapter as its ACP mode, and that ACP mode in effect reads
// back as the launch mode. The owner's ceiling is checked on the settings as
// read back, so it names the launch mode.
func setSettings(ctx context.Context, c *acp.Client, sessionID string, options []acp.ConfigOption, modes *acp.ModeState,
	call settingsCall) (inEffect map[string]string, unverified []string, required map[string]string, latest []acp.ConfigOption, err error) {
	l, ceiling := call.launch, call.ceiling
	call.set, call.required, call.prev, call.ceiling = l.toACP(call.set), l.toACP(call.required), l.toACP(call.prev), nil
	inEffect, unverified, required, latest, err = setSettingsACP(ctx, c, sessionID, options, modes, call)
	inEffect, required = l.fromACP(inEffect), l.fromACP(required)
	if err == nil && len(ceiling) > 0 && !contains(ceiling, inEffect["mode"]) {
		err = fmt.Errorf("mode %q in effect is outside the modes the owner allows (%s)", short(inEffect["mode"]), strings.Join(ceiling, ", "))
	}
	return inEffect, unverified, required, latest, err
}

// setSettingsACP applies a settingsCall through the adapter's config options by
// category. Values are checked as offered before anything is set, so an
// unoffered value changes nothing, except a thought level when the model
// changes in the same call and the speed: the levels and speeds offered
// depend on the model (a model may offer none), so they are checked against
// the options the model change reports. A value already in effect is not
// set again, except the speed; each set_config_option answer must report
// the value as current, exactly. Every required value must hold at the end
// (see settingsCall).
//
// A required speed is always set, named or not and even when the adapter
// reports it in effect already, whenever the model lists the option: an
// adapter may report a value it took from the owner's own settings, which
// only its setter overrides (claude-agent-acp seeds fast mode from the SDK
// and installs the session's flag only in applyFastMode).
// When the model in effect does not offer it, a speed this call does not
// name strictly is cleared to the normal tier and returned so in the
// required settings; a strict one fails.
//
// A model the session does not list fails with the values it lists
// (notOffered), unless the provider declares that its adapter resolves model
// values: then the value is sent as asked, and the listed value the adapter's
// answer reports in effect replaces it in set and required. An error answer
// fails with the values listed, as above.
//
// It returns the settings in effect as the adapter reports them, also after
// an error, so a partial change is never hidden; the required settings, with
// resolved models and cleared speeds; and the adapter's latest config
// options. A mode set through session/set_mode (an agent with modes but no
// mode option) has no read-back and is listed in unverified, never presented
// as verified.
func setSettingsACP(ctx context.Context, c *acp.Client, sessionID string, options []acp.ConfigOption, modes *acp.ModeState,
	call settingsCall) (inEffect map[string]string, unverified []string, required map[string]string, latest []acp.ConfigOption, err error) {
	set, required := maps.Clone(call.set), maps.Clone(call.required)
	if set == nil {
		set = map[string]string{}
	}
	if required == nil {
		required = map[string]string{}
	}
	if v, ok := required["speed"]; ok && set["speed"] == "" {
		set["speed"] = v
	}
	options = present(options, call.speed)
	find := func(category string) *acp.ConfigOption {
		for i := range options {
			if options[i].Category == category {
				return &options[i]
			}
		}
		return nil
	}
	setMode := ""
	state := func() (map[string]string, []string) {
		out, unv := map[string]string{}, []string(nil)
		for _, category := range settingOrder {
			if o := find(category); o != nil {
				var v string
				if json.Unmarshal(o.CurrentValue, &v) == nil && v != "" {
					out[category] = v
				}
			}
		}
		if _, ok := out["mode"]; !ok && modes != nil {
			switch {
			case setMode != "":
				out["mode"], unv = setMode, []string{"mode"}
			case call.prevUnverified["mode"] && call.prev["mode"] != "":
				out["mode"], unv = call.prev["mode"], []string{"mode"}
			case modes.CurrentModeID != "":
				out["mode"] = modes.CurrentModeID
			}
		}
		if _, ok := out["speed"]; !ok && call.speed != nil && find("speed") == nil {
			out["speed"] = harness.SpeedNormal // the model lists no speed option
		}
		return out, unv
	}
	fail := func(err error) (map[string]string, []string, map[string]string, []acp.ConfigOption, error) {
		in, unv := state()
		return in, unv, required, latest, err
	}
	resolve := "" // the unlisted model the adapter is asked to resolve
	if want, ok := set["model"]; ok && call.resolves {
		if o := find("model"); o != nil && !contains(o.Values(), want) {
			resolve = want
		}
	}
	check := func(category, value string) error {
		switch opt := find(category); {
		case opt != nil:
			if category == "model" && value == resolve {
				return nil // the adapter decides
			}
			if !contains(opt.Values(), value) {
				return notOffered(*opt, category, value)
			}
		case category == "mode" && modes != nil:
			if !modeOffered(modes, value) {
				return fmt.Errorf("mode %q is not offered", short(value))
			}
		case category == "speed" && call.speed != nil:
			if value != harness.SpeedNormal {
				in, _ := state()
				return fmt.Errorf("speed %q is not offered: model %q has only the normal speed", short(value), short(in["model"]))
			}
		default:
			return fmt.Errorf("the adapter offers no %s setting", category)
		}
		return nil
	}
	_, modelChanges := set["model"]
	modelDependent := func(category string) bool {
		return category == "speed" || (category == "thought_level" && modelChanges)
	}
	for _, category := range settingOrder {
		if value, ok := set[category]; ok && !modelDependent(category) {
			if err := check(category, value); err != nil {
				return fail(err)
			}
		}
	}
	for _, category := range settingOrder {
		value, ok := set[category]
		if !ok {
			continue
		}
		if modelDependent(category) {
			if err := check(category, value); err != nil {
				if category == "thought_level" && !call.strict[category] {
					// The new model does not offer it: what the model sets
					// is a side effect, checked below.
					delete(set, category)
					continue
				}
				if category != "speed" || call.strict["speed"] {
					if modelChanges {
						err = fmt.Errorf("with model %q: %w", short(set["model"]), err)
					}
					return fail(err)
				}
				// The model has no such speed: cleared to the normal tier.
				value = harness.SpeedNormal
				set[category], required[category] = value, value
			}
		}
		// A model the session does not list goes to its setter even when the
		// adapter reports it in effect: only the setter's answer says which
		// listed model runs for it.
		if in, _ := state(); in[category] == value && (category != "speed" || find("speed") == nil) && !(category == "model" && value == resolve) {
			continue // already in effect
		}
		opt := find(category)
		if opt == nil { // only a mode without a mode option passes check
			if err := c.SetMode(ctx, acp.SetModeRequest{SessionID: sessionID, ModeID: value}); err != nil {
				return fail(fmt.Errorf("set mode: %w", boundedErr{err}))
			}
			setMode = value
			continue
		}
		raw, err := c.SetConfigOption(ctx, acp.SetConfigOptionRequest{SessionID: sessionID, ConfigID: opt.ID, Value: adapterValue(call.speed, category, value)}, call.observe)
		if err != nil {
			if category == "model" && value == resolve && signInAsked(err) == nil {
				// The adapter's refusal names no listed value: say which.
				return fail(notOffered(*opt, category, value))
			}
			return fail(fmt.Errorf("set %s: %w", category, boundedErr{err}))
		}
		var answer struct {
			ConfigOptions []acp.ConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(raw, &answer) != nil || answer.ConfigOptions == nil {
			return fail(fmt.Errorf("set %s: the adapter did not report the options in effect", category))
		}
		latest, options = answer.ConfigOptions, present(answer.ConfigOptions, call.speed)
		if category == "model" && value == resolve {
			// The listed model the adapter runs for the value it resolved
			// is the one required from now on.
			in, _ := state()
			o := find("model")
			if in["model"] == "" || o == nil || !contains(o.Values(), in["model"]) {
				return fail(fmt.Errorf("set model: the adapter took %q but reports no listed model in effect", short(value)))
			}
			if required["model"] == value {
				required["model"] = in["model"]
			}
			value, set["model"] = in["model"], in["model"]
		}
		if in, _ := state(); in[category] != value {
			return fail(fmt.Errorf("set %s: the adapter reports %q in effect, not %q", category, short(in[category]), short(value)))
		}
	}
	inEffect, unverified = state()
	for _, category := range settingOrder {
		want, ok := required[category]
		if !ok || inEffect[category] == want {
			continue
		}
		if call.strict[category] || call.allowed == nil || !call.allowed(category, inEffect[category]) {
			return inEffect, unverified, required, latest, fmt.Errorf("%s is %q after the other settings, not %q", category, short(inEffect[category]), short(want))
		}
	}
	return inEffect, unverified, required, latest, nil
}

// choice is one value of a select option with its display text.
type choice struct {
	Value       string          `json:"value"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Options     json.RawMessage `json:"options"`
}

func choices(raw json.RawMessage) []choice {
	var items []choice
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var out []choice
	for _, it := range items {
		if it.Value != "" {
			out = append(out, it)
		}
		if len(it.Options) > 0 {
			out = append(out, choices(it.Options)...)
		}
	}
	return out
}

func modeOffered(modes *acp.ModeState, id string) bool {
	for _, m := range modes.AvailableModes {
		if m.ID == id {
			return true
		}
	}
	return false
}
