package claude

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/harness/skills"
	"github.com/cuejack/cuejack/internal/permissions"
)

// The Claude Code integration: `cuejack integrate claude` installs the Cuejack
// plugin through the owner's claude command, `cuejack integrate status` and the
// setup read report it.

// Integration describes `cuejack integrate claude`.
func (Plugin) Integration() integration.Info {
	return integration.Info{Title: "Claude Code", Minimum: "minimumClaudeCodeVersion", Update: "run `claude update`",
		Summary: "Install the Cuejack plugin (Mod and MCP server) into the owner's Claude Code (--remove takes it out; --dry-run shows what would change)"}
}

// configRoot is where a claude child reads its configuration: this
// process's HOME and CLAUDE_CONFIG_DIR, or, pinned (--claude-home,
// --claude-config-dir), the ones given, such as the daemon's that the
// setup read names.
type configRoot struct {
	pinned          bool
	home, configDir string
}

// rootFlags adds the flags that pin the claude children's configuration
// root.
func rootFlags(f *flag.FlagSet, read integration.SetupIntegration) func() (configRoot, error) {
	home := f.String("claude-home", read.UserHome, "the HOME the claude children run with (pins the configuration root; default this process's)")
	dir := f.String("claude-config-dir", read.ConfigDir, "the CLAUDE_CONFIG_DIR the claude children run with (with --claude-home: unset when empty)")
	return func() (configRoot, error) {
		r := configRoot{home: *home, configDir: *dir}
		if r.home == "" && r.configDir == "" {
			return configRoot{}, nil
		}
		r.pinned = true
		if r.home == "" {
			r.home = os.Getenv("HOME")
		}
		for _, p := range []string{r.home, r.configDir} {
			if p != "" && !filepath.IsAbs(p) {
				return configRoot{}, fmt.Errorf("--claude-home and --claude-config-dir must be absolute paths")
			}
		}
		if r.home == "" {
			return configRoot{}, fmt.Errorf("the claude children's HOME is unknown; pass --claude-home")
		}
		return r, nil
	}
}

// environ is the claude children's environment: base (integration.Env.Environ);
// pinned, HOME is set and CLAUDE_CONFIG_DIR set or removed.
func (r configRoot) environ(base []string) []string {
	if !r.pinned {
		return base
	}
	var out []string
	for _, kv := range base {
		if !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			out = append(out, kv)
		}
	}
	out = append(out, "HOME="+r.home)
	if r.configDir != "" {
		out = append(out, "CLAUDE_CONFIG_DIR="+r.configDir)
	}
	return out
}

// dir is the configuration directory Claude Code reads under the root.
func (r configRoot) dir() string {
	home, dir := r.home, r.configDir
	if !r.pinned {
		home, dir = os.Getenv("HOME"), os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if dir != "" {
		return dir
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// callTimeout bounds one claude call, reading its output included.
const callTimeout = 2 * time.Minute

// runner runs the owner's claude binary (--claude, else claude on PATH)
// under root, each call in its own process group and within callTimeout
// (and ctx): at the deadline the group is killed, and output not read by
// then makes the call fail, never return a truncated answer
// (env.RunGroup).
func runner(env integration.Env, bin string, root configRoot) (Runner, error) {
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("claude"); err != nil {
			return nil, fmt.Errorf("Claude Code's claude command is not on PATH; pass --claude")
		}
	}
	return func(ctx context.Context, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = root.environ(env.Environ())
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := env.RunGroup(ctx, cmd)
		out := stdout.Bytes()
		switch {
		case ctx.Err() != nil:
			return out, fmt.Errorf("claude %s did not finish in time", strings.Join(args, " "))
		case err != nil:
			detail := strings.TrimSpace(stderr.String() + " " + string(out))
			return out, fmt.Errorf("claude %s: %v: %s", strings.Join(args, " "), err, detail)
		case args[0] == "--version" && env.Saw != nil:
			env.Saw(string(out))
		}
		return out, nil
	}, nil
}

// setupFor is what integrate installs; configDir is the configuration
// directory it installs into.
func setupFor(env integration.Env, command string, preapproval *integration.Preapproval, configDir string) (Setup, error) {
	if command == "" {
		var err error
		if command, err = integration.Self(); err != nil {
			return Setup{}, err
		}
	}
	if configDir != "" {
		// A relative CLAUDE_CONFIG_DIR is relative to here, as for Claude Code.
		if abs, err := filepath.Abs(configDir); err == nil {
			configDir = abs
		}
	}
	command, err := filepath.Abs(command)
	return Setup{Command: command, StateDir: env.StateDir, AgentSocket: env.AgentSocket, Preapproval: preapproval,
		Tools: env.ToolNames, ConfigDir: configDir}, err
}

// Install is `cuejack integrate claude`. A setup run asks the claude
// binary setup found.
func (Plugin) Install(f *flag.FlagSet, setup *integration.Setup) func(ctx context.Context, env integration.Env) error {
	command := f.String("command", "", "the cuejack binary the plugin's MCP server runs (default this binary)")
	claudeBin := f.String("claude", "", "the claude binary to run (default claude on PATH)")
	remove := f.Bool("remove", false, "uninstall the plugin and remove its marketplace")
	preapproval := integration.PreapproveFlags(f)
	dryRun := f.Bool("dry-run", false, integration.DryRunUsage)
	var read integration.SetupIntegration
	if setup != nil {
		read = setup.Read
	}
	root := rootFlags(f, read)
	return func(ctx context.Context, env integration.Env) error {
		choice, err := preapproval()
		if err != nil {
			return err
		}
		fl := installFlags{command: *command, bin: *claudeBin, remove: *remove, dryRun: *dryRun, preapproval: choice}
		if setup != nil {
			fl.bin, fl.keepDisabled = setup.Binary, true
		}
		return install(ctx, env, fl, root)
	}
}

// installFlags are integrate claude's flags.
type installFlags struct {
	command, bin   string
	remove, dryRun bool
	preapproval    *integration.Preapproval
	// keepDisabled: a setup run leaves a plugin that the owner disabled.
	keepDisabled bool
}

func install(ctx context.Context, env integration.Env, fl installFlags, rootFlags func() (configRoot, error)) error {
	if fl.dryRun && fl.remove {
		return integration.ErrDryRunRemove
	}
	root, err := rootFlags()
	if err != nil {
		return err
	}
	run, err := runner(env, fl.bin, root)
	if err != nil {
		return err
	}
	if fl.dryRun {
		setup, err := setupFor(env, fl.command, fl.preapproval, root.dir())
		if err != nil {
			return err
		}
		setup.Home = root.home
		st, steps, err := Plan(ctx, run, setup)
		if err != nil {
			return err
		}
		changes := []string{}
		for _, s := range steps {
			changes = append(changes, s.Plan)
		}
		if len(steps) > 0 {
			if line := integration.PreapprovalChange("Claude Code", st.Installed, len(st.Preapproved) > 0, len(st.setup.Preapprove) > 0); line != "" {
				changes = append(changes, line)
			}
		}
		target := root.dir()
		return env.Print(map[string]any{"plugin": PluginID, "notices": NoticesID, "dryRun": true, "target": target, "changes": changes, "sourceCurrent": st.SourceCurrent, "loadedCurrent": st.LoadedCurrent}, func(w io.Writer) {
			fmt.Fprintln(w, "Claude Code configuration: "+target)
			integration.PrintPlan(w, changes)
			fmt.Fprintln(w, integration.PreapprovalLine("Claude Code", len(st.setup.Preapprove) > 0))
		})
	}
	var changes, preapproved []string
	if fl.remove {
		changes, err = UninstallAt(ctx, run, Setup{StateDir: env.StateDir, Home: root.home, ConfigDir: root.dir()})
	} else {
		var setup Setup
		if setup, err = setupFor(env, fl.command, fl.preapproval, root.dir()); err == nil {
			setup.Home, setup.KeepDisabled = root.home, fl.keepDisabled
			changes, err = Install(ctx, run, setup)
			var off DisabledError
			if errors.As(err, &off) {
				fmt.Fprintln(env.Stdout, "Claude Code: "+off.Error())
				return nil
			}
		}
	}
	if err != nil {
		return err
	}
	out := map[string]any{"plugin": PluginID, "notices": NoticesID, "changes": changes, "removed": fl.remove}
	if !fl.remove {
		preapproved, _ = installedPreapproval(preapprovalPath(env.StateDir))
		out["preapproved"] = preapproved
		out["sourceCurrent"], out["loadedCurrent"] = true, true
		out["runningLoads"] = "Reload or resume running Claude Code sessions to load the updated plugin."
	}
	return env.Print(out, func(w io.Writer) {
		for _, c := range changes {
			fmt.Fprintln(w, c)
		}
		switch {
		case fl.remove && len(changes) == 0:
			fmt.Fprintf(w, "%s and %s are not installed; nothing to remove\n", PluginID, NoticesID)
		case fl.remove:
		case len(changes) == 0:
			fmt.Fprintf(w, "%s and %s are installed and current\n", PluginID, NoticesID)
		default:
			fmt.Fprintln(w, "New Claude Code sessions load it. Reload or resume running sessions to load the updated plugin.")
		}
		if !fl.remove {
			fmt.Fprintln(w, "Source current: yes. Loaded current: yes.")
			if len(changes) == 0 {
				fmt.Fprintln(w, "Reload or resume running Claude Code sessions to load the current plugin.")
			}

			fmt.Fprintln(w, integration.PreapprovalLine("Claude Code", len(preapproved) > 0))
		}
	})
}

type integrationStatus struct {
	Status
	Error  string `json:"error,omitempty"`
	Daemon string `json:"daemon"`
	// Sessions are the Claude Code sessions whose Mod registered, with
	// whether each is live and when it last polled.
	Sessions []harness.Registration `json:"sessions"`
}

// Status is the Claude Code part of `cuejack integrate status`.
func (Plugin) Status(f *flag.FlagSet) func(ctx context.Context, env integration.Env, command string) (integration.Report, error) {
	bin := f.String("claude", "", "the claude binary to ask (default claude on PATH)")
	return func(ctx context.Context, env integration.Env, command string) (integration.Report, error) {
		st, err := readStatus(ctx, env, *bin, command)
		if err != nil {
			return integration.Report{}, err
		}
		return integration.Report{Value: st, Rows: statusRows(st)}, nil
	}
}

func readStatus(ctx context.Context, env integration.Env, bin, command string) (integrationStatus, error) {
	st, err := readFiles(ctx, env, bin, command)
	if err != nil {
		return st, err
	}
	owner := env.Owner()
	defer owner.Close()
	for cursor := ""; ; {
		page, next, err := owner.Originators(ctx, Name, cursor)
		if err != nil {
			line, answered := env.DaemonLine(err)
			if answered {
				return st, err
			}
			st.Daemon = line
			return st, nil
		}
		st.Daemon = "running (" + env.StateDir + ")"
		st.Sessions = append(st.Sessions, page...)
		if cursor = next; cursor == "" {
			return st, nil
		}
	}
}

// readFiles reads what integrate status shows of the owner's Claude Code
// without the daemon: its version, the plugin (current with or without
// pre-approval) and the skill. The setup read uses it too.
func readFiles(ctx context.Context, env integration.Env, bin, command string) (integrationStatus, error) {
	st := integrationStatus{Sessions: []harness.Registration{}}
	// Report skill paths even when the Claude binary is unavailable.
	dir, ok := InstalledConfigDir(env.StateDir)
	if !ok || dir == "" {
		dir = configRoot{}.dir()
	}
	home := InstalledSkillHome(env.StateDir)
	var err error
	st.SkillPath, err = skills.Dir(home)
	if err != nil {
		return st, err
	}
	st.SkillLinkPath, err = filepath.Abs(filepath.Join(dir, "skills", skill.Name))
	if err != nil {
		return st, err
	}
	if st.Skill, err = skills.Inspect(st.SkillPath); err != nil {
		st.Skill = "unreadable: " + err.Error()
	}
	if st.SkillLink, err = skills.LinkState(st.SkillLinkPath, st.SkillPath); err != nil {
		st.SkillLink = "unreadable: " + err.Error()
	}
	run, err := runner(env, bin, configRoot{})
	if err != nil {
		st.Error = err.Error()
		return st, nil
	}
	// Current with or without pre-approval: status reports which.
	setup, err := setupFor(env, command, &integration.Preapproval{}, dir)
	if err != nil {
		return st, err
	}
	setup.Home = home
	if got, inspectErr := Inspect(ctx, run, setup); inspectErr != nil {
		st.Error = inspectErr.Error()
	} else {
		st.Status = got
	}
	return st, nil
}

// statusFacts are integrate status's lines for Claude Code: version,
// plugin, pre-approval, skill, marketplace.
func statusFacts(st integrationStatus) []integration.Fact {
	if st.Error != "" {
		return []integration.Fact{{Label: "claude code", Value: st.Error},
			{Label: "skill", Value: st.Skill + " (" + st.SkillPath + ")"},
			{Label: "skill link", Value: st.SkillLink + " (" + st.SkillLinkPath + ")"}}
	}
	version := st.Version + " (Mods supported)"
	if !st.Supported {
		version = st.Version + fmt.Sprintf(" (no Mods: %s or later needed)", MinVersion)
	}
	facts := []integration.Fact{{Label: "claude code", Value: version}}
	plugin := "not installed; run cuejack integrate claude"
	switch {
	case st.Installed && st.Enabled && st.Current:
		plugin = "installed and enabled (current)"
	case st.Installed && !st.Enabled:
		plugin = "installed but disabled; run cuejack integrate claude to enable it"
	case st.Installed:
		plugin = "installed, but its files are not current (another binary, state directory or Cuejack version); run cuejack integrate claude"
	}
	facts = append(facts, integration.Fact{Label: "plugin", Value: plugin + " (" + PluginID + ")"})
	notices := "not installed; run cuejack integrate claude"
	switch n := st.Notices; {
	case n.Installed && n.Enabled && n.LoadedCurrent:
		notices = "installed and enabled (current)"
	case n.Installed && !n.Enabled:
		notices = "installed but disabled; run cuejack integrate claude to enable it"
	case n.Installed:
		notices = "installed, but its files are not current; run cuejack integrate claude"
	}
	facts = append(facts, integration.Fact{Label: "notice rows", Value: notices + " (" + NoticesID + ")"})
	facts = append(facts, integration.Fact{Label: "source current", Value: strconv.FormatBool(st.SourceCurrent)},
		integration.Fact{Label: "loaded current", Value: strconv.FormatBool(st.LoadedCurrent)},
		integration.Fact{Label: "running sessions", Value: "Reload or resume to load the current plugin."})
	if st.ReadFrom != "" {
		facts = append(facts, integration.Fact{Label: "loaded from", Value: st.ReadFrom})
	}

	if st.Installed {
		approval := strings.TrimPrefix(integration.PreapprovalLine("Claude Code", len(st.Preapproved) > 0), "pre-approval: ")
		if st.PreapprovalUnknown != "" {
			approval = "unknown (" + st.PreapprovalUnknown + ")"
		}
		facts = append(facts, integration.Fact{Label: "pre-approval", Value: approval},
			integration.Fact{Label: "skill", Value: integration.SkillStatus(st.Skill, "cuejack integrate claude") + " (" + st.SkillPath + ")"})
	}
	facts = append(facts, integration.Fact{Label: "token data", Value: tokenStatus(st)})
	facts = append(facts, integration.Fact{Label: "skill link", Value: st.SkillLink + " (" + st.SkillLinkPath + ")"})
	if !st.Installed {
		facts = append(facts, integration.Fact{Label: "skill", Value: st.Skill + " (" + st.SkillPath + ")"})
	}
	if st.MarketplacePath != "" {
		facts = append(facts, integration.Fact{Label: "marketplace", Value: st.MarketplacePath})
	}
	return facts
}

// statusRows are integrate status's table rows for Claude Code.
func statusRows(st integrationStatus) []integration.Fact {
	rows := statusFacts(st)
	row := func(label, value string) { rows = append(rows, integration.Fact{Label: label, Value: value}) }
	row("daemon", st.Daemon)
	live := 0
	for _, r := range st.Sessions {
		state := "live, last poll " + r.SeenAt
		switch {
		case r.ReleasedAt != "":
			state = "ended " + r.ReleasedAt
		case !r.Live:
			state = "silent since " + r.SeenAt
		default:
			live++
		}
		row("session "+r.Originator, state)
	}
	if st.Daemon != "" && !strings.HasPrefix(st.Daemon, "not") && live == 0 {
		row("mod", "no live Claude Code session has registered; a session started after integrate registers within seconds")
	}
	return rows
}

// tokenStatus is integrate status's token data line for Claude Code: whether
// the loaded plugin's Mod has the command that hands its token items to the
// spool, and whether that command is this binary's. A plugin from before the
// hand-over, or a command of an older binary (its hook does nothing for this
// client), gives no token data.
func tokenStatus(st integrationStatus) string {
	switch {
	case !st.Installed:
		return "no token data: the plugin is not installed; run cuejack integrate claude"
	case len(st.UsageHook) == 0:
		return "no token data: the loaded plugin has no usage hook command; run cuejack integrate claude, then reload or resume the sessions"
	case !st.LoadedCurrent:
		return "the Mod hands token items to " + st.UsageHook[0] + ", which is not this plugin's current command: an older cuejack takes none of them (no token data); run cuejack integrate claude"
	}
	return "the Mod hands each turn's token item to the usage spool (" + st.UsageHook[0] + "). Compactions count as observed; the session title, prompt suggestions and model calls that run inside a request (an advisor) are not counted; a turn that used such a call is marked partial."
}

// SetupRead reads the integration as `integrate status` does, with the
// claude on the daemon's PATH and for its binary.
func (Plugin) SetupRead(ctx context.Context, env integration.Env) integration.SetupIntegration {
	command, _ := integration.Self()
	// The children run in this environment: its HOME and
	// CLAUDE_CONFIG_DIR are the configuration root a fix must name.
	in := integration.SetupIntegration{Harness: Name, Name: "Claude Code", Command: command,
		UserHome: os.Getenv("HOME"), ConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), Target: configRoot{}.dir()}
	bin, err := exec.LookPath("claude")
	if err != nil {
		in.NoProgram = true
		in.State, in.Facts = "absent", []integration.Fact{{Label: "claude code", Value: "no claude command on the daemon's PATH"}}
		return in
	}
	st, err := readFiles(ctx, env, bin, command)
	if err != nil {
		in.State, in.Facts = "unreadable", []integration.Fact{{Label: "claude code", Value: err.Error()}}
		return in
	}
	in.Binary, in.State, in.Skill, in.Facts = bin, setupState(st), st.Skill, statusFacts(st)
	in.PreapprovalOff = st.Installed && st.PreapprovalUnknown == "" && len(st.Preapproved) == 0
	return in
}

// SetupUses is Claude Code's configuration directory. A relative root is
// resolved against the daemon's directory, where its children run, for
// this use only: their environment keeps it.
func (Plugin) SetupUses() []permissions.Use {
	if dir := (configRoot{}).dir(); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return []permissions.Use{{Path: abs, Why: "Claude config"}}
		}
	}
	return nil
}

// setupState names the plugin's state for setup.
func setupState(st integrationStatus) string {
	switch {
	case st.Error != "":
		return "unreadable"
	case !st.Supported:
		return "unsupported"
	case !st.Installed:
		return "absent"
	case !st.Enabled || (st.Notices.Installed && !st.Notices.Enabled):
		return "disabled"
	case !st.Current || st.Skill == skill.Outdated:
		return "outdated"
	}
	return "current"
}
