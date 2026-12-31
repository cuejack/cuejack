package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/worktree"
)

// hostProcess runs one detached session host (`__host`, launched by the
// daemon). It needs neither the daemon nor the state directory flag.
func hostProcess(ctx context.Context, plugins *harness.Registry, args []string, stderr io.Writer) error {
	f := flag.NewFlagSet("__host", flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("dir", "", "host session directory")
	deleteOnly := f.Bool("delete", false, "delete the closed session's harness session, journal the outcome and exit (host.R45)")
	auto := f.Bool("auto", false, "with --delete: an automatic try of the daemon's background delete (executor.R23)")
	confirm := f.Bool("confirm-stopped", false, "with --delete: the owner asserts that recorded processes that cannot be compared stopped (host.R66)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*dir) {
		return fmt.Errorf("absolute --dir is required")
	}
	if *deleteOnly {
		// SIGTERM (a stopped purge) ends it; it still stops and reaps
		// what it started.
		ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM)
		defer stop()
		_, err := host.RunDelete(ctx, plugins, *dir, host.DeleteOptions{Auto: *auto, ConfirmStopped: *confirm})
		return err
	}
	return host.Run(ctx, plugins, *dir)
}

// setupProcess runs one detached worktree setup supervisor (`__setup`,
// launched by the daemon).
func setupProcess(ctx context.Context, args []string, stderr io.Writer) error {
	f := flag.NewFlagSet("__setup", flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("dir", "", "workspace setup directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*dir) {
		return fmt.Errorf("absolute --dir is required")
	}
	return worktree.Supervise(ctx, *dir, os.Stdout, nil)
}

// serveMCP serves MCP over stdio. Exactly one mode: --executor (the executor
// bridge: host reports/sends and local daemon task reads), or an originator binding: --client
// codex|claude, --originator ID for a fixed originator, or a bare
// --originator for clients whose conversations join. An originator mode is
// a relay to the daemon's MCP server on the agent socket (local.Relay): the
// daemon binds, validates and answers every call, and this process carries
// only its launch facts (local.RelayDescriptor).
func serveMCP(ctx context.Context, e *env, args []string, resolveDir func() error) error {
	f := flag.NewFlagSet("mcp", flag.ContinueOnError)
	f.SetOutput(e.stderr)
	f.Usage = func() {}
	executor := f.Bool("executor", false, "serve the executor report tool to the host named by the environment")
	client := f.String("client", "", "bind each call to the MCP client's own identity: codex (_meta.threadId) or claude (session id the Cuejack plugin's Mod adds)")
	originator := f.String("originator", "", "bind every call to this originator id; without an id, each conversation calls join and passes its handle")
	// bindings are the clients whose calls carry their own identity.
	var bindings []string
	for _, p := range e.plugins.Plugins() {
		if _, ok := e.plugins.Binding(p.Name()); ok {
			bindings = append(bindings, p.Name())
		}
	}
	// A binding that takes a home names its flag.
	homes, homeFlags := map[string]*string{}, map[string]harness.HomeFlag{}
	for _, name := range e.plugins.Names() {
		if b, ok := e.plugins.Binding(name); ok && b.TakesHome() {
			if h, ok := b.(harness.HomeFlagger); ok {
				hf := h.HomeFlag()
				homes[name], homeFlags[name] = f.String(hf.Flag, "", hf.Usage), hf
			}
		}
	}
	// A bare --originator (last, or followed by another flag) is the join
	// mode: the flag package needs a value, so it gets an empty one.
	args = slices.Clone(args)
	for i, a := range args {
		if (a == "--originator" || a == "-originator") && (i == len(args)-1 || strings.HasPrefix(args[i+1], "-")) {
			args[i] = "--originator="
		}
	}
	if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(e.stdout, "cuejack mcp: serve MCP over stdio for an orchestrating agent (--client "+strings.Join(bindings, "|")+", --originator ID, or a bare --originator for clients whose conversations call join) or for an executor session (--executor)\n\n")
		commandHelp(e.stdout, "mcp", f, "")
		return err
	} else if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", f.Arg(0))
	}
	join := false
	f.Visit(func(fl *flag.Flag) { join = join || (fl.Name == "originator" && *originator == "") })
	modes := 0
	for _, set := range []bool{*executor, *client != "", *originator != "" || join} {
		if set {
			modes++
		}
	}
	if modes != 1 {
		return fmt.Errorf("give exactly one of --executor, --client %s, --originator ID or --originator", strings.Join(bindings, "|"))
	}
	if *executor {
		return mcp.ServeExecutor(ctx, os.Stdin, e.stdout, os.Getenv)
	}
	if err := resolveDir(); err != nil {
		return err
	}
	for name, home := range homes {
		if *home != "" && *client != name {
			return fmt.Errorf("--%s needs --client %s", homeFlags[name].Flag, name)
		}
	}
	d := local.RelayDescriptor{Client: *client, Originator: *originator, Join: join,
		Executor: os.Getenv(harness.EnvRole) == harness.RoleExecutor}
	if d.Executor {
		d.Incarnation = os.Getenv(harness.EnvIncarnation)
	}
	if *client != "" {
		if _, ok := e.plugins.Binding(*client); !ok {
			return fmt.Errorf("--client must be %s", orList(slices.Sorted(slices.Values(bindings))))
		}
	}
	if hf, ok := homeFlags[*client]; ok {
		d.Home = *homes[*client]
		if d.Home == "" {
			d.Home = os.Getenv(hf.Env)
		}
		if d.Home != "" && (!filepath.IsAbs(d.Home) || filepath.Clean(d.Home) != d.Home) {
			return fmt.Errorf("the %s must be a clean absolute path, not %q", hf.Noun, d.Home)
		}
	}
	if *client != "" && !d.Executor {
		d.Process = selfProcess(ctx)
	}
	return local.Relay(ctx, local.RelayOptions{Dir: e.dir, Descriptor: d, In: os.Stdin, Out: e.stdout, Log: e.stderr})
}

// selfProcess is what a --client relay says of itself: its pid
// and its parent's, which is the harness process that started it, each
// with its start time, and its working directory, which the harness set
// to the session's. A start or directory it cannot read is left out.
func selfProcess(ctx context.Context) *harness.LoadProcess {
	p := &harness.LoadProcess{Pid: os.Getpid(), Host: os.Getppid()}
	p.Start, _ = harness.ProcessStart(ctx, p.Pid)
	p.HostStart, _ = harness.ProcessStart(ctx, p.Host)
	if cwd, err := os.Getwd(); err == nil && filepath.IsAbs(cwd) {
		p.Cwd = filepath.Clean(cwd)
	}
	return p
}
