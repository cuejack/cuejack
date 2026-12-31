package harness

// The hosted capability: Cuejack launches and drives the session through its
// ACP adapter (internal/host). The plugin gives the catalog seed, the
// harness part of a profile (its binary and settings), the adapter's
// environment and generated files, how the executor bridge is attached, and
// the discovery home. Everything else about a hosted session (ACP, the
// journal, approvals, steering) is harness-neutral.

// Hosted is a plugin whose sessions Cuejack launches.
type Hosted interface {
	Plugin
	// Seed is the plugin's own catalog: what the provider listing shows
	// until discovery reads the adapter, which modes are high-permission,
	// and the mode Cuejack sets by default.
	Seed() Catalog
	// Check validates the harness part of a profile and returns it with the
	// plugin's built-in settings. adapterEnv is the profile's adapter env,
	// which must not set what the plugin sets itself. Path, when set, is
	// absolute.
	Check(l Launch, adapterEnv map[string]string) (Launch, error)
	// BridgeTools names the bridge's tools as the adapter names them in
	// permission requests, so the host allows them itself; nil when the
	// adapter sends no tool identity and LaunchEnv pre-approves them.
	BridgeTools(server string, tools []string) []string
	// BridgeInSession reports whether the bridge is passed to session/new
	// and session/load in mcpServers; otherwise the plugin attaches it in
	// LaunchEnv or in its session `_meta` (Waker.SessionMeta).
	BridgeInSession() bool
	// LaunchEnv returns the variables the plugin sets in the adapter's
	// environment ("NAME=value", in order), which override any inherited
	// value. It may write generated files under stateRoot. be is nil for a
	// run without a session bridge (discovery).
	LaunchEnv(stateRoot string, l Launch, be *BridgeEnv) ([]string, error)
	// LaunchEnvNames lists every variable LaunchEnv may set. A test or
	// smoke run clears those the owner's shell may export.
	LaunchEnvNames() []string
	// HomeEnv returns the variables ("NAME=value", in order) that point the
	// harness at its configuration under home instead of the owner's.
	// Discovery, tests and smoke set them at a temporary home; the caller
	// creates each directory they name.
	HomeEnv(home string) []string
	// PrepareDiscovery writes under home what the harness needs to open a
	// session without the owner's settings or sign-in (after HomeEnv's
	// directories exist).
	PrepareDiscovery(home string) error
	// OwnerEnvPrefixes are the prefixes of variables that hold the owner's
	// own settings for this harness; discovery never passes them on.
	OwnerEnvPrefixes() []string
	// Without names the harness capabilities that the profile's checked
	// launch turns off on purpose, for the profile listings; nil when it
	// turns off none.
	Without(l Launch) []string
	// Speed is the adapter's speed setting, or nil when it has none. ACP's
	// category "speed" does not say which value is which tier, so the
	// plugin names the config option and its values.
	Speed() *SpeedOption
	// ResolvesModels reports whether the adapter takes a model value its
	// session does not list and runs the listed model that the value names
	// (an alias or another spelling of its id), answering with that listed
	// value as the one in effect. When false, an unlisted value fails.
	ResolvesModels() bool
}

// SpeedOption is an adapter's speed setting: the session config option
// that takes it and the adapter's value for each Cuejack speed tier. The
// adapter lists the option only for a model that has more than the
// standard tier; without it the model runs at SpeedNormal.
type SpeedOption struct {
	ConfigID string
	// Values maps each tier, SpeedNormal included, to the adapter's value.
	Values map[string]string
}

// Speed tiers. SpeedNormal is the default of every session that has a
// speed setting.
const (
	SpeedNormal = "normal"
	SpeedFast   = "fast"
)

// SpeedUnknown is the speed in effect when the adapter's speed option is
// present but its current value maps to no tier (codex-acp's "ultrafast",
// for which Cuejack has no tier). It is never a tier nor a target.
const SpeedUnknown = "unknown"

// Tier returns the Cuejack tier of an adapter value, or "".
func (o SpeedOption) Tier(value string) string {
	for tier, v := range o.Values {
		if v == value {
			return tier
		}
	}
	return ""
}

// Launch is the harness part of a profile.
type Launch struct {
	// Profile is the profile's name; generated files carry it.
	Profile string
	// Path is the harness binary the adapter runs; empty when the profile
	// names none.
	Path string
	// Config is the harness-specific settings; their meaning is the
	// plugin's.
	Config map[string]any
	// Mode is the launch mode this adapter process starts in: the profile's
	// mode when the seed marks it one, else "".
	Mode string
	// LeaveOut is the leave-out list of this adapter start (LeavesOut):
	// the owner's list for ResolveLeaveOut, the applied entries for
	// LaunchEnv and SessionMeta; empty for a plugin without the
	// capability.
	LeaveOut LeaveOut
}
