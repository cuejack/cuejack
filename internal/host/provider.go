package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
)

// Provider is the owner's entry for one provider (a harness and its ACP
// adapter): how its adapter starts, optional default model, effort and
// speed, and optional limits. Modes, Models and Efforts restrict a call only when the
// entry lists them (nil: every value the provider offers); listed Modes are
// also the ceiling on the mode in effect. An entry that lists `modes: []`
// allows no mode and is refused. Model and Effort are defaults, below a
// profile's values and a call's options (Resolve). The default mode is not
// here: it is the daemon's setting (Resolve's ownerModes), else the
// plugin's Cuejack default.
type Provider struct {
	Adapter AdapterCommand `json:"adapter"`
	// Path is the harness binary of the provider's profiles (Profile.Path).
	Path    string   `json:"path,omitempty"`
	Model   string   `json:"model,omitempty"`
	Effort  string   `json:"effort,omitempty"`
	Speed   string   `json:"speed,omitempty"`
	Modes   []string `json:"modes,omitempty"`
	Models  []string `json:"models,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
	// Derived marks a launch configuration (adapter, binary) the daemon took
	// in memory from the provider's profiles (a file without this provider's
	// entry). It has no defaults and no limits: profiles never restrict.
	Derived bool `json:"-"`
}

// Options are the settings a delegation requests by name; empty is not
// requested. Effort is the ACP thought level (Profile.Effort); Speed is a
// speed tier (Profile.Speed).
type Options struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Speed  string `json:"speed,omitempty"`
}

// Values maps the options by ACP config option category.
func (o Options) Values() map[string]string {
	return Profile{Mode: o.Mode, Model: o.Model, Effort: o.Effort, Speed: o.Speed}.settings()
}

// Config is the owner's executor configuration from profiles.json, with the
// provider plugins' seed catalogs.
type Config struct {
	Providers map[string]Provider
	Profiles  []Profile
	// Underived says, per provider, why no launch configuration could be
	// taken from its profiles.
	Underived map[string]string
	// Seeds are the provider plugins' own catalogs by provider: what the
	// listing shows until discovery reads the adapter, and which modes are
	// high-permission (harness.Registry.Seeds).
	Seeds map[string]harness.Catalog
	// Digest names the file content LoadConfig read (ProfilesDigest).
	Digest string
}

// Where a snapshot's mode came from (Profile.ModeSource).
const (
	ModeFromCall    = "call"
	ModeFromProfile = "profile"
	ModeFromOwner   = "owner setting"
	ModeFromCuejack = "Cuejack default"
	// ModeFromLimit: the call named no mode, the default was
	// high-permission, and the work's origin allows none (ResolveLimited).
	ModeFromLimit = "limit of the connected agent's Risky steps"
)

// DefaultMode is the mode a provider's session gets when no call or
// profile names one, and where it comes from: the owner's setting, else
// the plugin's Cuejack default.
func (c Config) DefaultMode(provider string, ownerModes map[string]string) (mode, source string) {
	if m := ownerModes[provider]; m != "" {
		return m, ModeFromOwner
	}
	if m := c.Seeds[provider].CuejackDefaultMode; m != "" {
		return m, ModeFromCuejack
	}
	return "", ""
}

// HighPermissionModes lists the modes the provider's seed marks
// high-permission (they skip the owner's approvals).
func (c Config) HighPermissionModes(provider string) []string {
	var out []string
	for _, m := range c.Seeds[provider].Modes {
		if m.HighPermission {
			out = append(out, m.ID)
		}
	}
	return out
}

// Profile returns the named effective profile.
func (c Config) Profile(name string) (Profile, bool) {
	for _, p := range c.Profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

// OptionError refuses a requested option outside the owner's envelope. It
// names the values allowed, which may be none.
type OptionError struct {
	Option  string // model, effort or mode
	Value   string
	Scope   string // "provider claude" or "profile review"
	Allowed []string
}

func (e *OptionError) Error() string {
	if len(e.Allowed) == 0 {
		return fmt.Sprintf("%s %q is not allowed. The %s allows no %s value.", e.Option, e.Value, e.Scope, e.Option)
	}
	return fmt.Sprintf("%s %q is not allowed. The %s allows: %s.", e.Option, e.Value, e.Scope, strings.Join(e.Allowed, ", "))
}

// Allowed lists the values a session may request or adjust to, by option
// name (model, effort, mode). An empty list does not restrict: the
// adapter's offer does, at stage 2. Only the owner's providers entry lists
// values; profiles never restrict.
type Allowed struct {
	Scope                  string
	Models, Efforts, Modes []string
}

func (a Allowed) check(o Options) error {
	for _, c := range []struct {
		name, value string
		list        []string
	}{{"mode", o.Mode, a.Modes}, {"model", o.Model, a.Models}, {"effort", o.Effort, a.Efforts}} {
		if c.value != "" && len(c.list) > 0 && !slices.Contains(c.list, c.value) {
			return &OptionError{Option: c.name, Value: c.value, Scope: a.Scope, Allowed: slices.Clone(c.list)}
		}
	}
	return nil
}

// Envelope returns the owner's limits for a profile's session: its explicit
// provider entry's lists, or none (a generic agent, or a provider without an
// entry).
func (c Config) Envelope(p Profile) Allowed {
	if h, ok := c.Providers[p.Provider]; ok && p.Provider != "" && !h.Derived {
		return h.allowed(p.Provider)
	}
	return Allowed{Scope: "provider " + cmp(p.Provider, "generic")}
}

func (h Provider) allowed(name string) Allowed {
	return Allowed{Scope: "provider " + name, Models: h.Models, Efforts: h.Efforts, Modes: h.Modes}
}

// Resolve returns the configuration snapshot of a new executor session. A call
// names a provider, a profile or both: a profile pre-fills the provider and
// options, and the call's options override them. Precedence is fixed: provider
// entry defaults < profile < call options. A value nobody gives is not set, and
// the harness's own default applies, except the mode and the speed, which
// Cuejack always sets (normal for the speed). Only the owner's explicit
// providers entry limits a requested option (Envelope); nothing is dropped or
// clamped. The snapshot is a Profile in the host's spec format, named after the
// profile or, without one, the provider; it is never registered as a profile.
// It records the owner's limits as its allowed adjustments and the seed's
// high-permission modes.
func (c Config) Resolve(plugins *harness.Registry, profile, provider string, o Options, ownerModes map[string]string) (Profile, error) {
	return c.ResolveLimited(plugins, profile, provider, o, ownerModes, false)
}

// ResolveLimited is Resolve for work whose origin allows no high-permission
// mode when limited (a connected agent's Risky steps): a mode the call did
// not name that is high-permission (the profile's, the owner's default or
// Cuejack's) gives way to the plugin seed's limited default before the
// owner's modes are checked, so the check sees the mode the session gets. A
// named mode is never replaced.
func (c Config) ResolveLimited(plugins *harness.Registry, profile, provider string, o Options, ownerModes map[string]string, limited bool) (Profile, error) {
	var p Profile
	switch {
	case profile != "":
		var ok bool
		if p, ok = c.Profile(profile); !ok {
			return Profile{}, fmt.Errorf("unknown profile %q. %s", profile, c.choices(plugins))
		}
		// A profile is bound to its provider: its model, effort and mode mean
		// nothing for another. Naming another provider is a mistake, never
		// an override.
		if provider != "" && provider != p.Provider {
			return Profile{}, fmt.Errorf("profile %s is for provider %s; drop the profile or use provider %s",
				p.Name, cmp(p.Provider, "generic"), cmp(p.Provider, "generic"))
		}
	case provider != "":
		h, ok := c.Providers[provider]
		if !ok {
			if !slices.Contains(plugins.HostedNames(), provider) {
				return Profile{}, fmt.Errorf("unknown provider %q. %s", provider, c.choices(plugins))
			}
			why := c.Underived[provider]
			if why == "" {
				why = "profiles.json has no providers." + provider + " entry."
			}
			return Profile{}, fmt.Errorf("provider %s is not configured. %s", provider, why)
		}
		p = h.profile(provider)
	default:
		return Profile{}, fmt.Errorf("delegate needs a provider or a profile. %s", c.choices(plugins))
	}
	allowed := c.Envelope(p)
	if err := allowed.check(o); err != nil {
		return Profile{}, err
	}
	if err := checkSpeed(plugins, p.Provider, o.Speed); err != nil {
		return Profile{}, err
	}
	if p.Mode != "" {
		p.ModeSource = ModeFromProfile
	}
	if p.Speed != "" {
		p.SpeedSource = ModeFromProfile
	}
	for _, f := range []struct {
		dst *string
		v   string
	}{{&p.Mode, o.Mode}, {&p.Model, o.Model}, {&p.Effort, o.Effort}, {&p.Speed, o.Speed}} {
		if f.v != "" {
			*f.dst = f.v
		}
	}
	if o.Mode != "" {
		p.ModeSource = ModeFromCall
	}
	if o.Speed != "" {
		p.SpeedSource = ModeFromCall
	}
	// Every session of a provider with a speed setting gets a speed: never
	// the harness's own, which the owner's harness settings decide (Codex's
	// /fast writes service_tier to the config executors read).
	if p.Speed == "" && SpeedTiers(plugins, p.Provider) != nil {
		p.Speed, p.SpeedSource = harness.SpeedNormal, ModeFromCuejack
	}
	// Cuejack always sets the mode of a provider's session: never the
	// harness's own default, which the owner's harness settings decide.
	if p.Mode == "" && p.Provider != "" {
		if m := ownerModes[p.Provider]; m != "" {
			p.Mode, p.ModeSource = m, ModeFromOwner
		} else if m := c.Seeds[p.Provider].CuejackDefaultMode; m != "" {
			p.Mode, p.ModeSource = m, ModeFromCuejack
		}
	}
	high := c.HighPermissionModes(p.Provider)
	if m := c.Seeds[p.Provider].LimitedDefaultMode; limited && o.Mode == "" && m != "" && slices.Contains(high, p.Mode) {
		p.Mode, p.ModeSource = m, ModeFromLimit
	}
	if d := p.ModeSource == ModeFromOwner || p.ModeSource == ModeFromCuejack || p.ModeSource == ModeFromLimit; d &&
		len(allowed.Modes) > 0 && !slices.Contains(allowed.Modes, p.Mode) {
		return Profile{}, fmt.Errorf("the default mode %s (%s) is not allowed. The provider %s allows: %s. Name a mode; to set the default, give your user this command: cuejack admin settings --default-mode %s=MODE",
			p.Mode, p.ModeSource, p.Provider, strings.Join(allowed.Modes, ", "), p.Provider)
	}
	p.Adjust = Adjustments{Modes: allowed.Modes, Models: allowed.Models, Efforts: allowed.Efforts}
	p.HighPermissionModes = high
	// The mode is always held exactly (stage 2), whoever chose it.
	requested := o.Values()
	if p.Mode != "" {
		requested["mode"] = p.Mode
	}
	k := &Constraints{Requested: slices.Sorted(maps.Keys(requested))}
	if len(allowed.Modes) > 0 {
		k.ModeCeiling = slices.Clone(allowed.Modes)
	}
	if len(k.Requested) > 0 || len(k.ModeCeiling) > 0 {
		p.Constraints = k
	}
	return p.Effective(plugins)
}

// choices names what a call can delegate to: the configured providers and
// the profiles with their providers.
func (c Config) choices(plugins *harness.Registry) string {
	var providers, profiles []string
	for _, name := range plugins.HostedNames() {
		if _, ok := c.Providers[name]; ok {
			providers = append(providers, name)
		}
	}
	for _, p := range c.Profiles {
		profiles = append(profiles, p.Name+" ("+cmp(p.Provider, "generic")+")")
	}
	return "Providers: " + cmp(strings.Join(providers, ", "), "none") + ". Profiles: " + cmp(strings.Join(profiles, ", "), "none") + "."
}

func cmp(v, empty string) string {
	if v == "" {
		return empty
	}
	return v
}

// profile is the provider's entry as a session configuration: its adapter,
// binary and defaults.
func (h Provider) profile(name string) Profile {
	return Profile{Name: name, Purpose: "provider " + name + " defaults", Provider: name, Adapter: h.Adapter,
		Path: h.Path, Model: h.Model, Effort: h.Effort, Speed: h.Speed}
}

// ProviderProfile is the provider's entry as a session configuration, for
// an availability check or a discovery run.
func (c Config) ProviderProfile(plugins *harness.Registry, name string) (Profile, bool) {
	h, ok := c.Providers[name]
	if !ok {
		return Profile{}, false
	}
	p, err := h.profile(name).Effective(plugins)
	return p, err == nil
}

// LoadConfig reads {"providers": {...}, "profiles": [...]}. Paths may start
// with ~/ or ./ and ../. A provider entry fills what a
// profile of that provider leaves out (adapter, binary, defaults), and the
// profile's values must lie in the entry's lists. A provider without an
// entry takes its launch configuration (adapter, binary) in memory from its
// profiles when they agree on it, with no defaults and no limits. A profile
// pre-fills values and describes a purpose; it never restricts, so the old
// `adjust` lists are refused. The file is never rewritten.
func LoadConfig(plugins *harness.Registry, path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return ParseConfig(plugins, b, path)
}

// ParseConfig is LoadConfig of the bytes b, read from path: relative paths
// in it are relative to path's directory.
func ParseConfig(plugins *harness.Registry, b []byte, path string) (Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Config{}, err
	}
	dir := filepath.Dir(abs)
	var file struct {
		Providers map[string]Provider `json:"providers"`
		Profiles  []fileProfile       `json:"profiles"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return Config{}, decodeError(err, path)
	}
	// The file is one document: a second Decode finds only its end.
	if err := dec.Decode(&json.RawMessage{}); err != io.EOF {
		return Config{}, &ConfigError{Stage: "decode", Class: "more than one document",
			err: fmt.Errorf("profiles %s: the file holds more than one JSON document", path)}
	}

	fail := func(format string, args ...any) (Config, error) {
		return Config{}, &ConfigError{Stage: "check", Class: "invalid content",
			err: fmt.Errorf("profiles %s: "+format, append([]any{path}, args...)...)}
	}
	cfg := Config{Providers: map[string]Provider{}, Underived: map[string]string{}, Digest: ProfilesDigest(b, true)}
	for name, h := range file.Providers {
		if !slices.Contains(plugins.HostedNames(), name) {
			return fail("unknown provider %q; providers are %s", name, strings.Join(plugins.HostedNames(), ", "))
		}
		if err := checkOwnCommand(plugins, name, h.Adapter); err != nil {
			return fail("provider %s: %v", name, err)
		}
		if err := h.validate(plugins, name, dir); err != nil {
			return fail("provider %s: %v", name, err)
		}
		cfg.Providers[name] = h
	}
	seen := map[string]bool{}
	for _, fp := range file.Profiles {
		p := fp.profile()
		if err := checkOwnCommand(plugins, p.Provider, p.Adapter); err != nil {
			return fail("profile %s: %v", p.Name, err)
		}
		if err := p.resolvePaths(dir); err != nil {
			return fail("profile %s: %v", p.Name, err)
		}
		if h, ok := cfg.Providers[p.Provider]; ok {
			p = h.fill(plugins, p)
			if err := h.contains(p); err != nil {
				return fail("profile %s: %v", p.Name, err)
			}
		}
		e, err := p.Effective(plugins)
		if err != nil {
			return fail("%v", err)
		}
		if seen[e.Name] {
			return fail("duplicate profile %q", e.Name)
		}
		seen[e.Name] = true
		cfg.Profiles = append(cfg.Profiles, e)
	}
	cfg.derive(plugins)
	return cfg, nil
}

// ConfigError is a profiles file that does not load. Error is the detailed
// diagnosis for the caller of an explicit operation; it can hold the file's
// own text (a key's name, a value). Describe, which redact.Cause uses, is the
// stage and class only: the form a log keeps.
type ConfigError struct {
	Stage string // "decode" or "check"
	Class string // fixed words
	err   error
}

func (e *ConfigError) Error() string    { return e.err.Error() }
func (e *ConfigError) Unwrap() error    { return e.err }
func (e *ConfigError) Describe() string { return "profiles " + e.Stage + ": " + e.Class }

// decodeError is the strict decoder's err as a ConfigError, with advice
// for a renamed or removed key.
func decodeError(err error, path string) error {
	class := redact.Cause(err)
	detail := fmt.Errorf("profiles %s: %w", path, err)
	// The decoder matches names in any case, so a key is named in any case.
	if m := unknownField.FindStringSubmatch(err.Error()); m != nil {
		class = "unknown key"
		for old, now := range renamedKeys {
			if strings.EqualFold(m[1], old) {
				detail = fmt.Errorf("profiles %s: the key %q is renamed. Use %s: %w", path, m[1], now, err)
			}
		}
		if strings.EqualFold(m[1], "mode") { // only a providers entry lacks it
			detail = fmt.Errorf("profiles %s: a providers entry has no %q any more (%w). The default mode is a daemon setting; to set it, give your user this command: cuejack admin settings --default-mode PROVIDER=MODE", path, m[1], err)
		}
		if strings.EqualFold(m[1], "adjust") {
			detail = fmt.Errorf("profiles %s: the key %q is removed. Profiles do not restrict values; to limit what a delegation may request, list modes, models or efforts in a providers entry: %w", path, m[1], err)
		}
	}
	return &ConfigError{Stage: "decode", Class: class, err: detail}
}

// ProfilesConfig is the configuration of effective profiles without
// provider entries, with the launch configurations taken from them
// (LoadConfig).
func ProfilesConfig(plugins *harness.Registry, profiles []Profile) Config {
	cfg := Config{Providers: map[string]Provider{}, Underived: map[string]string{}, Profiles: profiles}
	cfg.derive(plugins)
	return cfg
}

// derive gives each provider without an entry the launch configuration of
// its profiles.
func (c *Config) derive(plugins *harness.Registry) {
	for _, name := range plugins.HostedNames() {
		if _, ok := c.Providers[name]; ok {
			continue
		}
		h, why := derive(plugins, name, c.Profiles)
		if why != "" {
			c.Underived[name] = why
			continue
		}
		c.Providers[name] = h
	}
}

// fileProfile is a profile as profiles.json holds it: only what the owner
// sets. It has no adjust, constraints or highPermissionModes, so the strict
// decoder refuses those keys in any spelling; a stored snapshot or spec
// decodes Profile, which keeps them.
type fileProfile struct {
	Name         string         `json:"name"`
	Purpose      string         `json:"purpose"`
	Provider     string         `json:"provider,omitempty"`
	Adapter      AdapterCommand `json:"adapter"`
	Mode         string         `json:"mode,omitempty"`
	Model        string         `json:"model,omitempty"`
	Effort       string         `json:"effort,omitempty"`
	Speed        string         `json:"speed,omitempty"`
	Permissions  string         `json:"permissions,omitempty"`
	Path         string         `json:"path,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
	AutoAllow    []string       `json:"autoAllow,omitempty"`
	WorktreeRoot string         `json:"worktreeRoot,omitempty"`
	KeepSession  *bool          `json:"keepSession,omitempty"`
}

func (f fileProfile) profile() Profile {
	return Profile{Name: f.Name, Purpose: f.Purpose, Provider: f.Provider, Adapter: f.Adapter, Mode: f.Mode, Model: f.Model,
		Effort: f.Effort, Speed: f.Speed, Permissions: f.Permissions, Path: f.Path, Config: f.Config,
		AutoAllow: f.AutoAllow, WorktreeRoot: f.WorktreeRoot, KeepSession: f.KeepSession}
}

// unknownField finds the key the strict decoder refused.
var unknownField = regexp.MustCompile(`unknown field "([^"]*)"`)

// renamedKeys are profiles.json keys renamed without an alias, with what to
// use instead; a file that still has one fails to load naming it.
var renamedKeys = map[string]string{
	"thinking":  `"effort"`,
	"harnesses": `"providers"`,
	"harness":   `"provider" in a profile`,
}

// validate checks an explicit entry: its paths and adapter as a session
// configuration would (Effective) and its defaults within its lists.
// Absent modes allow every mode; `modes: []` allows none and is refused.
func (h *Provider) validate(plugins *harness.Registry, name, dir string) error {
	p := h.profile(name)
	if err := p.resolvePaths(dir); err != nil {
		return err
	}
	h.Adapter, h.Path = p.Adapter, p.Path
	if _, err := p.Effective(plugins); err != nil {
		return err
	}
	if h.Modes != nil && len(h.Modes) == 0 {
		return fmt.Errorf("modes is empty, so it allows no mode. Leave modes out to allow every mode the provider offers, or list the modes to allow")
	}
	return Allowed{Scope: "its own lists", Models: h.Models, Efforts: h.Efforts, Modes: h.Modes}.
		check(Options{Model: h.Model, Effort: h.Effort})
}

// checkOwnCommand refuses an adapter command for a provider whose harness
// binary is its own adapter: its command follows the launch.
func checkOwnCommand(plugins *harness.Registry, provider string, a AdapterCommand) error {
	if len(a.Command) > 0 && OwnAdapter(plugins, provider) {
		return fmt.Errorf("provider %s is its own adapter: set path to its binary and leave out the adapter command (adapter env is allowed)", provider)
	}
	return nil
}

// fill gives a profile what it leaves to its provider entry: adapter, binary
// and default values. A provider that is its own adapter has no adapter
// command in the file, so its entry gives only the env, when the profile
// sets none.
func (h Provider) fill(plugins *harness.Registry, p Profile) Profile {
	switch {
	case OwnAdapter(plugins, p.Provider):
		if p.Adapter.Env == nil {
			p.Adapter.Env = h.Adapter.Env
		}
	case len(p.Adapter.Command) == 0:
		p.Adapter = h.Adapter
	}
	if p.Path == "" {
		p.Path = h.Path
	}
	for _, f := range []struct {
		dst *string
		v   string
	}{{&p.Model, h.Model}, {&p.Effort, h.Effort}, {&p.Speed, h.Speed}} {
		if *f.dst == "" {
			*f.dst = f.v
		}
	}
	return p
}

// contains checks that an effective profile's values lie in the entry's
// lists.
func (h Provider) contains(p Profile) error {
	return h.allowed(p.Provider).check(Options{Mode: p.Mode, Model: p.Model, Effort: p.Effort})
}

// derive takes a provider's launch configuration (adapter, binary) from its
// profiles, which must agree on it; otherwise it says why there is none. It
// takes no defaults and no limits.
func derive(plugins *harness.Registry, name string, profiles []Profile) (Provider, string) {
	var h Provider
	var first string
	for _, p := range profiles {
		if p.Provider != name {
			continue
		}
		a := p.Adapter
		if OwnAdapter(plugins, name) {
			// Its command follows each profile's launch mode.
			a.Command = nil
		}
		if first == "" {
			first = p.Name
			h = Provider{Adapter: a, Path: p.Path, Derived: true}
		} else if !reflect.DeepEqual(h.Adapter, a) || h.Path != p.Path {
			return Provider{}, fmt.Sprintf("Profiles %s and %s use different adapters or binaries. Add a providers.%s entry.", first, p.Name, name)
		}
	}
	if first == "" {
		return Provider{}, "profiles.json has no providers." + name + " entry and no " + name + " profile."
	}
	h.Adapter.Env = maps.Clone(h.Adapter.Env) // not shared with the first profile
	return h, ""
}
