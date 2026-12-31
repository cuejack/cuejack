package host

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// Profile is owner configuration for one kind of executor session.
type Profile struct {
	Name        string         `json:"name"`
	Purpose     string         `json:"purpose"`
	Provider    string         `json:"provider,omitempty"` // a hosted plugin's name, or empty for a generic ACP agent
	Adapter     AdapterCommand `json:"adapter"`
	Mode        string         `json:"mode,omitempty"`
	Model       string         `json:"model,omitempty"`
	Effort      string         `json:"effort,omitempty"`      // the ACP thought level
	Speed       string         `json:"speed,omitempty"`       // a speed tier (harness.SpeedOption)
	Permissions string         `json:"permissions,omitempty"` // relay (default) or reject
	Adjust      Adjustments    `json:"adjust,omitempty"`
	// Path is the harness binary the adapter runs, and Config the
	// harness-specific settings; the provider's plugin checks and applies
	// both (harness.Hosted). A generic ACP agent has neither.
	Path   string         `json:"path,omitempty"`
	Config map[string]any `json:"config,omitempty"`
	// AutoAllow lists tool names whose permission requests the host answers
	// allow_once itself. It matches only the name the adapter sends in the
	// request (toolCall.name), never the title, which may be model text.
	AutoAllow []string `json:"autoAllow,omitempty"`
	// WorktreeRoot holds this profile's context worktrees; empty selects
	// <state>/worktrees.
	WorktreeRoot string `json:"worktreeRoot,omitempty"`
	// KeepSession keeps (true) or deletes (false) the harness session of a
	// context the profile starts when it closes; nil leaves it to the
	// delegation, else the owner's setting.
	KeepSession *bool `json:"keepSession,omitempty"`
	// Constraints come from a delegation (Config.Resolve), never from
	// profiles.json, which refuses them.
	Constraints *Constraints `json:"constraints,omitempty"`
	// HighPermissionModes are the provider's modes that skip the owner's
	// approvals, recorded from its seed at delegation (Config.Resolve); a
	// task in one is marked. profiles.json refuses them.
	HighPermissionModes []string `json:"highPermissionModes,omitempty"`
	// ModeSource says who chose Mode in a snapshot: call, profile, owner
	// setting or Cuejack default (Config.Resolve). profiles.json refuses it.
	ModeSource string `json:"modeSource,omitempty"`
	// SpeedSource says who chose Speed in a snapshot: call, profile or
	// Cuejack default (Config.Resolve). profiles.json refuses it.
	SpeedSource string `json:"speedSource,omitempty"`
}

// Constraints bind a session beyond its targets. The mode in effect must be
// one of ModeCeiling (when set), and each category in Requested (the
// call's explicit options, by ACP category) must hold exactly as targeted:
// a side effect to it is never accepted.
type Constraints struct {
	ModeCeiling []string `json:"modeCeiling,omitempty"`
	Requested   []string `json:"requested,omitempty"`
}

// strict marks the categories a delegation requested explicitly.
func (p Profile) strict() map[string]bool {
	out := map[string]bool{}
	if p.Constraints != nil {
		for _, c := range p.Constraints.Requested {
			out[c] = true
		}
	}
	return out
}

// ceiling is the modes the session's mode in effect must lie in, or nil.
func (p Profile) ceiling() []string {
	if p.Constraints == nil {
		return nil
	}
	return p.Constraints.ModeCeiling
}

// AdapterCommand starts the ACP adapter. Package records the pinned adapter
// package for humans; the command is what runs.
type AdapterCommand struct {
	Command []string          `json:"command"`
	Package string            `json:"package,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Adjustments lists the next-turn values an orchestrator may select. An
// empty list does not restrict. In a snapshot they are the owner's limits
// (Config.Resolve); profiles.json refuses them.
type Adjustments struct {
	Modes   []string `json:"modes,omitempty"`
	Models  []string `json:"models,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
}

const (
	PermissionsRelay  = "relay"
	PermissionsReject = "reject"
)

// bridgeTools are the bridge's tools. A plugin names them as its adapter
// does in permission requests (harness.Hosted.BridgeTools), and the host
// allows them itself. Reporting is how an executor finishes; the report
// itself is validated by the host.
var bridgeTools = []string{"task_done", "ask", "send", "task"}

// BridgeTools names the bridge's tools, which every executor session runs
// without asking.
func BridgeTools() []string { return append([]string(nil), bridgeTools...) }

var (
	profileName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// resolvePaths expands the file-level spellings of the profile's paths. A
// bare name such as "node" stays as written, so Effective refuses it rather
// than guess between PATH and the profiles directory.
func (p *Profile) resolvePaths(dir string) error {
	resolve := func(v *string) error {
		switch s := *v; {
		case s == "~" || strings.HasPrefix(s, "~/"):
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("cannot expand %s: %w", s, err)
			}
			*v = filepath.Join(home, strings.TrimPrefix(s, "~"))
		case strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../"):
			*v = filepath.Join(dir, s)
		}
		return nil
	}
	if len(p.Adapter.Command) > 0 {
		// A copy: the slice is the decoded file's.
		p.Adapter.Command = append([]string(nil), p.Adapter.Command...)
		if err := resolve(&p.Adapter.Command[0]); err != nil {
			return err
		}
	}
	for _, v := range []*string{&p.Path, &p.WorktreeRoot} {
		if *v != "" {
			if err := resolve(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// Effective validates the profile and applies built-in harness defaults.
func (p Profile) Effective(plugins *harness.Registry) (Profile, error) {
	if !profileName.MatchString(p.Name) {
		return p, fmt.Errorf("invalid profile name %q", p.Name)
	}
	fail := func(format string, args ...any) (Profile, error) {
		return p, fmt.Errorf("profile %s: "+format, append([]any{p.Name}, args...)...)
	}
	if p.Purpose == "" {
		return fail("purpose is required")
	}
	if p.WorktreeRoot != "" && (!filepath.IsAbs(p.WorktreeRoot) || filepath.Clean(p.WorktreeRoot) != p.WorktreeRoot) {
		return fail("worktreeRoot must be an absolute clean path")
	}
	_, own := ownAdapter(plugins, p.Provider)
	if !own && (len(p.Adapter.Command) == 0 || !filepath.IsAbs(p.Adapter.Command[0])) {
		return fail("adapter command must start with an absolute path, ~/ or ./ (relative to the profiles file); a bare name is not looked up on PATH")
	}
	for k := range p.Adapter.Env {
		if !envName.MatchString(k) {
			return fail("invalid env name %q", k)
		}
	}
	switch p.Permissions {
	case "":
		p.Permissions = PermissionsRelay
	case PermissionsRelay, PermissionsReject:
	default:
		return fail("permissions must be relay or reject")
	}
	if err := checkAutoAllow(p.AutoAllow); err != nil {
		return fail("%v", err)
	}
	env := map[string]string{}
	for k, v := range p.Adapter.Env {
		env[k] = v
	}
	p.Adapter.Env = env
	if err := checkSpeed(plugins, p.Provider, p.Speed); err != nil {
		return fail("%v", err)
	}
	if p.Provider == "" {
		if p.Path != "" || p.Config != nil {
			return fail("path and config require a provider")
		}
		return p, nil
	}
	h, ok := plugins.Hosted(p.Provider)
	if !ok {
		return fail("unknown provider %q", p.Provider)
	}
	// The harness home names the account its limits belong to; a relative one
	// would name another home in each session's working directory.
	for _, kv := range h.HomeEnv("/") {
		name, _, _ := strings.Cut(kv, "=")
		if v, set := env[name]; set && !filepath.IsAbs(v) {
			return fail("%s in the adapter env must be an absolute path, not %q", name, v)
		}
	}
	l, err := h.Check(p.launch(plugins), env)
	if err != nil {
		return fail("%v", err)
	}
	p.Path, p.Config = l.Path, l.Config
	if o, ok := h.(harness.OwnAdapter); ok {
		// The harness binary is the adapter: its command follows the checked
		// launch, the launch mode included, each time.
		if p.Path == "" {
			return fail("provider %s is its own adapter: set path to its binary (an absolute path)", p.Provider)
		}
		l.Mode = p.launchMode(plugins).mode
		p.Adapter.Command = append([]string{p.Path}, o.AdapterArgs(l)...)
	}
	for _, name := range h.BridgeTools(harness.BridgeServer, bridgeTools) {
		if !contains(p.AutoAllow, name) {
			p.AutoAllow = append(append([]string(nil), p.AutoAllow...), name)
		}
	}
	return p, nil
}

// MaxAutoAllow bounds a profile's autoAllow list.
const MaxAutoAllow = 32

// checkAutoAllow checks the tool names a profile auto-allows: each is one
// exact tool name as the adapter sends it, 1 to 128 bytes of printable text
// without "*", listed once. A name never stands for others, so the list
// allows only what the owner wrote.
func checkAutoAllow(names []string) error {
	if len(names) > MaxAutoAllow {
		return fmt.Errorf("autoAllow has %d names; at most %d", len(names), MaxAutoAllow)
	}
	for i, n := range names {
		switch {
		case len(n) == 0 || len(n) > 128:
			return fmt.Errorf("autoAllow name %q must be 1 to 128 bytes", n)
		case strings.Contains(n, "*"):
			return fmt.Errorf("autoAllow name %q has \"*\": each name is one exact tool name, there is no pattern", n)
		case strings.IndexFunc(n, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }) >= 0:
			return fmt.Errorf("autoAllow name %q has a space or a control character", n)
		case slices.Contains(names[:i], n):
			return fmt.Errorf("autoAllow lists %q twice", n)
		}
	}
	return nil
}

// Without names the harness capabilities the profile turns off on purpose
// (harness.Hosted.Without); nil for a generic ACP agent.
func (p Profile) Without(plugins *harness.Registry) []string {
	if h, ok := plugins.Hosted(p.Provider); ok {
		return h.Without(p.launch(plugins))
	}
	return nil
}

// launch is the profile's harness part, with its launch mode.
func (p Profile) launch(plugins *harness.Registry) harness.Launch {
	return harness.Launch{Profile: p.Name, Path: p.Path, Config: p.Config, Mode: p.launchMode(plugins).mode}
}

// launchMode is the launch mode the profile's adapter starts in: its mode,
// when the provider's seed marks it one.
func (p Profile) launchMode(plugins *harness.Registry) launchMode {
	return launchModeOf(plugins, p.Provider, p.Mode)
}

// Environ is base plus the profile's adapter env, which wins.
func (p Profile) Environ(base []string) []string {
	keys := make([]string, 0, len(p.Adapter.Env))
	for k := range p.Adapter.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(base)+len(keys))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := p.Adapter.Env[name]; !ok {
			out = append(out, kv)
		}
	}
	for _, k := range keys {
		out = append(out, k+"="+p.Adapter.Env[k])
	}
	return out
}

// Unavailable says why this machine cannot start the profile's sessions: its
// adapter command, or the harness binary it names, is not an executable
// file. Empty means available. It checks paths only and starts nothing.
func (p Profile) Unavailable() string {
	if !executable(p.Adapter.Command[0]) {
		return "adapter command " + p.Adapter.Command[0] + " is not an executable file"
	}
	if p.Path != "" && !executable(p.Path) {
		return "path " + p.Path + " is not an executable file"
	}
	return ""
}

func executable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// settings lists the requested values by config option category; the speed
// is Cuejack's own category (speedOption).
func (p Profile) settings() map[string]string {
	out := map[string]string{}
	for k, v := range map[string]string{"mode": p.Mode, "model": p.Model, "thought_level": p.Effort, "speed": p.Speed} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// allows reports whether the configuration allows value for a category: a
// side effect to it is accepted. An empty list does not restrict.
func (p Profile) allows(category, value string) bool {
	var list []string
	switch category {
	case "mode":
		list = p.Adjust.Modes
	case "model":
		list = p.Adjust.Models
	case "thought_level":
		list = p.Adjust.Efforts
	case "speed":
		// The owner does not limit speeds; a speed the model lacks is
		// cleared to the default, never accepted as a side effect.
		return false
	default:
		return false
	}
	return len(list) == 0 || contains(list, value)
}

// HighPermission reports whether mode is one of the snapshot's
// high-permission modes.
func (p Profile) HighPermission(mode string) bool {
	return mode != "" && contains(p.HighPermissionModes, mode)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

var clientInfo = acp.Implementation{Name: "cuejack-host", Version: "0"}
