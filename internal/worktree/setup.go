package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// SetupFile is a repository's worktree setup script: a committed shell
// script the daemon runs in each worktree it creates, before the first
// turn.
const SetupFile = ".cuejack/worktree-setup"

const (
	setupFileMax   = 64 << 10 // bytes of script
	setupLogMax    = 4 << 20  // bytes of log kept: the tail
	setupTailLines = 20       // lines of the log tail for the executor
	setupTailMax   = 2 << 10  // bytes of that tail
	// SetupTimeout bounds one run of the script.
	SetupTimeout = 15 * time.Minute
)

// setupDrain bounds the wait for the log's last output after the script
// exited: a process that left its group may still hold the output.
var setupDrain = 2 * time.Second

// Where a setup script came from.
const (
	SetupFromCommit       = "commit"
	SetupFromMainCheckout = "main_checkout"
)

// ReadSetup reads the setup script as the commit has it: never the main
// checkout's working copy of a committed script. When the commit has none,
// it reads the main checkout's copy that git ignores there. It returns
// where the script or the reason came from, and "" for all three when there
// is no script; a reason when it cannot run one (not a regular file, too
// large, a git error).
func ReadSetup(ctx context.Context, repo, commit string) (script, from, reason string) {
	// A script the commit has ends the choice, even an empty one.
	script, found, reason := readCommittedSetup(ctx, repo, commit)
	if found || reason != "" {
		return script, SetupFromCommit, reason
	}
	script, reason = readIgnoredSetup(ctx, repo)
	if script != "" || reason != "" {
		return script, SetupFromMainCheckout, reason
	}
	return "", "", ""
}

// readCommittedSetup reads the commit's script; found tells a path the
// commit has (its body may be empty) from none.
func readCommittedSetup(ctx context.Context, repo, commit string) (script string, found bool, reason string) {
	if commit == "" {
		return "", false, "the workspace has no base commit"
	}
	line, err := git(ctx, quickTimeout, repo, "ls-tree", "-l", "--full-tree", commit, "--", SetupFile)
	if err != nil {
		return "", false, "cannot read " + SetupFile + ": " + err.Error()
	}
	if line == "" {
		return "", false, ""
	}
	meta, _, _ := strings.Cut(line, "\t")
	f := strings.Fields(meta)
	if len(f) != 4 {
		return "", true, "cannot read " + SetupFile + ": unexpected git ls-tree output"
	}
	switch mode, kind := f[0], f[1]; {
	case mode == "120000":
		return "", true, SetupFile + " is a symbolic link; it is not run"
	case kind != "blob" || (mode != "100644" && mode != "100755"):
		return "", true, SetupFile + " is not a regular file; it is not run"
	}
	if size, err := strconv.ParseInt(f[3], 10, 64); err != nil || size > setupFileMax {
		return "", true, fmt.Sprintf("%s is over %d KiB; it is not run", SetupFile, setupFileMax>>10)
	}
	body, err := git(ctx, quickTimeout, repo, "cat-file", "blob", f[2])
	if err != nil {
		return "", true, "cannot read " + SetupFile + ": " + err.Error()
	}
	return body, true, ""
}

// readIgnoredSetup reads the main checkout's script when git ignores it
// there, with the checks of .worktreeinclude: no symbolic link on its path,
// a regular file, the same size bound. A tracked file, or one git does not
// ignore, is no script.
func readIgnoredSetup(ctx context.Context, repo string) (script, reason string) {
	const name = "the main checkout's " + SetupFile
	src, err := MainCheckout(ctx, repo)
	if err != nil {
		return "", "cannot find the main checkout: " + err.Error()
	}
	if src == "" {
		return "", ""
	}
	info, ok, why := lstatBelow(src, SetupFile)
	switch {
	case why != "":
		return "", name + " is refused (" + why + "); it is not run"
	case !ok:
		return "", ""
	}
	inSrc, err := ignored(ctx, src, []string{SetupFile})
	switch {
	case err != nil:
		return "", "cannot ask git whether it ignores " + name + ": " + err.Error()
	case !inSrc[SetupFile]:
		return "", ""
	case info.Mode()&fs.ModeSymlink != 0:
		return "", name + " is a symbolic link; it is not run"
	}
	data, err := readRegular(src, SetupFile, setupFileMax)
	switch {
	case errors.Is(err, errLarger):
		return "", fmt.Sprintf("%s is over %d KiB; it is not run", name, setupFileMax>>10)
	case errors.Is(err, errNotRegular):
		return "", name + " is not a regular file; it is not run"
	case err != nil:
		return "", "cannot read " + name + ": " + err.Error()
	}
	return strings.TrimRight(string(data), "\n"), ""
}

// SetupRun is one run of a worktree's setup script.
type SetupRun struct {
	Script string
	// Dir is the worktree's root; Source the repository's main checkout
	// (or the checkout it was created from when it has none); Branch the
	// worktree's branch.
	Dir, Source, Branch string
	// Env is the environment executors get; the run adds the CUEJACK_
	// variables and removes nothing else.
	Env []string
	// Log is the output file, outside the worktree.
	Log string
	// Started, when set, records the script's process group id before the
	// script may run: an error stops the group, which has run nothing, and
	// the run fails with it.
	Started func(pgid int) error
	// Timeout bounds the run; zero is SetupTimeout.
	Timeout time.Duration
}

// SetupResult is how a run ended.
type SetupResult struct {
	// Err: the script could not start (or its log could not be written).
	Err error
	// Exit is the script's exit code, -1 when a signal ended it.
	Exit int
	// TimedOut: the run passed its timeout and was killed. Stopped: ctx
	// ended first and the run was killed; context.Cause tells why.
	TimedOut, Stopped bool
	Elapsed           time.Duration
	// Tail is the end of the log: its last lines, at most 2 KiB.
	Tail string
}

// RunSetup runs the script with /bin/sh in the worktree's root, in its own
// process group, its output (stdout and stderr) in the log, bounded to its
// last 4 MiB. A timeout or the end of ctx kills the whole group; so does the
// script's own exit, for what it left running there.
func RunSetup(ctx context.Context, r SetupRun) SetupResult {
	start := time.Now()
	timeout := r.Timeout
	if timeout == 0 {
		timeout = SetupTimeout
	}
	if err := os.MkdirAll(filepath.Dir(r.Log), 0o700); err != nil {
		return SetupResult{Err: err, Exit: -1}
	}
	f, err := os.OpenFile(r.Log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return SetupResult{Err: err, Exit: -1}
	}
	defer f.Close()
	log := &tailLog{f: f}
	rd, wr, err := os.Pipe()
	if err != nil {
		return SetupResult{Err: err, Exit: -1}
	}
	// The script starts behind a gate that runs it only after the release
	// line, which comes once Started recorded the group: no command of the
	// script runs before its group is known.
	in, release, err := os.Pipe()
	if err != nil {
		rd.Close()
		wr.Close()
		return SetupResult{Err: err, Exit: -1}
	}
	cmd := exec.Command("/bin/sh", "-c", releaseGate, "cuejack-setup-gate", releaseToken, r.Script, SetupFile)
	cmd.Dir, cmd.Env = r.Dir, setupEnv(r)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, wr, wr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	wr.Close()
	in.Close()
	if err != nil {
		rd.Close()
		release.Close()
		return SetupResult{Err: err, Exit: -1}
	}
	var gateErr error
	if r.Started != nil {
		if err := r.Started(cmd.Process.Pid); err != nil {
			gateErr = fmt.Errorf("cannot record the script's process group, so it was not run: %w", err)
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	if gateErr == nil {
		_, _ = io.WriteString(release, releaseToken+"\n")
	}
	// Closed: the script's stdin then reads end of file.
	release.Close()
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(log, rd)
		close(copied)
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var res SetupResult
	var werr error
	select {
	case werr = <-exited:
	case <-timer.C:
		res.TimedOut = true
	case <-ctx.Done():
		res.Stopped = true
	}
	// The group is killed while its leader is unreaped (a timeout, a stop):
	// its id cannot belong to anyone else then. After the leader's exit
	// the group is killed for what it left running; the id stays its own
	// while any member lives.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if res.TimedOut || res.Stopped {
		werr = <-exited
	}
	select {
	case <-copied:
	case <-time.After(setupDrain):
	}
	rd.Close()
	<-copied
	res.Elapsed = time.Since(start).Round(time.Millisecond)
	res.Exit = cmd.ProcessState.ExitCode()
	var end string
	switch {
	case gateErr != nil:
		res.Err = gateErr
		end = gateErr.Error()
	case res.TimedOut:
		end = "killed after the time limit of " + timeout.String()
	case res.Stopped:
		end = "killed: " + context.Cause(ctx).Error()
	case werr != nil && !errors.As(werr, new(*exec.ExitError)):
		res.Err = werr
		end = werr.Error()
	default:
		end = cmd.ProcessState.String()
	}
	_, _ = fmt.Fprintf(log, "\n[cuejack] %s: %s after %s\n", SetupFile, end, res.Elapsed)
	if err := log.finish(); err != nil && res.Err == nil {
		res.Err = fmt.Errorf("writing the setup log: %w", err)
	}
	res.Tail = LogTail(log.tail)
	return res
}

// releaseGate runs the script ($2, named $3) only when its stdin's first
// line is the release token ($1); end of file or another line exits 125
// without running it. exec keeps the gate's process, so its group.
const releaseGate = `IFS= read -r line || exit 125
[ "$line" = "$1" ] || exit 125
unset line
exec /bin/sh -c "$2" "$3"`

const releaseToken = "cuejack-release"

// setupEnv is the executors' environment with the run's CUEJACK_ variables,
// which replace any inherited ones.
func setupEnv(r SetupRun) []string {
	add := []string{"CUEJACK_SOURCE_CHECKOUT=" + r.Source, "CUEJACK_WORKTREE=" + r.Dir, "CUEJACK_BRANCH=" + r.Branch}
	env := make([]string, 0, len(r.Env)+len(add))
	for _, kv := range r.Env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "CUEJACK_SOURCE_CHECKOUT", "CUEJACK_WORKTREE", "CUEJACK_BRANCH":
		default:
			env = append(env, kv)
		}
	}
	return append(env, add...)
}

// tailLog writes the log file and keeps its last setupLogMax bytes: when
// the file reaches twice that, it is rewritten with its tail.
type tailLog struct {
	f    *os.File
	size int64
	tail []byte
	err  error
}

const logCut = "[cuejack] earlier output cut; the log keeps its last 4 MiB\n"

func (l *tailLog) Write(p []byte) (int, error) {
	l.tail = append(l.tail, p...)
	if len(l.tail) > 2*setupLogMax {
		l.tail = append([]byte(nil), l.tail[len(l.tail)-setupLogMax:]...)
	}
	if l.err != nil {
		return len(p), nil // keep the run going; finish reports it
	}
	if l.size+int64(len(p)) > 2*setupLogMax {
		l.err = l.compact()
		return len(p), nil
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	l.err = err
	return len(p), nil
}

// compact rewrites the file with the last setupLogMax bytes.
func (l *tailLog) compact() error {
	keep := l.tail
	if len(keep) > setupLogMax {
		keep = keep[len(keep)-setupLogMax:]
	}
	if err := l.f.Truncate(0); err != nil {
		return err
	}
	if _, err := l.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	n, err := l.f.WriteString(logCut)
	l.size = int64(n)
	if err != nil {
		return err
	}
	n, err = l.f.Write(keep)
	l.size += int64(n)
	return err
}

func (l *tailLog) finish() error {
	if l.err == nil && l.size > setupLogMax+int64(len(logCut)) {
		l.err = l.compact()
	}
	return l.err
}

// LogTail is a setup log's last 20 lines, at most 2 KiB, cut on a rune
// boundary.
func LogTail(b []byte) string {
	if len(b) > setupTailMax {
		b = b[len(b)-setupTailMax:]
		for len(b) > 0 && !utf8.RuneStart(b[0]) {
			b = b[1:]
		}
	}
	lines := strings.Split(strings.TrimRight(strings.ToValidUTF8(string(b), "?"), "\n"), "\n")
	if len(lines) > setupTailLines {
		lines = lines[len(lines)-setupTailLines:]
	}
	return strings.Join(lines, "\n")
}

// MainCheckout is the repository's main checkout, "" when it
// has none: a bare repository, or one with a separate git dir.
func MainCheckout(ctx context.Context, repo string) (string, error) {
	common, err := commonDir(ctx, repo)
	if err != nil {
		return "", err
	}
	if filepath.Base(common) != ".git" || !IsMainCheckout(common, filepath.Dir(common)) {
		return "", nil
	}
	return filepath.Dir(common), nil
}
