package codex

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/harness/skills"
)

// The install side of the Codex integration: `cuejack integrate codex` adds the
// Cuejack MCP server, its hooks and the skill to the owner's Codex home, and
// `cuejack setup` does the same, and looks up the ChatGPT apps only until a
// Cuejack app is recorded.

// Integration describes `cuejack integrate codex`.
func (Plugin) Integration() integration.Info {
	return integration.Info{Title: "Codex", Minimum: "minimumCodexVersion", Update: "update the Codex CLI",
		Consent: consent,
		Summary: "Add the Cuejack MCP server and its hooks to the owner's Codex config, and ask Codex to trust these hooks (--remove takes it out; --dry-run shows what would change; --codex-home)"}
}

// homeFrom is --codex-home, else $CODEX_HOME, else ~/.codex: where the
// owner's Codex reads config.toml. The entry pins it, so nothing later
// assumes it.
func homeFrom(flagValue string) (string, error) {
	home := flagValue
	if home == "" {
		home = os.Getenv("CODEX_HOME")
	}
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(user, ".codex")
	}
	return filepath.Abs(home)
}

// entryFor is the entry integrate writes for this binary (or command) and
// state directory.
func entryFor(env integration.Env, home, command string, preapproval *integration.Preapproval) (Entry, error) {
	if command == "" {
		var err error
		if command, err = integration.Self(); err != nil {
			return Entry{}, err
		}
	}
	command, err := filepath.Abs(command)
	return Entry{Command: command, StateDir: env.StateDir, CodexHome: home, Preapproval: preapproval}, err
}

// Install is `cuejack integrate codex`, and the Codex step of a setup, which
// looks the ChatGPT apps up only while the config records no Cuejack app.
func (Plugin) Install(f *flag.FlagSet, setup *integration.Setup) func(ctx context.Context, env integration.Env) error {
	homeFlag := f.String("codex-home", "", "the Codex home whose config.toml to edit (default $CODEX_HOME, else ~/.codex)")
	command := f.String("command", "", "the cuejack binary the entry runs (default this binary)")
	remove := f.Bool("remove", false, "remove the entry integrate added, restoring the rest of the file")
	preapproval := integration.PreapproveFlags(f)
	dryRun := f.Bool("dry-run", false, integration.DryRunUsage)
	return func(ctx context.Context, env integration.Env) error {
		choice, err := preapproval()
		if err != nil {
			return err
		}
		if setup != nil {
			*homeFlag = cmp.Or(*homeFlag, setup.Read.Home)
		}
		return configure(ctx, env, configureFlags{home: *homeFlag, command: *command, remove: *remove, dryRun: *dryRun, preapproval: choice}, setup)
	}
}

// configureFlags are integrate codex's flags.
type configureFlags struct {
	home, command  string
	remove, dryRun bool
	preapproval    *integration.Preapproval
}

func configure(ctx context.Context, env integration.Env, fl configureFlags, setup *integration.Setup) error {
	if fl.dryRun && fl.remove {
		return integration.ErrDryRunRemove
	}
	home, err := homeFrom(fl.home)
	if err != nil {
		return err
	}
	apps := AppCheck{State: "kept", Detail: "ChatGPT app settings kept; removing the local integration does not re-enable any app."}
	discoverApps := setup == nil && !fl.remove
	const why = " to turn off a Cuejack app of your ChatGPT account in this Codex: it can lead to another computer."
	if setup != nil {
		apps = InspectApps(home)
		discoverApps = apps.unrecorded
		if apps.unrecorded && (Plugin{}).SignIn().SaysSignedOut(ctx, setup.Binary, append(env.Environ(), "CODEX_HOME="+home)) {
			discoverApps, apps.Detail = false, "ChatGPT apps: not checked, because Codex is not signed in."
			setup.Left = append(setup.Left, "After you sign in to Codex, run cuejack setup again"+why)
		}
	}
	if discoverApps {
		fmt.Fprintln(env.Stderr, "Looking up your ChatGPT apps…")
		apps = CheckApps(ctx, env.Environ(), home, appSignature(env.JoinTools))
		if setup != nil {
			apps.Detail = strings.TrimSuffix(apps.Detail, " "+AppHelp)
			if apps.State == "unverified" {
				setup.Left = append(setup.Left, "Your ChatGPT apps, or their settings in the Codex config, could not be checked. Run cuejack integrate codex"+why)
			}
		}
	}
	shell := shellEnv(home, env.ForeignCredentials, fl.remove)
	var tokens tokenHookCheck
	if !fl.remove {
		tokens = tokenHook(ctx, env)
		fmt.Fprintln(env.Stderr, ConfigPath(home)+": "+consent)
	}
	if fl.dryRun {
		entry, err := entryFor(env, home, fl.command, fl.preapproval)
		if err != nil {
			return err
		}
		entry.TokenHook = tokens.Supported
		if discoverApps {
			entry.DisableApps = verifiedAppIDs(apps)
		}
		entry.ExcludeEnv = shell.exclude
		changes, preapprove, err := plan(entry)
		if err != nil {
			return err
		}
		return env.Print(map[string]any{"config": ConfigPath(home), "dryRun": true, "target": ConfigPath(home), "changes": changes, "cuejackApps": apps, "shellEnv": shell, "tokenHook": tokens, "hookTrust": hookTrust{State: "planned", Detail: trustPlan}}, func(w io.Writer) {
			fmt.Fprintln(w, "Codex configuration: "+ConfigPath(home))
			if len(changes) == 0 {
				fmt.Fprintln(w, "nothing to change in the entry and the skill: they are current")
			} else {
				integration.PrintPlan(w, changes)
			}
			fmt.Fprintln(w, "hooks: "+trustPlan)
			fmt.Fprintln(w, integration.PreapprovalLine("Codex", preapprove))
			fmt.Fprintln(w, "token usage: "+tokens.Detail)
			fmt.Fprintln(w, apps.Detail)
			fmt.Fprintln(w, shell.Detail)
		})
	}
	// The first backup holds the config from before Cuejack; a later change
	// keeps it rather than overwrite it with an already integrated file.
	_, hadBackup, _ := Backup(home)
	var changed, preapproved bool
	var entry Entry
	var trust hookTrust
	var others []string
	entryChanged := true
	if fl.remove {
		if got, err := Inspect(home, Entry{}); err == nil && got.State == "managed" && !strings.Contains(got.Block, "\nargs = ["+quote("--state-dir")+", "+quote(env.StateDir)+", ") {
			return fmt.Errorf("the Cuejack entry in %s is not of the state directory %s; nothing was changed. Remove it with cuejack --state-dir <its own> integrate codex --remove", ConfigPath(home), env.StateDir)
		}
		changed, err = Uninstall(home)
	} else {
		if entry, err = entryFor(env, home, fl.command, fl.preapproval); err == nil {
			if discoverApps {
				entry.DisableApps = verifiedAppIDs(apps)
				if setup != nil {
					entry.AppsOff = &apps.IDs
				}
			}
			entry.ExcludeEnv = shell.exclude
			entry.TokenHook = tokens.Supported
			if got, inspectErr := Inspect(home, entry); inspectErr == nil {
				entryChanged = !got.Current
				others = got.OtherTokenHandlers
			}
			changed, err = Install(entry)
		}
	}
	if err != nil {
		if fl.remove {
			return err
		}
		return fmt.Errorf("%w\n%s", err, AppHelp)
	}
	if !fl.remove {
		shell.installed()
	}
	if discoverApps && apps.State == "enabled" && len(apps.IDs) == 0 {
		apps.State, apps.Detail = "kept", "ChatGPT Cuejack apps: kept as your Codex config sets them."
	} else if discoverApps && apps.State == "enabled" {
		apps.State, apps.Detail = "disabled", "Disabled ChatGPT Cuejack apps in this Codex config: "+strings.Join(apps.IDs, ", ")+". New Codex sessions load this setting; restart running sessions."
	}
	// The skill follows the entry: an entry integrate refused leaves it as
	// it was.
	var skillState string
	if fl.remove {
		skillState, err = UninstallSkill(home)
	} else {
		skillState, err = skills.Install(SkillDir(home), ConfigPath(home))
	}
	if err != nil {
		what := "entry is in"
		if fl.remove {
			what = "entry is gone from"
		}
		return fmt.Errorf("the Cuejack MCP %s %s, but the skill step failed: %w", what, ConfigPath(home), err)
	}
	skillMessage := skillLine(SkillDir(home), skillState, fl.remove)
	if fl.remove && skillState != skill.Foreign && skillState != skill.Absent {
		after, inspectErr := InspectSkill(home)
		if inspectErr != nil {
			return inspectErr
		}
		if after == skill.Current || after == skill.Outdated {
			skillMessage = "skill: kept the shared copy; another integration uses it"
		}
	}
	out := map[string]any{"config": ConfigPath(home), "changed": changed, "removed": fl.remove, "skill": skillState, "cuejackApps": apps, "shellEnv": shell}
	if !fl.remove {
		out["tokenHook"] = tokens
	}
	backup, hasBackup, _ := Backup(home)
	backupLine := ""
	switch {
	case !changed:
	case hadBackup:
		backupLine = "kept the existing backup " + backup + " (the config from before the first integrate); it was not overwritten"
		out["backup"], out["backupKept"] = backup, true
	case hasBackup:
		backupLine = "saved the previous config as " + backup
		out["backup"] = backup
	default:
		backupLine = "there was no previous config, so no backup was written"
	}
	if !fl.remove {
		if got, err := Inspect(home, Entry{}); err == nil {
			preapproved = got.Preapproved
			out["preapproved"], out["hooks"] = preapproved, got.Hooks
		}
		// Last: no error after it can hide what Codex now trusts.
		trust = trustHooks(ctx, env.Environ(), entry)
		out["changed"], out["hookTrust"] = changed || trust.saved, trust
		if setup != nil && trust.State != "trusted" && !hookRan(ctx, env, home) {
			setup.Left = append(setup.Left, trust.Detail)
		}
	}
	return env.Print(out, func(w io.Writer) {
		switch {
		case fl.remove && changed:
			fmt.Fprintf(w, "removed the Cuejack MCP server from %s\n%s\n%s\n", ConfigPath(home), backupLine, trustStays)
		case fl.remove:
			fmt.Fprintf(w, "%s has no Cuejack entry; nothing to remove\n", ConfigPath(home))
		case changed && !entryChanged:
			fmt.Fprintf(w, "updated the settings integrate keeps beside its entry in %s\n%s\n", ConfigPath(home), backupLine)
		case changed:
			fmt.Fprintf(w, "added the Cuejack MCP server and its turn hooks to %s\n%s\n"+
				"New Codex sessions load it; running ones need a restart. Results are pushed into the thread that delegated.\n",
				ConfigPath(home), backupLine)
		default:
			fmt.Fprintf(w, "%s already has the current Cuejack entry\n", ConfigPath(home))
		}
		if !fl.remove {
			fmt.Fprintln(w, integration.PreapprovalLine("Codex", preapproved))
			fmt.Fprintln(w, "token usage: "+tokenAfterInstall(tokens, others))
			fmt.Fprintln(w, "hooks: "+trust.Detail)
		}
		fmt.Fprintln(w, skillMessage)
		fmt.Fprintln(w, apps.Detail)
		fmt.Fprintln(w, shell.Detail)
	})
}

// shellEnvCheck is what integrate codex does with the credential variables of
// the other harnesses. Names are the ones the config does not exclude yet
// ("missing"), or that this run excluded ("excluded"). Overridden are the ones
// the policy's set gives every shell command anyway: then the state is
// "overridden", whatever exclude holds, and nothing claims they are kept out.
// "unverified": set could not be read.
type shellEnvCheck struct {
	State      string   `json:"state"`
	Names      []string `json:"names,omitempty"`
	Overridden []string `json:"overridden,omitempty"`
	Detail     string   `json:"detail"`
	// exclude is what the install adds; nil when the config's shape
	// refuses the edit, which then leaves the entry's install alone.
	exclude []string
	// setErr is why set could not be read.
	setErr error
}

func shellEnv(home string, names []string, remove bool) shellEnvCheck {
	if remove {
		return shellEnvCheck{State: "kept", Detail: "shell environment: kept the exclusions in [shell_environment_policy]; removing the integration does not undo them."}
	}
	missing, err := MissingExcludes(home, names)
	if err != nil {
		return shellEnvCheck{State: "unchanged", Names: names, Detail: "shell environment: not changed: " + err.Error() + ". " + ExcludeHelp(names)}
	}
	c := shellEnvCheck{State: "current", Names: missing, exclude: names}
	if len(missing) > 0 {
		c.State = "missing"
	}
	c.Overridden, c.setErr = Overrides(home, names)
	switch {
	case c.setErr != nil:
		c.State = "unverified"
	case len(c.Overridden) > 0:
		c.State = "overridden"
	}
	c.describe(false)
	return c
}

// installed records that the install added the missing exclusions.
func (c *shellEnvCheck) installed() {
	if c.State == "missing" {
		c.State = "excluded"
	}
	if c.State != "unchanged" && c.State != "kept" {
		c.describe(true)
	}
}

func (c *shellEnvCheck) describe(done bool) {
	var parts []string
	switch {
	case len(c.Names) > 0 && done:
		parts = append(parts, "Codex shell commands no longer get "+strings.Join(c.Names, ", ")+" (credentials of other harnesses) through the inherited environment. New Codex sessions load this setting; restart running sessions.")
	case len(c.Names) > 0:
		parts = append(parts, "Codex shell commands get "+strings.Join(c.Names, ", ")+" (credentials of other harnesses); run cuejack integrate codex to exclude them.")
	case c.State == "current":
		parts = append(parts, "Codex shell commands do not get the credentials of other harnesses.")
	}
	switch c.State {
	case "overridden":
		parts = append(parts, "Conflict: [shell_environment_policy] set gives every Codex shell command "+strings.Join(c.Overridden, ", ")+
			" (credentials of other harnesses), and set applies after exclude. Integrate does not edit set; remove those entries to keep them out.")
	case "unverified":
		parts = append(parts, "Cannot read [shell_environment_policy] set ("+c.setErr.Error()+"), so a credential of another harness may still reach Codex shell commands.")
	}
	c.Detail = "shell environment: " + strings.Join(parts, " ")
}

// appSignature is what the public tool inventory must hold: these three
// complete Cuejack descriptions. They are the server's own join mode tools,
// so an unrelated app named Cuejack cannot pass, and there is no second
// copy of the signature to drift.
func appSignature(tools []integration.Tool) []AppTool {
	var out []AppTool
	for _, tool := range tools {
		if slices.Contains([]string{"join", "leave", "delegate"}, tool.Name) {
			out = append(out, AppTool{Name: tool.Name, Description: tool.Description})
		}
	}
	return out
}

func verifiedAppIDs(apps AppCheck) []string {
	if apps.State == "enabled" || apps.State == "disabled" {
		return apps.IDs
	}
	return nil
}

// plan is what integrate codex would change now, by the plans the edit
// and the skill install commit (PlanInstall, the skill's state), and what it
// would pre-approve.
func plan(entry Entry) (changes []string, preapprove bool, err error) {
	home := entry.CodexHome
	changes = []string{}
	changed, err := PlanInstall(entry)
	if err != nil {
		return nil, false, err
	}
	got, err := Inspect(home, entry)
	if err != nil {
		return nil, false, err
	}
	entry = entry.chosen(got)
	if changed {
		installed := got.State == "managed"
		verb := "add the Cuejack MCP server to "
		if installed {
			verb = "update the Cuejack MCP server in "
		}
		if !got.Current {
			changes = append(changes, verb+ConfigPath(home))
		}
		if len(entry.DisableApps) > 0 {
			changes = append(changes, "record enabled = false for verified ChatGPT Cuejack apps: "+strings.Join(entry.DisableApps, ", "))
		}
		if line := integration.PreapprovalChange("Codex", installed, got.Preapproved, entry.Preapprove); line != "" {
			changes = append(changes, line)
		}
		if missing, _ := MissingExcludes(home, entry.ExcludeEnv); len(missing) > 0 {
			changes = append(changes, "exclude from Codex shell commands: "+strings.Join(missing, ", "))
		}
		backup, hasBackup, _ := Backup(home)
		_, statErr := os.Stat(ConfigPath(home))
		switch {
		case hasBackup:
			changes = append(changes, "keep the existing backup "+backup)
		case statErr == nil:
			changes = append(changes, "save the previous config as "+ConfigPath(home)+".cuejack-backup")
		}
	}
	steps, err := skills.PlanInstall(SkillDir(home), ConfigPath(home))
	if err != nil {
		return nil, false, err
	}
	return append(changes, steps...), entry.Preapprove, nil
}

// skillLine says what integrate did with the Cuejack skill it found in state.
func skillLine(dir, state string, remove bool) string {
	switch {
	case state == skill.Foreign:
		return "skill: left " + dir + " alone; Cuejack did not write it"
	case remove && state == skill.Absent:
		return "skill: not installed"
	case remove:
		return "skill: removed " + dir
	case state == skill.Current:
		return "skill: current (" + dir + ")"
	case state == skill.Outdated:
		return "skill: updated " + dir
	default:
		return "skill: installed " + dir
	}
}

// trustStays is said at a removal: hooks/list finds a hook trusted only when its
// definition has the hash of the entry.
const trustStays = "Codex can keep its trust entries of Cuejack's hooks (hooks.state). They allow nothing by themselves: only exactly these hooks again."

// tokenHookCheck is whether the Codex on PATH has the PostModelRequest
// hook: its version and what that means for token data.
type tokenHookCheck struct {
	Version   string `json:"version,omitempty"`
	Supported bool   `json:"supported"`
	Detail    string `json:"detail"`
}

// tokenHook reads `codex --version` of the codex on PATH, bounded, and
// compares it with the first release known to have the hook. A Codex it
// cannot find or read gets no hook: unknown is not supported.
func tokenHook(ctx context.Context, env integration.Env) tokenHookCheck {
	bin, err := exec.LookPath(Name)
	if err != nil {
		return tokenHookCheck{Detail: "no token data: codex is not on PATH, so its version is unknown"}
	}
	out := env.Version(ctx, Name, bin)
	if env.Saw != nil {
		env.Saw(out)
	}
	v, err := ParseVersion(out)
	if err != nil {
		return tokenHookCheck{Detail: "no token data: " + bin + " --version gave no version"}
	}
	if v.Less(TokenHookMin) {
		return tokenHookCheck{Version: v.String(), Detail: fmt.Sprintf("no token data: Codex %s is older than %s, the first version known to have the %s hook", v, TokenHookMin, TokenHookEvent)}
	}
	return tokenHookCheck{Version: v.String(), Supported: true, Detail: fmt.Sprintf("Codex %s has the %s hook", v, TokenHookEvent)}
}

// tokenObserved is how Codex totals count.
const tokenObserved = "Codex totals are as observed: a second run of the hook for one request counts twice, and a run that stops before it writes leaves nothing."

// tokenAfterInstall is integrate codex's token usage line.
func tokenAfterInstall(t tokenHookCheck, others []string) string {
	line := t.Detail
	if t.Supported {
		line = "the " + TokenHookEvent + " hook is installed"
	}
	return line + secondHandlers(others)
}

// secondHandlers names the Cuejack token handlers outside the block.
func secondHandlers(others []string) string {
	if len(others) == 0 {
		return ""
	}
	return fmt.Sprintf(". A second Cuejack token handler (%s): Codex runs each one, so each request counts more than once; remove it", strings.Join(others, ", "))
}
