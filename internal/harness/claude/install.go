package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	claudecode "github.com/cuejack/cuejack/integrations/claude-code"
	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/harness/skills"
)

// Marketplace is the directory marketplace integrate adds under Cuejack's
// state directory. It holds two plugins, both installed: PluginID, the Mod,
// and NoticesID, its companion that draws the Mod's digest rows (Claude Code
// skips a plugin's ui.render hooks for a prompt that plugin raised, so the
// Mod cannot draw them).
const (
	Marketplace = "cuejack-local"
	PluginID    = "cuejack@" + Marketplace
	NoticesID   = "cuejack-notices@" + Marketplace
)

// marketPlugins are the marketplace's plugins: the id and the folder under
// Dir that holds it, the same folder as in the embedded files.
var marketPlugins = []struct{ ID, Dir string }{{PluginID, "plugin"}, {NoticesID, "notices"}}

// MinVersion is the first Claude Code release with Mods. It is a capability
// minimum: below it the plugin's Mod never loads, so integrate refuses.
var MinVersion = Version{2, 1, 287}

// Version is a Claude Code release, major.minor.patch.
type Version [3]int

var versionPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)\b`)

// ParseVersion reads `claude --version` output, such as "2.1.290 (Claude Code)".
func ParseVersion(out string) (Version, error) {
	m := versionPattern.FindStringSubmatch(string(bytes.TrimSpace([]byte(out))))
	if m == nil {
		return Version{}, fmt.Errorf("unrecognized claude --version output %q", out)
	}
	var v Version
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, nil
}

func (v Version) Less(o Version) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] < o[i]
		}
	}
	return false
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// Runner runs the owner's claude CLI and returns its standard output. Its
// environment is the caller's, so CLAUDE_CONFIG_DIR picks the configuration.
type Runner func(ctx context.Context, args ...string) ([]byte, error)

// Setup is what integrate installs: the plugin's MCP server runs Command
// against StateDir, and the Mod reaches the daemon at AgentSocket.
type Setup struct {
	Command     string
	StateDir    string
	AgentSocket string
	// Preapprove names the plugin's MCP tools the Mod allows without asking;
	// empty turns pre-approval off.
	Preapprove []string
	// Preapproval, when set, decides Preapprove (Tools or none) from the
	// plugin as found.
	Preapproval *integration.Preapproval
	// KeepDisabled refuses (DisabledError) to change a plugin that the owner
	// disabled.
	KeepDisabled bool
	// Tools names every originator tool of the plugin's MCP server, which
	// the Mod denies in a Cuejack executor session unless the owner allows
	// nested delegation.
	Tools []string
	// ConfigDir is the Claude Code configuration directory integrate
	// installs into (CLAUDE_CONFIG_DIR, else $HOME/.claude), the account
	// the Mod's usage reports name; "" when unknown.
	ConfigDir string
	// Home pins the personal skill root; empty uses this process's HOME.
	Home string
}

var toolName = regexp.MustCompile(`^[a-z][a-z_]*$`)

// preapprovedLine is the config.js line that lists the pre-approved tools.
const preapprovedLine = "export const preapproved = "

// configDirLine is the config.js line that names the configuration
// directory.
const configDirLine = "export const configDir = "

// skillHomeLine pins status to the HOME used for the shared skill install.
const skillHomeLine = "export const skillHome = "

// usageHookLine is the config.js line with the argument vector the Mod runs to
// hand a token usage item to the spool: this binary, its state directory and
// the hidden hook command. The Mod runs it as it is; the child gets no Cuejack
// variable, so the state directory is always named.
const usageHookLine = "export const usageHook = "

// UsageHookArgv is that argument vector for a command and a state
// directory.
func UsageHookArgv(command, state string) []string {
	return []string{command, "--state-dir", state, harness.UsageHookCommand, "--client", Name}
}

// Dir is the marketplace directory integrate owns under a state directory.
func Dir(state string) string { return filepath.Join(state, "integrations", "claude") }

// maxSocketPath is the longest Unix socket path a Mod's fetch accepts.
const maxSocketPath = 100

// files are the marketplace's files by path relative to Dir: the embedded
// plugin and the generated config.js, .mcp.json and
// marketplace.json.
func (s Setup) files() (map[string][]byte, error) {
	for name, p := range map[string]string{"command": s.Command, "state directory": s.StateDir, "agent socket": s.AgentSocket} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return nil, fmt.Errorf("the %s must be a clean absolute path, not %q", name, p)
		}
	}
	if s.ConfigDir != "" && (!filepath.IsAbs(s.ConfigDir) || filepath.Clean(s.ConfigDir) != s.ConfigDir) {
		return nil, fmt.Errorf("the Claude Code configuration directory must be a clean absolute path, not %q", s.ConfigDir)
	}
	if s.Home != "" && (!filepath.IsAbs(s.Home) || filepath.Clean(s.Home) != s.Home) {
		return nil, fmt.Errorf("the skill HOME must be a clean absolute path, not %q", s.Home)
	}
	if len(s.AgentSocket) > maxSocketPath {
		return nil, fmt.Errorf("the agent socket path %s is longer than the %d bytes a Claude Code Mod can reach; use a shorter --state-dir", s.AgentSocket, maxSocketPath)
	}
	out := map[string][]byte{}
	var err error
	for _, p := range marketPlugins {
		err := fs.WalkDir(claudecode.Files, p.Dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := claudecode.Files.ReadFile(path)
			out[path] = b
			return err
		})
		if err != nil {
			return nil, err
		}
		// The card modules of both plugins.
		err = fs.WalkDir(claudecode.Files, "shared", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := claudecode.Files.ReadFile(path)
			out[p.Dir+"/hooks/"+d.Name()] = b
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	for _, t := range append(append([]string{}, s.Preapprove...), s.Tools...) {
		if !toolName.MatchString(t) {
			return nil, fmt.Errorf("invalid tool name %q", t)
		}
	}
	socket, _ := json.Marshal(s.AgentSocket)
	preapproved, _ := json.Marshal(append([]string{}, s.Preapprove...))
	tools, _ := json.Marshal(append([]string{}, s.Tools...))
	configDir, _ := json.Marshal(s.ConfigDir)
	home := s.Home
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	skillHome, _ := json.Marshal(home)
	usageHook, _ := json.Marshal(UsageHookArgv(s.Command, s.StateDir))
	out["plugin/hooks/config.js"] = []byte("// Written by cuejack integrate claude: the daemon's agent socket, the\n" +
		"// plugin tools the Mod pre-approves (none with --no-preapprove), every\n" +
		"// originator tool, which it refuses in an executor session, the\n" +
		"// configuration directory it was installed into, which its usage\n" +
		"// reports name, the skill HOME, and the command that takes a token\n" +
		"// usage item.\n" +
		"export const agentSocket = " + string(socket) + "\n" + preapprovedLine + string(preapproved) + "\n" +
		"export const originatorTools = " + string(tools) + "\n" + configDirLine + string(configDir) + "\n" + skillHomeLine + string(skillHome) + "\n" +
		usageHookLine + string(usageHook) + "\n")
	out["notices/hooks/config.js"] = []byte("// Written by cuejack integrate claude: the daemon's agent socket.\n" +
		"export const agentSocket = " + string(socket) + "\n")
	// hooks.json adds the PermissionRequest command hook to the Mod: a Mod's
	// handler has a 10 s budget, too short for an owner's answer from a device.
	var hooks map[string]any
	if err := json.Unmarshal(out["plugin/hooks/hooks.json"], &hooks); err != nil {
		return nil, fmt.Errorf("the embedded hooks.json: %w", err)
	}
	hooks["hooks"] = map[string]any{harness.HookPermission: []map[string]any{{"matcher": "*", "hooks": []map[string]any{{
		"type": "command", "command": PromptHookCommand(s.Command, s.StateDir), "timeout": HookTimeout}}}}}
	out["plugin/hooks/hooks.json"] = indent(hooks)
	mcp := map[string]any{"mcpServers": map[string]any{"cuejack": map[string]any{
		"command": s.Command, "args": []string{"--state-dir", s.StateDir, "mcp", "--client", Name}}}}
	out["plugin/.mcp.json"] = indent(mcp)
	// Version the whole installed payload, including its generated configuration.
	// A new directory-cache key lets Claude update without writing its cache here.
	names := make([]string, 0, len(out))
	for name := range out {
		names = append(names, name)
	}
	sort.Strings(names)
	digest := sha256.New()
	for _, name := range names {
		fmt.Fprintf(digest, "%d:%s%d:", len(name), name, len(out[name]))
		digest.Write(out[name])
	}
	// Both plugins carry the payload's digest: a change to either refreshes both.
	stamp := digest.Sum(nil)[:8]
	var listed []map[string]string
	for _, p := range marketPlugins {
		path := p.Dir + "/.claude-plugin/plugin.json"
		var manifest map[string]any
		if err := json.Unmarshal(out[path], &manifest); err != nil {
			return nil, err
		}
		manifest["version"] = fmt.Sprintf("%s-cj%x", manifest["version"], stamp)
		out[path] = indent(manifest)
		listed = append(listed, map[string]string{"name": fmt.Sprint(manifest["name"]), "source": "./" + p.Dir,
			"description": fmt.Sprint(manifest["description"])})
	}
	out[".claude-plugin/marketplace.json"] = indent(map[string]any{
		"name":    Marketplace,
		"owner":   map[string]string{"name": "Cuejack"},
		"plugins": listed,
	})
	return out, nil
}

// PromptHookCommand is the hook's shell command: the daemon's binary with
// its state directory.
func PromptHookCommand(command, state string) string {
	return shellQuote(command) + " --state-dir " + shellQuote(state) + " __prompt-hook --client " + Name
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func indent(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return append(b, '\n')
}

// Status is what the owner's Claude Code has of the plugin.
type Status struct {
	Version   string `json:"version"`
	Supported bool   `json:"supported"`
	// MarketplacePath is where the cuejack-local marketplace points; empty
	// when Claude Code does not know it.
	MarketplacePath string `json:"marketplacePath,omitempty"`
	Installed       bool   `json:"installed"`
	Enabled         bool   `json:"enabled"`
	// ReadFrom is the folder Claude Code loads the plugin from.
	ReadFrom string `json:"readFrom,omitempty"`
	// Notices is the companion plugin that draws the digest rows.
	Notices Companion `json:"notices"`
	// Disabled lists the installed plugins the owner disabled, each of
	// the marketplace's: a release leaves them as they are and names them.
	Disabled []string `json:"disabled,omitempty"`
	// Current requires the marketplace source and both plugins' loaded
	// payloads.
	Current       bool `json:"current"`
	SourceCurrent bool `json:"sourceCurrent"`
	LoadedCurrent bool `json:"loadedCurrent"`
	// UsageHook is the command the loaded Mod runs to hand over a token
	// usage item; empty when the loaded plugin has none.
	UsageHook []string `json:"usageHook,omitempty"`
	// Preapproved lists the tools the installed Mod pre-approves.
	Preapproved []string `json:"preapproved,omitempty"`
	// setup is the Setup asked about as an install writes it here: with the
	// pre-approval decided and the installed command kept when it is the same
	// binary. choiceUnknown says why the owner's choice so far cannot be read.
	setup         Setup
	choiceUnknown string
	// PreapprovalUnknown says why the installed plugin's pre-approval
	// could not be read; then Preapproved proves nothing.
	PreapprovalUnknown string `json:"preapprovalUnknown,omitempty"`
	// Skill is the shared copy; SkillLink is the personal link.
	Skill         string `json:"skill"`
	SkillPath     string `json:"skillPath"`
	SkillLink     string `json:"skillLink"`
	SkillLinkPath string `json:"skillLinkPath"`
}

// Companion is what the owner's Claude Code has of the notices plugin.
type Companion struct {
	Installed     bool   `json:"installed"`
	Enabled       bool   `json:"enabled"`
	ReadFrom      string `json:"readFrom,omitempty"`
	LoadedCurrent bool   `json:"loadedCurrent"`
}

type marketplace struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type installed struct {
	ID       string `json:"id"`
	Scope    string `json:"scope"`
	Enabled  bool   `json:"enabled"`
	ReadFrom string `json:"readFromFolder"`
}

// Inspect reads the owner's Claude Code: its version, the marketplace and the
// plugin at user scope, and whether the files are current.
func Inspect(ctx context.Context, run Runner, s Setup) (Status, error) {
	var st Status
	out, err := run(ctx, "--version")
	if err != nil {
		return st, err
	}
	v, err := ParseVersion(string(out))
	if err != nil {
		return st, err
	}
	st.Version, st.Supported = v.String(), !v.Less(MinVersion)
	var markets []marketplace
	if err := runJSON(ctx, run, &markets, "plugin", "marketplace", "list", "--json"); err != nil {
		return st, err
	}
	for _, m := range markets {
		if m.Name == Marketplace {
			st.MarketplacePath = m.Path
		}
	}
	var plugins []installed
	if err := runJSON(ctx, run, &plugins, "plugin", "list", "--json"); err != nil {
		return st, err
	}
	for _, p := range plugins {
		switch {
		case p.Scope != "user":
		case p.ID == PluginID:
			st.Installed, st.Enabled, st.ReadFrom = true, p.Enabled, p.ReadFrom
		case p.ID == NoticesID:
			st.Notices = Companion{Installed: true, Enabled: p.Enabled, ReadFrom: p.ReadFrom}
		}
	}
	for _, mp := range marketPlugins {
		for _, p := range plugins {
			if p.ID == mp.ID && p.Scope == "user" && !p.Enabled {
				st.Disabled = append(st.Disabled, p.ID)
			}
		}
	}
	s.Command = integration.Kept(installedCommand(s.StateDir), s.Command)
	if st.Installed {
		if !filepath.IsAbs(st.ReadFrom) {
			st.PreapprovalUnknown = "Claude Code names no folder the plugin loads from"
		} else if st.Preapproved, err = installedPreapproval(filepath.Join(st.ReadFrom, "hooks/config.js")); err != nil {
			st.PreapprovalUnknown = err.Error()
		}
		if filepath.IsAbs(st.ReadFrom) {
			st.UsageHook = installedUsageHook(filepath.Join(st.ReadFrom, "hooks/config.js"))
		}
	}
	if s.Preapproval != nil {
		// The owner's last choice is in the files integrate wrote; what Claude
		// Code loads can be an older copy, or none.
		had, installed := st.Preapproved, st.Installed
		st.choiceUnknown = st.PreapprovalUnknown
		if wrote := preapprovalPath(s.StateDir); exists(wrote) {
			installed, st.choiceUnknown = true, ""
			if had, err = installedPreapproval(wrote); err != nil {
				st.choiceUnknown = err.Error()
			}
		}
		s.Preapprove = nil
		if s.Preapproval.Of(installed, len(had) > 0) {
			s.Preapprove = s.Tools
		}
		s.Preapproval = nil
	}
	st.setup = s
	files, err := s.files()
	if err != nil {
		return st, err
	}
	st.SkillPath, st.SkillLinkPath, err = s.skillPaths()
	if err != nil {
		return st, err
	}
	st.Skill, err = skills.Inspect(st.SkillPath)
	if err != nil {
		return st, err
	}
	st.SkillLink, err = skills.LinkState(st.SkillLinkPath, st.SkillPath)
	if err != nil {
		return st, err
	}
	st.SourceCurrent = filesCurrent(Dir(s.StateDir), files, "")
	if st.Installed && filepath.IsAbs(st.ReadFrom) && filepath.Clean(st.ReadFrom) == st.ReadFrom {
		st.LoadedCurrent = filesCurrent(st.ReadFrom, files, "plugin/")
	}
	if n := st.Notices; n.Installed && filepath.IsAbs(n.ReadFrom) && filepath.Clean(n.ReadFrom) == n.ReadFrom {
		st.Notices.LoadedCurrent = filesCurrent(n.ReadFrom, files, "notices/")
	}
	st.Current = st.SourceCurrent && st.LoadedCurrent && st.Notices.LoadedCurrent

	return st, nil
}

// filesCurrent reads only. Claude's plugin CLI owns writes to its loaded cache.
func filesCurrent(dir string, files map[string][]byte, prefix string) bool {
	for name, want := range files {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if got, err := atomicfile.ReadRegular(filepath.Join(dir, strings.TrimPrefix(name, prefix))); err != nil || !bytes.Equal(got, want) {
			return false
		}
	}
	return true
}

func (s Setup) skillPaths() (string, string, error) {
	dir, err := skills.Dir(s.Home)
	if err != nil {
		return "", "", err
	}
	home := s.Home
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return "", "", err
		}
	}
	config := s.ConfigDir
	if config == "" {
		config = filepath.Join(home, ".claude")
	}
	link, err := filepath.Abs(filepath.Join(config, "skills", skill.Name))
	return dir, link, err
}

// DisabledError names the installed plugins that the owner disabled, which
// KeepDisabled leaves as they are.
type DisabledError []string

func (e DisabledError) Error() string {
	return "you disabled " + strings.Join(e, " and ") + ", so nothing was changed there; cuejack integrate claude enables and updates it"
}

// Step is one change Install makes: Plan says it as what would happen,
// Install as what it did. Plugin names the plugin of an install, update or
// enable.
type Step struct {
	Kind   string // skill, link, write, marketplace, update, install or enable
	Plan   string
	Done   string
	Plugin string
}

// Plan reads the owner's Claude Code and returns what it found and the
// steps Install would take now, or Install's refusal; it changes nothing
// (integrate --dry-run). Each step is needed, so a current install plans
// none.
func Plan(ctx context.Context, run Runner, s Setup) (Status, []Step, error) {
	st, err := Inspect(ctx, run, s)
	if err != nil {
		return st, nil, err
	}
	if !st.Supported {
		return st, nil, fmt.Errorf("Claude Code %s has no Mods (they need %s or later), so the Cuejack plugin would not load; update Claude Code first", st.Version, MinVersion)
	}
	if s.KeepDisabled && len(st.Disabled) > 0 {
		return st, nil, DisabledError(st.Disabled)
	}
	if s.Preapproval != nil && !s.Preapproval.Set && st.choiceUnknown != "" {
		return st, nil, fmt.Errorf("the pre-approval of the installed plugin cannot be read (%s); nothing was changed: %s", st.choiceUnknown, integration.PreapprovalCommands(Name))
	}
	dir := Dir(s.StateDir)
	if st.MarketplacePath != "" && st.MarketplacePath != dir {
		return st, nil, fmt.Errorf("Claude Code's %s marketplace points at %s, not %s (another Cuejack state directory?); remove it there first with cuejack --state-dir <that state> integrate claude --remove", Marketplace, st.MarketplacePath, dir)
	}
	if st.Skill == skill.Foreign || st.SkillLink == skill.Foreign {
		return st, nil, fmt.Errorf("skill: shared copy %s is %s; link %s is %s; foreign paths were left alone. Move the foreign path before integrating Claude Code", st.SkillPath, st.Skill, st.SkillLinkPath, st.SkillLink)
	}
	var steps []Step
	needs, err := skills.NeedsInstall(st.SkillPath, st.SkillLinkPath)
	if err != nil {
		return st, nil, err
	}
	if needs {
		steps = append(steps, Step{Kind: "skill", Plan: "install or update the shared Cuejack skill in " + st.SkillPath, Done: "installed or updated the shared Cuejack skill in " + st.SkillPath})
	}
	if st.SkillLink == skill.Absent {
		steps = append(steps, Step{Kind: "link", Plan: "link " + st.SkillLinkPath + " to " + st.SkillPath, Done: "linked " + st.SkillLinkPath + " to " + st.SkillPath})
	}
	if !st.SourceCurrent {
		steps = append(steps, Step{Kind: "write", Plan: "write the plugins to " + dir, Done: "wrote the plugins to " + dir})
	}
	if st.MarketplacePath == "" {
		steps = append(steps, Step{Kind: "marketplace", Plan: "add the " + Marketplace + " marketplace (claude plugin marketplace add)", Done: "added the " + Marketplace + " marketplace"})
	}
	for _, p := range []struct {
		id                         string
		installed, enabled, loaded bool
	}{{PluginID, st.Installed, st.Enabled, st.LoadedCurrent}, {NoticesID, st.Notices.Installed, st.Notices.Enabled, st.Notices.LoadedCurrent}} {
		if p.installed && !p.loaded {
			steps = append(steps, Step{Kind: "update", Plan: "refresh " + p.id + " (claude plugin update)", Done: "refreshed " + p.id + " at user scope", Plugin: p.id})
		}
		switch {
		case !p.installed:
			steps = append(steps, Step{Kind: "install", Plan: "install " + p.id + " at user scope (claude plugin install)", Done: "installed " + p.id + " at user scope", Plugin: p.id})
		case !p.enabled:
			steps = append(steps, Step{Kind: "enable", Plan: "enable " + p.id + " (claude plugin enable)", Done: "enabled " + p.id, Plugin: p.id})
		}
	}
	return st, steps, nil
}

// Install writes the plugin's marketplace under the state directory and has
// the owner's Claude Code add it and install and enable the plugin at user
// scope, through the claude plugin CLI only; it never edits settings.json.
// It takes the steps Plan gives, so a repeat changes nothing. It returns
// what it changed. It refuses a Claude Code below MinVersion and a
// cuejack-local marketplace that points elsewhere.
func Install(ctx context.Context, run Runner, s Setup) ([]string, error) {
	st, steps, err := Plan(ctx, run, s)
	if err != nil {
		return nil, err
	}
	s = st.setup
	if len(steps) == 0 {
		return nil, nil
	}

	dir := Dir(s.StateDir)
	var changes []string
	for _, step := range steps {
		switch step.Kind {
		case "skill":
			shared, link, pathErr := s.skillPaths()
			if pathErr != nil {
				return changes, pathErr
			}
			state, installErr := skills.Install(shared, link)
			if installErr != nil {
				return changes, installErr
			}
			if state == skill.Foreign {
				return changes, fmt.Errorf("skill: left %s alone; Cuejack did not write the shared path", shared)
			}
		case "link":
			shared, link, pathErr := s.skillPaths()
			if pathErr != nil {
				return changes, pathErr
			}
			err = skills.InstallLink(link, shared)
		case "write":
			files, err := s.files()
			if err != nil {
				return nil, err
			}
			// A state directory integrate creates is private, as the daemon requires.
			if err := os.MkdirAll(s.StateDir, 0o700); err != nil {
				return nil, err
			}
			unlock, err := skills.Lock(dir, true)
			if err != nil {
				return changes, err
			}
			err = publish(dir, files)
			unlock()
			if err != nil {
				return changes, err
			}
		case "marketplace":
			_, err = run(ctx, "plugin", "marketplace", "add", dir, "--scope", "user")
		case "install", "update", "enable":
			_, err = run(ctx, "plugin", step.Kind, step.Plugin, "--scope", "user")
		}
		if err != nil {
			return changes, err
		}
		changes = append(changes, step.Done)
	}
	after, err := Inspect(ctx, run, s)
	if err != nil {
		return changes, fmt.Errorf("verify the loaded Claude Code plugin: %w", err)
	}
	if !after.Current || !after.Enabled || !after.Notices.Enabled {
		return changes, fmt.Errorf("the Claude Code plugins are not current after installation (source current: %t; loaded current: %t; notices loaded current: %t); check claude plugin list and run cuejack integrate claude again",
			after.SourceCurrent, after.LoadedCurrent, after.Notices.LoadedCurrent)
	}

	return changes, nil
}

// UninstallAt has the owner's Claude Code uninstall the plugin and remove the
// marketplace, through the claude plugin CLI, and deletes the marketplace
// directory. It first verifies that what is installed belongs to this state
// directory: the cuejack-local marketplace must point at its directory, and
// the plugin must be read from there. Anything installed from another state
// directory is refused before anything changes. It uses the same personal
// roots as Install, including pinned roots, and returns what it changed.
func UninstallAt(ctx context.Context, run Runner, s Setup) ([]string, error) {
	state := s.StateDir
	var plugins []installed
	if err := runJSON(ctx, run, &plugins, "plugin", "list", "--json"); err != nil {
		return nil, err
	}
	var markets []marketplace
	if err := runJSON(ctx, run, &markets, "plugin", "marketplace", "list", "--json"); err != nil {
		return nil, err
	}
	dir := Dir(state)
	market := ""
	for _, m := range markets {
		if m.Name == Marketplace {
			market = m.Path
		}
	}
	foreign := func(id, where string) error {
		return fmt.Errorf("%s is installed from %s, not from this state directory's %s; nothing was changed. "+
			"Remove it from its own state with cuejack --state-dir <that state> integrate claude --remove", id, where, dir)
	}
	if market != "" && market != dir {
		return nil, foreign(PluginID, market)
	}
	// Each plugin is removed only with evidence that this state owns it:
	// its loaded folder is this state's, or, with no folder named, the
	// marketplace is this state's. Unknown is not owned.
	var remove []string
	for _, mp := range marketPlugins {
		for _, p := range plugins {
			if p.ID != mp.ID || p.Scope != "user" {
				continue
			}
			switch {
			case p.ReadFrom != "" && filepath.Clean(p.ReadFrom) != filepath.Join(dir, mp.Dir):
				return nil, foreign(p.ID, p.ReadFrom)
			case p.ReadFrom == "" && market != dir:
				return nil, fmt.Errorf("%s is installed, but Claude Code names neither its folder nor a %s marketplace, so nothing shows that this state directory's %s owns it; nothing was changed. "+
					"Remove it with claude plugin uninstall %s --scope user if it is yours", p.ID, Marketplace, dir, p.ID)
			}
			remove = append(remove, p.ID)
		}
	}
	var changes []string
	for _, id := range remove {
		if _, err := run(ctx, "plugin", "uninstall", id, "--scope", "user"); err != nil {
			return changes, err
		}
		changes = append(changes, "uninstalled "+id)
	}
	if market != "" {
		if _, err := run(ctx, "plugin", "marketplace", "remove", Marketplace); err != nil {
			return changes, err
		}
		changes = append(changes, "removed the "+Marketplace+" marketplace")
	}
	if exists(dir) {
		unlock, err := skills.Lock(dir, false)
		if err != nil {
			return changes, err
		}
		err = os.RemoveAll(dir)
		unlock()
		if err != nil {
			return changes, err
		}
		changes = append(changes, "deleted "+dir)
	}
	shared, link, err := s.skillPaths()
	if err != nil {
		return changes, err
	}
	linkState, err := skills.RemoveLink(link, shared)
	if err != nil {
		return changes, err
	}
	switch linkState {
	case skill.Foreign:
		changes = append(changes, "skill link: left "+link+" alone; Cuejack did not write it")
	case skill.Current, skill.Outdated:
		changes = append(changes, "removed the skill link "+link)
	}
	before, err := skills.Remove(shared, link)
	if err != nil {
		return changes, err
	}
	if before == skill.Foreign {
		changes = append(changes, "skill: left "+shared+" alone; Cuejack did not write it")
	} else if before != skill.Absent {
		after, err := skills.Inspect(shared)
		if err != nil {
			return changes, err
		}
		if after == skill.Current || after == skill.Outdated {
			changes = append(changes, "kept the shared skill; another integration uses it")
		} else {
			changes = append(changes, "removed the shared skill from "+shared)
		}
	}
	return changes, nil
}

// installedUsageHook reads the usage hook's argument vector from an
// installed config.js; nil when the file or the line is absent (an older
// plugin) or does not parse: such a Mod hands over no token items.
func installedUsageHook(path string) []string {
	b, err := atomicfile.ReadRegular(path)
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, usageHookLine); ok {
			var argv []string
			if json.Unmarshal([]byte(rest), &argv) != nil {
				return nil
			}
			return argv
		}
	}
	return nil
}

// preapprovalPath is the config.js that integrate wrote under a state
// directory.
func preapprovalPath(state string) string { return filepath.Join(Dir(state), "plugin/hooks/config.js") }

// installedPreapproval reads the pre-approved tools from an installed
// config.js. A missing file or one without the line (an older plugin)
// pre-approves nothing; a file that cannot be read or a line that does not
// parse is an error: unknown is not off.
func installedPreapproval(path string) ([]string, error) {
	b, err := atomicfile.ReadRegular(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, preapprovedLine); ok {
			var tools []string
			if err := json.Unmarshal([]byte(rest), &tools); err != nil {
				return nil, fmt.Errorf("%s: the pre-approval line does not parse", path)
			}
			return tools, nil
		}
	}
	return nil, nil
}

// installedCommand is the command the installed plugin's MCP server runs,
// from its .mcp.json; "" when it cannot be read.
func installedCommand(state string) string {
	b, err := atomicfile.ReadRegular(filepath.Join(Dir(state), "plugin/.mcp.json"))
	if err != nil {
		return ""
	}
	var m struct {
		MCPServers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.MCPServers["cuejack"].Command
}

// InstalledSkillHome reads the shared skill HOME from an installed config.
func InstalledSkillHome(state string) string {
	b, err := atomicfile.ReadRegular(filepath.Join(Dir(state), "plugin/hooks/config.js"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, skillHomeLine); ok {
			var home string
			if json.Unmarshal([]byte(rest), &home) == nil && filepath.IsAbs(home) {
				return home
			}
		}
	}
	return ""
}

// InstalledConfigDir reads the configuration directory from the config.js
// installed under a state directory; ok is false for a missing or older
// file.
func InstalledConfigDir(state string) (string, bool) {
	b, err := atomicfile.ReadRegular(filepath.Join(Dir(state), "plugin/hooks/config.js"))
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, configDirLine); ok {
			var dir string
			if json.Unmarshal([]byte(rest), &dir) == nil {
				return dir, true
			}
		}
	}
	return "", false
}

func runJSON(ctx context.Context, run Runner, v any, args ...string) error {
	out, err := run(ctx, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("claude %v printed no JSON list: %w", args, err)
	}
	return nil
}

// writeFile replaces a file atomically, so a session reading the plugin
// never sees half a file.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(path, b, 0o644)
}
