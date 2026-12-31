package harness

import (
	"fmt"
	"slices"
)

// Declarations of a hosted plugin whose harness is its own ACP adapter
// (docs/modules/harness-own-adapter.md). The core names no harness: each
// difference is one interface or one declared field.

// An OwnAdapter is a hosted plugin whose harness binary is its own ACP
// adapter: no adapter of the npm set serves it.
type OwnAdapter interface {
	Hosted
	// AdapterArgs are the arguments after the harness binary that start
	// its ACP adapter for the checked launch, with its launch mode
	// (Launch.Mode) applied.
	AdapterArgs(l Launch) []string
	// Anchor is the harness version this build was checked with, in
	// place of the adapter set's harnesses.json.
	Anchor() Anchor
}

// A TempEnver is a hosted plugin whose harness puts its temporary files
// in a directory named by a variable of its own, not TMPDIR. TempEnv
// returns the variables ("NAME=value") that point it at tmp; discovery
// sets them at its private tmp, so a discovery run leaves nothing outside
// its temporary root.
type TempEnver interface {
	Hosted
	TempEnv(tmp string) []string
}

// An AdapterLogger is an own-adapter plugin whose harness writes a log
// of its own: LogArgs are the arguments that send it to file.
type AdapterLogger interface {
	OwnAdapter
	LogArgs(file string) []string
}

// Anchor is an own-adapter plugin's version anchor: the version fields
// an attached surface declares (Surface).
type Anchor struct {
	// Command is the CLI whose --version line gives the harness version.
	Command string
	// CheckedWith is the harness version a dated record of the
	// integration ran; "" when none did.
	CheckedWith string
}

// An Undiscovered plugin has no discovery run. NoDiscovery says why, in
// one short line.
type Undiscovered interface {
	Hosted
	NoDiscovery() string
}

// LaunchMode returns the ACP mode a session reports under mode when the
// catalog marks mode a launch mode; ok is false otherwise.
func (c Catalog) LaunchMode(mode string) (acpMode string, ok bool) {
	for _, m := range c.Modes {
		if m.ID == mode && m.ACPMode != "" {
			return m.ACPMode, true
		}
	}
	return "", false
}

// WithLaunchModes is c with each launch mode of seed that c does not list
// added at the end: an adapter never lists a launch mode, so a catalog
// read from it (discovery, a session) gets them from the seed.
func (c Catalog) WithLaunchModes(seed Catalog) Catalog {
	modes := slices.Clone(c.Modes)
	for _, m := range seed.Modes {
		if m.ACPMode != "" && !slices.ContainsFunc(modes, func(x Choice) bool { return x.ID == m.ID }) {
			modes = append(modes, m)
		}
	}
	c.Modes = modes
	return c
}

// checkOwnAdapter refuses an own-adapter plugin's launch modes and anchor
// that the core cannot use.
func checkOwnAdapter(p Plugin) error {
	o, ok := p.(OwnAdapter)
	if !ok {
		return nil
	}
	if o.Anchor().Command == "" {
		return fmt.Errorf("harness plugin %q is its own adapter and names no version command", p.Name())
	}
	seed := o.Seed()
	for _, m := range seed.Modes {
		if m.ACPMode == "" {
			continue
		}
		if _, launch := seed.LaunchMode(m.ACPMode); launch || m.ACPMode == m.ID {
			return fmt.Errorf("harness plugin %q: launch mode %q must name an ACP mode that is not a launch mode", p.Name(), m.ID)
		}
		if m.ID == seed.LimitedDefaultMode {
			return fmt.Errorf("harness plugin %q: launch mode %q cannot be the limited default mode", p.Name(), m.ID)
		}
	}
	return nil
}
