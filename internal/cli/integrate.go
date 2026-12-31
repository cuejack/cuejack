package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/procrun"
	"github.com/cuejack/cuejack/internal/service"
)

// The integrate commands of each harness come from its plugin's
// integration capability, in the composition root's order.
func init() {
	var titles []string
	for _, it := range integration.All(harnesses) {
		register(command{"integrate", it.Name(), it.Integration().Summary, integrateRun(it)})
		titles = append(titles, it.Integration().Title)
	}
	register(
		command{"integrate", "mcp", "Print the MCP configuration for other stdio clients (Cursor, VS Code, Windsurf, ...): --print [--client NAME]; it writes nothing", integrateMCP},
		command{"integrate", "status", "Show what is installed and whether delivery reaches " + strings.Join(titles, " and ") + " (--client, --codex-home)", integrateStatus},
	)
}

// integrationEnv is what an integration step of the named harness gets
// from this command: print writes its output (nil for a read that prints
// nothing).
func (e *env) integrationEnv(name string, print func(v any, human func(w io.Writer)) error) integration.Env {
	var join []integration.Tool
	for _, t := range mcp.OriginatorTools(nil, &mcp.Joined{}) {
		join = append(join, integration.Tool{Name: t.Name, Description: t.Description})
	}
	return integration.Env{StateDir: e.dir, AgentSocket: local.SocketPath(e.dir, service.Agent), Stdout: e.stdout, Stderr: e.stderr,
		Print: print, ToolNames: mcp.OriginatorToolNames(), JoinTools: join,
		Owner: func() integration.Daemon { return ownerDaemon{local.NewClient(e.dir, service.Owner)} },
		DaemonLine: func(err error) (string, bool) {
			var se *service.Error
			return daemonLine(e.dir, err), errors.As(err, &se)
		},
		RunGroup: procrun.RunGroup, ForeignCredentials: e.plugins.ForeignCredentials(name),
		Version: func(ctx context.Context, provider, bin string) string {
			return cliVersion(ctx, e.plugins, provider, bin)
		}}
}

// ownerDaemon is the owner socket's client as an integration reads it.
type ownerDaemon struct{ *local.Client }

func (d ownerDaemon) Push(ctx context.Context, plugin string) (integration.Push, error) {
	s, err := d.Settings(ctx)
	on, set := s.Originators[plugin]
	return integration.Push{Set: set, On: on}, err
}

func (d ownerDaemon) Originators(ctx context.Context, plugin, cursor string) ([]harness.Registration, string, error) {
	page, err := d.Client.Originators(ctx, plugin, cursor)
	return page.Originators, page.NextCursor, err
}

// integrateRun is `cuejack integrate <name>`: the plugin's flags and run.
func integrateRun(it integration.Integrator) func(ctx context.Context, e *env, args []string) error {
	return func(ctx context.Context, e *env, args []string) error {
		return e.install(ctx, it, args, nil)
	}
}

// install parses an integrate command's args and runs it; setup is
// non-nil for the install `cuejack setup` makes.
func (e *env) install(ctx context.Context, it integration.Integrator, args []string, setup *integration.Setup) error {
	f := e.flags("integrate "+it.Name(), unscoped)
	run := it.Install(f.FlagSet, setup)
	if err := f.parse(args); err != nil {
		return err
	}
	env, old := e.integrationEnv(it.Name(), f.print), ""
	if setup == nil { // the setup says it once, at its end
		env.Saw = func(line string) { old = tooOld(it, line) }
	}
	err := run(ctx, env)
	if err == nil && old != "" {
		w := e.stdout
		if f.json {
			w = e.stderr // stdout is one JSON document
		}
		fmt.Fprintln(w, old)
	}
	return err
}

// tooOld says that a harness's CLI, by its --version line, is too old for the
// executors of the installed adapter set; "" when it is not, or not known.
func tooOld(it integration.Integrator, line string) string {
	info := it.Integration()
	h, ok := adapters.Build().Harness(it.Name())
	store, err := adapterStore()
	if !ok || err != nil {
		return ""
	}
	need := store.Needs(h.Adapter, info.Minimum)
	if adapters.Compare(line, need) != "older" {
		return ""
	}
	return fmt.Sprintf("%s %s is too old for executors: %s to get %s or later.", info.Title, adapters.Version(line), info.Update, need)
}

// integrateStatus is `cuejack integrate status`: each integration's
// report, in order, as a table of its own.
func integrateStatus(ctx context.Context, e *env, args []string) error {
	f := e.flags("integrate status", unscoped)
	all := integration.All(e.plugins)
	var names []string
	reads := make([]func(context.Context, integration.Env, string) (integration.Report, error), len(all))
	for i, it := range all {
		names = append(names, it.Name())
		reads[i] = it.Status(f.FlagSet)
	}
	every := "all"
	if len(names) == 2 {
		every = "both"
	}
	client := f.String("client", "", "only this client: "+orList(names)+" (default "+every+")")
	command := f.String("command", "", "the cuejack binary the entries should run (default this binary)")
	if err := f.parse(args); err != nil {
		return err
	}
	if *client != "" && !slices.Contains(names, *client) {
		return fmt.Errorf("--client must be %s", orList(names))
	}
	out := map[string]any{}
	var reports []integration.Report
	for i, it := range all {
		if *client != "" && *client != it.Name() {
			continue
		}
		r, err := reads[i](ctx, e.integrationEnv(it.Name(), f.print), *command)
		if err != nil {
			return err
		}
		out[it.Name()] = r.Value
		reports = append(reports, r)
	}
	return f.print(out, func(w io.Writer) {
		for _, r := range reports {
			tw := table(w)
			for _, f := range r.Rows {
				row(tw, f.Label, f.Value)
			}
			tw.Flush()
		}
	})
}

// orList is names joined as a choice: "a, b or c".
func orList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// integrateMCP prints the join mode configuration for stdio MCP clients that
// integrate claude and codex do not cover. It writes nothing.
func integrateMCP(_ context.Context, e *env, args []string) error {
	f := e.flags("integrate mcp", unscoped)
	printFlag := f.Bool("print", false, "print the configuration (required: integrate mcp writes nothing)")
	client := f.String("client", "", "print only this client's configuration: "+strings.Join(mcp.ClientNames(e.plugins), ", "))
	if err := f.parse(args); err != nil {
		return err
	}
	if !*printFlag {
		return errors.New("integrate mcp writes nothing; run it with --print")
	}
	configs, err := e.mcpClientConfigs()
	if err != nil {
		return err
	}
	if *client != "" {
		i := slices.IndexFunc(configs, func(c mcp.ClientConfig) bool { return c.Client == *client })
		if i < 0 {
			return fmt.Errorf("unknown --client %q; use one of: %s", *client, strings.Join(mcp.ClientNames(e.plugins), ", "))
		}
		configs = configs[i : i+1]
	}
	return f.print(map[string]any{"clients": configs, "note": mcp.ClientNote(e.plugins)}, func(w io.Writer) {
		if *client != "" {
			// Only the configuration goes to stdout, ready to paste or pipe.
			fmt.Fprintln(w, configs[0].Text)
			fmt.Fprintf(e.stderr, "%s: paste into %s.\n%s\n", configs[0].Name, configs[0].Where, mcp.ClientNote(e.plugins))
			return
		}
		fmt.Fprintln(w, mcp.ClientNote(e.plugins))
		for _, c := range configs {
			fmt.Fprintf(w, "\n# %s (--client %s): paste into %s\n%s\n", c.Name, c.Client, c.Where, c.Text)
		}
	})
}

// mcpClientConfigs is the client configuration for this binary and state
// directory.
func (e *env) mcpClientConfigs() ([]mcp.ClientConfig, error) {
	command, state, err := e.mcpServer()
	if err != nil {
		return nil, err
	}
	return mcp.ClientConfigs(e.plugins, command, state), nil
}

// mcpServer is the binary a client starts, and the state directory it names:
// "" for the default one.
func (e *env) mcpServer() (command, state string, err error) {
	if command, err = stableBinary(); err != nil {
		return "", "", err
	}
	state = e.dir
	if home, err := os.UserHomeDir(); err == nil && filepath.Join(home, ".cuejack") == state {
		state = ""
	}
	return command, state, nil
}

// stableBinary is the path a client configuration should name: the
// ~/.local/bin/cuejack link when it leads to this binary, else this binary
// with links resolved (inside Cuejack.app, the bundle path; on Linux
// integration.Self, which resolves them all but Homebrew's opt link).
func stableBinary() (string, error) {
	kept, err := integration.Self()
	if err != nil {
		return "", err
	}
	self, err := filepath.EvalSymlinks(kept)
	if err != nil {
		return "", err
	}
	if home, err := os.UserHomeDir(); err == nil {
		link := filepath.Join(home, ".local", "bin", "cuejack")
		if target, err := filepath.EvalSymlinks(link); err == nil && target == self {
			return link, nil
		}
	}
	if runtime.GOOS == "linux" {
		return kept, nil
	}
	return filepath.Abs(self)
}
