package worktree

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
)

// A worktree's setup runs under its own detached supervisor:
// `cuejack __setup --dir <dir>`, where dir is the workspace's setup
// directory. These are its files there.
const (
	SetupSpecFile   = "setup.json"   // what to run, written by the daemon first
	SetupLockFile   = "setup.lock"   // the supervisor's flock, with its pid
	SetupGroupFile  = "setup.group"  // the script's process group id
	SetupResultFile = "setup.result" // the outcome, written once, atomically
	SetupLogFile    = "setup.log"    // the script's output
	supervisorLog   = "supervisor.log"
	setupReady      = "ready"
)

// Outcome states in a setup result.
const (
	SetupOK          = "ok"
	SetupFailed      = "failed"
	SetupTimedOut    = "timed_out"
	SetupStopped     = "stopped"     // the supervisor was asked to stop (SIGTERM)
	SetupInterrupted = "interrupted" // the supervisor died; the daemon wrote this
)

// SetupSpec is what the supervisor runs. Its environment is the
// supervisor's own: the daemon starts it with the executors' environment.
type SetupSpec struct {
	Script        string `json:"script"`
	Dir           string `json:"dir"`
	Source        string `json:"source"`
	Branch        string `json:"branch"`
	TimeoutMillis int64  `json:"timeoutMillis,omitempty"`
}

// SetupOutcome is how a setup ended, as its result file says.
type SetupOutcome struct {
	State  string `json:"state"`
	Exit   int    `json:"exit"`
	Detail string `json:"detail,omitempty"`
	Millis int64  `json:"millis"`
	Tail   string `json:"tail,omitempty"`
}

// readOutcome reads the result file; nil when there is none.
func readOutcome(dir string) (*SetupOutcome, error) {
	b, err := os.ReadFile(filepath.Join(dir, SetupResultFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var o SetupOutcome
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, fmt.Errorf("%s: %w", SetupResultFile, err)
	}
	return &o, nil
}

func writeOutcome(dir string, o SetupOutcome) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, SetupResultFile), b, 0o600)
}

// Supervise is the main of `__setup`: it takes the setup lock (waiting
// while a daemon's check holds it), exits at once when a result exists, so
// a setup never runs twice, records its pid in the lock file, says ready
// on stdout, runs the script (RunSetup) and writes the outcome. The end of
// ctx (SIGTERM) stops the script: outcome stopped. Only this process holds
// the lock (close-on-exec): a held lock proves the supervisor lives. It
// never touches the ledger. observe, when set, gets the script's group
// leader while it is this process's unreaped child, before the group is
// recorded and the script released (tests record its identity); its error
// fails the setup as a failed record does.
func Supervise(ctx context.Context, dir string, ready *os.File, observe func(pgid int) error) error {
	lock, err := os.OpenFile(filepath.Join(dir, SetupLockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if o, err := readOutcome(dir); err != nil || o != nil {
		return err
	}
	if err := lock.Truncate(0); err != nil {
		return err
	}
	if _, err := lock.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, SetupSpecFile))
	if err != nil {
		return err
	}
	var spec SetupSpec
	if err := json.Unmarshal(b, &spec); err != nil {
		return err
	}
	// A daemon that stopped waiting closed the pipe: the write fails with
	// EPIPE instead of SIGPIPE killing this process. Caught, not ignored,
	// so the script still gets SIGPIPE's default.
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)
	defer signal.Stop(pipe)
	fmt.Fprintln(ready, setupReady)
	ready.Close()
	r := RunSetup(ctx, SetupRun{Script: spec.Script, Dir: spec.Dir, Source: spec.Source, Branch: spec.Branch, Env: os.Environ(),
		Log: filepath.Join(dir, SetupLogFile), Timeout: time.Duration(spec.TimeoutMillis) * time.Millisecond,
		Started: func(pgid int) error {
			if observe != nil {
				if err := observe(pgid); err != nil {
					return err
				}
			}
			return atomicfile.Write(filepath.Join(dir, SetupGroupFile), []byte(strconv.Itoa(pgid)+"\n"), 0o600)
		}})
	o := SetupOutcome{Exit: r.Exit, Millis: r.Elapsed.Milliseconds(), Tail: r.Tail}
	switch {
	case r.TimedOut:
		o.State = SetupTimedOut
	case r.Stopped:
		o.State, o.Detail = SetupStopped, "stopped on request"
	case r.Err != nil:
		o.State, o.Detail = SetupFailed, r.Err.Error()
	case r.Exit != 0:
		o.State, o.Detail = SetupFailed, fmt.Sprintf("exit %d", r.Exit)
	default:
		o.State, o.Tail = SetupOK, ""
	}
	return writeOutcome(dir, o)
}

// SetupStartWait is the default bound of StartSetup's wait for ready.
const SetupStartWait = 10 * time.Second

// StartError is a supervisor that exited without ready and without a
// result: the setup did not start. Tail is the end of its log.
type StartError struct{ Tail string }

func (e *StartError) Error() string { return "the setup supervisor did not start" }

// StartSetup writes the spec and starts the supervisor detached (its own
// session, so it survives the daemon), with env, and waits until it says
// ready. A supervisor that exits without ready and without a result is a
// *StartError. The wait ends with ctx (its error) or after wait (zero is
// SetupStartWait; nil): the supervisor may still start, so the setup stays running and
// CheckSetup settles it, never twice (a late supervisor runs it, or the
// check writes interrupted first).
func StartSetup(ctx context.Context, dir string, argv, env []string, spec SetupSpec, wait time.Duration) error {
	if wait == 0 {
		wait = SetupStartWait
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(dir, SetupSpecFile), b, 0o600); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(dir, supervisorLog), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	// Our own pipe: Wait does not close its read end.
	rd, wr, err := os.Pipe()
	if err != nil {
		return err
	}
	defer rd.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, wr, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	wr.Close()
	if err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	ready := make(chan bool, 1)
	go func() {
		line, _ := bufio.NewReader(rd).ReadString('\n')
		ready <- strings.TrimSpace(line) == setupReady
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	case ok := <-ready:
		if ok {
			return nil
		}
	}
	// End of file before ready: the supervisor exited.
	if o, err := readOutcome(dir); err != nil || o != nil {
		return err
	}
	b, _ = os.ReadFile(filepath.Join(dir, supervisorLog))
	return &StartError{Tail: LogTail(b)}
}

// SetupState is what a check of a setup directory found.
type SetupState struct {
	// Outcome is the result, when there is one.
	Outcome *SetupOutcome
	// Running: the supervisor holds its lock; Pid is its pid when written.
	Running bool
	Pid     int
	// Held: the supervisor is gone without a result and the script's
	// process group still exists; Group is its id. Nothing is signalled.
	Held  bool
	Group int
}

// CheckSetup reads a setup directory. A held lock proves that the
// supervisor lives: running. A free lock is taken for the check, so no
// supervisor starts meanwhile: a result is the outcome; without one the
// supervisor died. Then the script's recorded group decides: none recorded,
// or kill(-group, 0) says it is gone, and the check writes the result
// interrupted (a supervisor that starts later finds it and runs nothing); a
// group that still exists is held, and no signal is sent.
func CheckSetup(dir string) (SetupState, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SetupState{}, err
	}
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	f, err := os.OpenFile(filepath.Join(dir, SetupLockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return SetupState{}, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		b, _ := os.ReadFile(filepath.Join(dir, SetupLockFile))
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return SetupState{Running: true, Pid: pid}, nil
	} else if err != nil {
		return SetupState{}, err
	}
	if o, err := readOutcome(dir); err != nil || o != nil {
		return SetupState{Outcome: o}, err
	}
	o := SetupOutcome{State: SetupInterrupted, Exit: -1, Detail: "the setup supervisor stopped before the script started"}
	b, err := os.ReadFile(filepath.Join(dir, SetupGroupFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return SetupState{}, err
	default:
		group, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || group <= 1 {
			return SetupState{}, fmt.Errorf("%s: %q is not a process group", SetupGroupFile, b)
		}
		if err := syscall.Kill(-group, 0); !errors.Is(err, syscall.ESRCH) {
			return SetupState{Held: true, Group: group}, nil
		}
		o.Detail = "the setup supervisor stopped; the script's process group has ended"
		if lb, err := os.ReadFile(filepath.Join(dir, SetupLogFile)); err == nil {
			o.Tail = LogTail(lb)
		}
	}
	return SetupState{Outcome: &o}, writeOutcome(dir, o)
}

// StopSupervisor asks a running supervisor to stop the script (SIGTERM):
// only while its lock is held, which proves the pid is the supervisor's.
// It returns whether it sent the signal.
func StopSupervisor(dir string) (bool, error) {
	st, err := CheckSetup(dir)
	if err != nil || !st.Running || st.Pid <= 1 {
		return false, err
	}
	return true, syscall.Kill(st.Pid, syscall.SIGTERM)
}
