package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/procrun"
	"github.com/cuejack/cuejack/internal/supervisor"
)

func init() {
	register(
		command{"adapter", "status", "Show the ACP adapter set in use and the harness CLI versions it was checked with", adapterStatus},
		command{"adapter", "upgrade", "Install this build's adapter set, check it with discovery and switch to it only when the check passes", adapterUpgrade},
		command{"adapter", "rollback", "Go back to the previous adapter set after the same discovery check; the current set becomes the previous one", adapterRollback},
	)
}

// adapterStore is the owner's store of adapter sets.
func adapterStore() (adapters.Store, error) {
	dir, err := adapters.DefaultDir()
	return adapters.Store{Dir: dir}, err
}

// findCLIs finds each harness CLI of the set on PATH, then each hosted
// harness that is its own adapter with its plugin's version anchor,
// and reads its --version, each bounded and in its own
// process group. Without slow a read has the short bound, and a CLI that does
// not answer in it has no version. With slow, which tells the owner that a
// command is still at its first start, it has firstStart, and a CLI that does
// not answer in that is the error.
func findCLIs(ctx context.Context, plugins *harness.Registry, set adapters.Set, slow func(command string)) ([]adapters.CLI, error) {
	want := wantedCLIs(plugins, set)
	for i := range want {
		var err error
		if want[i], err = findCLI(ctx, plugins, want[i], slow); err != nil {
			return nil, err
		}
	}
	return want, nil
}

func wantedCLIs(plugins *harness.Registry, set adapters.Set) []adapters.CLI {
	want := []adapters.CLI{}
	for _, h := range set.Harnesses {
		want = append(want, adapters.CLI{Provider: h.Provider, Command: h.Command})
	}
	for _, name := range plugins.HostedNames() {
		h, _ := plugins.Hosted(name)
		if o, ok := h.(harness.OwnAdapter); ok {
			a := o.Anchor()
			want = append(want, adapters.CLI{Provider: name, Command: a.Command, CheckedWith: a.CheckedWith, Own: true})
		}
	}
	return want
}

// setCLIs names the CLIs that can check the adapter set: its harnesses'
// commands. A provider that is its own adapter cannot.
func setCLIs(set adapters.Set) string {
	var names []string
	for _, h := range set.Harnesses {
		names = append(names, h.Command)
	}
	return orList(names)
}

// findCLI is c with its binary on PATH and its version, when found.
func findCLI(ctx context.Context, plugins *harness.Registry, c adapters.CLI, slow func(string)) (adapters.CLI, error) {
	bin, err := exec.LookPath(c.Command)
	if err != nil {
		return c, nil
	}
	if abs, err := filepath.Abs(bin); err == nil {
		bin = abs
	}
	c.Binary = bin
	if slow == nil {
		c.Version = cliVersion(ctx, plugins, c.Provider, bin)
		return c, nil
	}
	ctx, cancel := context.WithTimeout(ctx, firstStart)
	defer cancel()
	read := make(chan string, 1)
	go func() { read <- readVersion(ctx, plugins, c.Provider, bin) }()
	select {
	case c.Version = <-read:
	case <-time.After(versionWait):
		slow(c.Command)
		c.Version = <-read
	}
	if c.Version == "" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return c, fmt.Errorf("%s did not start within %d minutes; run %s --version yourself until it answers, then run this command again", c.Command, int(firstStart.Minutes()), bin)
	}
	return c, nil
}

// versionWait bounds a --version read of a CLI that started before; firstStart
// bounds a first one: macOS checks a new binary before it runs, which can take
// minutes. The one read that waits for it makes the starts after it normal.
var versionWait, firstStart = 10 * time.Second, 10 * time.Minute

// slowStart says on w that a command's first start is slow.
func slowStart(w io.Writer) func(string) {
	return func(command string) {
		fmt.Fprintf(w, "%s: still starting. macOS checks a new program at its first start, which can take a few minutes; waiting up to %d minutes\n", command, int(firstStart.Minutes()))
	}
}

// cliVersion is readVersion within versionWait.
func cliVersion(ctx context.Context, plugins *harness.Registry, provider, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	return readVersion(ctx, plugins, provider, bin)
}

// readVersion is the first line of bin --version, or "" when it fails. The
// harness of provider runs it, with its launch environment.
func readVersion(ctx context.Context, plugins *harness.Registry, provider, bin string) string {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Stdout, cmd.Env = &out, plugins.Environ(provider, os.Environ())
	if err := procrun.RunGroup(ctx, cmd); err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	return line
}

// readAdapterStatus is the adapter line's source for adapter status,
// service status and the setup read.
func readAdapterStatus(ctx context.Context, plugins *harness.Registry) (adapters.Status, error) {
	store, err := adapterStore()
	if err != nil {
		return adapters.Status{}, err
	}
	set := adapters.Build()
	clis, _ := findCLIs(ctx, plugins, set, nil)
	// A declaration the table refuses shows in the status; no command
	// fails for it.
	integrations, integrationsErr := capability.Integrations(plugins)
	st := store.Status(set, append(clis, attachedCLIs(ctx, plugins, clis, integrations)...))
	return withAttachedError(st, integrationsErr), nil
}

// withAttachedError shows a refused capability declaration in the status:
// its attached rows are missing, and the line and AttachedError say why.
func withAttachedError(st adapters.Status, err error) adapters.Status {
	if err != nil {
		st.AttachedError = err.Error()
		st.Line += "; attached integrations not read: " + err.Error()
	}
	return st
}

// attachedCLIs are the attached integrations whose version a command
// reads, each with the version its declaration was checked with.
// A command the set's harnesses read already is not run
// again.
func attachedCLIs(ctx context.Context, plugins *harness.Registry, read []adapters.CLI, integrations []capability.Integration) []adapters.CLI {
	var out []adapters.CLI
	for _, i := range integrations {
		if i.Side != capability.Attached || i.Command == "" || i.CheckedWith == "" {
			continue
		}
		c := adapters.CLI{Provider: i.Plugin, Command: i.Command, CheckedWith: i.CheckedWith, Attached: i.Title}
		if j := slices.IndexFunc(read, func(r adapters.CLI) bool { return r.Command == i.Command }); j >= 0 {
			c.Binary, c.Version = read[j].Binary, read[j].Version
		} else if bin, err := exec.LookPath(i.Command); err == nil {
			if abs, err := filepath.Abs(bin); err == nil {
				bin = abs
			}
			c.Binary, c.Version = bin, cliVersion(ctx, plugins, i.Plugin, bin)
		}
		out = append(out, c)
	}
	return out
}

func adapterStatus(ctx context.Context, e *env, args []string) error {
	f := e.flags("adapter status", unscoped)
	if err := f.parse(args); err != nil {
		return err
	}
	st, err := readAdapterStatus(ctx, e.plugins)
	if err != nil {
		return err
	}
	store, err := adapterStore()
	if err != nil {
		return err
	}
	st.Outside, err = outsideAdapters(e.plugins, filepath.Join(e.dir, "profiles.json"), store)
	if err != nil {
		return err
	}
	return f.print(st, func(w io.Writer) { printAdapterStatus(w, st) })
}

// outsideAdapters lists the adapter commands that profiles.json sets
// outside the current set. It only reads; no file changes. A missing file
// is none; a file that does not load is an error.
func outsideAdapters(plugins *harness.Registry, path string, store adapters.Store) ([]adapters.Outside, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Which entries set an adapter themselves; ParseConfig gives the
	// expanded commands.
	var raw struct {
		Providers map[string]struct {
			Adapter json.RawMessage `json:"adapter"`
		} `json:"providers"`
		Profiles []struct {
			Name    string          `json:"name"`
			Adapter json.RawMessage `json:"adapter"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("profiles %s: %w", path, err)
	}
	cfg, err := host.ParseConfig(plugins, b, path)
	if err != nil {
		return nil, err
	}
	set := adapters.Build()
	current := func(provider string) string {
		if h, ok := set.Harness(provider); ok {
			return store.Command(h.Adapter)
		}
		return ""
	}
	var out []adapters.Outside
	// supplies: the explicit providers entry that gives a profile of the
	// provider the current set when the profile drops its adapter (gaps are
	// filled only from explicit entries).
	supplies := map[string]bool{}
	for _, name := range plugins.HostedNames() {
		h, ok := cfg.Providers[name]
		if !ok || len(raw.Providers[name].Adapter) == 0 || len(h.Adapter.Command) == 0 {
			continue
		}
		p := store.Locate(h.Adapter.Command[0])
		if p.Inside {
			supplies[name] = true
			continue
		}
		fix := "Set its adapter command to the current set."
		if c := current(name); c != "" {
			fix = fmt.Sprintf("Set its adapter command to %s.", c)
		}
		out = append(out, adapters.Outside{Provider: name, Command: h.Adapter.Command[0], Place: p, Fix: fix})
	}
	own := map[string]bool{}
	for _, p := range raw.Profiles {
		own[p.Name] = len(p.Adapter) > 0 && string(p.Adapter) != "null"
	}
	for _, p := range cfg.Profiles {
		// A harness that is its own adapter has no set adapter.
		if !own[p.Name] || len(p.Adapter.Command) == 0 || host.OwnAdapter(plugins, p.Provider) {
			continue
		}
		pl := store.Locate(p.Adapter.Command[0])
		if pl.Inside {
			continue
		}
		var fix string
		switch c := current(p.Provider); {
		case supplies[p.Provider] && len(p.Adapter.Env) == 0: // dropping it loses no env
			fix = fmt.Sprintf("Remove `adapter` from profile %s; providers.%s supplies the current set.", p.Name, p.Provider)
		case c != "":
			fix = fmt.Sprintf("Set profile %s's adapter command to %s.", p.Name, c)
		default:
			fix = fmt.Sprintf("Set profile %s's adapter command to an adapter of the current set.", p.Name)
		}
		out = append(out, adapters.Outside{Profile: p.Name, Provider: p.Provider, Command: p.Adapter.Command[0], Place: pl, Fix: fix})
	}
	return out, nil
}

func printAdapterStatus(w io.Writer, st adapters.Status) {
	fmt.Fprintf(w, "adapters: %s\n", st.Line)
	fmt.Fprintf(w, "directory: %s\n", st.Dir)
	if st.Previous != "" {
		fmt.Fprintf(w, "previous set: %s\n", st.Previous)
	}
	for _, c := range st.CLIs {
		if c.Binary != "" && c.Attached == "" {
			fmt.Fprintf(w, "%s: %s (%s)\n", c.Command, c.Binary, c.Version)
		}
	}
	for _, c := range st.CLIs {
		switch {
		case c.State != "unverified":
		case c.Attached != "":
			fmt.Fprintf(w, "%s %s is newer than the attached integration was checked with (%s). It can work; if its sessions fail, look for a newer Cuejack build.\n", c.Attached, adapters.Version(c.Version), c.CheckedWith)
		default:
			fmt.Fprintf(w, "%s is newer than the set was checked with. It can work; if sessions fail, look for a newer Cuejack build.\n", c.Command)
		}
	}
	for _, o := range st.Outside {
		fmt.Fprintln(w, o.Line())
	}
}

func adapterUpgrade(ctx context.Context, e *env, args []string) error {
	f := e.flags("adapter upgrade", unscoped)
	if err := f.parse(args); err != nil {
		return err
	}
	serviceEnvironment(ctx, e.stdout, e.stderr)
	store, err := adapterStore()
	if err != nil {
		return err
	}
	set := adapters.Build()
	clis, err := findCLIs(ctx, e.plugins, set, slowStart(e.stdout))
	if err != nil {
		return err
	}
	_, err = upgradeAdapters(ctx, e.plugins, e.stdout, store, set, clis, installLines(e.stdout, store, set))
	return err
}

func adapterRollback(ctx context.Context, e *env, args []string) error {
	f := e.flags("adapter rollback", unscoped)
	if err := f.parse(args); err != nil {
		return err
	}
	store, err := adapterStore()
	if err != nil {
		return err
	}
	r, err := store.Rollback(ctx, func(ctx context.Context, set adapters.Set, dir string) error {
		clis, err := findCLIs(ctx, e.plugins, set, slowStart(e.stdout))
		if err != nil {
			return err
		}
		return verifySet(e.plugins, set, clis)(ctx, dir)
	})
	if err != nil {
		if r.From != "" {
			fmt.Fprintf(e.stdout, "adapters: %s stays current\n", r.From)
		}
		return fmt.Errorf("adapter rollback: %w", err)
	}
	fmt.Fprintf(e.stdout, "adapters: %s checked and current again; %s is now the previous set\n", r.To, r.From)
	fmt.Fprintln(e.stdout, "adapters: running sessions keep their adapter; new sessions use this set")
	if r.To != adapters.Build().ID {
		fmt.Fprintln(e.stdout, "adapters: this is not this build's set; cuejack setup and cuejack adapter upgrade switch to the build's set again")
	}
	return nil
}

// serviceEnvironment gives this command the environment the service's
// daemon has: the owner's login shell resolves it and this
// process takes it on (supervisor.ApplyShellEnv, the daemon's function,
// bound and merge rule), so npm, the harness CLIs and the checks run with
// the login shell's PATH and proxy settings from ssh, a script or a
// terminal alike. A failure leaves this process's environment and says so
// with the daemon's reason, which it returns; no value is printed.
func serviceEnvironment(ctx context.Context, stdout, stderr io.Writer) error {
	env, err := supervisor.ApplyShellEnv(ctx, supervisor.ShellTimeout)
	if err != nil {
		fmt.Fprintf(stderr, "WARNING: cannot resolve the owner's shell environment; this command has its own environment only, so npm can lack a proxy the service has: %v\n", err)
		return err
	}
	fmt.Fprintf(stdout, "environment: %s (as the service has)\n", env.Summary())
	return nil
}

// quietSaid is how long an install gets nothing new before its progress says so.
const quietSaid = 2 * time.Minute

// installLines prints an install's progress; that nothing new came, once.
func installLines(w io.Writer, store adapters.Store, set adapters.Set) adapters.Progress {
	said := false
	return func(size int64, after, quiet time.Duration) {
		switch {
		case after == 0:
			fmt.Fprintf(w, "adapters: installing %s (%s) in %s\n", set.ID, set.Versions(), store.Dir)
			fmt.Fprintln(w, "adapters: npm downloads them, about 90 MB on disk; on a slow network this takes minutes")
		case quiet.Round(time.Second) >= quietSaid && !said:
			said = true
			fmt.Fprintf(w, "adapters: nothing new for 2 minutes. A slow network can do this. If it goes on, stop with Ctrl-C, %s.\n", adapters.InstallAdvice)
		default:
			fmt.Fprintf(w, "adapters: npm still runs, %s; %d MB are there\n", after.Round(time.Second), size>>20)
		}
	}
}

// upgradeAdapters installs the build's set beside the current one, checks
// it with discovery for each harness found (also when it is current
// already) and switches only when every check passes. It prints what it
// did; on failure the current set stays.
func upgradeAdapters(ctx context.Context, plugins *harness.Registry, w io.Writer, store adapters.Store, set adapters.Set, clis []adapters.CLI, progress adapters.Progress) (adapters.Result, error) {
	npm, _ := exec.LookPath("npm")
	r, err := adapters.Upgrade{Store: store, Set: set, NPM: npm, Verify: verifySet(plugins, set, clis), Progress: progress}.Run(ctx)
	if err != nil {
		if r.From != "" {
			fmt.Fprintf(w, "adapters: %s stays current\n", r.From)
		}
		return r, fmt.Errorf("adapter upgrade: %w", err)
	}
	switch {
	case !r.Switched && r.Prepared != "":
		fmt.Fprintf(w, "adapters: %s repaired (%s), checked and current\n", r.To, r.Prepared)
	case !r.Switched:
		fmt.Fprintf(w, "adapters: %s is current and checked\n", r.To)
	case r.From == "":
		fmt.Fprintf(w, "adapters: %s %s, checked and current\n", r.To, r.Prepared)
	default:
		fmt.Fprintf(w, "adapters: %s %s, checked and current; %s stays as the previous set\n", r.To, r.Prepared, r.From)
		fmt.Fprintln(w, "adapters: running sessions keep their adapter; new sessions use the new set")
	}
	return r, nil
}

// verifySet runs discovery (no prompt, temporary home) against the set's
// adapter for each harness found on PATH. Without any harness nothing can
// check the set, so it fails.
func verifySet(plugins *harness.Registry, set adapters.Set, clis []adapters.CLI) func(context.Context, string) error {
	return func(ctx context.Context, dir string) error {
		checked := 0
		for _, c := range clis {
			h, ok := set.Harness(c.Provider)
			if !ok || c.Binary == "" {
				continue
			}
			p := host.Profile{Name: "adapter-check", Purpose: "adapter set check", Provider: h.Provider, Path: c.Binary,
				Adapter: host.AdapterCommand{Command: []string{filepath.Join(dir, "node_modules", ".bin", h.Adapter)}}}
			cat, err := host.DiscoverCatalog(ctx, plugins, p)
			if err == nil && len(cat.Modes) == 0 {
				err = errors.New("the adapter lists no modes")
			}
			if err != nil {
				return fmt.Errorf("discovery with %s and %s failed: %w", h.Adapter, c.Binary, err)
			}
			checked++
		}
		if checked == 0 {
			return fmt.Errorf("no CLI of the adapter set (%s) is on PATH, so nothing can check the set; install one", setCLIs(set))
		}
		return nil
	}
}
