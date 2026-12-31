// Package owntest is a synthetic hosted plugin for tests: a harness that is
// its own ACP adapter, with a launch mode, its own version anchor and no
// discovery. It names no real harness; tests run it with a fake ACP agent as
// its binary.
package owntest

import (
	"errors"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/harness"
)

// Name is the plugin's provider name.
const Name = "ownstub"

// Launch mode and its flag.
const (
	LaunchMode = "skip-asks"
	ACPMode    = "default"
	Flag       = "--skip-asks"
	AdapterArg = "acp"
)

// Plugin is the synthetic plugin. Anchor is its version anchor; the zero
// value is unverified with the synthetic command "ownstub".
type Plugin struct {
	Version harness.Anchor
}

func (Plugin) Name() string  { return Name }
func (Plugin) Title() string { return "Own adapter stub" }

// Seed lists the fake ACP agent's models and modes, and the launch mode,
// which is the Cuejack default.
func (Plugin) Seed() harness.Catalog {
	return harness.Catalog{DefaultModel: "fake-a",
		Models: []harness.CatalogModel{{ID: "fake-a", Efforts: []string{"low", "high"}}, {ID: "fake-b", Efforts: []string{"low", "high"}}},
		Modes: []harness.Choice{{ID: "default", Description: "Asks before each tool."}, {ID: "plan", Description: "Plans only."},
			{ID: LaunchMode, Description: "Asks nothing: a launch flag.", HighPermission: true, ACPMode: ACPMode}},
		CuejackDefaultMode: LaunchMode, LimitedDefaultMode: "default"}
}

// Check takes an optional absolute path and no config.
func (Plugin) Check(l harness.Launch, _ map[string]string) (harness.Launch, error) {
	if l.Path != "" && !filepath.IsAbs(l.Path) {
		return l, errors.New("path must be absolute")
	}
	if len(l.Config) > 0 {
		return l, errors.New("config is not supported")
	}
	return l, nil
}

func (Plugin) BridgeTools(string, []string) []string { return nil }
func (Plugin) BridgeInSession() bool                 { return true }
func (Plugin) LaunchEnv(string, harness.Launch, *harness.BridgeEnv) ([]string, error) {
	return nil, nil
}
func (Plugin) LaunchEnvNames() []string        { return nil }
func (Plugin) HomeEnv(string) []string         { return nil }
func (Plugin) PrepareDiscovery(string) error   { return nil }
func (Plugin) OwnerEnvPrefixes() []string      { return nil }
func (Plugin) Without(harness.Launch) []string { return nil }
func (Plugin) Speed() *harness.SpeedOption     { return nil }
func (Plugin) ResolvesModels() bool            { return false }

// AdapterArgs starts the binary's ACP server, with the flag in the launch
// mode.
func (Plugin) AdapterArgs(l harness.Launch) []string {
	if l.Mode == LaunchMode {
		return []string{AdapterArg, Flag}
	}
	return []string{AdapterArg}
}

func (p Plugin) Anchor() harness.Anchor {
	if p.Version == (harness.Anchor{}) {
		return harness.Anchor{Command: Name}
	}
	return p.Version
}

func (Plugin) NoDiscovery() string { return "a synthetic plugin for tests" }

var (
	_ harness.OwnAdapter   = Plugin{}
	_ harness.Undiscovered = Plugin{}
	_ harness.Titled       = Plugin{}
)

// Back is the synthetic plugin under another provider name that declares
// whether its sessions come back after their background work: no Waker, so
// with Yes the host reads the tool calls a turn leaves open.
type Back struct {
	Plugin
	Provider string
	Yes      bool
}

func (b Back) Name() string { return b.Provider }

func (b Back) ComesBackAfterBackground() (bool, string) {
	return b.Yes, "a synthetic plugin for tests"
}

var _ harness.ComesBack = Back{}
