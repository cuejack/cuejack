package executor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/codex/codextest"
	"github.com/cuejack/cuejack/internal/harness/owntest"

	"github.com/cuejack/cuejack/internal/acp/acptest"
	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/worktree"
)

const roleEnv = "CUEJACK_EXECUTOR_TEST_ROLE"

// Setup supervisor test hooks (TestMain): fail before ready with a
// diagnostic of this many bytes; wait before starting until a file exists.
const (
	setupFailEnv = "CUEJACK_TEST_SETUP_FAIL"
	setupHoldEnv = "CUEJACK_TEST_SETUP_HOLD"
)

// plugins are the harness plugins of these tests and of the hosts they start.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{}, owntest.Back{Provider: backYes, Yes: true}, owntest.Back{Provider: backNo})

// The test binary re-executes itself as the fake ACP agent, the executor
// bridge or the session host, so real processes run without other binaries.
func TestMain(m *testing.M) {
	// A worktree setup supervisor (`__setup`) has the executors'
	// environment, the host role included: its argv names it.
	if len(os.Args) > 2 && os.Args[1] == "__setup" {
		if err := testenv.Record("setup", os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, "record:", err)
			os.Exit(1)
		}
		// Test hooks: a supervisor that fails before ready with a
		// diagnostic of n bytes, or one held before it starts.
		if n, _ := strconv.Atoi(os.Getenv(setupFailEnv)); n > 0 {
			fmt.Fprintln(os.Stderr, strings.Repeat("x", n))
			os.Exit(1)
		}
		if hold := os.Getenv(setupHoldEnv); hold != "" {
			_ = os.WriteFile(hold+".reached", []byte(strconv.Itoa(os.Getpid())), 0o600)
			for i := 0; i < 600; i++ {
				if _, err := os.Stat(hold); err == nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		// The script's group leader is recorded while it is the
		// supervisor's unreaped child, so cleanup can prove it the test's.
		err := worktree.Supervise(ctx, os.Args[len(os.Args)-1], os.Stdout, func(pgid int) error { return testenv.Record("setup-group", pgid) })
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "setup:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// The Codex plugin's delete runs `<path> ... app-server` with the
	// adapter's environment: a scripted stub.
	if codextest.IsAppServer() {
		codextest.Main()
	}
	role := os.Getenv(roleEnv)
	if role == "agent" || role == "host" || role == "driver" || role == "bridge" {
		// Recorded while certainly the test's own; cleanup signals only those.
		if err := testenv.Record(role, os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, "record:", err)
			os.Exit(1)
		}
	}
	switch role {
	case "agent":
		acptest.Main()
	case "bridge":
		if err := mcp.ServeExecutor(context.Background(), os.Stdin, os.Stdout, os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "driver":
		os.Exit(driverMain(os.Args[len(os.Args)-1]))
	case "locker":
		os.Exit(testenv.HoldLock(filepath.Join(os.Args[len(os.Args)-1], "host.lock")))
	case "host":
		if dir, opt, ok := testenv.DeleteHostArgs(); ok {
			// The delete-only host (`__host --dir DIR --delete [--auto]`).
			if _, err := host.RunDelete(testenv.DeleteHostContext(), plugins, dir, opt); err != nil {
				fmt.Fprintln(os.Stderr, "host:", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
		if os.Getenv(envOldHost) != "" {
			// A host of an older build: it ignores the lock its launcher
			// handed it and takes the lock itself.
			os.Unsetenv("CUEJACK_HOST_LOCK_FD")
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		testenv.StopWithParent(stop, 20*time.Second) // never outlive the test binary
		err := host.Run(ctx, plugins, os.Args[len(os.Args)-1])
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "host:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	testenv.Main(m)
}

// env is a daemon without sockets: a ledger, the service and the executor
// driver over real hosts and fake agents, all in temporary state.
type env struct {
	t     *testing.T
	root  string
	owned string // identities the test's processes recorded (testenv.Record)
	agent string
	work  string
	bin   string
	store *task.Store
	svc   *service.Service
	prof  host.Profile
	stop  context.CancelFunc
	done  chan struct{}
	ctx   context.Context
	// hostEnv is added to every host's environment; baseHostEnv is the
	// one restartHosts adds its extra variables to.
	hostEnv, baseHostEnv []string
	// unreachableAfter overrides the driver's bound (zero: its default).
	unreachableAfter time.Duration
	// beforeClaim is this env's driver's cleanup hook (SetBeforeClaim).
	beforeClaim func(listed task.Workspace)
	// lookedAgain is this env's driver's hook after a look at kept
	// branches (SetLookedAgain).
	lookedAgain func(repository string)
	// afterTry is this env's driver's hook after an automatic delete try
	// (SetAfterTry).
	afterTry func(sessionID string)
	// config, when set, is the service's configuration instead of e.prof's.
	config *host.Config
	// orig, when set, is the originator task and notices reads use instead
	// of "orig".
	orig string
	// logged is everything the driver logged, across daemon restarts.
	logged *logBuffer
	// pushes are the usage readings the driver gave (Options.Usage).
	pushes *pushLog
	// interval, when set, is the driver's Interval instead of 50 ms.
	interval time.Duration
	// waitGrace, when set, is the driver's WaitGrace.
	waitGrace time.Duration
	// steps counts the driver's steps per session (SetStepped).
	steps *stepCounter
	// spawned is what the driver's Run waits for (shutdown's report);
	// shutdownWait and shutdownFailed replace shutdownBound and the test's
	// Errorf for a test of that report.
	spawned        *runningSet
	shutdownWait   time.Duration
	shutdownFailed func(format string, args ...any)
	// setupTimeout, when set, bounds worktree setup (SetSetupTimeout);
	// setupStartWait its supervisor's ready (SetSetupStartWait).
	setupTimeout, setupStartWait time.Duration
	// deleteMillis, when set, bounds the hosts' session/delete.
	deleteMillis int
	// drainMillis, when set, is the hosts' drain window instead of 300 ms.
	drainMillis int
	// purger is the session purge over this env's driver options.
	purger *executor.Purger
	// closes counts closeDone's delegations.
	closes int
	// sleepUnit, when set, is the unit of the sleep setting (SetSleepUnit);
	// sleepers is what the status reads.
	sleepUnit time.Duration
	// sharedTick, when set, is the shared import's tick.
	sharedTick time.Duration
	sleepers   *executor.Sleepers
}

// stepCounter counts the driver's steps per session and tells whether a
// session waits after its last step with no ledger wake pending.
type stepCounter struct {
	mu    sync.Mutex
	n     map[string]int
	quiet map[string]bool
}

func (c *stepCounter) add(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[sessionID]++
	c.quiet[sessionID] = false
}

func (c *stepCounter) waited(sessionID string, pending bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quiet[sessionID] = !pending
}

// of returns the steps of a session so far.
func (c *stepCounter) of(sessionID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[sessionID]
}

// waiting reports whether the session waits after its last step and that
// step left no ledger wake pending.
func (c *stepCounter) waiting(sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quiet[sessionID]
}

// total returns the steps of every session so far.
func (c *stepCounter) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, v := range c.n {
		n += v
	}
	return n
}

func (e *env) originator() string {
	if e.orig != "" {
		return e.orig
	}
	return "orig"
}

func newEnv(t *testing.T, hostEnv ...string) *env {
	t.Helper()
	t.Parallel()
	root, err := os.MkdirTemp("/tmp", "cj-ex-")
	if err != nil {
		t.Fatal(err)
	}
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, root: root, owned: filepath.Join(root, "owned"), agent: filepath.Join(root, "agent"), work: filepath.Join(root, "work"), bin: bin, ctx: context.Background(), hostEnv: hostEnv,
		logged: &logBuffer{}, pushes: &pushLog{}, steps: &stepCounter{n: map[string]int{}, quiet: map[string]bool{}}}
	for _, d := range []string{e.agent, e.work} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The work directory is a repository, so every delegation runs in its
	// own worktree, the default.
	gitRepo(t, e.work)
	e.prof, err = fakeProfile(bin, e.agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.cleanup)
	fresh.Copy(t, filepath.Join(e.root, "tasks.db"))
	e.daemon()
	return e
}

// fakeProfile is the profile of the fake agent, whose state is in agent.
func fakeProfile(bin, agent string) (host.Profile, error) {
	return host.Profile{Name: "fake", Purpose: "fake agent", Adapter: host.AdapterCommand{
		Command: []string{bin}, Env: map[string]string{roleEnv: "agent", "FAKE_ACP_STATE": agent}},

		Adjust: host.Adjustments{Modes: []string{"default", "plan"}, Models: []string{"fake-a", "fake-b", "fake-c", "fake-z"}, Efforts: []string{"low", "high"}}}.Effective(plugins)

}

// driverMain is the main of a daemon's driver in its own process, over the
// test's state in root, so a test can SIGKILL it (setup_test.go).
func driverMain(root string) int {
	ctx, stop := context.WithCancel(context.Background())
	testenv.StopWithParent(stop, 20*time.Second)
	store, err := task.Open(filepath.Join(root, "tasks.db"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "driver:", err)
		return 1
	}
	fs, err := files.Open(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "driver:", err)
		return 1
	}
	store.SetFiles(fs)
	bin, _ := filepath.Abs(os.Args[0])
	executor.Run(ctx, store, executor.Options{Root: root, Plugins: plugins, Binary: bin,
		HostEnv:     append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+filepath.Join(root, "owned")),
		Bridge:      &harness.Bridge{Command: bin, Env: map[string]string{roleEnv: "bridge"}},
		DrainMillis: 300, RecoveryMillis: 1500, CancelMillis: 3000, Interval: 50 * time.Millisecond, Log: os.Stderr})
	return 0
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// daemon opens the ledger and starts the driver, as the daemon does at start.
func (e *env) daemon() {
	var err error
	if e.store, err = task.Open(filepath.Join(e.root, "tasks.db")); err != nil {
		e.t.Fatal(err)
	}
	fs, err := files.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	e.store.SetFiles(fs)
	config := host.ProfilesConfig(plugins, []host.Profile{e.prof})
	if e.config != nil {
		config = *e.config
	}
	e.svc = service.New(e.store, config, plugins)
	e.svc.SetWorktreeRoot(filepath.Join(e.root, "worktrees"))
	// A slow machine changes no answer; a test of the bound shortens it.
	e.svc.SetCleanupWait(15 * time.Second)
	e.svc.SetFollowUpHolder(executor.NewHolder(e.store, e.root))
	ctx, stop := context.WithCancel(context.Background())
	e.stop, e.done = stop, make(chan struct{})
	opt := executor.Options{Root: e.root, Plugins: plugins, Binary: e.bin, HostEnv: append(append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned), e.hostEnv...),
		Bridge:      &harness.Bridge{Command: e.bin, Env: map[string]string{roleEnv: "bridge"}},
		DrainMillis: 300, RecoveryMillis: 1500, CancelMillis: 3000,
		Interval: 50 * time.Millisecond, UnreachableAfter: e.unreachableAfter, Log: testLog{e.t, e.logged}, Usage: e.pushes.add, Tier: e.pushes.addTier, Sessions: e.svc.OpenSessions}
	if e.beforeClaim != nil {
		executor.SetBeforeClaim(&opt, e.beforeClaim)
	}
	if e.afterTry != nil {
		executor.SetAfterTry(&opt, e.afterTry)
	}
	if e.lookedAgain != nil {
		executor.SetLookedAgain(&opt, e.lookedAgain)
	}
	if e.interval != 0 {
		opt.Interval = e.interval
	}
	opt.WaitGrace = e.waitGrace
	if e.sleepUnit != 0 {
		executor.SetSleepUnit(&opt, e.sleepUnit)
	}
	if e.sharedTick != 0 {
		executor.SetSharedTick(&opt, e.sharedTick)
	}
	e.sleepers = executor.NewSleepers()
	opt.Sleepers = e.sleepers
	e.svc.SetSleepers(e.sleepers)
	opt.Hosts = executor.NewHosts(e.root)
	e.svc.SetHosts(opt.Hosts)
	e.spawned = &runningSet{n: map[string]int{}}
	executor.SetRunning(&opt, e.spawned.mark)
	executor.SetStepped(&opt, e.steps.add)
	executor.SetWaited(&opt, e.steps.waited)
	if e.setupTimeout != 0 {
		executor.SetSetupTimeout(&opt, e.setupTimeout)
	}
	if e.setupStartWait != 0 {
		executor.SetSetupStartWait(&opt, e.setupStartWait)
	}
	opt.DeleteMillis = e.deleteMillis
	if e.drainMillis != 0 {
		opt.DrainMillis = e.drainMillis
	}
	e.purger = executor.NewPurger(e.store, opt)
	e.svc.SetPurger(e.purger)
	go func() {
		defer close(e.done)
		executor.Run(ctx, e.store, opt)
	}()
}

// shutdownBound bounds the wait for executor.Run to end after its stop,
// under the package timeout: the driver's own bounds end each goroutine
// sooner (a delete-only host gets 20 s after SIGTERM).
var shutdownBound = testenv.Scale(90 * time.Second)

// shutdown stops the driver and closes the ledger; hosts keep running. A
// driver that does not end within shutdownBound fails the test with what
// did not end: the goroutines Run waits for, by kind and id, and the
// driver goroutines' stacks. The ledger then stays open: they may use it.
func (e *env) shutdown() {
	if e.stop == nil {
		return
	}
	e.stop()
	e.stop = nil
	wait, failed := shutdownBound, e.t.Errorf
	if e.shutdownWait != 0 {
		wait = e.shutdownWait
	}
	if e.shutdownFailed != nil {
		failed = e.shutdownFailed
	}
	select {
	case <-e.done:
		e.store.Close()
	case <-time.After(wait):
		failed("executor.Run did not end %v after its stop; still running: %s\n%s", wait, e.spawned, driverStacks())
	}
}

// runningSet is what executor.Run waits for, by "kind id" (SetRunning).
type runningSet struct {
	mu sync.Mutex
	n  map[string]int
}

func (r *runningSet) mark(kind, id string, started bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := kind + " " + id
	if started {
		r.n[key]++
	} else if r.n[key]--; r.n[key] <= 0 {
		delete(r.n, key)
	}
}

// running reports whether a goroutine of this kind and id runs.
func (r *runningSet) running(kind, id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n[kind+" "+id] > 0
}

func (r *runningSet) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := slices.Sorted(maps.Keys(r.n))
	if len(names) == 0 {
		return "none of its goroutines (its own loop did not return)"
	}
	return strings.Join(names, ", ")
}

// driverStacks is the stacks of the goroutines that run driver code, of
// every driver of the package (they are not told apart by test).
func driverStacks() string {
	return testenv.Stacks("cuejack/internal/executor.(*driver)", "cuejack/internal/executor.Run(")
}

type testLog struct {
	t   *testing.T
	buf *logBuffer
}

func (l testLog) Write(b []byte) (int, error) {
	l.t.Logf("%s", b)
	l.buf.mu.Lock()
	l.buf.b.Write(b)
	l.buf.mu.Unlock()
	return len(b), nil
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// cleanup stops the driver, then the test's hosts, so none starts another
// adapter, then every other process the test recorded, each only if its
// identity still matches. A host the driver launched just before it stopped
// may not have recorded itself yet; StopHosts kills it once it has.
func (e *env) cleanup() {
	e.shutdown()
	dirs, _ := filepath.Glob(filepath.Join(e.root, "hosts", "*"))
	if err := testenv.StopHosts(e.owned, dirs, testenv.Scale(5*time.Second)); err != nil {
		e.t.Errorf("cleanup: %v", err)
	}
	if err := e.stopSetups(); err != nil {
		e.t.Errorf("cleanup: %v", err)
	}
	e.killOwned()
	testenv.RemoveTree(e.root)
}

// stopSetups ends the test's setup supervisors: SIGTERM first, so each
// stops its script's group and writes its result, waiting until no setup
// lock is held; then SIGKILL. A setup with a result needs nothing more:
// its supervisor ended the group. A group left without a result (its
// supervisor was killed) is signalled only through its leader's identity,
// recorded while it was known to be the test's (role setup-group), and
// checked again before the signal. A group still there that cannot be
// proven the test's is an error, and nothing is sent to it.
func (e *env) stopSetups() error {
	var errs []error
	if _, err := testenv.Signal(e.owned, syscall.SIGTERM, "setup"); err != nil {
		errs = append(errs, fmt.Errorf("stop setups: %w", err))
	}
	dirs, _ := filepath.Glob(filepath.Join(e.root, "workspaces", "*"))
	for deadline := time.Now().Add(testenv.Scale(5 * time.Second)); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		held := false
		for _, dir := range dirs {
			held = held || lockHeld(filepath.Join(dir, worktree.SetupLockFile))
		}
		if !held {
			break
		}
	}
	if _, err := testenv.Signal(e.owned, syscall.SIGKILL, "setup"); err != nil {
		errs = append(errs, fmt.Errorf("kill setups: %w", err))
	}
	owned, err := testenv.ReadOwned(e.owned)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, worktree.SetupResultFile)); err == nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, worktree.SetupGroupFile))
		if errors.Is(err, os.ErrNotExist) {
			continue // the script never ran
		}
		group, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || group <= 1 {
			errs = append(errs, fmt.Errorf("%s: unreadable setup group %q: %v", dir, b, err))
			continue
		}
		var leader []host.Proc
		for _, o := range owned {
			if o.Role == "setup-group" && o.PID == group && o.PGID == group {
				leader = append(leader, o.Proc)
			}
		}
		if _, err := host.SignalIdentified(leader, syscall.SIGKILL, true); err != nil {
			errs = append(errs, err)
		}
		for deadline := time.Now().Add(testenv.Scale(5 * time.Second)); syscall.Kill(-group, 0) == nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				errs = append(errs, fmt.Errorf("%s: process group %d outlived its setup supervisor and cannot be proven the test's; it was not signalled", dir, group))
				break
			}
		}
	}
	return errors.Join(errs...)
}

// lockHeld reports whether another open file description holds the flock
// on path.
func lockHeld(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
}

// killOwned SIGKILLs the recorded processes of roles (all when none).
func (e *env) killOwned(roles ...string) {
	if _, err := testenv.Signal(e.owned, syscall.SIGKILL, roles...); err != nil {
		e.t.Errorf("signal owned processes: %v", err)
	}
}

// signal sends sig to pid only as a process this test recorded, with the
// identity it had then.
func (e *env) signal(pid int, sig syscall.Signal) {
	e.t.Helper()
	testenv.SignalRecorded(e.t, e.owned, pid, sig)
}

func hello(dir string) (host.Hello, error) {
	var h host.Hello
	l, err := host.Dial(filepath.Join(dir, host.SocketFile))
	if err != nil {
		return h, err
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h, l.Call(ctx, host.MethodHello, struct{}{}, &h)
}

func records(dir string) []host.Record {
	rs, _, _ := host.ScanJournal(dir)
	return rs
}

func count(dir, typ string) int {
	n := 0
	for _, r := range records(dir) {
		if r.Type == typ {
			n++
		}
	}
	return n
}

// hostDir is the host directory of a task's executor session.
func (e *env) hostDir(t service.Task) string {
	c, err := e.store.Context(e.ctx, t.ContextID)
	if err != nil {
		e.t.Fatal(err)
	}
	return filepath.Join(e.root, "hosts", c.SessionID)
}

func (e *env) delegate(brief string, edit ...func(*service.DelegateRequest)) service.Task {
	e.t.Helper()
	in := service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: brief, Cwd: e.work}
	for _, f := range edit {
		f(&in)
	}
	t, err := e.svc.Delegate(e.ctx, service.Agent, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

func (e *env) task(id string) service.TaskDetail {
	e.t.Helper()
	t, err := e.svc.Task(e.ctx, service.Agent, id, service.TaskQuery{Originator: e.originator()})
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

// stepLimit bounds one observable step of a test. A wait for work that
// advances in steps (pages of a journal import) fails when no step was
// observed for this long, not at a fixed total, so a loaded machine slows it
// without failing it. Under -race the bound is scaled (testenv.Scale).
var stepLimit = testenv.Scale(20 * time.Second)

// unsnapshotted records a task in a new context without a configuration
// snapshot or a worktree, as an older Cuejack recorded contexts.
func (e *env) unsnapshotted(brief string) service.Task {
	e.t.Helper()
	off := false
	t, _, err := e.store.Delegate(e.ctx, task.Delegate{Originator: "orig", Key: task.NewKey(), Profile: "fake", Brief: brief, Cwd: e.work,
		WorktreeOption: &off})
	if err != nil {
		e.t.Fatal(err)
	}
	return service.Task{ID: t.ID, ContextID: t.ContextID}
}

// wait polls a task until ok. The work it waits for advances in steps (the
// driver starts a host, the host its adapter, each journals a record, the
// ledger imports it), so it fails, with the session journal, only when no
// step was seen for stepLimit: neither the host's journal nor the task
// changed. Under load a correct run of a few steps took longer than one
// step bound in total.
func (e *env) wait(t service.Task, what string, ok func(service.TaskDetail) bool) service.TaskDetail {
	e.t.Helper()
	return e.poll(t, what, 25*time.Millisecond, ok)
}

// poll is wait polling every interval.
func (e *env) poll(t service.Task, what string, every time.Duration, ok func(service.TaskDetail) bool) service.TaskDetail {
	e.t.Helper()
	var last string
	since := time.Now()
	for {
		d := e.task(t.ID)
		if ok(d) {
			return d
		}
		dir := e.hostDir(t)
		if now := e.progress(dir, d); now != last {
			last, since = now, time.Now()
		} else if time.Since(since) > stepLimit {
			e.stall(dir, "no step for %v waiting for %s: %+v", stepLimit, what, d)
		}
		time.Sleep(every)
	}
}

// progress is what changes with each step of a task's work: the size of
// its host's journal and the task as the ledger shows it (taskState).
func (e *env) progress(dir string, d service.TaskDetail) string {
	e.t.Helper()
	var size int64
	if info, err := os.Stat(filepath.Join(dir, host.JournalFile)); err == nil {
		size = info.Size()
	}
	return fmt.Sprintf("%d %s", size, e.taskState(d))
}

// taskState is the task as the ledger shows it, without what a read adds
// at its own time: the task's usage answer is a read made now (each
// machine's asOf), so it differs on every read. With it, a task that never
// moves again looked like progress on every poll and the wait never failed
// (a 4-minute hang in a full run). The usage counts change
// only with a turn's end, which the journal shows.
func (e *env) taskState(d service.TaskDetail) string {
	e.t.Helper()
	d.Usage = nil
	b, err := json.Marshal(d)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func state(want string) func(service.TaskDetail) bool {
	return func(d service.TaskDetail) bool {
		got := d.State
		if d.Reason != "" {
			got += "/" + d.Reason
		}
		return got == want
	}
}

// stall fails a wait that saw no step. The message and the dump are
// reported first, so a collection that the package timeout cuts cannot lose
// them. Then each process this test recorded as a host, a fake agent or a
// bridge, and the groups they lead, gets SIGQUIT through the identity
// check: Go writes every goroutine's stack to the process's stderr,
// host.log and adapter.stderr, and the last failure shows them. The
// collection ends at stackWait or a second before the test's deadline.
func (e *env) stall(dir, format string, args ...any) {
	e.t.Helper()
	e.t.Errorf(format+"\njournal:\n%s", append(args, e.dump(dir))...)
	end := time.Now().Add(stackWait)
	if d, ok := e.t.Deadline(); ok && d.Add(-time.Second).Before(end) {
		end = d.Add(-time.Second)
	}
	quitOwned(e.owned, end)
	e.t.Fatalf("logs after SIGQUIT to the test's processes:\n%s", e.logs(dir))
}

// stackWait bounds a stall's stack collection: the identity reads, the
// signal and the wait for the processes to write their stacks and exit.
const stackWait = 5 * time.Second

// quitOwned sends SIGQUIT to the hosts, fake agents and bridges recorded in
// owned, and to the groups they lead, and waits until none of them still
// runs with its recorded identity. A record whose pid now has another
// identity was not signalled and is not waited for. Everything, ps included,
// ends at end.
func quitOwned(owned string, end time.Time) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		list, err := testenv.ReadOwned(owned)
		if err != nil {
			return
		}
		var procs []host.Proc
		var pids []int
		for _, o := range list {
			if o.Role == "host" || o.Role == "agent" || o.Role == "bridge" {
				procs, pids = append(procs, o.Proc), append(pids, o.PID)
			}
		}
		if _, err := host.SignalIdentified(procs, syscall.SIGQUIT, true); err != nil {
			return
		}
		for time.Now().Before(end) {
			now, err := host.Identify(pids...)
			if err != nil || !slices.ContainsFunc(now, func(n host.Proc) bool {
				return slices.ContainsFunc(procs, func(p host.Proc) bool { return p.PID == n.PID && p.PGID == n.PGID && p.Start == n.Start })
			}) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	t := time.NewTimer(time.Until(end))
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

func (e *env) dump(dir string) string {
	var b strings.Builder
	for _, r := range records(dir) {
		data := string(r.Data)
		if len(data) > 160 {
			data = data[:160]
		}
		fmt.Fprintf(&b, "%d %s t%d %s\n", r.Seq, r.Type, r.Turn, data)
	}
	return b.String() + e.logs(dir)
}

// logs is the host's and the fake agent's logs of a session directory.
func (e *env) logs(dir string) string {
	var b strings.Builder
	if log, err := os.ReadFile(filepath.Join(dir, "host.log")); err == nil {
		b.WriteString("host.log: " + string(log))
	}
	// The fake agent's prompts and the timed steps of its reports (the
	// bridge's own retries land in adapter.stderr).
	for _, name := range []string{"prompts.log", "trace.log"} {
		if log, err := os.ReadFile(filepath.Join(e.agent, name)); err == nil {
			b.WriteString("\n" + name + ": " + string(log))
		}
	}
	// A fake adapter's panic or runtime fatal error (exit status 2) lands
	// here, and after a stall the fake's and the bridge's stacks (stall).
	if log, err := os.ReadFile(filepath.Join(dir, "adapter.stderr")); err == nil {
		if len(log) > 64<<10 {
			log = log[len(log)-64<<10:]
		}
		b.WriteString("\nadapter.stderr: " + string(log))
	}
	return b.String()
}

func (e *env) notices() []service.Notice {
	e.t.Helper()
	n, err := e.svc.Notices(e.ctx, service.Agent, service.NoticesRequest{Originator: e.originator()})
	if err != nil {
		e.t.Fatal(err)
	}
	return n.Notices
}

func kinds(ns []service.Notice) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Kind)
	}
	return strings.Join(out, " ")
}

// prompts counts the prompts the fake agent received that contain text.
func (e *env) prompts(text string) int {
	b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
	return strings.Count(string(b), text)
}

// gitRepo makes dir a repository with one commit on main. Git runs with a
// fixed identity and no signing, so the user's configuration cannot interfere.
func gitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "README"}, {"commit", "-q", "-m", "init"}} {
		git(t, dir, args...)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pushLog records the driver's usage pushes and tiers.
type pushLog struct {
	mu    sync.Mutex
	list  []push
	tiers []string
}

// addTier records a tier as "provider account tier".
func (l *pushLog) addTier(provider, account, tier string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tiers = append(l.tiers, provider+" "+account+" "+tier)
}

func (l *pushLog) allTiers() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.tiers...)
}

type push struct {
	provider, account string
	limits            json.RawMessage
	at                time.Time
}

func (l *pushLog) add(provider, account string, limits json.RawMessage, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, push{provider, account, limits, at})
}

func (l *pushLog) all() []push {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]push(nil), l.list...)
}

// Here a workspace cleanup is held in its claim.
//
// Rule: a test environment's wait for executor.Run is bounded and names
// each goroutine Run still waits for. It must fail when a driver goroutine
// starts without its name (spawn not calling the running hook) and when
// shutdown waits without its bound (it would hang: here the guard fails the
// test). Every wait of this test is bounded.
func TestShutdownNamesWhatDidNotEnd(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	held, hold := make(chan string, 1), make(chan struct{})
	var once, released sync.Once
	release := func() { released.Do(func() { close(hold) }) }
	// Registered after newEnv's cleanup, so it runs first: an earlier
	// failure never leaves the claim held while the environment stops.
	t.Cleanup(release)
	e.beforeClaim = func(listed task.Workspace) {
		once.Do(func() {
			held <- listed.ID
			<-hold
		})
	}
	e.daemon()
	worker := e.delegate("fake:report work")
	e.wait(worker, "completed", state(task.Completed))
	if _, err := e.svc.Accept(e.ctx, service.Agent, worker.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, worker.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	id := testenv.Await(t, "a cleanup pass at the claim", 20*time.Second, held)
	var mu sync.Mutex
	var report string
	e.shutdownWait = 500 * time.Millisecond
	e.shutdownFailed = func(format string, args ...any) {
		mu.Lock()
		report = fmt.Sprintf(format, args...)
		mu.Unlock()
	}
	done, store := e.done, e.store
	// shutdown itself runs under a guard: one that waited without its
	// bound would fail here, not end the package.
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		e.shutdown()
	}()
	testenv.Await(t, "env.shutdown with its 500 ms bound", 30*time.Second, stopped, "cuejack/internal/executor")
	mu.Lock()
	got := report
	mu.Unlock()
	if !strings.Contains(got, "still running: workspace cleanup "+id) || !strings.Contains(got, "executor.(*driver).cleanup") {
		t.Errorf("report = %s", got)
	}
	release()
	testenv.Await(t, "the driver's Run after the release", 90*time.Second, done, "cuejack/internal/executor")
	store.Close()
}
