// Package host owns one detached process per executor session. The host owns
// the ACP adapter (in its own process group), keeps a durable journal of the
// session, holds approvals open, and serves the _cuejack/* link on host.sock.
// It outlives daemon restarts and never re-executes work during recovery.
package host

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

const (
	SpecFile    = "spec.json"
	JournalFile = "journal.jsonl"
	SocketFile  = "host.sock"
	hostLock    = "host.lock"
	stderrFile  = "adapter.stderr"
	// HarnessLogFile is the log an AdapterLogger's harness writes for the
	// session.
	HarnessLogFile = "harness.log"

	// maxSocketPath leaves room for the NUL in sockaddr_un.sun_path (104 on macOS).
	maxSocketPath = 103

	defaultDrainMillis    = 5000
	defaultRecoveryMillis = 5000
	defaultCancelMillis   = 30000

	defaultSteerReceiptMillis = 20000
	defaultSteerOverdueMillis = 120000
)

// Spec is the immutable description of one executor session, written before
// the host process starts.
type Spec struct {
	Session     string         `json:"session"`
	Incarnation string         `json:"incarnation"`
	Cwd         string         `json:"cwd"`
	Profile     Profile        `json:"profile"`
	Bridge      harness.Bridge `json:"bridge"`
	// Title names a new harness session through session/set_title when the
	// adapter advertises it; "" sends none.
	Title string `json:"title,omitempty"`
	// UsageProjection names the values of a prompt result that the host keeps
	// at a turn's end, from the provider's plugin; nil keeps none.
	UsageProjection *harness.UsageProjection `json:"usageProjection,omitempty"`
	// Timing; zero selects the defaults.
	DrainMillis    int `json:"drainMillis,omitempty"`
	RecoveryMillis int `json:"recoveryMillis,omitempty"`
	CancelMillis   int `json:"cancelMillis,omitempty"`
	// SteerReceiptMillis bounds how long a steer call waits for the
	// adapter's answer before it answers pending; the request itself is
	// never abandoned. SteerOverdueMillis bounds how long a steer may stay
	// open after its turn ended.
	SteerReceiptMillis int `json:"steerReceiptMillis,omitempty"`
	SteerOverdueMillis int `json:"steerOverdueMillis,omitempty"`
	// DeleteMillis bounds the wait for the adapter's session/delete answer.
	DeleteMillis int `json:"deleteMillis,omitempty"`
}

var sessionName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// NewSpec fills a fresh incarnation and the default bridge (this binary's
// `mcp --executor`). The spec keeps the bridge for each later adapter, also
// one that wakes after an upgrade.
func NewSpec(session, cwd string, p Profile) (Spec, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return Spec{}, err
	}
	exe, err := integration.Self()
	if err != nil {
		return Spec{}, err
	}
	return Spec{Session: session, Incarnation: "inc_" + hex.EncodeToString(b), Cwd: cwd, Profile: p,
		Bridge: harness.Bridge{Command: exe, Args: []string{"mcp", "--executor"}}}, nil
}

// Dir is the session's host directory under the state root.
func Dir(root, session string) (string, error) {
	if !sessionName.MatchString(session) {
		return "", fmt.Errorf("invalid session name %q", session)
	}
	return filepath.Join(root, "hosts", session), nil
}

func (s Spec) validate(plugins *harness.Registry) error {
	if !sessionName.MatchString(s.Session) || s.Incarnation == "" {
		return fmt.Errorf("spec needs a session name and incarnation")
	}
	if !filepath.IsAbs(s.Cwd) || !filepath.IsAbs(s.Bridge.Command) {
		return fmt.Errorf("spec needs an absolute cwd and bridge command")
	}
	if s.UsageProjection != nil {
		if err := s.UsageProjection.Validate(); err != nil {
			return err
		}
	}
	_, err := s.Profile.Effective(plugins)
	return err
}

// Prepare creates the host directory and writes the spec once. Repeating it
// with the same session and incarnation is a no-op; a different one conflicts.
func Prepare(plugins *harness.Registry, root string, s Spec) (string, error) {
	if err := s.validate(plugins); err != nil {
		return "", err
	}
	dir, err := Dir(root, s.Session)
	if err != nil {
		return "", err
	}
	if len(filepath.Join(dir, SocketFile)) > maxSocketPath {
		return "", fmt.Errorf("host socket path exceeds %d bytes: %s", maxSocketPath, filepath.Join(dir, SocketFile))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for _, d := range []string{filepath.Dir(dir), filepath.Dir(filepath.Dir(dir))} {
		if err := atomicfile.SyncDir(d); err != nil {
			return "", err
		}
	}
	old, err := ReadSpec(plugins, dir)
	switch {
	case err == nil:
		if old.Session != s.Session || old.Incarnation != s.Incarnation {
			return "", fmt.Errorf("host %s already holds incarnation %s", s.Session, old.Incarnation)
		}
		return dir, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	return dir, atomicfile.Write(filepath.Join(dir, SpecFile), append(b, '\n'), 0o600)
}

func ReadSpec(plugins *harness.Registry, dir string) (Spec, error) {
	var s Spec
	b, err := os.ReadFile(filepath.Join(dir, SpecFile))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s: %w", SpecFile, err)
	}
	return s, s.validate(plugins)
}

// ErrHostRunning reports that another process holds the session's ownership
// lock: a host owns the directory, or one is starting or still exiting.
var ErrHostRunning = errors.New("another host owns the session directory")

// lock takes the ownership lock. flock belongs to the open file description,
// which every fork duplicates until the child execs: a fork in this process
// while the lock fd is open keeps the lock held after this process closes it.
// The host keeps its fd for life, so that window only delays a successor.
func lock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, hostLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if busy(err) {
			return nil, fmt.Errorf("%w: %s", ErrHostRunning, dir)
		}
		return nil, err
	}
	return f, nil
}

// heldLock keeps this process's host.lock referenced, so no finalizer
// closes it.
var heldLock *os.File

// envLockFD names the descriptor through which Launch hands its child the
// ownership lock it took.
const envLockFD = "CUEJACK_HOST_LOCK_FD"

// lockUntilExit takes host.lock for the rest of the process: the kernel
// releases it at exit, after the host's last write to its stderr (the
// caller's report of Run's error, a panic). A next host that takes it knows
// that no earlier host still writes host.log. Only a host process calls it,
// once. A host that Launch started keeps the lock Launch handed it; any other
// takes it itself.
func lockUntilExit(dir string) error {
	f, err := inheritedLock(dir)
	if f == nil && err == nil {
		f, err = lock(dir)
	}
	if err != nil {
		return err
	}
	heldLock = f
	return nil
}

// inheritedLock is the lock Launch handed this process, nil when it was
// handed none. The descriptor must be dir's host.lock; it is closed on
// exec from here on, so no child of the host holds the lock after the
// host exits. The variable is removed, so no child sees it.
func inheritedLock(dir string) (*os.File, error) {
	v, ok := os.LookupEnv(envLockFD)
	if !ok {
		return nil, nil
	}
	os.Unsetenv(envLockFD)
	fd, err := strconv.Atoi(v)
	if err != nil || fd < 3 {
		return nil, fmt.Errorf("%s=%q is not an inherited descriptor", envLockFD, v)
	}
	var got, want syscall.Stat_t
	if err := syscall.Fstat(fd, &got); err != nil {
		return nil, fmt.Errorf("%s=%d: %w", envLockFD, fd, err)
	}
	if err := syscall.Stat(filepath.Join(dir, hostLock), &want); err != nil {
		return nil, err
	}
	if got.Dev != want.Dev || got.Ino != want.Ino {
		return nil, fmt.Errorf("%s=%d is not the lock of %s", envLockFD, fd, dir)
	}
	syscall.CloseOnExec(fd)
	f := os.NewFile(uintptr(fd), filepath.Join(dir, hostLock))
	// The launcher's lock belongs to this descriptor's open file
	// description, so taking it again holds it; a descriptor without it
	// takes it like lock does.
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if busy(err) {
			return nil, fmt.Errorf("%w: %s", ErrHostRunning, dir)
		}
		return nil, err
	}
	return f, nil
}

func busy(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}

// Running reports whether a host process currently owns dir. The probe takes
// the lock briefly, so it excludes forks while its fd is open (ForkLock):
// otherwise a child forked meanwhile holds the lock against the next host.
// Holding ForkLock across open is deliberate; the state directory is local.
func Running(dir string) (bool, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	f, err := lock(dir)
	if errors.Is(err, ErrHostRunning) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	f.Close()
	return false, nil
}

// Launch starts a detached host process (own session, no inherited stdio)
// that owns the session directory once Launch returns: Launch takes the
// ownership lock and hands it to the child, so Running is true at once and a
// second Launch starts nothing while the first host starts. While another
// process holds the lock it starts nothing and returns ErrHostRunning: that
// owner may be serving, starting or still exiting, so the caller retries
// visibly rather than assume a live host. A nil env inherits this process's
// environment.
func Launch(dir string, argv, env []string) error {
	f, err := lock(dir)
	if err != nil {
		return err
	}
	// The child keeps the lock through its own descriptor; a child that
	// was not started frees it here.
	defer f.Close()
	if env == nil {
		env = os.Environ()
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = override(env, []string{envLockFD + "=3"})
	cmd.ExtraFiles = []*os.File{f} // descriptor 3
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin, cmd.Stdout = nil, nil
	logf, err := os.OpenFile(filepath.Join(dir, "host.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd.Stderr = logf
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
