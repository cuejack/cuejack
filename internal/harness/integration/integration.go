// Package integration is the install and configuration capability of a
// harness plugin (harness-integration.md): what `cuejack integrate
// <name>`, `cuejack integrate status`, the setup read and `cuejack setup`
// do with one harness's own configuration. The composition root calls it
// through the registry; only the plugin knows its harness's files, flags
// and checks. It imports no service package: the service's internal tests
// import the plugins, so the setup read's types are defined here and the
// service names them by alias.
package integration

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/permissions"
)

// Integrator is a plugin that installs Cuejack into its harness's own
// configuration and reports on it. Each method declares or reads; none starts
// the harness.
type Integrator interface {
	harness.Plugin
	// Integration describes the integration for the command list and the
	// setup read.
	Integration() Info
	// Install declares the flags of `cuejack integrate <name>` on fs and
	// returns its run, which installs, updates, plans (--dry-run) or removes
	// the integration and prints what it did through env.Print. A setup run
	// (setup non-nil) installs as `cuejack setup` does: with the harness
	// binary setup found, and keeps the choices that the owner wrote.
	Install(fs *flag.FlagSet, setup *Setup) func(ctx context.Context, env Env) error
	// Status declares the plugin's flags of `cuejack integrate status` on fs
	// and returns its read: what is installed, whether it is current, and
	// what the daemon knows of the harness's sessions command is the cuejack
	// binary the entries should run, "" for this one.
	Status(fs *flag.FlagSet) func(ctx context.Context, env Env, command string) (Report, error)
	// SetupRead is the setup read's view of the integration in the daemon's
	// environment, for this binary; it never fails, an unreadable integration
	// says so in its state and facts.
	SetupRead(ctx context.Context, env Env) SetupIntegration
	// SetupUses are the folders the setup read touches, for the macOS
	// folder check.
	SetupUses() []permissions.Use
}

// OwnFiles is an integration whose harness loads files that are only Cuejack's, in
// the state directory or in a plugin folder of Cuejack's own: a new build replaces them as a whole. RefreshFiles does that
// and returns skill.Absent, skill.Current or Updated. It touches no other file of the harness and starts nothing.
type OwnFiles interface {
	RefreshFiles(env Env) (string, error)
}

// Updated: a refresh brought the files to this build.
const Updated = "updated"

// Info describes an integration.
type Info struct {
	// Title is the harness's display name ("Codex").
	Title string
	// Summary is the command list's line for `cuejack integrate <name>`.
	Summary string
	// Minimum is the member of the ACP adapter's package.json with the oldest
	// version of the CLI for an executor, Update how the owner updates that CLI.
	Minimum, Update string
	// Consent is what the owner agrees to with a setup, besides the entry; "" for nothing.
	Consent string
}

// Setup is what `cuejack setup` gives an install: the harness binary it
// found on PATH.
type Setup struct {
	Binary string
	// Read names the files to work on, as the daemon's setup read found them;
	// zero: this process's own.
	Read SetupIntegration
	// Left gets from the install what it leaves to the owner, one line each,
	// for the end of the setup.
	Left []string
}

// Report is one harness's part of `cuejack integrate status`: Value for
// --json, Rows for the table.
type Report struct {
	Value any
	Rows  []Fact
}

// Daemon is the owner's daemon calls an integration reads, over the
// owner socket.
type Daemon interface {
	// Push is the owner's push setting for the named plugin.
	Push(ctx context.Context, plugin string) (Push, error)
	// Originators is one page of the plugin's registrations; next is ""
	// on the last page.
	Originators(ctx context.Context, plugin, cursor string) (page []harness.Registration, next string, err error)
	Close()
}

// Push is the owner's push setting for one plugin.
type Push struct {
	Set, On bool
}

// Env is what the composition root gives an integration step.
type Env struct {
	// StateDir is the Cuejack state directory; AgentSocket its agent
	// socket.
	StateDir, AgentSocket string
	// Stdout takes the step's output, Stderr its progress lines.
	Stdout, Stderr io.Writer
	// Print writes v with --json, else the human text.
	Print func(v any, human func(w io.Writer)) error
	// ToolNames are the names of Cuejack's originator tools. JoinTools are
	// the join mode's tools.
	ToolNames []string
	JoinTools []Tool
	// Owner opens a client of the daemon's owner socket; the caller
	// closes it.
	Owner func() Daemon
	// DaemonLine is the daemon row for err, a failed daemon call;
	// answered is true when the daemon answered with the error itself
	// (a refusal), which the step returns instead.
	DaemonLine func(err error) (line string, answered bool)
	// RunGroup runs cmd in its own process group within ctx.
	RunGroup func(ctx context.Context, cmd *exec.Cmd) error
	// ForeignCredentials are the credential variables of the other
	// harnesses (harness.Registry.ForeignCredentials).
	ForeignCredentials []string
	// Version is a harness binary's --version line, bounded; "" when it
	// gives none.
	Version func(ctx context.Context, provider, bin string) string
	// Saw takes the --version line that an install read of its binary; nil: not asked.
	Saw func(line string)
}

// Tool is one Cuejack tool as its server describes it.
type Tool struct {
	Name, Description string
}

// Environ is the environment of the harness's own processes: this process's
// without the other harnesses' credentials.
func (e Env) Environ() []string { return harness.WithoutEnv(os.Environ(), e.ForeignCredentials) }

// Preapproval is what the owner says about pre-approval to an install.
// Without a flag (Set false) an install keeps what is installed.
type Preapproval struct {
	Set, On bool
}

// Of is whether an install pre-approves Cuejack's tools, given whether the
// integration is installed and pre-approves them now (had). The one rule for
// setup, integrate and status.
func (p Preapproval) Of(installed, had bool) bool {
	if p.Set {
		return p.On
	}
	return had || !installed
}

// PreapproveFlags adds the flags that turn pre-approval on and off.
func PreapproveFlags(f *flag.FlagSet) func() (*Preapproval, error) {
	on := f.Bool("preapprove", false, "pre-approve Cuejack's originator tools: the harness runs them without asking (the default of a first install; an installed integration keeps what it has)")
	off := f.Bool("no-preapprove", false, "do not pre-approve Cuejack's originator tools; the harness asks (or refuses) as it would for any MCP tool")
	return func() (*Preapproval, error) {
		if *on && *off {
			return nil, errors.New("--preapprove and --no-preapprove do not go together")
		}
		return &Preapproval{Set: *on || *off, On: *on}, nil
	}
}

// PreapprovalCommands names the commands that set the pre-approval of the
// harness name, for an installed one that cannot be read.
func PreapprovalCommands(name string) string {
	return fmt.Sprintf("set it with cuejack integrate %s --preapprove, or cuejack integrate %s --no-preapprove", name, name)
}

// All are the registry's integrators in the composition root's order.
func All(r *harness.Registry) []Integrator {
	var out []Integrator
	for _, p := range r.Plugins() {
		if it, ok := p.(Integrator); ok {
			out = append(out, it)
		}
	}
	return out
}

// Named are the integrators' names, sorted, and their titles in that order
// as one phrase, "A, B and C".
func Named(r *harness.Registry) (names []string, titles string) {
	var each []string
	for _, name := range r.Names() {
		if it, ok := Get(r, name); ok {
			names, each = append(names, name), append(each, it.Integration().Title)
		}
	}
	titles = strings.Join(each, ", ")
	if i := strings.LastIndex(titles, ", "); i >= 0 {
		titles = titles[:i] + " and " + titles[i+2:]
	}
	return names, titles
}

// Get is the integrator named name.
func Get(r *harness.Registry, name string) (Integrator, bool) {
	for _, it := range All(r) {
		if it.Name() == name {
			return it, true
		}
	}
	return nil, false
}

// DryRunUsage is the usage of --dry-run, which every integration has.
const DryRunUsage = "show what integrate would change and change nothing"

// ErrDryRunRemove refuses --dry-run with --remove: a dry run plans an
// install.
var ErrDryRunRemove = errors.New("--dry-run plans an install; it does not go with --remove")

// PrintPlan prints a dry run's changes, or that there are none.
func PrintPlan(w io.Writer, changes []string) {
	if len(changes) == 0 {
		fmt.Fprintln(w, "nothing to change: the integration is current")
		return
	}
	fmt.Fprintln(w, "integrate would:")
	for _, c := range changes {
		fmt.Fprintln(w, "  "+c)
	}
}

// PreapprovalLine says whether the installed entry or plugin of the harness
// titled title pre-approves: the default, not what each tool does.
func PreapprovalLine(title string, on bool) string {
	if !on {
		return "pre-approval: off (" + title + " decides by its own rules if a Cuejack tool asks; --preapprove turns it on)"
	}
	return "pre-approval: on (" + preapproved + "; --no-preapprove turns it off)"
}

const preapproved = "Cuejack's tools run without asking, except a tool for which you set something else"

// PreapprovalFact is PreapprovalLine as a status line.
func PreapprovalFact(title string, on bool) Fact {
	return Fact{Label: "pre-approval", Value: strings.TrimPrefix(PreapprovalLine(title, on), "pre-approval: ")}
}

// PushLine is a status's push delivery line for the plugin name.
func PushLine(name string, p Push) string {
	if p.Set && !p.On {
		return "disabled (cuejack admin settings --enable-push " + name + ")"
	}
	return "enabled"
}

// PreapprovalChange is the plan's line for a change to pre-approval, a
// policy change of its own: "" when the installed setting stays.
func PreapprovalChange(title string, installed, had, want bool) string {
	switch {
	case !installed && !want:
		return "leave pre-approval off: " + title + " decides by its own rules if a Cuejack tool asks"
	case want && !(installed && had):
		return "turn pre-approval on: " + preapproved
	case had && !want:
		return "turn pre-approval off: " + title + " decides by its own rules if a Cuejack tool asks"
	}
	return ""
}

// SkillStatus describes an integration's copy of the Cuejack skill for
// status; fix is the command that installs or updates it.
func SkillStatus(state, fix string) string {
	switch state {
	case skill.Absent:
		return "not installed; run " + fix
	case skill.Current:
		return "installed (current)"
	case skill.Outdated:
		return "installed, but outdated; run " + fix
	case skill.Foreign:
		return "a skill that Cuejack did not write; integrate leaves it alone"
	}
	return state
}
