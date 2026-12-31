package supervisor

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/testenv"
)

const roleEnv = "CUEJACK_SUPERVISOR_TEST_ROLE"

// TestMain puts failing launchctl and systemctl stubs first on PATH, so a
// test without its own recording stub cannot reach the real service manager.
// The test binary re-executes itself as a starting daemon that rotates its
// log, or one that takes on the shell environment and starts a child.
func TestMain(m *testing.M) {
	if os.Getenv(roleEnv) == "rotate" {
		if err := testenv.Record("rotate", os.Getpid()); err != nil {
			os.Exit(3)
		}
		rotated, err := RotateLog(os.Getenv("STATE_DIR"), os.Getenv("LOG_NAME"))
		fmt.Printf("stdout after rotate %v %v\n", rotated, err)
		fmt.Fprintln(os.Stderr, "stderr after rotate")
		os.Exit(0)
	}
	if os.Getenv(roleEnv) == "rotating" {
		// A long-running process: each line goes through RotatingLog; the
		// log grows past the limit between the lines.
		if err := testenv.Record("rotating", os.Getpid()); err != nil {
			os.Exit(3)
		}
		dir, name := os.Getenv("STATE_DIR"), os.Getenv("LOG_NAME")
		w := &RotatingLog{Dir: dir, Name: name, Prefix: "menubar: ", W: os.Stderr}
		for i := range 3 {
			if i == 1 {
				if f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_APPEND, 0); err == nil {
					f.Write(make([]byte, LogLimit+1))
					f.Close()
				}
			}
			fmt.Fprintf(w, "line %d\n", i)
		}
		os.Exit(0)
	}
	if os.Getenv(roleEnv) == "shellenv" {
		if err := testenv.Record("shellenv", os.Getpid()); err != nil {
			os.Exit(3)
		}
		if _, err := ApplyShellEnv(context.Background(), 5*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		cmd := exec.Command("/usr/bin/env", "-0")
		cmd.Stdout = os.Stdout
		if cmd.Run() != nil {
			os.Exit(5)
		}
		os.Exit(0)
	}
	testenv.Main(m)
}

func testUnit(t *testing.T) Unit {
	root := t.TempDir()
	return Unit{Binary: filepath.Join(root, "bin & co", "cuejack"), StateDir: filepath.Join(root, "state"),
		Home: root, Path: "/opt/node/bin:/usr/bin:/bin"}
}

func manager(t *testing.T, goos string) Manager {
	m, err := New(goos, t.TempDir(), "", 501)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%s:\ngot  %q\nwant %q", what, got, want)
	}
}

// The launchd agent runs this binary with --state-dir, HOME and the
// installer's PATH and no other variable, starts at load, restarts after any
// exit, and logs to <state>/daemon.log. It is well-formed XML.
func TestLaunchdUnit(t *testing.T) {
	u := testUnit(t)
	m := manager(t, "darwin")
	data := m.Render(u)
	if m.UnitPath() != filepath.Join(m.UnitDir, "dev.cuejack.daemon.plist") || !strings.HasSuffix(m.UnitDir, "Library/LaunchAgents") {
		t.Fatalf("unit path %s", m.UnitPath())
	}
	var strs []string
	for d := xml.NewDecoder(bytes.NewReader(data)); ; {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("not XML: %v\n%s", err, data)
		}
		if c, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(c)) != "" {
			strs = append(strs, string(c))
		}
	}
	same(t, "plist values", strs, "Label", Label, "ProgramArguments", u.Binary, "--state-dir", u.StateDir, "daemon", "serve",
		"EnvironmentVariables", "HOME", u.Home, "PATH", u.Path, "CUEJACK_SERVICE", "1", "ProcessType", "Interactive", "RunAtLoad", "KeepAlive", "ThrottleInterval", "10",
		"ExitTimeOut", "30", "StandardOutPath", u.LogPath(), "StandardErrorPath", u.LogPath())
	for _, want := range []string{"<key>RunAtLoad</key>\n\t<true/>", "<key>KeepAlive</key>\n\t<true/>", "bin &amp; co"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q:\n%s", want, data)
		}
	}
}

// The systemd unit quotes every argument, escapes specifiers everywhere and
// variables in ExecStart only (the one setting that expands them),
// restarts on failure, and sends SIGTERM to the daemon alone, so the session
// hosts in its control group outlive it.
func TestSystemdUnit(t *testing.T) {
	u := testUnit(t)
	u.Path = "/opt/100%/bin:/usr/b$in"
	u.StateDir = filepath.Join(u.Home, `st"ate $X`)
	m := manager(t, "linux")
	if m.UnitPath() != filepath.Join(m.UnitDir, "cuejack.service") || !strings.HasSuffix(m.UnitDir, ".config/systemd/user") {
		t.Fatalf("unit path %s", m.UnitPath())
	}
	if xdg, _ := New("linux", "/home/o", "/cfg", 1); xdg.UnitDir != "/cfg/systemd/user" {
		t.Fatalf("XDG_CONFIG_HOME: %s", xdg.UnitDir)
	}
	data := string(m.Render(u))
	for _, want := range []string{
		`ExecStart="` + u.Binary + `" "--state-dir" "` + u.Home + `/st\"ate $$X" "daemon" "serve"`,
		`Environment="HOME=` + u.Home + `"`,
		`Environment="PATH=/opt/100%%/bin:/usr/b$in"`,
		"\nEnvironment=CUEJACK_SERVICE=1\n",
		"\nRestart=on-failure\n", "\nKillMode=process\n", "\nTimeoutStopSec=30\n",
		"StandardOutput=append:" + u.Home + `/st"ate $X/daemon.log`,
		"\nWantedBy=default.target\n",
	} {
		if !strings.Contains(data, want) {
			t.Fatalf("missing %q:\n%s", want, data)
		}
	}
	if _, err := New("windows", "/h", "", 1); err == nil {
		t.Fatal("an unsupported platform was accepted")
	}
	u.Binary += "\nExecStartPre=/bin/evil"
	if _, err := m.Install(context.Background(), u, true); err == nil || !strings.Contains(err.Error(), "line break") {
		t.Fatalf("a line break in a unit value: %v", err)
	}
}

// snapshot is every file under dir with its content.
func snapshot(t *testing.T, dir string) map[string]string {
	files := map[string]string{}
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(path)
			files[path] = string(b)
		}
		return err
	})
	return files
}

// launchd: install loads a new unit (enable first) and does nothing when it
// is current and loaded; a changed unit is booted out and bootstrapped
// again. Restart sends SIGTERM; stop boots out; uninstall stops, removes the
// unit and keeps the state directory; without a unit it does nothing.
func TestLaunchdLifecycle(t *testing.T) {
	ctx := context.Background()
	stub := testenv.StubServiceManagers(t)
	m, u := manager(t, "darwin"), testUnit(t)
	svc, domain := "gui/501/"+Label, "gui/501"
	print := "launchctl print " + svc

	if changed, err := m.Install(ctx, u, false); err != nil || !changed {
		t.Fatalf("install: %v %v", changed, err)
	}
	same(t, "install", stub.Commands(), print, "launchctl enable "+svc, "launchctl bootstrap "+domain+" "+m.UnitPath())
	info, err := os.Stat(m.UnitPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("unit file: %v %v", info, err)
	}
	if st, err := os.Stat(u.StateDir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("state dir: %v", err)
	}
	if changed, err := m.Install(ctx, u, false); err != nil || changed {
		t.Fatalf("install again: %v %v", changed, err)
	}
	same(t, "install unchanged", stub.Commands(), print)
	if s, err := m.Status(ctx); err != nil || !s.Installed || !s.Loaded || s.PID != 4242 || s.LastExit != "0" {
		t.Fatalf("status: %+v %v", s, err)
	}
	same(t, "status", stub.Commands(), print)

	moved := u
	moved.Binary = "/opt/cuejack/bin/cuejack"
	if installed, err := m.Installed(); err != nil || installed.Binary != u.Binary || installed.StateDir != u.StateDir {
		t.Fatalf("installed: %+v %v", installed, err)
	}
	if _, err := m.Install(ctx, moved, false); err == nil || !strings.Contains(err.Error(), "state directory "+u.StateDir) ||
		!strings.Contains(err.Error(), "--replace") {
		t.Fatalf("install for another binary without --replace: %v", err)
	}
	same(t, "refused install", stub.Commands())
	if changed, err := m.Install(ctx, moved, true); err != nil || !changed {
		t.Fatalf("install changed: %v %v", changed, err)
	}
	same(t, "install changed", stub.Commands(), print, print, "launchctl bootout "+svc, print,
		"launchctl enable "+svc, "launchctl bootstrap "+domain+" "+m.UnitPath())

	// An earlier build's unit of the same binary: install applies this
	// build's without replace.
	earlier := strings.Replace(string(m.Render(moved)), "\t<key>ProcessType</key>\n\t<string>Interactive</string>\n", "", 1)
	if earlier == string(m.Render(moved)) {
		t.Fatal("the unit has no ProcessType")
	}
	if err := os.WriteFile(m.UnitPath(), []byte(earlier), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.Install(ctx, moved, false); err != nil || !changed {
		t.Fatalf("install over an earlier build's unit: %v %v", changed, err)
	}
	if data, _ := os.ReadFile(m.UnitPath()); string(data) != string(m.Render(moved)) {
		t.Fatalf("the unit is still the earlier build's:\n%s", data)
	}
	same(t, "install over an earlier build's unit", stub.Commands(), print, print, "launchctl bootout "+svc, print,
		"launchctl enable "+svc, "launchctl bootstrap "+domain+" "+m.UnitPath())

	if err := m.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	same(t, "restart", stub.Commands(), print, "launchctl kill SIGTERM "+svc)
	stub.SetPID(0)
	if err := m.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	same(t, "restart without a daemon", stub.Commands(), print, "launchctl kickstart "+svc)

	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	same(t, "stop", stub.Commands(), print, "launchctl bootout "+svc, print)
	if err := m.Restart(ctx); err == nil || !strings.Contains(err.Error(), "not loaded") {
		t.Fatalf("restart while stopped: %v", err)
	}
	stub.Commands()
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	same(t, "start", stub.Commands(), print, "launchctl enable "+svc, "launchctl bootstrap "+domain+" "+m.UnitPath())

	os.WriteFile(filepath.Join(u.StateDir, "tasks.db"), []byte("ledger"), 0o600)
	before := snapshot(t, u.StateDir)
	if removed, err := m.Uninstall(ctx); err != nil || len(removed) != 1 || removed[0] != m.UnitPath() {
		t.Fatalf("uninstall: %v %v", removed, err)
	}
	same(t, "uninstall", stub.Commands(), print, "launchctl bootout "+svc, print)
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("the unit is still there")
	}
	if after := snapshot(t, u.StateDir); len(after) != len(before) || after[filepath.Join(u.StateDir, "tasks.db")] != "ledger" {
		t.Fatalf("uninstall changed the state directory: %v", after)
	}
	if removed, err := m.Uninstall(ctx); err != nil || len(removed) != 0 {
		t.Fatalf("uninstall again: %v %v", removed, err)
	}
	same(t, "uninstall again", stub.Commands())
	for _, op := range []func(context.Context) error{m.Start, m.Stop, m.Restart} {
		if err := op(ctx); err == nil || !strings.Contains(err.Error(), "not installed") {
			t.Fatalf("without a unit: %v", err)
		}
	}
}

// A failing launchctl fails the command with its output. A print that
// fails for another reason than "no such service" (113) is not read as
// "not loaded": uninstall keeps the unit.
func TestLaunchdFailureIsReported(t *testing.T) {
	ctx := context.Background()
	stub := testenv.StubServiceManagers(t)
	stub.Fail("bootstrap")
	m := manager(t, "darwin")
	if _, err := m.Install(ctx, testUnit(t), false); err == nil || !strings.Contains(err.Error(), "bootstrap failed") {
		t.Fatalf("install: %v", err)
	}
	stub.Fail("")
	if _, err := m.Install(ctx, testUnit(t), false); err != nil {
		t.Fatal(err)
	}
	stub.Fail("print")
	if _, err := m.Uninstall(ctx); err == nil || !strings.Contains(err.Error(), "print failed") {
		t.Fatalf("uninstall when print fails: %v", err)
	}
	if _, err := os.Stat(m.UnitPath()); err != nil {
		t.Fatalf("uninstall removed the unit of a service it could not see: %v", err)
	}
}

// systemd: install reloads, enables and starts; a current unit that runs
// is left alone; a changed one is restarted. Uninstall disables and stops,
// removes the unit and reloads.
func TestSystemdLifecycle(t *testing.T) {
	ctx := context.Background()
	stub := testenv.StubServiceManagers(t)
	m, u := manager(t, "linux"), testUnit(t)
	show := "systemctl --user show cuejack.service --property=LoadState,ActiveState,MainPID,ExecMainStatus,ExecMainCode"

	if changed, err := m.Install(ctx, u, false); err != nil || !changed {
		t.Fatalf("install: %v %v", changed, err)
	}
	same(t, "install", stub.Commands(), show, "systemctl --user daemon-reload", "systemctl --user enable cuejack.service",
		"systemctl --user start cuejack.service")
	if _, err := m.Install(ctx, u, false); err != nil {
		t.Fatal(err)
	}
	same(t, "install unchanged", stub.Commands(), show)
	if s, err := m.Status(ctx); err != nil || !s.Loaded || s.PID != 4343 || s.Linger != "no" {
		t.Fatalf("status: %+v %v", s, err)
	}
	same(t, "status", stub.Commands(), show, "loginctl show-user 501 --property=Linger")
	u.Path = "/usr/local/bin:/usr/bin"
	if _, err := m.Install(ctx, u, false); err != nil {
		t.Fatal(err)
	}
	same(t, "install changed", stub.Commands(), show, "systemctl --user daemon-reload", "systemctl --user enable cuejack.service",
		"systemctl --user restart cuejack.service")
	stub.Fail("show")
	if _, err := m.Status(ctx); err == nil || !strings.Contains(err.Error(), "keep cuejack daemon serve running") {
		t.Fatalf("no user session: %v", err)
	}
	stub.Fail("")
	stub.Commands()

	for _, c := range []struct {
		op   func(context.Context) error
		want string
	}{{m.Restart, "restart"}, {m.Stop, "stop"}, {m.Start, "start"}} {
		if err := c.op(ctx); err != nil {
			t.Fatal(err)
		}
		same(t, c.want, stub.Commands(), "systemctl --user "+c.want+" cuejack.service")
	}
	if removed, err := m.Uninstall(ctx); err != nil || len(removed) != 1 || removed[0] != m.UnitPath() {
		t.Fatalf("uninstall: %v %v", removed, err)
	}
	same(t, "uninstall", stub.Commands(), "systemctl --user disable --now cuejack.service", "systemctl --user daemon-reload")
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("the unit is still there")
	}
}

// A unit is current when it runs this binary for this state directory; a
// PATH from another shell is reported apart and does not make it outdated.
func TestCurrent(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		m, u := manager(t, goos), testUnit(t)
		installed := m.Render(u)
		other := u
		other.Path = "/usr/bin"
		if current, samePath := m.Current(installed, other); !current || samePath {
			t.Fatalf("%s other PATH: %v %v", goos, current, samePath)
		}
		other = u
		other.StateDir = "/elsewhere"
		if current, _ := m.Current(installed, other); current {
			t.Fatalf("%s other state dir is current", goos)
		}
		other = u
		other.Binary = "/elsewhere/cuejack"
		if current, samePath := m.Current(installed, other); current || !samePath {
			t.Fatalf("%s other binary: %v %v", goos, current, samePath)
		}
	}
}

// startDaemon runs the rotate role with stdout and stderr appending to out,
// as launchd and systemd start the daemon.
func startDaemon(t *testing.T, state, out string) {
	t.Helper()
	startLogger(t, state, "daemon.log", out)
}

// startRole starts the test binary in role with stdout and stderr out
// and <state>/name as its log.
func startRole(t *testing.T, role, state, name, out string) {
	t.Helper()
	f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"="+role, "STATE_DIR="+state, "LOG_NAME="+name)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// startLogger starts the test binary as a process whose stdout and stderr
// are out and that rotates <state>/name.
func startLogger(t *testing.T, state, name, out string) {
	t.Helper()
	f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"=rotate", "STATE_DIR="+state, "LOG_NAME="+name)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A daemon that starts with a service log above 10 MiB shifts the rotated
// logs (keeping three), and from then on writes stdout and stderr into a
// new daemon.log. A smaller log, or a stdout that is not the log, is left
// alone.
func TestRotateLogAtStart(t *testing.T) {
	state := t.TempDir()
	log := filepath.Join(state, "daemon.log")
	for n, text := range []string{"one", "two", "three"} {
		os.WriteFile(fmt.Sprintf("%s.%d", log, n+1), []byte(text), 0o600)
	}
	os.WriteFile(log, []byte("small\n"), 0o600)
	startDaemon(t, state, log)
	if got := read(t, log); got != "small\nstdout after rotate false <nil>\nstderr after rotate\n" || read(t, log+".1") != "one" {
		t.Fatalf("a small log was rotated: %q", got)
	}

	if err := os.Truncate(log, LogLimit+1); err != nil {
		t.Fatal(err)
	}
	startDaemon(t, state, filepath.Join(state, "terminal"))
	if st, _ := os.Stat(log); st.Size() != LogLimit+1 {
		t.Fatal("rotated although stdout was not the log")
	}

	startDaemon(t, state, log)
	if got := read(t, log); got != "stdout after rotate true <nil>\nstderr after rotate\n" {
		t.Fatalf("new daemon.log: %q", got)
	}
	if st, err := os.Stat(log + ".1"); err != nil || st.Size() != LogLimit+1 {
		t.Fatalf("daemon.log.1: %v", err)
	}
	if read(t, log+".2") != "one" || read(t, log+".3") != "two" {
		t.Fatalf(".2 %q .3 %q", read(t, log+".2"), read(t, log+".3"))
	}
	if _, err := os.Stat(log + ".4"); !os.IsNotExist(err) {
		t.Fatal("more than three rotated logs")
	}
}

// The menu bar rotates its own menubar.log the same way (its stdout and
// stderr under launchd), also while it runs: a later call that finds the
// log over the limit points both at a new file.
func TestRotateMenuBarLog(t *testing.T) {
	state := t.TempDir()
	log := filepath.Join(state, "menubar.log")
	os.WriteFile(log, []byte("small\n"), 0o600)
	startLogger(t, state, "menubar.log", log)
	if got := read(t, log); got != "small\nstdout after rotate false <nil>\nstderr after rotate\n" {
		t.Fatalf("a small log was rotated: %q", got)
	}
	if err := os.Truncate(log, LogLimit+1); err != nil {
		t.Fatal(err)
	}
	startLogger(t, state, "menubar.log", log)
	if got := read(t, log); got != "stdout after rotate true <nil>\nstderr after rotate\n" {
		t.Fatalf("new menubar.log: %q", got)
	}
	if st, err := os.Stat(log + ".1"); err != nil || st.Size() != LogLimit+1 {
		t.Fatalf("menubar.log.1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "daemon.log.1")); !os.IsNotExist(err) {
		t.Fatal("rotated the daemon's log")
	}
}

// A long-running menu bar rotates when a line finds its log grown past
// the limit: the next lines go to a new menubar.log.
func TestRotatingLogWhileItRuns(t *testing.T) {
	state := t.TempDir()
	log := filepath.Join(state, "menubar.log")
	startRole(t, "rotating", state, "menubar.log", log)
	if got := read(t, log); got != "line 1\nline 2\n" {
		t.Fatalf("new menubar.log: %q", got)
	}
	if b := read(t, log+".1"); !strings.HasPrefix(b, "line 0\n") || len(b) != len("line 0\n")+LogLimit+1 {
		t.Fatalf("menubar.log.1: %d bytes", len(b))
	}
}

// A rotation that cannot run writes one fixed line without a path, once
// for the failure, not on every line; nothing is renamed.
func TestRotatingLogFailsOnceWithoutAPath(t *testing.T) {
	state := filepath.Join(t.TempDir(), "owner-zq7-private-state")
	os.MkdirAll(filepath.Join(state, "menubar.log.3", "kept"), 0o700)
	log := filepath.Join(state, "menubar.log")
	os.WriteFile(log, make([]byte, LogLimit+1), 0o600)
	startRole(t, "rotating", state, "menubar.log", log)
	b := read(t, log)
	text := strings.ReplaceAll(b, "\x00", "")
	if text != "menubar: cannot rotate menubar.log: check backup: not regular\nline 0\nline 1\nline 2\n" || strings.Contains(b, "owner-zq7") {
		t.Fatalf("log tail: %q", text)
	}
	if _, err := os.Stat(log + ".1"); !os.IsNotExist(err) {
		t.Fatal("renamed although a backup is a directory")
	}
}

// Rotation checks the log and its backups with Lstat before any rename:
// a log that is a symlink (to a log over the limit, which the
// descriptors write through) stays as it is, and so do all names when a
// backup is a symlink or a directory; each reports its class.
func TestRotateLeavesLinksAndOtherKinds(t *testing.T) {
	state := t.TempDir()
	target := filepath.Join(state, "real.log")
	os.WriteFile(target, make([]byte, LogLimit+1), 0o600)
	log := filepath.Join(state, "menubar.log")
	if err := os.Symlink(target, log); err != nil {
		t.Fatal(err)
	}
	startLogger(t, state, "menubar.log", log)
	if fi, err := os.Lstat(log); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced")
	}
	if got := strings.TrimLeft(read(t, target), "\x00"); got != "stdout after rotate false check log: symlink\nstderr after rotate\n" {
		t.Fatalf("symlink log: %q", got)
	}
	for _, c := range []struct {
		name, class string
		make        func(path string) error
	}{
		{"symlink backup", "symlink", func(p string) error { return os.Symlink(target, p) }},
		{"directory backup", "not regular", func(p string) error { return os.Mkdir(p, 0o700) }},
	} {
		state := t.TempDir()
		log := filepath.Join(state, "daemon.log")
		os.WriteFile(log, make([]byte, LogLimit+1), 0o600)
		os.WriteFile(log+".1", []byte("one"), 0o600)
		if err := c.make(log + ".2"); err != nil {
			t.Fatal(err)
		}
		startDaemon(t, state, log)
		if got := strings.TrimLeft(read(t, log), "\x00"); got != "stdout after rotate false check backup: "+c.class+"\nstderr after rotate\n" {
			t.Fatalf("%s: %q", c.name, got)
		}
		if read(t, log+".1") != "one" {
			t.Fatalf("%s: a backup moved", c.name)
		}
	}
}

// A manager step that fails after the unit was written puts the previous
// unit back (or removes a new one), so a retry redoes the whole step
// instead of reporting a current unit the manager never took.
func TestFailedInstallRestoresTheUnit(t *testing.T) {
	ctx := context.Background()
	for goos, failing := range map[string]string{"darwin": "bootout", "linux": "daemon-reload"} {
		stub := testenv.StubServiceManagers(t)
		m, u := manager(t, goos), testUnit(t)
		if _, err := m.Install(ctx, u, false); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(m.UnitPath())
		stub.Commands()
		u.Path = "/new/bin:/usr/bin:/bin"
		stub.Fail(failing)
		if _, err := m.Install(ctx, u, false); err == nil || !strings.Contains(err.Error(), failing+" failed") {
			t.Fatalf("%s: failing update: %v", goos, err)
		}
		if after, _ := os.ReadFile(m.UnitPath()); !bytes.Equal(after, before) {
			t.Fatalf("%s: the previous unit was not restored", goos)
		}
		stub.Commands()
		stub.Fail("")
		changed, err := m.Install(ctx, u, false)
		apply := "launchctl bootstrap"
		if goos == "linux" {
			apply = "systemctl --user restart"
		}
		if calls := strings.Join(stub.Commands(), "\n"); err != nil || !changed || !strings.Contains(calls, apply) {
			t.Fatalf("%s: retry: %v %v\n%s", goos, changed, err, calls)
		}
	}
	// A first install whose load fails leaves no unit behind.
	stub := testenv.StubServiceManagers(t)
	stub.Fail("bootstrap")
	m := manager(t, "darwin")
	if _, err := m.Install(ctx, testUnit(t), false); err == nil {
		t.Fatal("a failed bootstrap succeeded")
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatalf("a failed first install left the unit: %v", err)
	}
}

// Only a missing file is absence: an unreadable unit folder fails
// uninstall, status, install and start with the error, and stops nothing.
func TestUnreadableUnitFolder(t *testing.T) {
	ctx := context.Background()
	stub, m, u := testenv.StubServiceManagers(t), manager(t, "darwin"), testUnit(t)
	os.MkdirAll(m.UnitDir, 0o755)
	if err := os.WriteFile(m.UnitPath(), plist(u), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.Load(777)
	os.Chmod(m.UnitDir, 0o000)
	defer os.Chmod(m.UnitDir, 0o755)
	if _, err := m.Uninstall(ctx); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := m.Status(ctx); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("status: %v", err)
	}
	if _, err := m.Install(ctx, u, false); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("install: %v", err)
	}
	if err := m.Stop(ctx); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("stop: %v", err)
	}
	same(t, "no manager command", stub.Commands())
}

func TestInstallAppliesANotDurableUnit(t *testing.T) {
	ctx := context.Background()
	stub, m, u := testenv.StubServiceManagers(t), manager(t, "darwin"), testUnit(t)
	writeUnit = func(path string, data []byte, mode fs.FileMode) error {
		if err := atomicfile.Write(path, data, mode); err != nil {
			return err
		}
		return fmt.Errorf("%w: injected", atomicfile.ErrNotDurable)
	}
	t.Cleanup(func() { writeUnit = atomicfile.Write })
	changed, err := m.Install(ctx, u, false)
	if !changed || !errors.Is(err, atomicfile.ErrNotDurable) {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	if calls := strings.Join(stub.Commands(), "\n"); !strings.Contains(calls, "launchctl bootstrap") {
		t.Fatalf("the manager did not apply the unit:\n%s", calls)
	}
	if b, _ := os.ReadFile(m.UnitPath()); !bytes.Equal(b, m.Render(u)) {
		t.Fatal("the unit is not the new one")
	}
}

// The daemon's own lines have no time.
func TestStampedLines(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 21, 10, 0, 0, 0, time.FixedZone("X", 8*3600))
	var b strings.Builder
	w := Stamped(&b, func() time.Time { at = at.Add(time.Second); return at })
	for _, part := range []string{"one\ntwo ", "continues\n", "", "three\n"} {
		if n, err := io.WriteString(w, part); err != nil || n != len(part) {
			t.Fatal(n, err)
		}
	}
	want := "2026-11-21T02:00:01.000Z one\n2026-11-21T02:00:02.000Z two continues\n2026-11-21T02:00:03.000Z three\n"
	if b.String() != want {
		t.Fatalf("%q", b.String())
	}
}

// Without a stub on PATH, no manager command runs: the real launchctl and
// systemctl are out of reach of a test binary.
func TestNoTestReachesARealServiceManager(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	for _, name := range []string{"launchctl", "systemctl", "loginctl", "true"} {
		if out, err := command(context.Background(), name, "print"); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("%s ran: %q, %v", name, out, err)
		}
	}
	for _, goos := range []string{"darwin", "linux"} {
		m, _ := New(goos, t.TempDir(), "", os.Getuid())
		if _, err := m.Status(context.Background()); err == nil {
			t.Fatalf("%s: the status came from the real manager", goos)
		}
	}
}

// The daemon removes its own service: the file goes before the command that ends
// the daemon, and comes back when launchd refuses.
func TestUninstallOwn(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	m, err := New("darwin", os.Getenv("HOME"), "", 501)
	if err != nil {
		t.Fatal(err)
	}
	u := Unit{Binary: "/opt/cuejack", StateDir: t.TempDir(), Home: os.Getenv("HOME"), Path: "/usr/bin"}
	if _, err := m.Install(t.Context(), u, false); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	stub.Fail("bootout")
	if err := m.UninstallOwn(t.Context()); err == nil {
		t.Fatal("a refused bootout is a success")
	}
	if got, err := m.Installed(); err != nil || got.StateDir != u.StateDir {
		t.Fatalf("the unit after a refused bootout: %+v %v", got, err)
	}
	stub.Fail("")
	stub.Commands()
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the end of the daemon does not stop it
	if err := m.UninstallOwn(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stub.Commands(); len(got) != 1 || got[0] != "launchctl bootout gui/501/"+Label {
		t.Fatalf("commands %q", got)
	}
	if _, err := m.Installed(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the unit: %v", err)
	}
}

// systemd starts no daemon again that ends without a failure, so nothing stops it
// here. A reload while it runs would lose KillMode=process, which spares the executors.
func TestUninstallOwnSystemd(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	m, err := New("linux", os.Getenv("HOME"), "", 501)
	if err != nil {
		t.Fatal(err)
	}
	u := Unit{Binary: "/opt/cuejack", StateDir: t.TempDir(), Home: os.Getenv("HOME"), Path: "/usr/bin"}
	if _, err := m.Install(t.Context(), u, false); err != nil {
		t.Fatal(err)
	}
	stub.Fail("disable")
	if err := m.UninstallOwn(t.Context()); err == nil {
		t.Fatal("a refused disable is a success")
	}
	if _, err := m.Installed(); err != nil {
		t.Fatalf("the unit after a refused disable: %v", err)
	}
	stub.Fail("")
	stub.Commands()
	if err := m.UninstallOwn(t.Context()); err != nil {
		t.Fatal(err)
	}
	same(t, "own uninstall", stub.Commands(), "systemctl --user disable cuejack.service")
	if _, err := m.Installed(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the unit: %v", err)
	}
}
