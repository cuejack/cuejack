package host

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/cuejack/cuejack/internal/harness"
)

// A provider plugin may be its own ACP adapter (harness.OwnAdapter) and may
// declare launch modes: modes its adapter process starts in, which its
// sessions report as another ACP mode underneath.

// ownAdapter returns the provider's plugin when its harness binary is its
// own adapter.
func ownAdapter(plugins *harness.Registry, provider string) (harness.OwnAdapter, bool) {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil, false
	}
	o, ok := h.(harness.OwnAdapter)
	return o, ok
}

// OwnAdapter reports whether the provider's harness binary is its own ACP
// adapter: no adapter of the set serves it.
func OwnAdapter(plugins *harness.Registry, provider string) bool {
	_, ok := ownAdapter(plugins, provider)
	return ok
}

// Discovers reports whether the provider's catalog is read by discovery runs;
// false for a plugin that declares none.
func Discovers(plugins *harness.Registry, provider string) bool {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return false
	}
	_, none := h.(harness.Undiscovered)
	return !none
}

// IsLaunchMode reports whether mode is a launch mode of the provider's seed.
func IsLaunchMode(plugins *harness.Registry, provider, mode string) bool {
	return launchModeOf(plugins, provider, mode).mode != ""
}

// LaunchModeChange refuses a mode change inside one context that goes into or
// out of a launch mode: the adapter process would have to start again. from
// is the context's mode at its start; nil when the change stays on one side.
func LaunchModeChange(plugins *harness.Registry, provider, from, to string) error {
	if to == "" || to == from || (!IsLaunchMode(plugins, provider, from) && !IsLaunchMode(plugins, provider, to)) {
		return nil
	}
	m := to
	if IsLaunchMode(plugins, provider, from) {
		m = from
	}
	return fmt.Errorf("mode %s is set when the adapter starts. Start a new context to change into or out of %s", m, m)
}

// launchMode is a launch mode in effect for an adapter process: the mode
// Cuejack shows and the ACP mode its session reports underneath. The zero
// value is none.
type launchMode struct{ mode, acp string }

// launchModeOf is the launch mode of the provider's seed named mode, or none.
// Only a plugin that is its own adapter has launch modes.
func launchModeOf(plugins *harness.Registry, provider, mode string) launchMode {
	h, ok := ownAdapter(plugins, provider)
	if !ok || mode == "" {
		return launchMode{}
	}
	if acp, ok := h.Seed().LaunchMode(mode); ok {
		return launchMode{mode: mode, acp: acp}
	}
	return launchMode{}
}

// toACP is settings with the launch mode replaced by its ACP mode.
func (l launchMode) toACP(settings map[string]string) map[string]string {
	if l.mode == "" || settings["mode"] != l.mode {
		return settings
	}
	out := maps.Clone(settings)
	out["mode"] = l.acp
	return out
}

// fromACP is settings with the ACP mode read as the launch mode: under the
// launch, that ACP mode is the launch mode.
func (l launchMode) fromACP(settings map[string]string) map[string]string {
	if l.mode == "" || settings["mode"] != l.acp {
		return settings
	}
	out := maps.Clone(settings)
	out["mode"] = l.mode
	return out
}

// CheckAdapterWhole refuses, in a profiles file a write produced, an adapter
// with env and no command on the named profile or providers entry (one of
// them "") unless its provider is its own adapter: any other adapter is
// written whole, command and env. A profile's provider is the one the file
// gives it after the write, so an edit that keeps its provider is judged by
// that provider.
func CheckAdapterWhole(plugins *harness.Registry, file []byte, profile, provider string) error {
	type adapter struct {
		Command []string `json:"command"`
	}
	var f struct {
		Providers map[string]struct {
			Adapter *adapter `json:"adapter"`
		} `json:"providers"`
		Profiles []struct {
			Name     string   `json:"name"`
			Provider string   `json:"provider"`
			Adapter  *adapter `json:"adapter"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(file, &f); err != nil {
		return err
	}
	var a *adapter
	switch {
	case profile != "":
		for _, p := range f.Profiles {
			if p.Name == profile {
				a, provider = p.Adapter, p.Provider
			}
		}
	case provider != "":
		a = f.Providers[provider].Adapter
	}
	if a == nil || len(a.Command) > 0 || OwnAdapter(plugins, provider) {
		return nil
	}
	return fmt.Errorf("the adapter env needs an adapter command (--adapter): the adapter is written whole. Only a provider that is its own adapter takes env alone")
}
