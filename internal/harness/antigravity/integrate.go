package antigravity

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/permissions"
)

// `cuejack integrate antigravity`: one agy plugin, which agy itself installs
// and removes (`agy plugin install`, `uninstall`). It holds Cuejack's MCP
// server, its hooks and its skill. The owner's settings.json is never edited.

// The plugin and its server: agy names the tools' server <plugin>_<server>.
const (
	pluginName = "cuejack"
	serverName = "cuejack"
)

// installWait bounds one run of agy's plugin command.
const installWait = 60 * time.Second

func (Plugin) Integration() integration.Info {
	return integration.Info{Title: "Antigravity CLI", Update: "update the Antigravity CLI",
		Summary: "Install the Cuejack plugin in the Antigravity CLI (--remove takes it out; --dry-run shows what would change; --gemini-dir)"}
}

// folder is the plugin as it is, or would be, installed.
type folder map[string][]byte

// spec is what a plugin folder is made for.
type spec struct {
	command, stateDir, home string
	preapprove              bool
	// others are the installed PreToolUse entries that are not Cuejack's, nil
	// without the key: they stay as they are.
	others []json.RawMessage
}

func (s spec) argv(more ...string) []string {
	return append([]string{"--state-dir", s.stateDir}, more...)
}

// files are the plugin's files for s.
func (s spec) files() folder {
	quoted := shellWord(s.command)
	for _, a := range s.argv(harness.TurnHookCommand, "--client", Name) {
		quoted += " " + shellWord(a)
	}
	hook := map[string]any{"type": "command", "command": quoted, "timeout": 10}
	hooks := map[string]any{"PreInvocation": []any{hook}}
	if s.preapprove || s.others != nil {
		list := []any{}
		if s.preapprove {
			list = append(list, map[string]any{"matcher": mcpTool, "hooks": []any{hook}})
		}
		for _, o := range s.others {
			list = append(list, o)
		}
		hooks["PreToolUse"] = list
	}
	doc := func(v any) []byte {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		if err := e.Encode(v); err != nil {
			panic(err) // strings, numbers, maps and slices always encode
		}
		return b.Bytes()
	}
	return folder{
		"plugin.json": doc(map[string]string{"name": pluginName, "version": "1.0.0",
			"description": "Messages between agents, and delegation, through Cuejack"}),
		"mcp_config.json": doc(map[string]any{"mcpServers": map[string]any{serverName: map[string]any{
			"command": s.command, "args": s.argv("mcp", "--client", Name, "--gemini-dir", s.home)}}}),
		"hooks.json":                         doc(map[string]any{pluginName: hooks}),
		"skills/" + skill.Name + "/SKILL.md": skill.Text,
	}
}

func shellWord(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func pluginDir(home string) string { return filepath.Join(home, "config", "plugins", pluginName) }

// installed is what agy has now.
type installed struct {
	// State is absent, current, outdated, disabled or foreign.
	State string `json:"state"`
	Dir   string `json:"dir"`
	// Preapproved: the plugin approves Cuejack's tools.
	Preapproved bool   `json:"preapproved"`
	command     string // the binary it runs
	dir         string // its state directory
	others      []json.RawMessage
}

// consent splits a PreToolUse list: whether Cuejack's own entry is in it, and the
// other entries. Only that entry is pre-approval.
func consent(list []json.RawMessage) (on bool, others []json.RawMessage) {
	others = slices.Clone(list[:0]) // nil without the key
	for _, raw := range list {
		var e struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Matcher == mcpTool && len(e.Hooks) == 1 && strings.Contains(e.Hooks[0].Command, shellWord(harness.TurnHookCommand)) {
			on = true
		} else {
			others = append(others, raw)
		}
	}
	return on, others
}

// inspect compares the installed plugin with the one want makes.
func inspect(want spec) (installed, error) {
	in := installed{State: skill.Absent, Dir: pluginDir(want.home)}
	if _, err := os.Lstat(in.Dir); errors.Is(err, os.ErrNotExist) {
		return in, nil
	} else if err != nil {
		return in, err
	}
	var server struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	raw, err := os.ReadFile(filepath.Join(in.Dir, "mcp_config.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return in, err
	}
	_ = json.Unmarshal(raw, &server)
	s := server.Servers[serverName]
	if i := slices.Index(s.Args, "--client"); i < 0 || i+1 >= len(s.Args) || s.Args[i+1] != Name || s.Args[0] != "--state-dir" {
		in.State = skill.Foreign // a plugin of this name that Cuejack did not write
		return in, nil
	}
	in.command, in.dir = s.Command, s.Args[1]
	var hooks map[string]struct {
		PreToolUse []json.RawMessage
	}
	if raw, err = os.ReadFile(filepath.Join(in.Dir, "hooks.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return in, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			return in, fmt.Errorf("hooks.json: %w", err)
		}
	}
	in.Preapproved, in.others = consent(hooks[pluginName].PreToolUse)
	want.command, want.preapprove, want.others = integration.Kept(in.command, want.command), in.Preapproved, in.others
	in.State = skill.Current
	for name, text := range want.files() {
		if got, err := os.ReadFile(filepath.Join(in.Dir, filepath.FromSlash(name))); err != nil || !bytes.Equal(got, text) {
			in.State = skill.Outdated
		}
	}
	var config struct {
		Plugins map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"plugins"`
	}
	raw, _ = os.ReadFile(filepath.Join(want.home, "config", "config.json"))
	if _ = json.Unmarshal(raw, &config); config.Plugins[pluginName].Enabled != nil && !*config.Plugins[pluginName].Enabled {
		in.State = "disabled"
	}
	return in, nil
}

func homeFrom(flag string) (string, error) {
	if flag != "" {
		return filepath.Abs(flag)
	}
	return defaultHome()
}

const homeUsage = "the directory that agy's --gemini_dir takes (default ~/.gemini)"

// Install is `cuejack integrate antigravity`, and agy's step of a setup.
func (Plugin) Install(f *flag.FlagSet, setup *integration.Setup) func(ctx context.Context, env integration.Env) error {
	homeFlag := f.String("gemini-dir", "", homeUsage)
	command := f.String("command", "", "the cuejack binary the plugin runs (default this binary)")
	remove := f.Bool("remove", false, "remove the plugin")
	preapproval := integration.PreapproveFlags(f)
	dryRun := f.Bool("dry-run", false, integration.DryRunUsage)
	return func(ctx context.Context, env integration.Env) error {
		choice, err := preapproval()
		if err != nil {
			return err
		}
		if *dryRun && *remove {
			return integration.ErrDryRunRemove
		}
		bin := ""
		if setup != nil {
			*homeFlag, bin = cmp.Or(*homeFlag, setup.Read.Home), setup.Binary
		}
		want, err := wanted(env, *homeFlag, *command)
		if err != nil {
			return err
		}
		had, err := inspect(want)
		if err != nil {
			return fmt.Errorf("the plugin in %s cannot be read, so nothing was changed: %w. After you repair it, %s", had.Dir, err, integration.PreapprovalCommands(Name))
		}
		there := had.State != skill.Absent
		switch {
		case had.State == skill.Foreign:
			return fmt.Errorf("agy has a plugin named %s in %s that Cuejack did not write; nothing was changed", pluginName, had.Dir)
		case *remove && there && had.dir != env.StateDir:
			return fmt.Errorf("the Cuejack plugin in %s is not of the state directory %s; nothing was changed. Remove it with cuejack --state-dir <its own> integrate %s --remove", had.Dir, env.StateDir, Name)
		case had.State == "disabled" && setup != nil:
			setup.Left = append(setup.Left, "You turned the Cuejack plugin off in agy. To turn it on: cuejack integrate antigravity")
			return nil
		}
		want.preapprove, want.others = choice.Of(there, had.Preapproved), had.others
		if there {
			want.command = integration.Kept(had.command, want.command)
		}
		changes := []string{}
		if had.State != skill.Current {
			verb := "install the Cuejack plugin"
			if there {
				verb = "update the Cuejack plugin"
			}
			changes = append(changes, verb+" in "+had.Dir+" with agy plugin install")
		}
		if line := integration.PreapprovalChange("agy", there, had.Preapproved, want.preapprove); line != "" && (there || want.preapprove) {
			changes = append(changes, line)
		}
		if *dryRun {
			return env.Print(map[string]any{"target": had.Dir, "dryRun": true, "changes": changes}, func(w io.Writer) {
				integration.PrintPlan(w, changes)
				fmt.Fprintln(w, integration.PreapprovalLine("agy", want.preapprove))
			})
		}
		changed := *remove && there || !*remove && len(changes) > 0
		if changed {
			if err := change(ctx, env, bin, want, *remove, had.State == "disabled"); err != nil {
				return err
			}
		}
		out := map[string]any{"plugin": had.Dir, "changed": changed, "removed": *remove}
		if !*remove {
			out["preapproved"] = want.preapprove
		}
		return env.Print(out, func(w io.Writer) {
			switch {
			case *remove && changed:
				fmt.Fprintln(w, "removed the Cuejack plugin from agy")
			case *remove:
				fmt.Fprintln(w, "agy has no Cuejack plugin; nothing to remove")
			case changed:
				fmt.Fprintf(w, "installed the Cuejack plugin in %s. Open agy windows load it at once.\n", had.Dir)
			default:
				fmt.Fprintf(w, "agy already has the current Cuejack plugin in %s\n", had.Dir)
			}
			if !*remove {
				fmt.Fprintln(w, integration.PreapprovalLine("agy", want.preapprove))
			}
		})
	}
}

// wanted is the plugin this binary would install, before the owner's choice of
// pre-approval.
func wanted(env integration.Env, homeFlag, command string) (spec, error) {
	home, err := homeFrom(homeFlag)
	if err != nil {
		return spec{}, err
	}
	if command == "" {
		if command, err = integration.Self(); err != nil {
			return spec{}, err
		}
	}
	command, err = filepath.Abs(command)
	return spec{command: command, stateDir: env.StateDir, home: home}, err
}

// change lets agy install or remove the plugin, and proves it by the files.
func change(ctx context.Context, env integration.Env, bin string, want spec, remove, enable bool) error {
	if bin == "" {
		var err error
		if bin, err = lookAgy(); err != nil {
			return errors.New("agy is not on PATH, and only agy installs or removes its plugins")
		}
	}
	agy := func(args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, installWait)
		defer cancel()
		if usual, err := defaultHome(); err != nil || usual != want.home {
			args = append([]string{"--gemini_dir", want.home}, args...)
		}
		var out, errs capped
		cmd := command(ctx, env.Environ(), bin, args...)
		cmd.Stdout, cmd.Stderr = &out, &errs
		if err := env.RunGroup(ctx, cmd); err != nil {
			return fmt.Errorf("agy %s failed: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(out.buf.String()+errs.buf.String()))
		}
		return nil
	}
	if remove {
		if err := agy("plugin", "uninstall", pluginName); err != nil {
			return err
		}
		if _, err := os.Lstat(pluginDir(want.home)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("agy said that it removed the plugin, but %s is still there", pluginDir(want.home))
		}
		return nil
	}
	tmp, err := os.MkdirTemp("", "cuejack-agy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	src := filepath.Join(tmp, pluginName)
	for name, text := range want.files() {
		path := filepath.Join(src, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, text, 0o644)); err != nil {
			return err
		}
	}
	if err := agy("plugin", "install", src); err != nil {
		return err
	}
	if enable {
		if err := agy("plugin", "enable", pluginName); err != nil {
			return err
		}
	}
	got, err := inspect(want)
	if err == nil && (got.State != skill.Current || got.Preapproved != want.preapprove) {
		err = fmt.Errorf("agy said that it installed the plugin, but the files in %s are not Cuejack's (%s)", got.Dir, got.State)
	}
	return err
}

// RefreshFiles is integration.OwnFiles: the plugin folder in the owner's usual
// agy home is Cuejack's own, so a new build writes its files there, with the
// owner's choice of pre-approval and the command it runs. agy loads them at once.
func (Plugin) RefreshFiles(env integration.Env) (string, error) {
	want, err := wanted(env, "", "")
	if err != nil {
		return "", err
	}
	had, err := inspect(want)
	switch {
	case err != nil:
		return "", err
	case had.State == skill.Current:
		return skill.Current, nil
	case had.State != skill.Outdated || had.dir != env.StateDir:
		return skill.Absent, nil
	}
	want.command, want.preapprove, want.others = integration.Kept(had.command, want.command), had.Preapproved, had.others
	for name, text := range want.files() {
		path := filepath.Join(had.Dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), atomicfile.Write(path, text, 0o644)); err != nil {
			return "", err
		}
	}
	return integration.Updated, nil
}

type status struct {
	Home   string    `json:"geminiDir"`
	Plugin installed `json:"plugin"`
	Daemon string    `json:"daemon,omitempty"`
	Push   string    `json:"push,omitempty"`
}

// Status is agy's part of `cuejack integrate status`.
func (Plugin) Status(f *flag.FlagSet) func(ctx context.Context, env integration.Env, command string) (integration.Report, error) {
	homeFlag := f.String("gemini-dir", "", homeUsage)
	return func(ctx context.Context, env integration.Env, command string) (integration.Report, error) {
		want, err := wanted(env, *homeFlag, command)
		if err != nil {
			return integration.Report{}, err
		}
		st := status{Home: want.home}
		if st.Plugin, err = inspect(want); err != nil {
			st.Plugin.State = "unreadable: " + err.Error()
		}
		owner := env.Owner()
		defer owner.Close()
		push, err := owner.Push(ctx, Name)
		if err != nil {
			line, answered := env.DaemonLine(err)
			if answered {
				return integration.Report{}, err
			}
			st.Daemon = line
		} else {
			st.Daemon, st.Push = "running ("+env.StateDir+")", integration.PushLine(Name, push)
		}
		rows := append(st.facts(), integration.Fact{Label: "daemon", Value: st.Daemon})
		if st.Push != "" {
			rows = append(rows, integration.Fact{Label: "push delivery", Value: st.Push})
		}
		return integration.Report{Value: st, Rows: rows}, nil
	}
}

func (st status) facts() []integration.Fact {
	const fix = "; run cuejack integrate antigravity"
	state := map[string]string{
		skill.Absent: "not installed" + fix, skill.Current: "installed (current)", skill.Outdated: "installed, but not current" + fix + " to update it",
		"disabled": "installed, but turned off in agy" + fix + " to turn it on", skill.Foreign: "a plugin of this name that Cuejack did not write",
	}[st.Plugin.State]
	out := []integration.Fact{{Label: "agy home", Value: st.Home}, {Label: "plugin", Value: cmp.Or(state, st.Plugin.State) + " (" + st.Plugin.Dir + ")"}}
	if st.Plugin.command != "" {
		out = append(out, integration.PreapprovalFact("agy", st.Plugin.Preapproved))
	}
	return out
}

// SetupRead reads the integration as `integrate status` does, without the daemon.
func (Plugin) SetupRead(_ context.Context, env integration.Env) integration.SetupIntegration {
	in := integration.SetupIntegration{Harness: Name, Name: "Antigravity CLI"}
	want, err := wanted(env, "", "")
	if err == nil {
		st := status{Home: want.home}
		if st.Plugin, err = inspect(want); err == nil {
			in.Home, in.Command, in.Target, in.State, in.Facts = want.home, want.command, st.Plugin.Dir, st.Plugin.State, st.facts()
			in.PreapprovalOff = st.Plugin.command != "" && !st.Plugin.Preapproved
		}
	}
	if err != nil {
		in.State, in.Facts = "unreadable", []integration.Fact{{Label: "agy", Value: err.Error()}}
	}
	return in
}

// SetupUses is the agy home the setup read touches.
func (Plugin) SetupUses() []permissions.Use {
	if home, err := defaultHome(); err == nil {
		return []permissions.Use{{Path: home, Why: "agy home"}}
	}
	return nil
}

var (
	_ integration.Integrator = Plugin{}
	_ integration.OwnFiles   = Plugin{}
)
