package supervisor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/procrun"
)

// ServiceEnv marks the daemon the service starts: the unit sets it, and only
// then does the daemon resolve the owner's shell environment. A daemon run
// by hand inherits its terminal's environment and resolves nothing.
const ServiceEnv = "CUEJACK_SERVICE"

// ShellTimeout bounds the login shell that resolves the environment.
const ShellTimeout = 10 * time.Second

// ShellEnv is an environment resolved from the owner's login shell.
type ShellEnv struct {
	Shell string
	At    time.Time
	Vars  map[string]string
}

// Summary describes the result without any value.
func (e ShellEnv) Summary() string {
	return fmt.Sprintf("from %s at %s, %d variables", e.Shell, e.At.Format(time.RFC3339), len(e.Vars))
}

// Names lists the variable names, sorted.
func (e ShellEnv) Names() []string {
	names := make([]string, 0, len(e.Vars))
	for k := range e.Vars {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ResolveShellEnv runs the owner's login shell as an interactive login shell
// (`-ilc`), the way a terminal starts it, and reads its environment. The
// dump sits between a start marker and an end marker printed only when
// `env -0` succeeded, so output of the rc files before or after it cannot
// corrupt it and a failing env is not masked. The account lookup and the
// shell share one deadline. A failure carries a structured reason (exit
// status, deadline, missing marker, empty dump) and never the shell's
// output, which may hold secrets.
func ResolveShellEnv(ctx context.Context, timeout time.Duration) (ShellEnv, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	shell, err := loginShell(ctx)
	if ctx.Err() != nil {
		if errors.Is(err, errKilledByPID) {
			return ShellEnv{}, fmt.Errorf("the account lookup did not finish within %v; %v", timeout, errKilledByPID)
		}
		return ShellEnv{}, fmt.Errorf("the account lookup did not finish within %v", timeout)
	}
	if err != nil {
		return ShellEnv{}, err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ShellEnv{}, err
	}
	marker := "__CUEJACK_ENV_" + hex.EncodeToString(b) + "__"
	// The end marker proves the dump whole, so a process the rc files left
	// holding stdout does not hold the resolution.
	out, err := bounded(ctx, false, shell, "-ilc",
		fmt.Sprintf("printf '%%s' '%s' && command env -0 && printf '%%s' '%s'", marker, marker))
	if ctx.Err() != nil {
		if errors.Is(err, errKilledByPID) {
			return ShellEnv{}, fmt.Errorf("%s did not finish within %v; %v", shell, timeout, errKilledByPID)
		}
		return ShellEnv{}, fmt.Errorf("%s did not finish within %v", shell, timeout)
	}
	if err != nil {
		return ShellEnv{}, fmt.Errorf("%s -ilc: %s", shell, reason(err))
	}
	_, rest, ok := strings.Cut(string(out), marker)
	dump, _, ok2 := strings.Cut(rest, marker)
	if !ok || !ok2 {
		return ShellEnv{}, fmt.Errorf("%s printed no environment between the markers", shell)
	}
	vars := map[string]string{}
	for _, kv := range strings.Split(dump, "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			vars[k] = v
		}
	}
	if len(vars) == 0 {
		return ShellEnv{}, fmt.Errorf("%s printed an empty environment", shell)
	}
	return ShellEnv{Shell: shell, At: time.Now(), Vars: vars}, nil
}

// reason describes a failed run without its output.
func reason(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.String() // "exit status N" or "signal: ..."
	}
	return err.Error() // a start failure: the path, not output
}

// errKilledByPID marks a run whose identity could not be read or checked
// in time, so its deadline killed its group by the pid it was started with.
var errKilledByPID = errors.New("its identity could not be read or checked, so its group was killed by its pid")

// bounded runs name with args in its own session, no terminal, stdin from
// /dev/null and stderr discarded, and returns its stdout. At ctx's deadline
// the process group is killed by the identity recorded right after start
// (pid, start time, group), so a reaped and reused pid is never signalled;
// a gone target is passed over. When that identity could not be read (ps
// failed, or had not answered by the deadline) or the signal by it was not
// delivered (the check before it failed or saw a change), the group is
// killed by the pid it was started with, and the error says so: exec calls
// Cancel while the command is unreaped, except when the deadline races the
// command's own end, the residual procrun.RunGroup also has (a group id is
// not reused while a member lives).
//
// With whole, the output is read to its end within the deadline
// (procrun.StartDrained): output not read to the end is an error, never a
// truncated answer. Without it, only what the command left in the pipe is
// read once it is reaped (Drained.WaitExit), so a process it left holding
// stdout does not hold the call; the caller proves completeness itself.
func bounded(ctx context.Context, whole bool, name string, args ...string) ([]byte, error) {
	var id atomic.Pointer[[]host.Proc]
	var byPID atomic.Bool
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if p := id.Load(); p != nil && boundedSignal(*p) == nil {
			return nil
		}
		byPID.Store(true)
		groupSignal(cmd.Process.Pid) // its own session: the group id is its pid
		return nil
	}
	d, err := procrun.StartDrained(cmd)
	if err != nil {
		return nil, err
	}
	// The command is this process's unreaped child here: its identity is ours.
	if p, err := host.Identify(cmd.Process.Pid); err == nil && len(p) == 1 {
		id.Store(&p)
	}
	identified()
	if whole {
		err = d.Wait(ctx, nil)
	} else {
		err = d.WaitExit(ctx)
	}
	if err != nil && byPID.Load() {
		err = fmt.Errorf("%w: %w", errKilledByPID, err)
	}
	return out.Bytes(), err
}

// identified runs once a command's identity was read, or could not be;
// tests end the command there.
var identified = func() {}

// boundedSignal kills a timed-out command's group by identity, and fails
// when a target could not be checked or no longer matched; tests replace
// it to observe the call.
var boundedSignal = func(p []host.Proc) error {
	skipped, err := host.SignalIdentified(p, syscall.SIGKILL, true)
	if err == nil && skipped > 0 {
		err = fmt.Errorf("%d targets changed identity", skipped)
	}
	return err
}

// groupSignal kills a timed-out command's group by the pid it was started
// with, when its identity is unknown; tests replace it to observe the call.
var groupSignal = func(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }

// dscl is the macOS Directory Services tool; tests replace it.
var dscl = "/usr/bin/dscl"

// loginShell is $SHELL, else the shell of the owner's account entry: from
// dscl on macOS (bounded by ctx), else from /etc/passwd.
func loginShell(ctx context.Context) (string, error) {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dscl); err == nil {
		out, err := bounded(ctx, true, dscl, ".", "-read", "/Users/"+u.Username, "UserShell")
		if errors.Is(err, errKilledByPID) {
			return "", fmt.Errorf("SHELL is unset and dscl failed: %w", errKilledByPID)
		}
		if err != nil {
			return "", fmt.Errorf("SHELL is unset and dscl failed: %s", reason(err))
		}
		if shell := dsclShell(string(out)); shell != "" {
			return shell, nil
		}
	} else if out, err := os.ReadFile("/etc/passwd"); err == nil {
		if shell := passwdShell(string(out), u.Uid); shell != "" {
			return shell, nil
		}
	}
	return "", errors.New("SHELL is unset and the account entry names no shell")
}

// dsclShell reads "UserShell: /bin/zsh".
func dsclShell(out string) string {
	_, shell, _ := strings.Cut(out, "UserShell:")
	return strings.TrimSpace(shell)
}

// passwdShell reads the shell (field 7) of uid's line in /etc/passwd.
func passwdShell(passwd, uid string) string {
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) == 7 && f[2] == uid {
			return strings.TrimSpace(f[6])
		}
	}
	return ""
}

// dropped are the shell's own per-process variables.
var dropped = map[string]bool{"_": true, "SHLVL": true, "PWD": true, "OLDPWD": true}

// Merge lays the shell's variables over the unit's environment (the
// process's, as launchd or systemd started it): the shell's values win,
// except for CUEJACK_* variables, which come from the unit only, and the
// shell's own per-process variables (_, SHLVL, PWD, OLDPWD). The result is
// the set of variables to set.
func Merge(shell map[string]string) map[string]string {
	set := map[string]string{}
	for k, v := range shell {
		if dropped[k] || strings.HasPrefix(k, "CUEJACK_") {
			continue
		}
		set[k] = v
	}
	return set
}

// ApplyShellEnv resolves the shell environment and sets the merged
// variables on this process, so every child (hosts, adapters) inherits
// them; the result lists what it set. Call it at daemon start,
// before anything else runs.
//
// It first unsets CUEJACK_SERVICE, which marks this process only: a daemon
// that an executor or a test starts must not resolve the shell again.
func ApplyShellEnv(ctx context.Context, timeout time.Duration) (ShellEnv, error) {
	if err := os.Unsetenv(ServiceEnv); err != nil {
		return ShellEnv{}, err
	}
	env, err := ResolveShellEnv(ctx, timeout)
	if err != nil {
		return env, err
	}
	env.Vars = Merge(env.Vars)
	for k, v := range env.Vars {
		if err := os.Setenv(k, v); err != nil {
			return env, err
		}
	}
	return env, nil
}
