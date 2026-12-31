// Package cli is Cuejack's command line for humans and scripts: noun-verb
// commands over the service operations, plus the daemon, host and MCP
// entrypoints. The originator MCP server (`cuejack mcp`) is the agents' surface.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/menubar/appkit"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A command is one noun-verb pair. Commands are grouped by noun in the help
// text in the order of nouns below; a file that adds a command appends it to
// commands from its own init.
type command struct {
	noun, verb string
	summary    string
	run        func(ctx context.Context, e *env, args []string) error
}

var nouns = []struct{ name, summary string }{
	{"task", "Tasks delegated to executor agents"},
	{"schedule", "Schedules: start a task or send a message on a timer"},
	{"inbox", "Read and acknowledge notices; read a pushed digest"},
	{"approval", "Review executor permission requests"},
	{"question", "Answer executor questions"},
	{"provider", "What a delegation can name: providers, their catalogs and profiles"},
	{"profile", "Executor profiles and the profiles file"},
	{"adapter", "Owner only: the ACP adapter set"},
	{"workspace", "Workspaces: create one, then delegate agents into it"},
	{"session", "Executor sessions (contexts)"},
	{"agent", "The agents Cuejack knows: sessions and executors"},
	{"input", "Owner only: text to a session the user started, as the user's own input"},
	{"status", "Owner only: every repository, workspace, agent and task on this machine (--closed, --json)"},
	{"usage", "Owner only: the tokens executor turns used on this machine (--since, --until, --by, --limit, --json)"},
	{"price", "Owner only: public reference prices of token usage"},
	{"admin", "Owner only: recovery, settings and the event log"},
	{"integrate", "Owner only: connect an originator harness"},
	{"remote", "Owner only: grants of the remote MCP endpoint"},
	{"device", "Owner only: devices paired with the owner web listener"},
	{"machine", "Owner only: federation with other machines"},
	{"table", "Owner only: Tables, where agents of different owners meet"},
	{"relay", "Owner only: a relay, such as your own; the deploy guide is relay/README.md in the Cuejack source"},
	{"feedback", "Owner only: tool feedback that executors reported"},
	{"daemon", "Run or check the daemon"},
	{"menubar", "macOS menu bar: workspaces, usage and settings"},
	{"service", "Owner only: run the daemon as a user service (launchd, systemd)"},
	{"setup", "Owner only: set up or check this computer: harness CLIs, adapters, providers, service, integrations"},
}

var commands []command

func register(c ...command) { commands = append(commands, c...) }

// env is what every command shares: the resolved state directory, output
// streams and the build version.
type env struct {
	dir            string
	stdout, stderr io.Writer
	version        string
	// plugins are the harness plugins the command uses.
	plugins *harness.Registry
	// stateFlag is the --state-dir this invocation gave, "" for the
	// default; originator, the --originator its command parsed. A next
	// command repeats them (withNext).
	stateFlag, originator string
	// resident: this process outlives an upgrade of its own file, so what
	// stands at its path can be another build.
	resident bool
}

// Run runs one command. A request for help prints it on stdout
// and returns nil.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, version string) error {
	err := runCommand(ctx, harnesses, args, stdout, stderr, version)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

// withNext ends a refusal that carries a next call (service.Error.Next)
// with the command that does it.
func (e *env) withNext(err error) error {
	var se *service.Error
	if !errors.As(err, &se) || se.Next == nil {
		return err
	}
	c := nextCommand(*se.Next)
	if c == "" {
		return err
	}
	cmd := []string{"cuejack"}
	if e.stateFlag != "" {
		// As resolved: the same daemon from any directory.
		cmd = append(cmd, "--state-dir", shellWord(e.dir))
	}
	cmd = append(cmd, c)
	if e.originator != "" {
		cmd = append(cmd, "--originator", shellWord(e.originator))
	}
	return fmt.Errorf("%w\nNext: %s", err, strings.Join(cmd, " "))
}

// shellWord quotes s for a POSIX shell when it needs it.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:@%+=,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// nextCommand is a next call (service.Error.Next) as the command words that
// do it after "cuejack", or "" for a call the CLI has no command for: the
// error's words say it then. TEXT and PROFILE are the caller's to give.
func nextCommand(a delivery.Action) string {
	args := a.Arguments
	switch a.Tool {
	case "delegate":
		c := "task delegate --profile PROFILE"
		if args.ContextID != "" {
			c = "task delegate --context " + args.ContextID
		}
		for _, r := range args.ReferenceTaskIDs {
			c += " --ref " + r
		}
		return c + " --brief TEXT"
	case "send":
		if task.IsTaskID(args.To) {
			return "task message --task " + args.To + " --text TEXT"
		}
	case "agents":
		return "agent list --scope machine"
	}
	return ""
}

func runCommand(ctx context.Context, plugins *harness.Registry, args []string, stdout, stderr io.Writer, version string) error {
	global := flag.NewFlagSet("cuejack", flag.ContinueOnError)
	global.SetOutput(stderr)
	dir := global.String("state-dir", "", "private local state directory (default ~/.cuejack)")
	showVersion := global.Bool("version", false, "print the build version")
	global.BoolVar(showVersion, "v", false, "print the build version")
	global.Usage = func() {}
	if err := global.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, usage())
		return nil
	} else if err != nil {
		fmt.Fprintln(stderr, "Run cuejack --help for the commands.")
		return err
	}
	if *showVersion {
		fmt.Fprintln(stdout, version)
		return nil
	}
	if global.NArg() == 0 {
		fmt.Fprint(stdout, usage())
		return nil
	}
	name, rest := global.Arg(0), global.Args()[1:]
	e := &env{stdout: stdout, stderr: stderr, version: version, plugins: plugins, stateFlag: *dir}
	if name == "help" {
		e.dir = *dir
		return help(stdout, e, rest)
	}
	switch name {
	case "version":
		// --ledger-step: the ledger step this build brings a ledger to,
		// for an installer that decides on a backup.
		if len(rest) == 1 && rest[0] == "--ledger-step" {
			fmt.Fprintln(stdout, task.LedgerStep())
			return nil
		}
		fmt.Fprintln(stdout, version)
		return nil
	case "__host":
		return hostProcess(ctx, plugins, rest, stderr)
	case "__grants":
		if len(rest) != 1 {
			return errors.New("__grants is internal")
		}
		return json.NewEncoder(stdout).Encode(appkit.Grants(rest[0]))
	case "__setup":
		return setupProcess(ctx, rest, stderr)
	}
	resolve := func() error {
		if *dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			*dir = filepath.Join(home, ".cuejack")
		}
		var err error
		e.dir, err = filepath.Abs(*dir)
		return err
	}
	if name == "mcp" {
		// The executor bridge runs inside an executor's environment, which
		// may lack HOME; only originator modes need the state directory.
		return serveMCP(ctx, e, rest, resolve)
	}
	if err := resolve(); err != nil {
		return err
	}
	if name == "__serves" {
		return e.serves(ctx, e.dir)
	}
	if name == "__prompt-hook" {
		return promptHookProcess(ctx, e, rest)
	}
	if name == harness.TurnHookCommand {
		return turnHookProcess(ctx, e, rest)
	}
	if name == harness.UsageHookCommand {
		return usageHookProcess(ctx, e, rest)
	}
	// A noun asks for help with --help, -h or help in place of a verb.
	if len(rest) > 0 && isHelp(rest[0]) && knownNoun(name) && !onlyNoun(name) {
		fmt.Fprint(stdout, nounHelp(name))
		return nil
	}
	var verbs []string
	for _, c := range commands {
		if c.noun != name {
			continue
		}
		if c.verb == "" {
			// A noun without verbs is the command itself.
			return e.withNext(c.run(ctx, e, rest))
		}
		if len(rest) > 0 && rest[0] == c.verb {
			return e.withNext(c.run(ctx, e, rest[1:]))
		}
		verbs = append(verbs, c.verb)
	}
	if verbs == nil {
		return fmt.Errorf("unknown command %q; run cuejack help", name)
	}
	fmt.Fprint(stderr, nounUsage(name))
	return fmt.Errorf("%s needs one of: %s; run cuejack %s --help", name, strings.Join(verbs, ", "), name)
}

func usage() string {
	var b strings.Builder
	b.WriteString("Cuejack — reliable task delegation to executor agents\n\n")
	b.WriteString("Usage: cuejack [--state-dir PATH] NOUN VERB [ID] [FLAGS]\n\n")
	for _, n := range nouns {
		b.WriteString(nounUsage(n.name))
	}
	b.WriteString(`mcp       Serve MCP over stdio: --client codex|claude or --originator ID for an
          orchestrating agent, or a bare --originator for desktop and other clients
          whose conversations call join; --executor for an executor session's report tool
version   Print the build version (also --version, -v)

Commands that take a role act as the owner (the owner socket) by default, but
schedule acts for the session in whose shell it runs;
--originator ID acts for that originator (same-account routing, not
authentication), and task delegate, task message, inbox list and inbox ack
require it. --json prints machine-readable output. Errors print as "cuejack: CODE: MESSAGE".
Help: cuejack --help (this text), cuejack NOUN --help (its verbs, with
examples), cuejack NOUN VERB --help (every flag, with examples). cuejack
help NOUN [VERB] is the same.
`)
	return b.String()
}

func nounUsage(noun string) string {
	var b strings.Builder
	for _, n := range nouns {
		if n.name == noun {
			fmt.Fprintf(&b, "%-9s %s\n", n.name, n.summary)
		}
	}
	list := []command{}
	for _, c := range commands {
		if c.noun == noun {
			list = append(list, c)
		}
	}
	for _, c := range list {
		if c.verb != "" {
			fmt.Fprintf(&b, "  %-9s %s\n", c.verb, c.summary)
		}
	}
	b.WriteString("\n")
	return b.String()
}

// flags is one command's flag set with the shared --json, --originator and
// --owner conventions.
type flags struct {
	*flag.FlagSet
	e          *env
	json       bool
	originator string
	owner      bool
	scope      int // what --originator and --owner allow; see the scope constants
	// ids are the flags that name the command's objects, which positional
	// arguments may give instead, in order (idFlag).
	ids     []*string
	idNames []string
	name    string // "noun verb"
}

const (
	unscoped     = iota // neither flag
	agentOnly           // --originator required, agent socket
	agentOrOwner        // --originator on the agent socket, else the owner socket
	ownerOnly           // owner socket, no originator
)

func (e *env) flags(name string, scope int) *flags {
	f := &flags{FlagSet: flag.NewFlagSet("cuejack "+name, flag.ContinueOnError), e: e, scope: scope, name: name}
	f.SetOutput(e.stderr)
	f.Usage = func() {}
	f.BoolVar(&f.json, "json", false, "print JSON")
	if scope == agentOnly || scope == agentOrOwner {
		f.StringVar(&f.originator, "originator", "", "originator id whose tasks these are (routing, not authentication); a session's is the originator of agent show HANDLE --json")
	}
	if scope == agentOrOwner {
		f.BoolVar(&f.owner, "owner", false, "use the owner socket (the default without --originator, but not for schedule in a session's shell: every originator's tasks; decisions are the human's)")
	}
	return f
}

// idFlag defines the flag that names the command's one object (a task, a
// context, ...); the command also takes it as its one positional argument.
func (f *flags) idFlag(name, usage string) *string {
	id := f.String(name, "", usage+" (or give it as the argument)")
	f.ids, f.idNames = append(f.ids, id), append(f.idNames, name)
	return id
}

// parse parses args and checks the scope flags before any daemon contact.
func (f *flags) parse(args []string) error {
	if err := f.parseArgs(args); errors.Is(err, flag.ErrHelp) {
		commandHelp(f.e.stdout, f.name, f.FlagSet, strings.Join(f.idNames, "] ["))
		return err
	} else if err != nil {
		fmt.Fprintf(f.e.stderr, "Run cuejack %s --help for its flags.\n", f.name)
		return err
	}
	f.e.originator = f.originator
	return f.scopeCheck()
}

// parseArgs parses args; the one positional argument may come before or
// after the flags.
func (f *flags) parseArgs(args []string) error {
	if err := f.Parse(args); err != nil {
		return err
	}
	var positional []string
	for f.NArg() != 0 {
		if len(positional) == len(f.ids) {
			return fmt.Errorf("unexpected argument %q", f.Arg(0))
		}
		// Flags may follow an id.
		positional = append(positional, f.Arg(0))
		if err := f.Parse(f.Args()[1:]); err != nil {
			return err
		}
	}
	for i, p := range positional {
		if *f.ids[i] != "" {
			return fmt.Errorf("give the %s once: as the argument or with --%s", f.idNames[i], f.idNames[i])
		}
		*f.ids[i] = p
	}
	return nil
}

// scopeCheck checks the scope flags before any daemon contact.
func (f *flags) scopeCheck() error {
	switch {
	case f.scope == agentOnly && f.originator == "":
		return fmt.Errorf("--originator is required")
	case f.scope == agentOrOwner && f.originator == "":
		// The human at the terminal is the owner.
		f.owner = true
	}
	return nil
}

// given reports whether the command line has the flag, also with an empty value.
func (f *flags) given(name string) bool {
	found := false
	f.Visit(func(g *flag.Flag) { found = found || g.Name == name })
	return found
}

// client connects to the socket the command's scope selects.
func (f *flags) client() *local.Client {
	if f.owner || f.scope == ownerOnly {
		return local.NewClient(f.e.dir, service.Owner)
	}
	return local.NewClient(f.e.dir, service.Agent)
}

// print writes v as JSON with --json, or else as human text.
func (f *flags) print(v any, human func(w io.Writer)) error {
	if f.json {
		enc := json.NewEncoder(f.e.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	human(f.e.stdout)
	return nil
}

func need(value, name string) error {
	if value == "" {
		return fmt.Errorf("--%s is required", name)
	}
	return nil
}

// list is a repeatable string flag.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// optBool is a boolean flag that stays nil when not given: --name is true,
// --name=false false.
// optString is a string flag that keeps whether it was given.
type optString struct {
	v   string
	set bool
}

func (o *optString) String() string { return o.v }

func (o *optString) Set(s string) error { o.v, o.set = s, true; return nil }

type optBool struct{ v *bool }

func (b *optBool) String() string {
	if b == nil || b.v == nil {
		return ""
	}
	return strconv.FormatBool(*b.v)
}

func (b *optBool) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	b.v = &v
	return nil
}

func (b *optBool) IsBoolFlag() bool { return true }

// table starts aligned output, with a header row when one is given.
func table(w io.Writer, header ...string) *tabwriter.Writer {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(header) > 0 {
		row(tw, header...)
	}
	return tw
}

func row(w io.Writer, cells ...string) {
	fmt.Fprintln(w, strings.Join(cells, "\t"))
}

// more tells a reader of a page how to get the next one.
func more(w io.Writer, cursor string) {
	if cursor != "" {
		fmt.Fprintf(w, "more: --cursor %s\n", cursor)
	}
}
