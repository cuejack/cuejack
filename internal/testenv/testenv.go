// Package testenv keeps test binaries away from the owner's harnesses. Main
// clears what an executor session leaves in the environment (every CUEJACK_
// variable and Inherited) and every XDG_ variable, points HOME, CLAUDE_CONFIG_DIR and CODEX_HOME at
// a temporary directory and puts stub claude, codex, agy, launchctl, systemctl,
// loginctl, npm and caffeinate executables first on PATH (the daemon runs
// caffeinate by absolute path, so CUEJACK_CAFFEINATE names its stub); a
// stub prints Marker and exits
// non-zero, so a test that reaches a real harness or service manager by
// accident fails loudly instead of touching the owner's state.
// GIT_CEILING_DIRECTORIES keeps git from finding a repository at or above
// the temporary directory. SHELL names
// a stub login shell that runs its command in the test's environment. A test that
// needs a fake one provides its own and names it explicitly.
package testenv

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Marker is what a stub prints when a test invokes it.
const Marker = "real harness binary invoked in test"

// Harnesses are the commands stubbed on PATH: the harnesses, the service
// managers (launchd, systemd) that `cuejack service` drives, and npm, which
// `cuejack setup` and `adapter upgrade` run to install adapters, and
// caffeinate, which the daemon runs to keep the Mac awake.
var Harnesses = []string{"claude", "codex", "agy", "launchctl", "systemctl", "loginctl", "npm", "caffeinate"}

// Isolate sets up the environment of this process and everything it starts,
// and returns a function that removes the temporary directory or reports why
// it could not. The caller reports cleanup errors without changing test results.
func Isolate() (func() error, error) {
	root, err := os.MkdirTemp("", "cj-testenv-")
	if err != nil {
		return nil, err
	}
	cleanup := func() error { return RemoveTree(root) }
	home, stubs := filepath.Join(root, "home"), filepath.Join(root, "bin")
	dirs := []string{stubs}
	for _, dir := range HomeDirs {
		dirs = append(dirs, filepath.Join(home, dir))
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, errors.Join(err, cleanup())
		}
	}
	for _, name := range Harnesses {
		script := fmt.Sprintf("#!/bin/sh\necho \"%s: %s $*\" >&2\nexit 97\n", Marker, name)
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(script), 0o755); err != nil {
			return nil, errors.Join(err, cleanup())
		}
	}
	// SHELL is a stub login shell: `-ilc` runs the command in the test's
	// own environment, so a command that resolves the owner's shell
	// environment (supervisor.ApplyShellEnv) never runs the owner's rc
	// files or takes their PATH.
	shell := filepath.Join(stubs, "login-shell")
	script := fmt.Sprintf("#!/bin/sh\n[ \"$1\" = -ilc ] || { echo \"%s: login shell $*\" >&2; exit 97; }\nexec /bin/sh -c \"$2\"\n", Marker)
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		return nil, errors.Join(err, cleanup())
	}
	if err := clearInherited(); err != nil {
		return nil, errors.Join(err, cleanup())
	}
	// GIT_CEILING_DIRECTORIES stops git's repository search at the parent
	// of the temporary roots (this root and every t.TempDir), so a stray
	// repository there or above it (such as an empty /tmp/.git) never
	// makes a test directory part of a repository.
	set := map[string]string{"HOME": home, "SHELL": shell, "PATH": stubs + string(os.PathListSeparator) + os.Getenv("PATH"),
		awake.CommandEnv: filepath.Join(stubs, "caffeinate"), "GIT_CEILING_DIRECTORIES": filepath.Dir(root)}
	for k, dir := range HomeDirs {
		set[k] = filepath.Join(home, dir)
	}
	for k, v := range set {
		if err := os.Setenv(k, v); err != nil {
			return nil, errors.Join(err, cleanup())
		}
	}
	return cleanup, nil
}

// RemoveTree retries after making directories owner-writable. Module-cache
// files and the shared files of a files folder (0500) are
// read-only: unlinking them needs write access to their parent.
// WalkDir skips existing symlinks. The root is private (0700); concurrent
// same-user writers are outside the isolation boundary.
func RemoveTree(root string) error {
	if err := os.RemoveAll(root); err == nil {
		return nil
	}
	writableErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return os.Chmod(path, info.Mode()|0o200)
	})
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("remove test environment %s: %w", root, errors.Join(writableErr, err))
	}
	return nil
}

// StateDir is a t.TempDir for a test that stores files: its end can remove
// the read-only folders of a files folder.
func StateDir(t testing.TB) string {
	dir := t.TempDir()
	t.Cleanup(func() {
		if err := RemoveTree(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// Inherited are the variables, besides every CUEJACK_ one, that Cuejack sets
// for an executor's adapter and that its code or adapters read: tests that
// an executor runs must not see them. CUEJACK_ROLE=executor would refuse a
// test daemon's delegations as nested, CUEJACK_SERVICE would resolve the
// owner's login shell, CODEX_PATH and CLAUDE_CODE_EXECUTABLE would point a
// fake adapter at the executor's real harness binary, and
// CLAUDE_CODE_DISABLE_ADVISOR_TOOL would turn off what the test expects on.
// The last two name the session whose shell runs the tests (harness.SessionEnv).
var Inherited = []string{"CODEX_PATH", "CLAUDE_CODE_EXECUTABLE", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL", "CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID"}

// HomeDirs are the variables that point each harness at its configuration,
// with their directory under the temporary HOME. Inherited and HomeDirs
// list what the plugins declare (harness.Hosted LaunchEnvNames and HomeEnv,
// harness.SessionEnv); a cli test keeps them, and scripts/smoke.py, in step.
var HomeDirs = map[string]string{"CLAUDE_CONFIG_DIR": ".claude", "CODEX_HOME": ".codex"}

// fixtureOptions are the variables that ask a fixture test to write its
// files, with their values at the start of this process ("" for none).
// clearInherited takes them out of the environment, so no test and no
// process that a test starts sees one.
var fixtureOptions = map[string]string{
	"CUEJACK_HOME_FIXTURE": "", "CUEJACK_LIMITS_FIXTURE": "", "CUEJACK_MOTION_VIEWS": "", "CUEJACK_POPOVER_FIXTURE": "", "CUEJACK_PUSH_FIXTURE": "",
	"CUEJACK_SWARM_VIEWS_FIXTURE": "", "CUEJACK_TASK_VALUES": "", "CUEJACK_TOKENS_FIXTURE": "", "CUEJACK_UPDATE_LOGOS": "", "CUEJACK_UPDATE_THEMES": "", "CUEJACK_USAGE_FIXTURE": "",
	"CUEJACK_WIRE_SHAPES": "",
}

// FixtureOption is the value the run was given for the fixture option name.
func FixtureOption(t testing.TB, name string) string {
	t.Helper()
	v, ok := fixtureOptions[name]
	if !ok {
		t.Fatalf("%s is no fixture option (testenv.fixtureOptions)", name)
	}
	// The read tells go test that the result depends on the variable, so a
	// cached pass never stands in for a run that must write a file.
	// A package without Main still has the variable in its environment.
	if now := os.Getenv(name); v == "" {
		return now
	}
	return v
}

// clearInherited unsets every CUEJACK_ variable (the fixture options are
// kept aside), Inherited and git's
// repository-local variables (worktree.RepoEnv: GIT_DIR, GIT_WORK_TREE, …,
// which a ceiling cannot override) in this process, before any test sets
// its own. It also unsets every XDG_ variable: one that names the user's
// folders goes before HOME in Cuejack, git and other children, and without
// it each folder is under the HOME of the test.
func clearInherited() error {
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if _, ok := fixtureOptions[name]; ok {
			fixtureOptions[name] = value
		}
		if strings.HasPrefix(name, "CUEJACK_") || strings.HasPrefix(name, "XDG_") || slices.Contains(Inherited, name) || worktree.RepoEnv[name] {
			if err := os.Unsetenv(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// Main runs a package's tests isolated and exits with their status. Call it
// from TestMain (after any subprocess role dispatch). It builds the
// package's templates before the first test starts, inside the package
// timeout.
func Main(m *testing.M) {
	cleanup, err := Isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "testenv:", err)
		os.Exit(1)
	}
	flag.Parse()
	withinTimeout(buildTemplates)
	code := m.Run()
	if err := cleanup(); err != nil {
		// A cleanup failure leaves disk state, but does not change test results.
		fmt.Fprintln(os.Stderr, "testenv cleanup:", err)
	}
	os.Exit(code)
}

// withinTimeout runs setup under the package timeout (-test.timeout) and
// leaves the rest of it to the tests. Go starts its own alarm only in
// m.Run, so without this a slow setup would pass a short timeout and stop
// only at the go command's later deadline. Past the timeout it panics as
// Go's alarm does.
func withinTimeout(setup func()) {
	timeout := testTimeout()
	if timeout <= 0 {
		setup()
		return
	}
	start := time.Now()
	alarm := time.AfterFunc(timeout, func() {
		debug.SetTraceback("all")
		panic(fmt.Sprintf("test timed out after %v (testenv.Main, before the tests)", timeout))
	})
	setup()
	alarm.Stop()
	rest := max(timeout-time.Since(start), time.Millisecond)
	if err := flag.Set("test.timeout", rest.String()); err != nil {
		panic(err)
	}
}

// testTimeout is the -test.timeout value; 0 is none.
func testTimeout() time.Duration {
	f := flag.Lookup("test.timeout")
	if f == nil {
		return 0
	}
	d, _ := f.Value.(flag.Getter).Get().(time.Duration)
	return d
}

// PhoneApp skips the rest of a test that compares with path, a file of the
// phone app (apps/ios), where the tree has no phone app: the public source
// tree. A tree that has the app and lacks the file goes on and fails.
func PhoneApp(t testing.TB, path string) {
	t.Helper()
	above, _, _ := strings.Cut(path, "apps/ios")
	if _, err := os.Stat(above + "apps/ios"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("this source tree has no phone app (apps/ios)")
	}
}
