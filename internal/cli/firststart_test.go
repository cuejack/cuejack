package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/codex/codextest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/supervisor"
	"github.com/cuejack/cuejack/internal/testenv"
)

type quietUI struct{ handed chan struct{} }

func (quietUI) IsOpen() bool           { return true }
func (quietUI) Ask(menubar.Sheet) bool { return false }
func (quietUI) OpenURL(string) bool    { return false }
func (quietUI) Guide(string)           {}
func (quietUI) RequestNotifications()  {}
func (quietUI) Quit()                  {}
func (u quietUI) Handoff()             { close(u.handed) }

// The page's setup is `cuejack setup`: from the bare PATH of an app opened in
// the Finder, with synthetic CLIs that only the login shell finds, on a Mac with
// no service. npm fails at first, and Try again finishes.
func TestFirstStartRunsTheRealSteps(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	// Codex's own words for a signed-out Codex.
	codexBin := filepath.Join(fakes, "codex")
	script, err := os.ReadFile(codexBin)
	if err != nil {
		t.Fatal(err)
	}
	signedOut := strings.Replace(string(script), "#!/bin/sh\n", "#!/bin/sh\n[ \"$1 $2\" = 'login status' ] && { echo 'Not logged in' >&2; exit 1; }\n[ \"$1\" = app-server ] && exec "+codextest.HooksCodex(t)+" app-server\n", 1)
	if err := os.WriteFile(codexBin, []byte(signedOut), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", os.Getenv("PATH")) // put back what the login shell sets
	shell := filepath.Join(t.TempDir(), "login-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexport PATH="+fakes+":$PATH\nexec /bin/sh -c \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	npm := filepath.Join(fakes, "npm")
	good, err := os.ReadFile(npm)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npm, []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo 11.0.0 && exit 0\nexit 42\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "cj-first-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// launchd starts the daemon when its job is loaded.
	served := make(chan struct{})
	go func() {
		defer close(served)
		for {
			if _, err := os.Stat(filepath.Join(os.Getenv("STUB_STATE"), "pid")); err == nil {
				profiles, err := host.OpenProfiles(harnesses, filepath.Join(dir, "profiles.json"), true, nil)
				if err != nil {
					t.Error(err)
					return
				}
				_ = local.ServeWithOptions(ctx, dir, io.Discard, local.Options{Harnesses: harnesses, Profiles: profiles})
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	defer func() { cancel(); <-served }()

	e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard, version: "test-version"}
	ui := quietUI{make(chan struct{})}
	c := &menubar.Controller{Client: local.NewClient(dir, service.Owner), Plugins: harnesses,
		ServiceStatus: func(ctx context.Context) (menubar.ServiceSnapshot, error) {
			m, err := e.manager()
			if err != nil {
				return menubar.ServiceSnapshot{}, err
			}
			u, err := e.unit()
			if err != nil {
				return menubar.ServiceSnapshot{}, err
			}
			return menuBarServiceSnapshot(ctx, m, u)
		}}
	defer c.Client.Close()
	var installs []string
	c.FirstStart = e.firstStart(func(context.Context, func() bool) (bool, error) {
		// The menu bar's job is the last thing: all the rest is there.
		if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")); err != nil {
			t.Error("the hand-over came before an agent was connected:", err)
		}
		installs = append(installs, "menu bar")
		if _, _, err := run(dir, "setup"); err == nil || !strings.Contains(err.Error(), "another cuejack setup") {
			t.Error("a second setup beside this one:", err)
		}
		return true, nil
	})
	w := menubar.StartWorker(ctx, c, ui)
	press := func(a string) {
		t.Helper()
		if err := w.Submit([]byte(`{"action":"` + a + `"}`)); err != nil {
			t.Fatal(a, err)
		}
	}
	until := func(state string) menubar.StartView {
		t.Helper()
		late := time.After(time.Minute)
		var last *menubar.StartView
		for {
			select {
			case u := <-w.Updates:
				if last = u.Model.Start; last != nil && last.State == state && !w.Busy() {
					return *last
				}
			case <-late:
				b, _ := json.Marshal(last)
				t.Fatalf("no %s: %s", state, b)
			}
		}
	}

	s := until(menubar.StartOffer)
	var names []string
	for _, a := range s.Agents {
		names = append(names, a.Name+" "+a.Version)
	}
	if !slices.Equal(names, []string{"Claude Code 2.1.358", "Codex 0.181.0", "Antigravity 1.6.4"}) || s.Node != "26.0.0" {
		t.Fatalf("%q, node %q", names, s.Node)
	}
	if s.Agents[0].SignIn != "" || s.Agents[1].SignIn != "codex login" || s.Agents[2].SignIn != "" {
		t.Fatalf("sign-ins %+v", s.Agents)
	}
	var titles, changes []string
	for _, x := range s.Steps {
		titles = append(titles, x.Title)
	}
	if want := []string{"Download the adapters", "Start the background service", "Connect Claude Code", "Connect Codex", "Connect Antigravity"}; !slices.Equal(titles, want) {
		t.Fatalf("%q", titles)
	}
	for _, x := range s.Changes {
		changes = append(changes, x.Path)
	}
	if !slices.ContainsFunc(s.Changes, func(c menubar.StartChange) bool {
		return strings.HasPrefix(c.What, "the trust in Cuejack's hooks. This setup is your consent")
	}) {
		t.Fatalf("the page does not say what the owner agrees to: %+v", s.Changes)
	}
	// The places are the ones the install writes, here the test's own.
	home, _ := os.UserHomeDir()
	m, _ := e.manager()
	store, _ := adapterStore()
	for _, want := range []string{os.Getenv("CODEX_HOME"), store.Dir, dir, m.UnitPath()} {
		if short := strings.Replace(want, home+"/", "~/", 1); !slices.Contains(changes, short) {
			t.Fatalf("%q lacks %s", changes, short)
		}
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("the look installed something", err)
	}

	press("start-run")
	s = until(menubar.StartFailed)
	if x := s.Steps[0]; x.State != menubar.StepFailed || !strings.Contains(x.Error, "npm ci failed: exit status 42") || s.Steps[1].State != "" || len(installs) != 0 {
		t.Fatalf("%+v", s.Steps)
	}
	if err := os.WriteFile(npm, good, 0o755); err != nil {
		t.Fatal(err)
	}
	press("start-run")
	var done []string
	// The failure's last views can still come before the first running one.
	for running, end := false, false; !end; {
		select {
		case u := <-w.Updates:
			if v := u.Model.Start; v != nil {
				running = running || v.State == menubar.StartRunning
				if running && v.State == menubar.StartFailed {
					t.Fatalf("%+v", v.Steps)
				}
				for _, x := range v.Steps {
					if running && x.State == menubar.StepDone && !slices.Contains(done, x.ID) {
						done = append(done, x.ID)
					}
				}
			}
		case <-ui.handed:
			end = true
		case <-time.After(time.Minute):
			t.Fatal("the setup did not end", done)
		}
	}
	slices.Sort(done)
	if !slices.Equal(done, []string{"adapters", "connect:antigravity", "connect:claude", "connect:codex", "service"}) || len(installs) != 1 {
		t.Fatalf("done %q, installs %q", done, installs)
	}
	// The app's own PATH has no codex: the trust went through the login shell's.
	b, err := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))
	if err != nil || strings.Count(string(b), "trusted_hash") != len(codex.HookEvents)+1 {
		t.Fatalf("the setup of the page did not record the trust: %v\n%s", err, b)
	}
	b, err = os.ReadFile(filepath.Join(dir, "profiles.json"))
	for _, want := range []string{`"claude"`, `"codex"`, `"antigravity"`} {
		if err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("profiles.json lacks %s: %v\n%s", want, err, b)
		}
	}
}

// A setup whose caller has ended, or beside another one, changes nothing.
func TestSetupStartsOnlyAloneAndWanted(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	unlock, err := adapters.Lock(filepath.Join(dir, "setup.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(dir, "setup"); err == nil || !strings.Contains(err.Error(), "another cuejack setup") || !strings.Contains(err.Error(), "wait for its end") {
		t.Fatal(err)
	}
	unlock()
	e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard}
	found, err := e.findSetup(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found.clis = slices.DeleteFunc(found.clis, func(c adapters.CLI) bool { return !c.Own })
	for i := range found.clis {
		found.clis[i].Binary = filepath.Join(fakes, "claude")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.setup(ctx, found, func(s menubar.SetupStep) { t.Error("a step", s) }, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles.json")); !os.IsNotExist(err) {
		t.Fatal("profiles.json was written", err)
	}
	if c := stub.Commands(); len(c) != 0 {
		t.Fatal(c)
	}
}

// Only a Mac where no Cuejack was ever known to be is new. The hand-over is read at each
// start until the owner leaves the pages, which says when it could not end it.
func TestWhatTheNextMenuBarReads(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "state")
	e := &env{dir: dir}
	m, err := e.manager()
	if err != nil {
		t.Fatal(err)
	}
	if !e.cuejackNew() || e.handedOver() || e.endHandOver() != nil {
		t.Fatal("nothing is here")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil || !e.cuejackNew() {
		t.Fatal("the menu bar's own directory is no Cuejack", err)
	}
	for _, p := range []string{filepath.Join(dir, "tasks.db"), m.UnitPath(), m.MenuBarPath()} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/gone", p); err != nil {
			t.Fatal(err)
		}
		if e.cuejackNew() {
			t.Fatal(p, "was not seen")
		}
		os.Remove(p)
	}
	file := e.handOverFile()
	for name, make := range map[string]func() error{
		"a link":      func() error { return os.Symlink(m.UnitPath(), file) },
		"a pipe":      func() error { return syscall.Mkfifo(file, 0o600) },
		"a directory": func() error { return os.Mkdir(file, 0o700) },
		"a big file":  func() error { return os.WriteFile(file, bytes.Repeat([]byte("x"), 100), 0o600) },
	} {
		if err := make(); err != nil {
			t.Fatal(err)
		}
		if e.handedOver() {
			t.Fatal(name)
		}
		os.Remove(file)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 && e.endHandOver() == nil {
		t.Fatal("the pages come again, and nothing said so")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 && e.cuejackNew() {
		t.Fatal("a directory that cannot be read counts as empty")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !e.handedOver() || !e.handedOver() {
		t.Fatal("a start ended it")
	}
	if err := e.endHandOver(); err != nil || e.handedOver() {
		t.Fatal("the owner left", err)
	}
}

// macOS's Quit & Reopen at a permission: the job quits, macOS opens the bundle without
// our arguments, and the job runs again, alone, with the pages after the setup.
func TestTheGuideOutlivesQuitAndReopen(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the menu bar is macOS's")
	}
	stub := testenv.StubServiceManagers(t)
	dir := t.TempDir()
	e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard}
	m, err := e.manager()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		t.Fatal(err)
	}
	unit := m.RenderMenuBar(supervisor.Unit{Binary: bin, StateDir: dir, Home: os.Getenv("HOME"), Path: "/fake"})
	state := os.Getenv("STUB_STATE")
	start := func(wait bool) *menubar.Instance {
		t.Helper()
		i, err := menubar.AcquireInstance(t.Context(), dir, wait)
		if err != nil {
			t.Fatal(err)
		}
		return i
	}

	// The opened app sets the Mac up and hands over.
	app := start(false)
	if err := e.takeOver(t.Context(), app, true, func() bool { return false }, func() error {
		if err := os.MkdirAll(filepath.Dir(m.MenuBarPath()), 0o700); err != nil {
			return err
		}
		return errors.Join(os.WriteFile(m.MenuBarPath(), unit, 0o600), os.WriteFile(filepath.Join(state, "menubar-loaded"), unit, 0o600))
	}); err != nil {
		t.Fatal(err)
	}
	app.Close()
	job := start(true)
	if first := e.firstStart(nil); !first.Finished || first.New() {
		t.Fatal("the job does not show the pages")
	}
	job.Close() // the quit event: launchd has the job, without a process

	// A directory in the lock's place: an opened app that wants to be the menu bar
	// fails there, before it opens anything.
	lock := filepath.Join(dir, "menubar.lock")
	if err := errors.Join(os.Rename(lock, lock+".job"), os.Mkdir(lock, 0o700)); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	if err := runMenuBar(t.Context(), e, nil); err != nil {
		t.Fatal("the opened app did not give way: ", err)
	}
	if err := errors.Join(os.Remove(lock), os.Rename(lock+".job", lock)); err != nil {
		t.Fatal(err)
	}
	cmds := strings.Join(stub.Commands(), "\n")
	if strings.Count(cmds, "kickstart") != 1 || !strings.HasSuffix(cmds, "/"+supervisor.MenuBarLabel) || strings.LastIndex(cmds, "launchctl print") < strings.Index(cmds, "kickstart") {
		t.Fatal("the opened app did not start the job and look that it stays", cmds)
	}

	job = start(true)
	defer job.Close()
	first := e.firstStart(nil)
	if !first.Finished || first.New() {
		t.Fatal("the guide ended with the restart")
	}
	if err := first.Leave(); err != nil || e.firstStart(nil).Finished {
		t.Fatal("Done did not end it", err)
	}
}

// connectDaemon serves e's state directory with the real setup read.
func connectDaemon(t *testing.T, e *env) {
	t.Helper()
	profiles, err := host.OpenProfiles(harnesses, filepath.Join(e.dir, "profiles.json"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = local.ServeWithOptions(ctx, e.dir, io.Discard, local.Options{Harnesses: harnesses, Profiles: profiles, Setup: e.setupOptions("/x/cuejack", false, "")})
	}()
	t.Cleanup(func() { cancel(); <-served })
}

// What Connect changes is what the daemon uses: the files that its read names, with
// the owner's choices, although the login shell names others now; and no entry over a
// provider that a profile already gives. An adapter set that does not read is not used.
func TestConnectWorksOnWhatTheDaemonUses(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, npmLog := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-uses-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard}
	read := func(path string) string { b, _ := os.ReadFile(path); return string(b) }
	profiles := filepath.Join(dir, "profiles.json")
	owner := `{"profiles": [{"name": "mine", "purpose": "own", "provider": "codex", "adapter": {"command": ["/opt/x/codex-acp"]}, "path": "/opt/x/codex"}]}`
	if err := os.WriteFile(profiles, []byte(owner), 0o600); err != nil {
		t.Fatal(err)
	}
	homes, others := t.TempDir(), t.TempDir()
	for _, d := range []string{homes, others} {
		if err := errors.Join(os.Mkdir(filepath.Join(d, "codex"), 0o700), os.Mkdir(filepath.Join(d, "claude"), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", filepath.Join(homes, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(homes, "claude"))
	if out, stderr, err := run(dir, "integrate", "codex", "--no-preapprove", "--command", "/old/cuejack"); err != nil {
		t.Fatal(err, out, stderr)
	}
	// Each claude command says for which directory it runs.
	real, roots := filepath.Join(fakes, "claude-real"), filepath.Join(fakes, "claude-roots")
	if err := os.Rename(filepath.Join(fakes, "claude"), real); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakes, "claude"), []byte("#!/bin/sh\n[ \"$2\" = install ] && echo \"$CLAUDE_CONFIG_DIR\" >> "+roots+"\nexec "+real+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(t.TempDir(), "login-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexport CODEX_HOME="+others+"/codex CLAUDE_CONFIG_DIR="+others+"/claude\nexec /bin/sh -c \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	connectDaemon(t, e)
	for _, name := range []string{"codex", "claude"} {
		// The daemon runs in this process: its homes come back for each read.
		t.Setenv("CODEX_HOME", filepath.Join(homes, "codex"))
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(homes, "claude"))
		if name == "claude" {
			// The set has its manifests and no adapters.
			store, _ := adapterStore()
			current, err := store.Current()
			if err != nil || current == "" {
				t.Fatal(current, err)
			}
			if err := os.RemoveAll(filepath.Join(store.Dir, "current", "node_modules")); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("SHELL", shell)
		if err := e.connect(t.Context(), name); err != nil {
			t.Fatal(name, err)
		}
	}
	config := read(filepath.Join(homes, "codex", "config.toml"))
	if strings.Contains(config, "/old/cuejack") || !strings.Contains(config, "cuejack") || strings.Contains(config, "approve") {
		t.Errorf("the daemon's Codex home:\n%s", config)
	}
	if entries, _ := os.ReadDir(filepath.Join(others, "codex")); len(entries) != 0 {
		t.Error("the shell's Codex home was changed", entries)
	}
	if got := strings.Fields(read(roots)); len(got) == 0 || slices.ContainsFunc(got, func(d string) bool { return d != filepath.Join(homes, "claude") }) {
		t.Errorf("claude ran for %q", got)
	}
	cfg, err := host.LoadConfig(harnesses, profiles)
	if err != nil || !cfg.Providers["codex"].Derived || cfg.Providers["codex"].Path != "/opt/x/codex" || cfg.Providers["claude"].Path == "" {
		t.Errorf("%+v, %v", cfg.Providers, err)
	}
	store, _ := adapterStore()
	if _, err := store.Current(); err != nil || strings.Count(read(npmLog), "ci --no-audit") != 2 {
		t.Errorf("the broken set was used: %v\n%s", err, read(npmLog))
	}
}

// The page's setup stops when Cuejack came here after the offer, but its own retry
// goes on. The hand-over file is new, stands only with a take-over, and is not left for
// an owner who left.
func TestTheSetupIsForANewMac(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, npmLog := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard}
	first := e.firstStart(func(context.Context, func() bool) (bool, error) { return true, nil })
	if _, err := first.Look(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(dir, "tasks.db")
	if err := os.WriteFile(ledger, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context) error {
		_, err := first.Run(ctx, func(menubar.SetupStep) {}, func() bool { return false })
		return err
	}
	if err := run(t.Context()); !errors.Is(err, menubar.ErrNotNew) {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(npmLog); strings.Contains(string(b), "ci --no-audit") {
		t.Fatal("it installed something", string(b))
	}
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if err := run(ended); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledger, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(ended); !errors.Is(err, context.Canceled) {
		t.Fatal("the retry stopped as if it were the first try", err)
	}

	instance, err := menubar.AcquireInstance(t.Context(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	there := func() bool { _, err := os.Lstat(e.handOverFile()); return err == nil }
	stays, left := func() bool { return false }, func() bool { return true }
	if err := syscall.Mkfifo(e.handOverFile(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.takeOver(t.Context(), instance, true, stays, func() error { return nil }); err != nil || !e.handedOver() || e.endHandOver() != nil {
		t.Fatal("a pipe in its place", err)
	}
	if err := e.takeOver(t.Context(), instance, true, left, func() error { return nil }); err != nil || there() {
		t.Fatal("the owner had left", err)
	}
	// left is read when the file is there: a Later after that look ends it itself.
	seen := false
	if err := e.takeOver(t.Context(), instance, true, func() bool { seen = there(); return false }, func() error { return nil }); err != nil || !seen {
		t.Fatal("a Later between the look and the file is lost", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := e.takeOver(ctx, instance, true, func() bool { cancel(); return false }, func() error { return nil }); !errors.Is(err, context.Canceled) || there() {
		t.Fatal("cancelled before the commit", err)
	}
	// Install in Settings, while the pages after the setup are still there.
	if err := os.WriteFile(e.handOverFile(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.takeOver(t.Context(), instance, true, nil, func() error { return errors.New("launchd refused") }); err == nil || !there() {
		t.Fatal("a failed install ended the pages", err)
	}
	if err := errors.Join(e.endHandOver(), os.Mkdir(e.handOverFile(), 0o700)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.handOverFile(), "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.takeOver(t.Context(), instance, true, stays, func() error { return nil }); err == nil {
		t.Fatal("a file that was not written")
	}
}

// Later counts until this menu bar has gone, also after the take-over is committed.
func TestALateLaterEndsTheGuide(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := &env{plugins: harnesses, dir: t.TempDir(), stdout: io.Discard, stderr: io.Discard}
	instance, err := menubar.AcquireInstance(ctx, e.dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	committed, end := make(chan error, 1), make(chan struct{})
	first := e.firstStart(nil)
	first.New = func() bool { return true }
	first.Look = func(context.Context, func(string)) (menubar.StartFacts, error) {
		return menubar.StartFacts{Agents: []menubar.StartAgent{{Harness: "a", Name: "A"}}}, nil
	}
	first.Run = func(ctx context.Context, _ func(menubar.SetupStep), left func() bool) (bool, error) {
		committed <- e.takeOver(ctx, instance, true, left, func() error { return nil })
		<-end
		return true, nil
	}
	client := local.NewClient(e.dir, service.Owner)
	defer client.Close()
	ui := quietUI{handed: make(chan struct{})}
	w := menubar.StartWorker(ctx, &menubar.Controller{Client: client, Plugins: harnesses, FirstStart: first,
		ServiceStatus: func(context.Context) (menubar.ServiceSnapshot, error) { return menubar.ServiceSnapshot{}, nil }}, ui)
	until := func(what string, ok func(*menubar.StartView) bool) {
		t.Helper()
		late := time.After(20 * time.Second)
		for {
			select {
			case u := <-w.Updates:
				if u.Model.Start != nil && ok(u.Model.Start) && !u.Busy && !w.Busy() {
					return
				}
			case <-late:
				t.Fatal("never came: " + what)
			}
		}
	}
	until("the offer", func(v *menubar.StartView) bool { return v.State == menubar.StartOffer })
	if err := w.Submit([]byte(`{"action":"start-run"}`)); err != nil {
		t.Fatal(err)
	}
	until("the setup", func(v *menubar.StartView) bool { return v.State == menubar.StartRunning })
	if err := <-committed; err != nil || !e.handedOver() {
		t.Fatal("no take-over", err)
	}
	if err := w.Submit([]byte(`{"action":"start-leave"}`)); err != nil {
		t.Fatal(err)
	}
	until("Later", func(v *menubar.StartView) bool { return v.Left })
	close(end)
	for handed := false; !handed; {
		select {
		case <-w.Updates:
		case <-ui.handed:
			handed = true
		case <-time.After(20 * time.Second):
			t.Fatal("no hand-over")
		}
	}
	if e.handedOver() {
		t.Fatal("the next menu bar shows the guide that the owner left")
	}
}

// A menu bar that stayed open over an upgrade does not write its own parts: neither
// Try again after a failed last step nor Connect, for an agent or the adapters. The setup
// goes on with no daemon there, its normal start; Connect needs one.
func TestAnOldMenuWritesNoParts(t *testing.T) {
	const refusal = "nothing was changed: this menu is Cuejack v1 and the daemon is v2. Close the menu and open it again. If you see this again, quit Cuejack and open it again"
	for _, tt := range []struct{ name, daemon string }{{"the same build", "v1"}, {"another build", "v2"}, {"no daemon", ""}} {
		t.Run(tt.name, func(t *testing.T) {
			testenv.StubServiceManagers(t)
			fakes, _ := setupFakes(t, "0.181.0")
			t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
			shell := filepath.Join(t.TempDir(), "login-shell")
			if err := os.WriteFile(shell, []byte("#!/bin/sh\nexec /bin/sh -c \"$2\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHELL", shell)
			dir, err := os.MkdirTemp("/tmp", "cj-old-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			// A resident menu asks the installed program, here this one, if it can serve.
			args, _ := json.Marshal([]string{"--state-dir", dir, "__serves"})
			t.Setenv(roleEnv, "cli")
			t.Setenv("CUEJACK_CLI_TEST_ARGS", string(args))
			// serve runs a daemon of build once launchd has its job.
			serve := func(build string) (stop func()) {
				ctx, cancel := context.WithCancel(t.Context())
				served := make(chan struct{})
				go func() {
					defer close(served)
					for ctx.Err() == nil {
						if _, err := os.Stat(filepath.Join(os.Getenv("STUB_STATE"), "pid")); err == nil {
							profiles, err := host.OpenProfiles(harnesses, filepath.Join(dir, "profiles.json"), true, nil)
							if err != nil {
								t.Error(err)
								return
							}
							_ = local.ServeWithOptions(ctx, dir, io.Discard, local.Options{Harnesses: harnesses, Profiles: profiles, Environment: local.Environment{Build: build}})
							return
						}
						time.Sleep(20 * time.Millisecond)
					}
				}()
				return func() { cancel(); <-served }
			}
			e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard, version: "v1", resident: true}
			installs := 0
			first := e.firstStart(func(context.Context, func() bool) (bool, error) {
				if installs++; installs == 1 {
					return false, errors.New("launchd said no")
				}
				return true, nil
			})
			if _, err := first.Look(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			stop := serve("v1")
			here := func() bool { return false }
			if _, err := first.Run(t.Context(), func(menubar.SetupStep) {}, here); err == nil || err.Error() != "launchd said no" {
				stop()
				t.Fatal(err)
			}
			stop()
			// The parts of the other build are none of this one's.
			store, _ := adapterStore()
			profiles := filepath.Join(dir, "profiles.json")
			if err := errors.Join(os.Remove(filepath.Join(store.Dir, "current")), os.Remove(profiles)); err != nil {
				t.Fatal(err)
			}
			wrote := func() bool {
				_, a := os.Lstat(filepath.Join(store.Dir, "current"))
				_, b := os.Lstat(profiles)
				return a == nil || b == nil
			}
			if tt.daemon != "" {
				defer serve(tt.daemon)()
				c := local.NewClient(dir, service.Owner)
				defer c.Close()
				testenv.Eventually(t, "the daemon answers", 30*time.Second, func() bool { h, err := c.Health(t.Context()); return err == nil && h["build"] == tt.daemon })
			}
			connectStops := func() {
				t.Helper()
				for _, id := range []string{"codex", partAdapters} {
					if err := e.connect(t.Context(), id); err == nil || tt.daemon != "" && err.Error() != refusal || wrote() {
						t.Fatal(id, err, wrote())
					}
				}
			}
			if tt.daemon == "" {
				connectStops()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			handed, err := first.Run(ctx, func(s menubar.SetupStep) {
				if s.ID == stepService && tt.daemon == "" {
					cancel() // the parts before it are what counts here
				}
			}, here)
			switch tt.daemon {
			case "v1":
				if err != nil || !handed || installs != 2 || !wrote() {
					t.Fatal(err, handed, installs)
				}
				if err := e.connect(t.Context(), partAdapters); err != nil {
					t.Fatal(err)
				}
			case "v2":
				if err == nil || err.Error() != refusal || installs != 1 || wrote() {
					t.Fatal(err, installs, wrote())
				}
				connectStops()
			default:
				if ctx.Err() == nil || !wrote() {
					t.Fatal(err, wrote())
				}
			}
		})
	}
}

// Connect touches its agent alone: not the service, and nothing of another agent,
// whose integration the owner removed.
func TestConnectIsForOneAgent(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, npmLog := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-one-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard}
	codexConfig := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	read := func(path string) string { b, _ := os.ReadFile(path); return string(b) }
	before := read(codexConfig)
	connectDaemon(t, e)
	if err := e.connect(t.Context(), "claude"); err != nil {
		t.Fatal(err)
	}
	profiles := read(filepath.Join(dir, "profiles.json"))
	if !strings.Contains(profiles, `"claude"`) || strings.Contains(profiles, `"codex"`) || read(codexConfig) != before {
		t.Fatalf("%s\n%s", profiles, read(codexConfig))
	}
	if calls := read(filepath.Join(fakes, "claude-calls")); !strings.Contains(calls, "plugin install") {
		t.Fatal(calls)
	}
	installs := strings.Count(read(npmLog), "ci")
	if err := e.connect(t.Context(), "codex"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(codexConfig), "cuejack") || !strings.Contains(read(filepath.Join(dir, "profiles.json")), `"codex"`) || installs == 0 || strings.Count(read(npmLog), "ci") != installs {
		t.Fatalf("codex: %s\nnpm: %s", read(codexConfig), read(npmLog))
	}
	if c := stub.Commands(); len(c) != 0 {
		t.Fatal("the service was touched:", c)
	}
	if err := e.connect(t.Context(), "other"); err == nil {
		t.Fatal("an unknown agent")
	}
	unlock, err := e.lockSetup(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := e.connect(t.Context(), "claude"); !errors.Is(err, adapters.ErrLocked) {
		t.Fatal(err)
	}
}
