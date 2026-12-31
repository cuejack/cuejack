package testenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/worktree"
)

func TestMain(m *testing.M) { Main(m) }

// An accidental call of a real harness binary fails loudly, and the owner's
// configuration directories are temporary.
func TestHarnessBinariesAreStubbed(t *testing.T) {
	for _, name := range Harnesses {
		out, err := exec.Command(name, "--version").CombinedOutput()
		var exit *exec.ExitError
		if err == nil || !strings.Contains(string(out), Marker) || (asExit(err, &exit) && exit.ExitCode() != 97) {
			t.Fatalf("%s: %v %q", name, err, out)
		}
	}
	home := os.Getenv("HOME")
	if !strings.HasPrefix(home, os.TempDir()) || os.Getenv("CLAUDE_CONFIG_DIR") != filepath.Join(home, ".claude") ||
		os.Getenv("CODEX_HOME") != filepath.Join(home, ".codex") {
		t.Fatalf("HOME=%s CLAUDE_CONFIG_DIR=%s CODEX_HOME=%s", home, os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME"))
	}
}

func TestLoginShellIsStubbed(t *testing.T) {
	shell := os.Getenv("SHELL")
	out, err := exec.Command(shell, "-ilc", "printenv HOME").Output()
	if err != nil || strings.TrimSpace(string(out)) != os.Getenv("HOME") || !strings.HasPrefix(shell, os.TempDir()) {
		t.Fatalf("%s -ilc: %v %q", shell, err, out)
	}
	out, err = exec.Command(shell, "-c", "true").CombinedOutput()
	if err == nil || !strings.Contains(string(out), Marker) {
		t.Fatalf("%s -c: %v %q", shell, err, out)
	}
}

func asExit(err error, target **exec.ExitError) bool {
	e, ok := err.(*exec.ExitError)
	*target = e
	return ok
}

// A recorded process is signalled only while its identity (group
// and start time) still matches the record; a changed one is skipped.
func TestSignalOnlyMatchingIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owned")
	t.Setenv(EnvOwned, path)
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	died := make(chan struct{})
	go func() { _ = child.Wait(); close(died) }()
	defer func() { _ = child.Process.Kill(); <-died }()
	if err := Record("sleeper", child.Process.Pid); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The same pid with another start time stands for a reused pid.
	stale := strings.Replace(string(good), `"start":"`, `"start":"Mon Jan  1 00:00:00 2001 was `, 1)
	if err := os.WriteFile(path, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if skipped, err := Signal(path, syscall.SIGKILL); skipped != 1 || err != nil {
		t.Fatalf("stale record: skipped %d, %v", skipped, err)
	}
	select {
	case <-died:
		t.Fatal("a process whose identity changed was signalled")
	case <-time.After(200 * time.Millisecond):
	}
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if skipped, err := Signal(path, syscall.SIGKILL, "sleeper"); skipped != 0 || err != nil {
		t.Fatalf("matching record: skipped %d, %v", skipped, err)
	}
	select {
	case <-died:
	case <-time.After(5 * time.Second):
		t.Fatal("the recorded process was not signalled")
	}
}

// Tests that an executor runs inherit its environment. Main
// clears every CUEJACK_ and XDG_ variable and Inherited before the tests run, so no
// daemon, host or adapter a test starts sees them.
func TestExecutorEnvironmentDoesNotReachTests(t *testing.T) {
	leaked := map[string]string{"CUEJACK_ROLE": "executor", "CUEJACK_HOST_SOCKET": "/nonexistent/host.sock",
		"CUEJACK_SERVICE": "1", "CODEX_PATH": "/nonexistent/codex", "CLAUDE_CODE_EXECUTABLE": "/nonexistent/claude",
		"CLAUDE_CODE_DISABLE_ADVISOR_TOOL": "1", "CLAUDE_CODE_SESSION_ID": "s", "CODEX_THREAD_ID": "t",
		"CUEJACK_UNRELATED_FIXTURE": "synthetic", "XDG_CONFIG_HOME": "/nonexistent/config", "XDG_RUNTIME_DIR": "/nonexistent/run", "CUEJACK_HOME_FIXTURE": "/nonexistent/fixtures"}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedChild$", "-test.v")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	for k, v := range leaked {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestInheritedChild") {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

const childEnv = "TESTENV_INHERITED_CHILD"

// TestInheritedChild runs only as the child of the test above: it starts a
// process, as a test starts a daemon, and checks its environment.
func TestInheritedChild(t *testing.T) {
	if os.Getenv(childEnv) == "" {
		t.Skip("runs as a child of TestExecutorEnvironmentDoesNotReachTests")
	}
	if got := FixtureOption(t, "CUEJACK_HOME_FIXTURE"); got != "/nonexistent/fixtures" {
		t.Errorf("the recorder's option is %q", got)
	}
	out, err := exec.Command("/usr/bin/env").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range strings.Split(string(out), "\n") {
		name, _, _ := strings.Cut(kv, "=")
		// Isolate sets the caffeinate stub's variable itself.
		if strings.HasPrefix(name, "CUEJACK_") && name != awake.CommandEnv || strings.HasPrefix(name, "XDG_") || slices.Contains(Inherited, name) {
			t.Errorf("a started process sees %s", kv)
		}
	}
}

// Isolate changes process-wide variables; keep each nested call serial and
// restore the enclosing TestMain environment when it finishes.
func isolateForTest(t *testing.T) (string, func() error) {
	t.Helper()
	return isolateWithTmp(t, t.TempDir())
}

// isolateWithTmp is isolateForTest with TMPDIR set to tmp.
func isolateWithTmp(t *testing.T, tmp string) (string, func() error) {
	t.Helper()
	for _, name := range []string{"HOME", "PATH", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "GIT_CEILING_DIRECTORIES"} {
		t.Setenv(name, os.Getenv(name))
	}
	t.Setenv("TMPDIR", tmp)
	cleanup, err := Isolate()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	return filepath.Dir(os.Getenv("HOME")), cleanup
}

// A stray repository at the parent of the temporary roots (an empty
// /tmp/.git) is simulated by a repository in a test directory
// that then serves as TMPDIR's parent; the real /tmp is not touched. A
// directory under the temporary root is not taken as part of that
// repository, and a repository a test makes on purpose is still found. An
// inherited GIT_DIR, which a ceiling cannot override, is cleared: the
// fixture's git commands never write where it points.
func TestStrayRepositoryAboveTempRootIsIgnored(t *testing.T) {
	stray := t.TempDir()
	git := func(dir string, env []string, args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(slices.Clone(env), "LC_ALL=C") // git translates its messages
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	tmp := filepath.Join(stray, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
	t.Setenv("GIT_DIR", elsewhere)
	isolateWithTmp(t, tmp)
	if out, err := git(stray, os.Environ(), "init", "-q"); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if _, err := os.Lstat(elsewhere); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a fixture git command wrote to the inherited GIT_DIR %s: %v", elsewhere, err)
		}
	})
	if got, want := os.Getenv("GIT_CEILING_DIRECTORIES"), filepath.Clean(tmp); got != want {
		t.Fatalf("GIT_CEILING_DIRECTORIES = %q, want %q", got, want)
	}
	plain, err := os.MkdirTemp("", "plain-")
	if err != nil {
		t.Fatal(err)
	}
	// The simulation is real: without the ceiling git finds the stray one.
	var unbounded []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_CEILING_DIRECTORIES=") {
			unbounded = append(unbounded, kv)
		}
	}
	if out, err := git(plain, unbounded, "rev-parse", "--absolute-git-dir"); err != nil || !strings.HasSuffix(out, filepath.Base(stray)+"/.git") {
		t.Fatalf("without the ceiling git should find the stray repository: %v %q", err, out)
	}
	if out, err := git(plain, os.Environ(), "rev-parse", "--absolute-git-dir"); err == nil || !strings.Contains(out, "not a git repository") {
		t.Fatalf("a plain temporary directory is part of a repository: %v %q", err, out)
	}
	repo := filepath.Join(plain, "repo")
	if out, err := git(plain, os.Environ(), "init", "-q", repo); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := git(sub, os.Environ(), "rev-parse", "--show-toplevel"); err != nil || out != real {
		t.Fatalf("the test's own repository: %v %q, want %q", err, out, real)
	}
}

func TestCleanupRemovesReadOnlyModuleCache(t *testing.T) {
	root, cleanup := isolateForTest(t)
	module := filepath.Join(root, "home", "go", "pkg", "mod", "example.com", "module@v1.0.0")
	if err := os.MkdirAll(module, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module example.com/module\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	// Leave no fixture behind even if a regression breaks cleanup.
	t.Cleanup(func() {
		if err := os.Chmod(module, 0o755); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
	})
	if err := os.Chmod(module, 0o555); err != nil {
		t.Fatal(err)
	}
	// Confirm this fixture exercises the former leak, rather than only a
	// read-only file whose writable parent already permits removal.
	if err := os.RemoveAll(root); err == nil {
		t.Fatal("read-only directory did not prevent the first removal")
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("test environment remains: %v", err)
	}
}

func TestCleanupLeavesSymlinkTargetAlone(t *testing.T) {
	root, cleanup := isolateForTest(t)
	target := t.TempDir()
	file := filepath.Join(target, "keep")
	if err := os.WriteFile(file, []byte("keep"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(target, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(target, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(root, 0o700); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
	})
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(file); err != nil || string(content) != "keep" {
		t.Fatalf("symlink target changed: %q, %v", content, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o444 {
		t.Fatalf("symlink target permissions changed: %v, %v", info, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("symlink target directory permissions changed: %v, %v", info, err)
	}
}

func TestCleanupReportsPersistentFailure(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(parent, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := RemoveTree(root); err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("persistent cleanup failure was not reported: %v", err)
	}
}

// A host started just before its test stopped launching may record itself
// only after cleanup's first kill read the records, then take its lock.
// StopHosts re-reads the records while the lock is held, so it kills that
// host instead of waiting out its bound.
func TestStopHostsKillsAHostRecordedLate(t *testing.T) {
	dir := t.TempDir()
	owned := filepath.Join(dir, "owned")
	child := exec.Command(os.Args[0], "-test.run=^TestLateHostChild$")
	child.Env = append(os.Environ(), lateHostEnv+"="+dir)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	died := make(chan struct{})
	go func() { _ = child.Wait(); close(died) }()
	defer func() { _ = child.Process.Kill(); <-died }()
	for deadline := time.Now().Add(Scale(10 * time.Second)); ; time.Sleep(20 * time.Millisecond) {
		if running, _ := host.Running(dir); running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the child never took the lock")
		}
	}
	stopped := make(chan error, 1)
	go func() { stopped <- StopHosts(owned, []string{dir}, Scale(5*time.Second)) }()
	time.Sleep(200 * time.Millisecond) // StopHosts has read no record yet
	select {
	case err := <-stopped:
		t.Fatalf("StopHosts returned while the lock was held: %v", err)
	case <-died:
		t.Fatal("an unrecorded process was signalled")
	default:
	}
	record, err := os.ReadFile(filepath.Join(dir, "record"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(owned, record, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	select {
	case <-died:
	case <-time.After(5 * time.Second):
		t.Fatal("the late-recorded host was not killed")
	}
}

const lateHostEnv = "TESTENV_LATE_HOST_DIR"

// TestLateHostChild runs only as the child of the test above: it records
// itself as a host in a file the parent has not shown StopHosts yet, then
// holds the host's ownership lock.
func TestLateHostChild(t *testing.T) {
	dir := os.Getenv(lateHostEnv)
	if dir == "" {
		t.Skip("runs as a child of TestStopHostsKillsAHostRecordedLate")
	}
	t.Setenv(EnvOwned, filepath.Join(dir, "record"))
	if err := Record("host", os.Getpid()); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Second)
	f.Close()
}

// Serve returns once the daemon wrote its ready line; stop ends it, returns
// its result and can be called again.
func TestServeStopsOnce(t *testing.T) {
	ended := errors.New("ended")
	calls := 0
	stop := Serve(t, func(ctx context.Context, ready io.Writer) error {
		calls++
		fmt.Fprintln(ready, "ready")
		<-ctx.Done()
		return ended
	})
	if err := stop(); err != ended {
		t.Fatal(err)
	}
	if err := stop(); err != ended || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestServeWaitsForReady(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	returned := make(chan struct{})
	// A failure below must still let the daemon stop at cleanup.
	releaseDaemon := sync.OnceFunc(func() { close(release) })
	defer releaseDaemon()
	go func() {
		defer close(returned)
		Serve(t, func(ctx context.Context, ready io.Writer) error {
			close(started)
			<-release
			fmt.Fprintln(ready, "ready")
			<-ctx.Done()
			return nil
		})
	}()
	<-started
	select {
	case <-returned:
		t.Fatal("Serve returned before the daemon was ready")
	case <-time.After(50 * time.Millisecond):
	}
	releaseDaemon()
	select {
	case <-returned:
	case <-time.After(Scale(5 * time.Second)):
		t.Fatal("Serve did not return after the daemon was ready")
	}
}

// fatalTB records Fatalf and ends the goroutine, as testing.T does, so a
// test can observe Serve failing another test.
type fatalTB struct {
	testing.TB
	msg string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestServeFailsWhenTheDaemonStopsBeforeReady(t *testing.T) {
	for _, result := range []error{errors.New("bind failed"), nil} {
		ft := &fatalTB{TB: t}
		failed := make(chan struct{})
		go func() {
			defer close(failed)
			Serve(ft, func(context.Context, io.Writer) error { return result })
		}()
		select {
		case <-failed:
		case <-time.After(Scale(5 * time.Second)):
			t.Fatalf("Serve hung after the daemon stopped with %v", result)
		}
		if want := fmt.Sprintf("the daemon stopped before it was ready: %v", result); ft.msg != want {
			t.Fatalf("Fatalf = %q, want %q", ft.msg, want)
		}
	}
}

func TestServiceStubGivesEachTestAnEmptyHome(t *testing.T) {
	pkg := os.Getenv("HOME")
	var homes []string
	for range 2 {
		t.Run("stub", func(t *testing.T) {
			StubServiceManagers(t)
			home := os.Getenv("HOME")
			if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
				t.Fatalf("HOME %s is not an empty directory: %v %v", home, entries, err)
			}
			if err := os.WriteFile(filepath.Join(home, "unit"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			homes = append(homes, home)
		})
	}
	if len(homes) != 2 || homes[0] == homes[1] || slices.Contains(homes, pkg) || os.Getenv("HOME") != pkg {
		t.Fatalf("package HOME %s, test HOMEs %v, after %s", pkg, homes, os.Getenv("HOME"))
	}
}

// RepoEnv is git's own list of repository-local variables, which the
// product's git runs and testenv.Isolate clear.
func TestRepoEnvIsGitsList(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Fields(string(out))
	if len(names) != len(worktree.RepoEnv) {
		t.Fatalf("git lists %v, RepoEnv has %d", names, len(worktree.RepoEnv))
	}
	for _, name := range names {
		if !worktree.RepoEnv[name] {
			t.Fatalf("RepoEnv lacks %s (git lists %v)", name, names)
		}
	}
}
