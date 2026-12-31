package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/supervisor"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
)

func TestServiceCommands(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	load, restart := "launchctl bootstrap", "launchctl kill SIGTERM"
	if runtime.GOOS == "linux" {
		load, restart = "systemctl --user start", "systemctl --user restart"
	}
	log := func() string { return strings.Join(stub.Commands(), "\n") }

	out, _, err := run(dir, "service", "status")
	if err != nil || !strings.Contains(out, "unit: absent") || !strings.Contains(out, "loaded: no") || !strings.Contains(out, "daemon: not reachable") {
		t.Fatalf("status before install: %v\n%s", err, out)
	}

	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{})
	})
	if _, _, err := run(dir, "daemon", "status"); err != nil {
		t.Fatal(err)
	}
	// A running daemon gives its runtime health; one without
	// an executor has no hosts part.
	out, _, err = run(dir, "service", "status", "--json")
	var running ServiceStatus
	if err != nil || json.Unmarshal([]byte(out), &running) != nil || running.Runtime == nil || running.Runtime.Goroutines < 1 ||
		running.Runtime.HeapInUse == 0 || running.Runtime.Hosts != nil || running.RuntimeError != "" {
		t.Fatalf("status of a running daemon: %v\n%s", err, out)
	}
	if out, _, err := run(dir, "service", "status"); err != nil || !strings.Contains(out, "\nruntime: up ") || strings.Contains(out, "hosts:") ||
		!strings.Contains(out, "\nledger: ") || !strings.Contains(out, "activity: 7 days after the work closed, at most 100.0 MB; ") ||
		!strings.Contains(out, "nothing deleted yet\n") {
		t.Fatalf("status text of a running daemon: %v\n%s", err, out)
	}
	log()
	for _, verb := range []string{"install", "start"} {
		if _, _, err := run(dir, "service", verb); err == nil || !strings.Contains(err.Error(), "did not start") {
			t.Fatalf("%s beside a hand-started daemon: %v", verb, err)
		}
	}
	if l := log(); strings.Contains(l, load) {
		t.Fatalf("the service was loaded beside a hand-started daemon:\n%s", l)
	}
	m, err := (&env{plugins: harnesses}).manager()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("a refused install wrote the unit")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	out, _, err = run(dir, "service", "install")
	if err != nil || !strings.Contains(out, m.UnitPath()) || !strings.Contains(out, dir+"/daemon.log") || !strings.Contains(log(), load) {
		t.Fatalf("install: %v\n%s", err, out)
	}
	out, _, err = run(dir, "service", "install")
	if err != nil || !strings.Contains(out, "is current") || strings.Contains(log(), load) {
		t.Fatalf("install again: %v\n%s", err, out)
	}
	out, _, err = run(dir, "service", "status", "--json")
	var st ServiceStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || !st.Installed || !st.Current || !st.SamePath || !st.Loaded || st.PID == 0 || st.StateDir != dir {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if out, _, err := run(t.TempDir(), "service", "status"); err != nil || !strings.Contains(out, "unit: outdated") {
		t.Fatalf("status for another state directory: %v\n%s", err, out)
	}
	log()
	if _, _, err := run(dir, "service", "restart"); err != nil || !strings.Contains(log(), restart) {
		t.Fatalf("restart: %v", err)
	}
	// One service per user: another state directory replaces it only with
	// --replace, and the refusal names the current one.
	other := privateDir(t)
	if _, _, err := run(other, "service", "install"); err == nil || !strings.Contains(err.Error(), "state directory "+dir) ||
		!strings.Contains(err.Error(), "--replace") {
		t.Fatalf("install for another state directory: %v", err)
	}
	if _, _, err := run(other, "service", "install", "--replace"); err != nil {
		t.Fatalf("install --replace: %v", err)
	}
	if out, _, err := run(dir, "service", "status", "--env-names"); err != nil || !strings.Contains(out, "unit: outdated") {
		t.Fatalf("status after the replace: %v\n%s", err, out)
	}
	if out, _, err := run(dir, "service", "uninstall"); err != nil || !strings.Contains(out, "removed") {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("uninstall left the unit")
	}
}

func TestServiceStatusText(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	printServiceStatus(&b, ServiceStatus{Manager: "systemd user unit cuejack.service", Unit: "/u", Installed: true, Current: true,
		SamePath: true, Loaded: true, PID: 7, Linger: "no", Daemon: "running (api v1)",
		Environment: "unit only (shell resolution failed: /bin/zsh did not finish within 10s)", EnvironmentNames: []string{"A", "PATH"}})
	for _, want := range []string{"linger: off. At your last logout, the service and the running executors end. To keep them, run: loginctl enable-linger\n", "environment: unit only (shell resolution failed:",
		"environment names: A PATH\n"} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("missing %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	printServiceStatus(&b, ServiceStatus{Daemon: "running (api v1)", Runtime: &service.RuntimeHealth{UptimeSeconds: 6360, Goroutines: 245,
		HeapInUse: 12_300_000, HeapFromOS: 20_100_000, TotalFromOS: 31_000_000, OpenFiles: 46,
		Hosts:      &service.HostsHealth{Linked: 7, OpenSessions: 7, Directories: 11, Closed: 2, Unknown: 2},
		PortsTaken: []service.PortTaken{{Setting: service.PortRemoteMCP, Port: 7420}, {Setting: service.PortOwnerWeb, Port: 7421}},
		Mismatches: []string{"2 host directories without a session in the ledger"},
		Ledger: service.LedgerHealth{FileBytes: 151_200_000, FreeBytes: 2_100_000, RetentionDays: 7, BudgetBytes: 100_000_000, KeptLines: 76543,
			KeptBytes: 50_300_000, Measured: time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC), LastCut: time.Date(2026, 11, 14, 8, 0, 1, 0, time.Local)}}})
	for _, want := range []string{
		"ledger: 151.2 MB, 2.1 MB free; activity: 7 days after the work closed, at most 100.0 MB; 76543 lines (50.3 MB) kept; last deleted on 2026-11-14\n",
		"runtime: up 1h46m0s, 245 goroutines, heap 12.3 MB in use of 20.1 MB from the OS (31.0 MB in all), 46 open files\n",
		"hosts: 7 linked, 7 open sessions; 11 host directories, 2 of closed sessions (kept)\n",
		"port 7420: another program has it, so the remote MCP endpoint does not serve. End that program, and it starts by itself",
		"port 7421: another program has it, so the owner web listener does not serve.",
		"cuejack admin settings --owner-web-port PORT, then cuejack service restart\n",
		"mismatch: 2 host directories without a session in the ledger\n"} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("missing %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	printServiceStatus(&b, ServiceStatus{Daemon: "running (api v1)", RuntimeError: "daemon returned HTTP 404"})
	if !strings.Contains(b.String(), "runtime: not available: daemon returned HTTP 404\n") {
		t.Fatalf("a daemon without the runtime read:\n%s", b.String())
	}
	b.Reset()
	printServiceStatus(&b, ServiceStatus{Linger: "yes", Daemon: "not reachable"})
	if strings.Contains(b.String(), "linger") || strings.Contains(b.String(), "environment") {
		t.Fatalf("linger on, no daemon:\n%s", b.String())
	}
}

// A daemon that another daemon's lock refuses touches nothing: it rotates
// no log, even one over the limit that is its stdout.
func TestRefusedDaemonDoesNotRotate(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	held, err := local.LockState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	log := filepath.Join(dir, "daemon.log")
	f, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(supervisor.LogLimit + 1); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal([]string{"--state-dir", dir, "daemon", "serve"})
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"=cli", "CUEJACK_CLI_TEST_ARGS="+string(args))
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Run(); err == nil {
		t.Fatal("a second daemon started")
	}
	if _, err := os.Stat(log + ".1"); !os.IsNotExist(err) {
		t.Fatal("the refused daemon rotated the log")
	}
	b, _ := os.ReadFile(log)
	if int64(len(b)) <= supervisor.LogLimit || !strings.Contains(string(b[supervisor.LogLimit:]), "another daemon owns this state directory") {
		t.Fatalf("log tail: %q", b[supervisor.LogLimit:])
	}
}

// A failed resolution reports a structured reason: the shell's output,
// which may hold a secret, reaches neither the log nor the health summary.
func TestShellFailureShowsNoOutput(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "login-shell")
	script := "#!/bin/sh\necho 'SYNTHETIC_SECRET=fixture-only' >&2\necho 'SYNTHETIC_SECRET=fixture-only'\nexit 3\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("CUEJACK_SERVICE", "1")
	var log strings.Builder
	got := daemonEnvironment(context.Background(), &env{plugins: harnesses, stderr: &log})
	if strings.Contains(log.String(), "fixture-only") || strings.Contains(got.Summary, "fixture-only") ||
		!strings.Contains(got.Summary, "unit only (shell resolution failed: "+shell+" -ilc: exit status 3)") || len(got.Names) != 0 {
		t.Fatalf("log %q, summary %q", log.String(), got.Summary)
	}
}

func TestServicePreflight(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	dir := t.TempDir()
	profiles := filepath.Join(dir, "profiles.json")
	if out, _, err := run(dir, "profile", "check"); err != nil || !strings.Contains(out, "no profiles file") {
		t.Fatalf("check without a file: %v\n%s", err, out)
	}
	old := `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/sh"]},"adjust":{"models":["opus"]}}]}`
	if err := os.WriteFile(profiles, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(dir, "profile", "check"); err == nil || !strings.Contains(err.Error(), `"adjust" is removed`) {
		t.Fatalf("check of a file the daemon refuses: %v", err)
	}
	m, err := (&env{plugins: harnesses}).manager()
	if err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	if _, _, err := run(dir, "service", "install"); err == nil || !strings.Contains(err.Error(), "the profiles do not load") ||
		!strings.Contains(err.Error(), `"adjust" is removed`) {
		t.Fatalf("install with a bad file: %v", err)
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("a refused install wrote the unit")
	}
	good := `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/sh"]}}]}`
	if err := os.WriteFile(profiles, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(dir, "profile", "check"); err != nil || !strings.Contains(out, "the profiles load") {
		t.Fatalf("check of a good file: %v\n%s", err, out)
	}
	// A unit that runs another binary: that binary checks the file.
	bin := filepath.Join(t.TempDir(), "cuejack")
	script := "#!/bin/sh\n[ \"$3\" = __serves ] && { echo 'cuejack: profiles: the key \"x\" is unknown' >&2; exit 1; }\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if err := os.MkdirAll(m.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), m.Render(supervisor.Unit{Binary: bin, StateDir: dir, Home: home, Path: os.Getenv("PATH")}), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.SetPID(4242)
	stub.Commands()
	if _, _, err := run(dir, "service", "restart"); err == nil || err.Error() != `profiles: the key "x" is unknown` {
		t.Fatalf("restart with a binary that refuses the file: %v", err)
	}
	if l := strings.Join(stub.Commands(), "\n"); strings.Contains(l, "kill") || strings.Contains(l, "restart") || strings.Contains(l, "kickstart") {
		t.Fatalf("restart signalled the daemon after a refused check:\n%s", l)
	}
}

// A build that cannot start on the state is refused with the reason, and the
// state stays as it is; so is one that can.
func TestPreflightStartsOnACopy(t *testing.T) {
	dir := privateDir(t)
	path := freshPath(t, filepath.Join(dir, "tasks.db"))
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	serves := func(name, why string) {
		t.Helper()
		before, _ := os.ReadFile(path)
		_, _, err := run(dir, "__serves")
		if (err == nil) != (why == "") || err != nil && !strings.Contains(err.Error(), why) {
			t.Fatalf("%s: %v, want %q", name, err, why)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Fatalf("%s: the ledger changed", name)
		}
	}
	serves("a good state", "")
	// An upgrade needs its backup where the real one goes.
	backups := filepath.Join(dir, "backups")
	if err := os.Mkdir(backups, 0o500); err != nil {
		t.Fatal(err)
	}
	// One step older: a last step that cannot run twice is undone here.
	setLedgerStep(t, path, task.LedgerStep()-1, "ALTER TABLE workspaces DROP COLUMN admin_mark;")
	serves("backups that cannot be written", "its backup in "+backups)
	if err := os.Chmod(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	serves("backups that can", "")
	if left, err := os.ReadDir(backups); err != nil || len(left) != 0 {
		t.Fatalf("the trial left %v %v", left, err)
	}
	setLedgerStep(t, path, 99999, "")
	serves("a newer ledger", "newer than this Cuejack")
	if err := os.WriteFile(path, good[:4096], 0o600); err != nil {
		t.Fatal(err)
	}
	serves("a cut ledger", "cannot be read")
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ledger.start"), []byte("9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serves("a ledger that is behind its start count", "backup put back")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	serves("an open state directory", "must be a private directory")
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte("["), 0o600); err != nil {
		t.Fatal(err)
	}
	serves("bad profiles", "the profiles do not load")
}

// privateDir is a temporary state directory as a daemon takes it.
func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func setLedgerStep(t *testing.T, path string, step int, undo string) {
	t.Helper()
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(fmt.Sprintf("%s PRAGMA user_version = %d", undo, step)); err != nil {
		t.Fatal(err)
	}
}

func TestRestartChecksTheUnitsStateDir(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	installed, invoked := privateDir(t), privateDir(t)
	bad := `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/sh"]},"adjust":{}}]}`
	good := `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/sh"]}}]}`
	for dir, body := range map[string]string{installed: bad, invoked: good} {
		if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := (&env{plugins: harnesses}).manager()
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := os.Executable()
	home, _ := os.UserHomeDir()
	if err := os.MkdirAll(m.UnitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), m.Render(supervisor.Unit{Binary: bin, StateDir: installed, Home: home, Path: os.Getenv("PATH")}), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.SetPID(4242)
	if err := os.WriteFile(filepath.Join(os.Getenv("STUB_STATE"), "loaded"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	if _, _, err := run(invoked, "service", "restart"); err == nil || !strings.Contains(err.Error(), `"adjust" is removed`) {
		t.Fatalf("restart with the unit's bad profiles: %v", err)
	}
	if l := strings.Join(stub.Commands(), "\n"); strings.Contains(l, "kill") || strings.Contains(l, "restart") || strings.Contains(l, "kickstart") {
		t.Fatalf("restart signalled the daemon after a refused check:\n%s", l)
	}
	// Fixed, the same restart signals the unit's daemon.
	if err := os.WriteFile(filepath.Join(installed, "profiles.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(invoked, "service", "restart"); err != nil {
		t.Fatalf("restart with good profiles: %v", err)
	}
}

// A unit that is there but cannot be read stops restart before any service
// manager command; only an absent unit falls back to this binary and state
// directory.
func TestRestartStopsAtACorruptUnit(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	dir := t.TempDir()
	m, err := (&env{plugins: harnesses}).manager()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.UnitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), []byte("not a unit"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.SetPID(4242)
	if err := os.WriteFile(filepath.Join(os.Getenv("STUB_STATE"), "loaded"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	if _, _, err := run(dir, "service", "restart"); err == nil || !strings.Contains(err.Error(), "cannot read the installed unit") {
		t.Fatalf("restart with a corrupt unit: %v", err)
	}
	if l := stub.Commands(); len(l) != 0 {
		t.Fatalf("restart ran service manager commands: %q", l)
	}
}

func TestAdminProfile(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{})
	})
	defer stop()
	gzipped := func(path string) bool {
		data, err := os.ReadFile(path)
		return err == nil && len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b
	}
	heap := filepath.Join(t.TempDir(), "heap.pprof")
	out, _, err := run(dir, "admin", "profile", "--kind", "heap", "--out", heap)
	if err != nil || !strings.Contains(out, "heap profile saved: "+heap) || !gzipped(heap) {
		t.Fatalf("heap profile: %v\n%s", err, out)
	}
	cpu := filepath.Join(t.TempDir(), "cpu.pprof")
	out, stderr, err := run(dir, "admin", "profile", "--seconds", "1", "--out", cpu, "--json")
	var saved ProfileSaved
	if err != nil || json.Unmarshal([]byte(out), &saved) != nil || saved.Kind != "cpu" || saved.Seconds != 1 || saved.File != cpu ||
		!gzipped(cpu) || !strings.Contains(stderr, "CPU for 1 s.") {
		t.Fatalf("cpu profile: %v\n%s\n%s", err, out, stderr)
	}
	// A file in place keeps none of its mode: the profile is 0600.
	if err := os.WriteFile(heap, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(heap, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(dir, "admin", "profile", "--kind", "goroutine", "--out", heap); err != nil || !gzipped(heap) {
		t.Fatalf("profile over an existing file: %v", err)
	}
	for _, path := range []string{heap, cpu} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: mode %v %v, want 0600", path, fi.Mode().Perm(), err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(heap), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %q", left)
	}
	bad := filepath.Join(t.TempDir(), "bad.pprof")
	if _, _, err := run(dir, "admin", "profile", "--kind", "goroutine", "--seconds", "5", "--out", bad); err == nil ||
		!strings.Contains(err.Error(), "seconds applies only to a cpu profile") {
		t.Fatalf("goroutine profile with seconds: %v", err)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("a refused profile wrote its file")
	}
}

func TestDaemonLineSlowDaemon(t *testing.T) {
	dir := shortState(t)
	sock := local.SocketPath(dir, service.Owner)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // held open, never answered
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err = health(ctx, dir)
	if got, want := daemonLine(dir, err), "slow to answer at "+dir+"; try again"; got != want {
		t.Fatalf("daemon line = %q (err %v), want %q", got, err, want)
	}
}

func TestDaemonLineMissingOrRefusedSocket(t *testing.T) {
	dir := shortState(t)
	want := "not reachable at " + dir + "; start it with cuejack daemon serve"
	_, err := health(context.Background(), dir) // no socket file
	if got := daemonLine(dir, err); got != want {
		t.Fatalf("missing socket: daemon line = %q (err %v)", got, err)
	}
	sock := local.SocketPath(dir, service.Owner)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := testenv.RefusedSocket(sock); err != nil {
		t.Fatal(err)
	}
	_, err = health(context.Background(), dir)
	if got := daemonLine(dir, err); got != want {
		t.Fatalf("refused socket: daemon line = %q (err %v)", got, err)
	}
}

// ownerSocket listens on dir's owner socket and gives each connection to
// handle.
func ownerSocket(t *testing.T, dir string, handle func(net.Conn)) {
	t.Helper()
	sock := local.SocketPath(dir, service.Owner)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			handle(c)
		}
	}()
}

// refusedBeside runs service install and start in dir and checks that each
// fails with want and loads nothing.
func refusedBeside(t *testing.T, dir string, want ...string) {
	t.Helper()
	stub := testenv.StubServiceManagers(t)
	for _, verb := range []string{"install", "start"} {
		_, _, err := run(dir, "service", verb)
		for _, w := range want {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Fatalf("%s: %v, want %q", verb, err, w)
			}
		}
	}
	if l := strings.Join(stub.Commands(), "\n"); strings.Contains(l, "bootstrap") || strings.Contains(l, "start") {
		t.Fatalf("the service was loaded:\n%s", l)
	}
}

func TestRefuseUnmanagedSlowDaemon(t *testing.T) {
	dir := shortState(t)
	var held []net.Conn
	var mu sync.Mutex
	ownerSocket(t, dir, func(c net.Conn) { mu.Lock(); held = append(held, c); mu.Unlock() })
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			c.Close()
		}
	})
	refusedBeside(t, dir, "did not start is serving "+dir, "slow to answer")
}

// The connection closes at once.
func TestRefuseUnmanagedUnknownState(t *testing.T) {
	dir := shortState(t)
	ownerSocket(t, dir, func(c net.Conn) { c.Close() })
	refusedBeside(t, dir, "cannot tell whether a daemon serves "+dir)
}

func shortState(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cj-line-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestServiceStatusChannels(t *testing.T) {
	t.Parallel()
	now := time.Now()
	var b strings.Builder
	printChannels(&b, service.RuntimeHealth{Window: 64}, now)
	if b.String() != "channels: none since the daemon started\n" {
		t.Fatalf("no channels:\n%s", b.String())
	}
	b.Reset()
	printChannels(&b, service.RuntimeHealth{Window: 64,
		Machines: []service.ChannelHealth{
			{Name: "mbp", Route: "relay", Connected: now.Add(-3*time.Minute - 30*time.Second), Connects: 2, Calls: 64, LastMS: 420, P50MS: 380, P95MS: 1200},
			{Name: "air", Route: "relay", Connected: now.Add(-21 * time.Minute), Calls: 3, LastMS: 500, P50MS: 500, P95MS: 600, Known: []string{"air.tail.ts.net", "air.example:8443"}},
			{Name: "mini", Route: "relay", Connected: now.Add(-time.Hour), Ended: now.Add(-10 * time.Second), Connects: 1},
			{Name: "studio", Route: "direct", Host: "studio.example:8443", Connected: now.Add(-5 * time.Second), Connects: 3, Calls: 9, LastMS: 12, P50MS: 10, P95MS: 30,
				Other: &service.RouteWindow{Route: "relay", Calls: 20, LastMS: 420, P50MS: 380, P95MS: 1200}},
		},
		Devices: []service.ChannelHealth{{Name: "iPhone", Route: "direct", Connected: now.Add(-2 * time.Minute)}},
	}, now)
	want := "channels: in memory since the daemon started; p50 and p95 of the newest 64 calls\n" +
		"machine mbp: relay, connected 3m ago, 2 connects; 64 calls, last 420ms, p50 380ms, p95 1.2s\n" +
		"machine air: relay, direct known (air.tail.ts.net, air.example:8443), connected 21m ago; 3 calls, last 500ms, p50 500ms, p95 600ms\n" +
		"machine mini: relay, ended 10s ago; no calls yet\n" +
		"machine studio: direct (studio.example:8443), connected 5s ago, 3 connects; 9 calls, last 12ms, p50 10ms, p95 30ms; relay: 20 calls, last 420ms, p50 380ms, p95 1.2s\n" +
		"device iPhone: direct, connected 2m ago\n"
	if b.String() != want {
		t.Fatalf("channels:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestLedgerLine(t *testing.T) {
	t.Parallel()
	utc8 := time.FixedZone("UTC+8", 8*3600)
	if got, want := ledgerLine(service.LedgerHealth{FileBytes: 4096, BudgetBytes: 100_000_000}, utc8),
		"ledger: 0.0 MB, 0.0 MB free; activity: forever, at most 100.0 MB; kept activity not measured yet; nothing deleted yet"; got != want {
		t.Fatalf("%q", got)
	}
	over := ledgerLine(service.LedgerHealth{RetentionDays: 7, BudgetBytes: 100_000_000, KeptLines: 3, KeptBytes: 120_000_000,
		Measured: time.Now(), OverBudget: true, LastCut: time.Date(2026, 11, 14, 23, 30, 0, 0, time.UTC)}, utc8)
	if !strings.Contains(over, "3 lines (120.0 MB) kept, over the limit with lines of open work only; last deleted on 2026-11-15") {
		t.Fatalf("%q", over)
	}
}

func TestServiceStatusOtherBuild(t *testing.T) {
	for _, v := range []string{"", "1", strconv.Itoa(wire.Version + 1)} {
		dir := shortState(t)
		sock := local.SocketPath(dir, service.Owner)
		if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if v != "" {
				w.Header().Set(wire.Header, v)
			}
			w.Write([]byte(`{"status":"ok","api":"v1","uptimeSeconds":5}`))
		})}
		go srv.Serve(ln)
		defer srv.Close()
		_, err = health(context.Background(), dir)
		line := daemonLine(dir, err)
		want := "restart the daemon with cuejack service restart"
		if v == strconv.Itoa(wire.Version+1) {
			want = "use the cuejack that is installed now"
		}
		if !strings.HasPrefix(line, "running, of another build: ") || !strings.Contains(line, want) {
			t.Fatalf("wire %q: daemon line %q", v, line)
		}
		var b strings.Builder
		printServiceStatus(&b, ServiceStatus{Daemon: line})
		if out := b.String(); strings.Contains(out, "push:") || strings.Contains(out, "channels:") || strings.Contains(out, "runtime:") {
			t.Fatalf("wire %q: a line from an unread answer:\n%s", v, out)
		}
	}
}
