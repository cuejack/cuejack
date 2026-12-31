package cli

import (
	"bytes"
	"cmp"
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
	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(command{"setup", "", "Owner only: set up or check this computer: harness CLIs, the adapter set, providers, the service, integrations (a repeat is the check); --remove takes the integrations and the service out and deletes no data", setupRun})
}

// setupRun is `cuejack setup`.
func setupRun(ctx context.Context, e *env, args []string) error {
	f := e.flags("setup", unscoped)
	remove := f.Bool("remove", false, "take out what setup installed: the integrations, the service and the menu bar job. Your data stays")
	if err := f.parse(args); err != nil {
		return err
	}
	if *remove {
		return e.removeSetup(ctx)
	}
	w := e.stdout
	// Every step finds and runs tools as the service will.
	_ = serviceEnvironment(ctx, w, e.stderr)

	fmt.Fprintln(w, "1. Harness CLIs and Node.js on PATH")
	found, err := e.findSetup(ctx, slowStart(indent(w)))
	if err != nil {
		return fmt.Errorf("setup stops before the adapters: %w", err)
	}
	for _, t := range slices.Concat(found.clis, found.node) {
		if t.Binary == "" {
			fmt.Fprintf(w, "   %s: not found\n", t.Command)
			continue
		}
		fmt.Fprintf(w, "   %s: %s (%s)\n", t.Command, t.Version, t.Binary)
	}
	if missing := found.missingNode(); len(missing) > 0 {
		return fmt.Errorf("setup stops before the adapters: %s not on PATH. Install Node.js (it includes npm), open a new terminal, then run cuejack setup again", strings.Join(missing, " and "))
	}
	if len(found.installed()) == 0 {
		var commands []string
		for _, c := range found.clis {
			commands = append(commands, c.Command)
		}
		return fmt.Errorf("setup stops before the adapters: no harness CLI is on PATH (looked for %s). The adapter set check needs %s: install one, then run cuejack setup again", strings.Join(commands, ", "), setCLIs(found.set))
	}
	unlock, err := e.lockSetup(ctx, false)
	if err != nil {
		return err
	}
	defer unlock()
	if err := e.setup(ctx, found, func(menubar.SetupStep) {}, nil); err != nil {
		return err
	}
	fmt.Fprintln(w, "setup is complete; run cuejack setup again at any time to check it")
	return nil
}

// setupFound is what a setup finds on this Mac before it changes anything:
// each harness CLI, and node and npm; one that is not there has no binary.
type setupFound struct {
	set        adapters.Set
	clis, node []adapters.CLI
}

func (f setupFound) installed() []adapters.CLI {
	return slices.DeleteFunc(slices.Clone(f.clis), func(c adapters.CLI) bool { return c.Binary == "" })
}

func (f setupFound) missingNode() (names []string) {
	for _, t := range f.node {
		if t.Binary == "" {
			names = append(names, t.Command)
		}
	}
	return names
}

// needsSet: an agent that is installed runs through the adapter set.
func (f setupFound) needsSet() bool {
	return slices.ContainsFunc(f.installed(), func(c adapters.CLI) bool { _, ok := f.set.Harness(c.Provider); return ok })
}

func (e *env) findSetup(ctx context.Context, slow func(command string)) (setupFound, error) {
	f := setupFound{set: adapters.Build()}
	var err error
	if f.clis, err = findCLIs(ctx, e.plugins, f.set, slow); err != nil {
		return f, err
	}
	for _, tool := range []string{"node", "npm"} {
		t := adapters.CLI{Command: tool}
		if bin, err := exec.LookPath(tool); err == nil {
			t.Binary, t.Version = bin, cliVersion(ctx, e.plugins, "", bin)
		}
		f.node = append(f.node, t)
	}
	return f, nil
}

// The ids of the setup's steps for the first-start page (firststart.go).
const (
	stepAdapters = "adapters"
	stepService  = "service"
	stepConnect  = "connect:" // and the harness
	stepMenuBar  = "menubar"
)

// setup is the one setup, for what found has: the terminal reads its lines, and
// tell hears each step start, go on and end. The caller holds lockSetup, and no
// step starts after ctx has ended. With menuBar, the page
// runs it: the service step leaves the menu bar's job to menuBar, the last step,
// because the installed menu bar replaces the process that called this; and the
// lines that only the terminal shows are not read.
func (e *env) setup(ctx context.Context, found setupFound, tell func(menubar.SetupStep), menuBar func(context.Context) error) error {
	w, set, clis := e.stdout, found.set, found.clis
	step := func(id string, run func() error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		tell(menubar.SetupStep{ID: id, State: menubar.StepRunning})
		err, now := run(), menubar.SetupStep{ID: id, State: menubar.StepDone}
		if err != nil {
			now.State, now.Error = menubar.StepFailed, host.OneLine(err.Error(), 1000)
		}
		tell(now)
		return err
	}

	fmt.Fprintln(w, "2. Adapter set")
	store, err := adapterStore()
	if err != nil {
		return err
	}
	if found.needsSet() {
		// The upgrade checks the current set too, so a repeat is the check.
		if err := step(stepAdapters, func() error {
			lines := installLines(indent(w), store, set)
			_, err := upgradeAdapters(ctx, e.plugins, indent(w), store, set, clis, func(size int64, after, quiet time.Duration) {
				lines(size, after, quiet)
				detail := fmt.Sprintf("%d MB so far", size>>20)
				if quiet.Round(time.Second) >= quietSaid {
					detail += ". Nothing new for 2 minutes; a slow network can do this"
				}
				tell(menubar.SetupStep{ID: stepAdapters, State: menubar.StepRunning, Detail: detail})
			})
			return err
		}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(w, "   not installed: only %s need it, and none is on PATH\n", setCLIs(set))
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Fprintln(w, "3. Providers in profiles.json")
	profiles := filepath.Join(e.dir, "profiles.json")
	if _, err := writeProviders(e.plugins, indent(w), profiles, store, set, clis); err != nil {
		// One write for all the agents: the first one's step says why it failed.
		return step(stepConnect+found.installed()[0].Provider, func() error { return err })
	}
	// Setup never edits profiles; it names those outside the set.
	// A providers entry outside it has its line above. A
	// file that does not load is step 4's failure, not a stop.
	if menuBar == nil {
		outside, _ := outsideAdapters(e.plugins, profiles, store)
		for _, o := range outside {
			if o.Profile != "" {
				fmt.Fprintf(w, "   %s\n", o.Line())
			}
		}
	}

	var failed []string
	fmt.Fprintln(w, "4. Service")
	if err := step(stepService, func() error {
		if _, err := e.withOutput(indent(w)).installService(ctx, false, menuBar == nil); err != nil {
			return err
		}
		return e.applyProfiles(ctx, indent(w), profiles)
	}); err != nil {
		fmt.Fprintf(w, "   failed: %v\n", err)
		failed = append(failed, "service")
	}

	fmt.Fprintln(w, "5. Integrations")
	var left []string
	for _, c := range found.installed() {
		if err := step(stepConnect+c.Provider, func() error {
			it, ok := integration.Get(e.plugins, c.Provider)
			if !ok {
				return nil // its entry is all that it needs
			}
			setup := &integration.Setup{Binary: c.Binary}
			err := e.withOutput(indent(w)).install(ctx, it, nil, setup)
			left = append(left, setup.Left...)
			return err
		}); err != nil {
			fmt.Fprintf(w, "   integrate %s failed: %v\n", c.Provider, err)
			failed = append(failed, "integrate "+c.Provider)
		}
	}

	if menuBar == nil {
		fmt.Fprintln(w, "6. What stays for you")
		e.remaining(ctx, indent(w), left)
	}
	if len(failed) > 0 {
		return fmt.Errorf("setup did not finish: %s failed; fix the cause above, then run cuejack setup again", strings.Join(failed, ", "))
	}
	if menuBar != nil {
		return step(stepMenuBar, func() error { return menuBar(ctx) })
	}
	return nil
}

// connect does for one agent what the setup does for each, and nothing else (for
// partAdapters, the adapter set alone): the
// adapter set when there is none, its providers entry when the daemon has no way to
// start it, and its integration, in the files that the daemon's setup read names.
func (e *env) connect(ctx context.Context, name string) error {
	unlock, err := e.lockSetup(ctx, true)
	if err != nil {
		return err
	}
	defer unlock()
	if name == partAdapters {
		return adapterUpgrade(ctx, e, nil)
	}
	read, err := e.readSetup(ctx)
	if err != nil {
		return err
	}
	envErr := serviceEnvironment(ctx, e.stdout, e.stderr)
	set := adapters.Build()
	clis := slices.DeleteFunc(wantedCLIs(e.plugins, set), func(c adapters.CLI) bool { return c.Provider != name })
	if len(clis) == 0 {
		return errors.New("Cuejack cannot start " + name)
	}
	if clis[0], err = findCLI(ctx, e.plugins, clis[0], nil); err != nil || clis[0].Binary == "" {
		return cmp.Or(err, envErr, errors.New(clis[0].Command+" is not on PATH"))
	}
	store, err := adapterStore()
	if err != nil {
		return err
	}
	if current, err := store.Current(); (err != nil || current == "") && !clis[0].Own {
		if _, err := upgradeAdapters(ctx, e.plugins, e.stdout, store, set, clis, nil); err != nil {
			return err
		}
	}
	unset := slices.ContainsFunc(read.Policy.Providers, func(p service.SetupProvider) bool { return p.Name == name && p.Unset })
	if unset && ctx.Err() == nil {
		_, err = writeProviders(e.plugins, e.stdout, filepath.Join(e.dir, "profiles.json"), store, set, clis)
	}
	it, ok := integration.Get(e.plugins, name)
	if err = cmp.Or(err, ctx.Err()); err != nil || !ok {
		return err
	}
	setup := &integration.Setup{Binary: clis[0].Binary}
	if i := slices.IndexFunc(read.Integrations, func(in service.SetupIntegration) bool { return in.Harness == name }); i >= 0 {
		setup.Read = read.Integrations[i]
		setup.Binary = cmp.Or(setup.Read.Binary, setup.Binary)
	}
	return e.install(ctx, it, nil, setup)
}

// lockSetup is the one way to what a setup writes: adapters, providers, integrations.
// For the menu bar, which can stay open over an upgrade and would write the parts of
// its own old build, it refuses when a daemon of another build answers, and with
// answer also when none does. An old menu gives way when it closes (Replaced).
func (e *env) lockSetup(ctx context.Context, answer bool) (func(), error) {
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		return nil, err
	}
	unlock, err := adapters.Lock(filepath.Join(e.dir, "setup.lock"))
	if err != nil || !e.resident {
		return unlock, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c := local.NewClient(e.dir, service.Owner)
	defer c.Close()
	h, err := c.Health(ctx)
	var wire *local.WireError
	switch {
	case err == nil && h["build"] != e.version:
		err = fmt.Errorf("nothing was changed: this menu is Cuejack %s and the daemon is %s. Close the menu and open it again. If you see this again, quit Cuejack and open it again", e.version, h["build"])
	case err != nil && !answer && !errors.As(err, &wire):
		err = nil
	}
	if err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// withOutput is e writing to w.
func (e *env) withOutput(w io.Writer) *env {
	c := *e
	c.stdout = w
	return &c
}

// indent writes each line of a step's output indented.
func indent(w io.Writer) io.Writer { return &indented{w: w, start: true} }

type indented struct {
	w     io.Writer
	start bool
}

func (i *indented) Write(p []byte) (int, error) {
	var b bytes.Buffer
	for _, c := range p {
		if i.start {
			b.WriteString("   ")
		}
		b.WriteByte(c)
		i.start = c == '\n'
	}
	if _, err := i.w.Write(b.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}

// setupProvider is the providers entry setup writes for a harness found:
// the adapter through the current set and the harness binary; for a
// harness that is its own adapter, the binary only.
type setupProvider struct {
	Adapter *setupAdapter `json:"adapter,omitempty"`
	Path    string        `json:"path"`
}

type setupAdapter struct {
	Command []string `json:"command"`
}

// command is the adapter command the entry names; none for a harness that
// is its own adapter.
func (p setupProvider) command() []string {
	if p.Adapter == nil {
		return nil
	}
	return p.Adapter.Command
}

// writeProviders adds a providers entry for each harness found that has
// none, through host.UpdateProfiles. It returns the providers whose
// entries it added.
func writeProviders(plugins *harness.Registry, w io.Writer, path string, store adapters.Store, set adapters.Set, clis []adapters.CLI) ([]string, error) {
	var added []string
	var lines []string
	wrote, err := host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) {
		added, lines = nil, nil
		file := map[string]json.RawMessage{}
		if old != nil {
			if err := json.Unmarshal(old, &file); err != nil {
				return nil, fmt.Errorf("%s is not valid JSON, so setup does not change it: %w", path, err)
			}
			if file == nil {
				return nil, fmt.Errorf("%s holds null, not a JSON object, so setup does not change it", path)
			}
		}
		providers := map[string]json.RawMessage{}
		if raw, ok := file["providers"]; ok {
			if err := json.Unmarshal(raw, &providers); err != nil {
				return nil, fmt.Errorf("%s: providers: %w", path, err)
			}
			if providers == nil { // "providers": null
				providers = map[string]json.RawMessage{}
			}
		}
		for _, c := range clis {
			if c.Binary == "" {
				continue
			}
			want := setupProvider{Path: c.Binary}
			if h, ok := set.Harness(c.Provider); ok {
				want.Adapter = &setupAdapter{Command: []string{store.Command(h.Adapter)}}
			} else if !c.Own {
				continue
			}
			adapter := "its own"
			if cmd := want.command(); len(cmd) > 0 {
				adapter = cmd[0]
			}
			if raw, ok := providers[c.Provider]; ok {
				var have host.Provider
				_ = json.Unmarshal(raw, &have)
				if sameLaunch(have, want) {
					lines = append(lines, c.Provider+": current")
				} else {
					lines = append(lines, fmt.Sprintf("%s: your entry stays as you wrote it (adapter %s, path %s); setup would write adapter %s, path %s",
						c.Provider, cmp.Or(strings.Join(have.Adapter.Command, " "), "its own"), have.Path, adapter, want.Path))
				}
				continue
			}
			raw, err := json.Marshal(want)
			if err != nil {
				return nil, err
			}
			providers[c.Provider], added = raw, append(added, c.Provider)
			lines = append(lines, fmt.Sprintf("%s: added (adapter %s, path %s)", c.Provider, adapter, want.Path))
		}
		if len(added) == 0 {
			return nil, nil
		}
		raw, err := json.Marshal(providers)
		if err != nil {
			return nil, err
		}
		file["providers"] = raw
		out, err := json.MarshalIndent(file, "", "  ")
		return append(out, '\n'), err
	})
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	if wrote && errors.Is(err, atomicfile.ErrNotDurable) {
		// Written: say so, and that a crash can still lose it.
		fmt.Fprintf(w, "warning: %v\n", err)
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if wrote {
		fmt.Fprintf(w, "wrote %s\n", path)
	}
	return added, nil
}

// applyProfiles makes the daemon run with profiles.json as it is now.
// A daemon whose health says profilesReload loads the file
// again by itself when it changes, so it is never restarted:
// a digest that differs from the file is a write that came in meanwhile,
// which it loads too. Only a daemon without the capability (an older
// build, which reads the file only when it starts) is compared by digest
// and restarted when it differs. Hosts keep running.
func (e *env) applyProfiles(ctx context.Context, w io.Writer, path string) error {
	h, err := e.loadedProfiles(ctx, "")
	if err != nil {
		return fmt.Errorf("the daemon does not answer (%v); check it with: cuejack service status", err)
	}
	if h["profilesReload"] != "" {
		fmt.Fprintln(w, "the daemon runs with the current profiles.json and loads it again when it changes")
		return nil
	}
	want, err := host.ReadProfilesDigest(path)
	if err != nil {
		return err
	}
	if h["profilesDigest"] == want {
		fmt.Fprintln(w, "the daemon runs with the current profiles.json")
		return nil
	}
	m, err := e.manager()
	if err != nil {
		return err
	}
	if err := m.Restart(ctx); err != nil {
		return fmt.Errorf("the daemon runs with an older profiles.json and does not load it again by itself, and its restart failed: %w", err)
	}
	if _, err := e.loadedProfiles(ctx, want); err != nil {
		return fmt.Errorf("restarted the daemon, but it did not report the current profiles.json (%v); see %s", err, filepath.Join(e.dir, "daemon.log"))
	}
	fmt.Fprintln(w, "restarted the daemon (its build loads profiles.json only when it starts), and it runs with the current profiles.json; session hosts keep running")
	return nil
}

// loadedProfiles waits up to 30 s for the daemon to answer health on the
// owner socket and returns its answer, with the digest of the profiles it
// runs with; with want set, it waits until that is the digest.
func (e *env) loadedProfiles(ctx context.Context, want string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var last map[string]string
	for {
		h, err := e.health(ctx)
		if err == nil {
			last = h
			if want == "" || h["profilesDigest"] == want {
				return h, nil
			}
			err = fmt.Errorf("it reports %q", h["profilesDigest"])
		}
		select {
		case <-ctx.Done():
			return last, err
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// sameLaunch reports whether an owner's entry starts the adapter and binary
// setup would write (a ~/ path counts as the path it names).
func sameLaunch(have host.Provider, want setupProvider) bool {
	home, _ := os.UserHomeDir()
	expand := func(p string) string {
		if strings.HasPrefix(p, "~/") && home != "" {
			return filepath.Join(home, p[2:])
		}
		return p
	}
	cmd := slices.Clone(have.Adapter.Command)
	if len(cmd) > 0 {
		cmd[0] = expand(cmd[0])
	}
	return slices.Equal(cmd, want.command()) && expand(have.Path) == want.Path
}

// remaining prints what setup cannot do for the owner, only where a fact
// shows it is missing: the macOS grants as the daemon's setup read shows
// them, what the installs left, and an agent that is too old.
func (e *env) remaining(ctx context.Context, w io.Writer, left []string) {
	s, err := e.readSetup(ctx)
	if err != nil {
		fmt.Fprintf(w, "the daemon did not answer the setup read (%v); check it with: cuejack service status\n", err)
	} else {
		for _, in := range s.Integrations {
			fmt.Fprintf(w, "integration %s: %s\n", in.Name, in.State)
		}
		if p := s.Permissions; p != nil {
			if p.Background.State != service.GrantAllowed {
				fmt.Fprintf(w, "macOS background item: %s. %s\n", p.Background.State, p.Background.Detail)
			}
			for _, f := range p.Folders {
				if f.State == permissions.Allowed || len(f.Uses) == 0 {
					continue
				}
				fmt.Fprintf(w, "macOS folder %s: %s. Answer Allow when macOS asks for cuejack; System Settings: %s\n", f.Name, f.State, f.Pane)
			}
		}
	}
	for _, a := range s.NotSignedIn {
		fmt.Fprintf(w, "%s says that it is not signed in. %s\n", a.Name, e.plugins.SignIn(a.Provider).How())
	}
	for _, line := range append(left, e.leftToOwner(ctx, s)...) {
		fmt.Fprintln(w, line)
	}
	if m, err := e.manager(); err == nil {
		if st, err := m.Status(ctx); err == nil && st.Linger == "no" {
			fmt.Fprintln(w, lingerOff)
		}
	}
}

// leftToOwner is what each agent that s shows as connected still needs from the
// owner.
func (e *env) leftToOwner(ctx context.Context, s service.Setup) (lines []string) {
	for _, in := range s.Integrations {
		if it, ok := integration.Get(e.plugins, in.Harness); ok && in.State == "current" {
			if s.Adapters != nil {
				for _, c := range s.Adapters.CLIs {
					if old := tooOld(it, c.Version); old != "" && c.Provider == in.Harness && c.Attached == "" {
						lines = append(lines, old)
					}
				}
			}
		}
	}
	return lines
}

// readSetup reads the owner's setup from the daemon, waiting a short time
// for a daemon that is starting.
func (e *env) readSetup(ctx context.Context) (service.Setup, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := local.NewClient(e.dir, service.Owner)
	defer c.Close()
	for {
		s, err := c.Setup(ctx, service.SetupRequest{})
		if err == nil || ctx.Err() != nil {
			return s, err
		}
		select {
		case <-ctx.Done():
			return s, err
		case <-time.After(500 * time.Millisecond):
		}
	}
}
