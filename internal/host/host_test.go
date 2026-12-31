package host_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/acp/acptest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/testenv"
)

const roleEnv = "CUEJACK_HOST_TEST_ROLE"

// plugins are the registry these tests pass.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, antigravity.Plugin{})

// The test binary re-executes itself as the fake agent, the bridge or the
// host, so tests spawn real processes without building other binaries.
func TestMain(m *testing.M) {
	role := os.Getenv(roleEnv)
	switch role {
	case "agent", "host", "sleeper":
		// Every process a test starts records itself while it is
		// certainly the test's own; cleanup signals only those.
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
	case "host":
		os.Exit(runHost())
	case "locker":
		os.Exit(testenv.HoldLock(filepath.Join(os.Args[len(os.Args)-1], "host.lock")))
	case "bridge-path":
		s, err := host.NewSpec("s", "/", host.Profile{})
		fmt.Print(s.Bridge.Command)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "watcher-git":
		// The file watcher's git. It outlives the watcher's own end (kill 0
		// at the adapter's exit), so only the host's stop ends it.
		signal.Ignore(syscall.SIGTERM)
		_ = os.WriteFile(os.Args[0]+".pid", []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "sleeper": // a hung ps
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "cutter":
		// Cuts the log it names and exits with 77 between the write and the
		// truncate.
		fmt.Fprintln(os.Stderr, host.CutLogExitAfterWrite(os.Args[len(os.Args)-1]))
		os.Exit(1)
	case "launcher":
		// Stands in for a test binary that starts a host and then dies,
		// as a package timeout kills it. It exits at EOF on stdin, whose
		// write end only the test holds, so it never outlives the test.
		dir := os.Args[len(os.Args)-1]
		if err := host.Launch(dir, []string{os.Args[0], "__host", "--dir", dir},
			append(os.Environ(), roleEnv+"=host")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("launched")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	testenv.Main(m)
}

func runHost() int {
	if at := os.Getenv("CUEJACK_TEST_CRASH_AT"); at != "" {
		host.SetCrashHook(func(typ string) {
			if typ == at {
				os.Exit(77)
			}
		})
	}
	if d, err := time.ParseDuration(os.Getenv("CUEJACK_TEST_WRITE_DELAY")); err == nil {
		host.SetWriteDelay(d)
	}
	if d, err := time.ParseDuration(os.Getenv("CUEJACK_TEST_TIMELINE_SYNC")); err == nil {
		host.SetTimelineSync(d)
	}
	// TYPE or TYPE:N: a power cut at the first, or the Nth, write of a
	// record of that type, before any sync of it.
	if at := os.Getenv("CUEJACK_TEST_POWER_CUT_AT"); at != "" {
		typ, nth, _ := strings.Cut(at, ":")
		left, _ := strconv.Atoi(nth)
		host.SetPowerCutHook(func(t string) bool {
			if t != typ {
				return false
			}
			left--
			return left <= 0
		})
	}
	// A barrier names a directory: the host writes <name>.wait there and
	// goes on once <name>.go exists (up to 30 s).
	barrierAt := func(dir, name string) func() {
		return func() {
			_ = os.WriteFile(filepath.Join(dir, name+".wait"), nil, 0o600)
			for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(dir, name+".go")); err == nil {
					return
				}
			}
		}
	}
	barrier := func(name string) func() { return barrierAt(os.Getenv("CUEJACK_TEST_BARRIER"), name) }
	if dir := os.Getenv("CUEJACK_TEST_START_BARRIER"); dir != "" {
		// A slow host start: the host waits before Run takes anything.
		barrierAt(dir, "start")()
	}
	if os.Getenv("CUEJACK_TEST_BARRIER") != "" {
		host.SetSleepCheckHook(barrier("sleep-check"))
		host.SetSleepWriteHook(barrier("sleep-write"))
		host.SetPermissionHook(barrier("permission"))
	}
	if trigger := os.Getenv("CUEJACK_TEST_ACCEPT_FAIL"); trigger != "" {
		host.SetListenHook(func(ln net.Listener) net.Listener { return &failingAccept{Listener: ln, trigger: trigger} })
	}
	if d, err := time.ParseDuration(os.Getenv("CUEJACK_TEST_READER_WAIT")); err == nil {
		host.SetReaderWait(d)
	}
	if d, err := time.ParseDuration(os.Getenv("CUEJACK_TEST_SETUP_TIMEOUT")); err == nil {
		host.SetSetupTimeout(d)
	}
	if d, err := time.ParseDuration(os.Getenv("CUEJACK_TEST_PS_TIMEOUT")); err == nil {
		host.SetPSTimeout(d)
	}
	if dir, opt, ok := testenv.DeleteHostArgs(); ok {
		// The delete-only host.
		ctx := testenv.DeleteHostContext()
		if os.Getenv(deleteCanceledEnv) == "1" {
			// The daemon's stop came before the delete reached the
			// harness (cleanup_antigravity_test.go).
			c, cancel := context.WithCancel(ctx)
			cancel()
			ctx = c
		}
		out, err := host.RunDelete(ctx, plugins, dir, opt)
		if err != nil {
			fmt.Fprintln(os.Stderr, "host:", err)
			return 1
		}
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	testenv.StopWithParent(stop, 20*time.Second) // never outlive the test binary
	dir := os.Args[len(os.Args)-1]
	if err := host.Run(ctx, plugins, dir); err != nil {
		fmt.Fprintln(os.Stderr, "host:", err)
		return 1
	}
	return 0
}

// failingAccept stands in for accept(2) failing with EMFILE: the first
// connection accepted after its trigger file exists is closed and Accept
// returns the error instead, once.
type failingAccept struct {
	net.Listener
	trigger string
	failed  bool
}

func (l *failingAccept) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil || l.failed {
		return c, err
	}
	if _, statErr := os.Stat(l.trigger); statErr == nil {
		l.failed = true
		c.Close()
		return nil, &net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept", syscall.EMFILE)}
	}
	return c, nil
}

type env struct {
	t     *testing.T
	root  string
	owned string // identities the test's processes recorded (testenv.Record)
	dir   string
	spec  host.Spec
	agent string
	bin   string
	extra []string
}

func newEnv(t *testing.T, edit func(*host.Spec)) *env {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "cj-host-")
	if err != nil {
		t.Fatal(err)
	}
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, root: root, owned: filepath.Join(root, "owned"), agent: filepath.Join(root, "agent"), bin: bin}
	for _, d := range []string{e.agent, filepath.Join(root, "work")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e.spec = host.Spec{
		Session: "s1", Incarnation: "inc_test", Cwd: filepath.Join(root, "work"),
		Profile: host.Profile{Name: "fake", Purpose: "fake agent", Adapter: host.AdapterCommand{
			Command: []string{bin}, Env: map[string]string{roleEnv: "agent", "FAKE_ACP_STATE": e.agent}}},
		Bridge:      harness.Bridge{Command: bin, Env: map[string]string{roleEnv: "bridge"}},
		DrainMillis: 300, RecoveryMillis: 1500, CancelMillis: 3000,
	}
	if edit != nil {
		edit(&e.spec)
	}
	if p := &e.spec.Profile; p.Provider == "claude" && p.Path == "" {
		p.Path = "/bin/sh" // the provider requires one; the fake adapter does not run it
	}
	if e.dir, err = host.Prepare(plugins, root, e.spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.cleanup)
	return e
}

// cleanup stops the test's hosts, so none starts another adapter, then
// every other process the test recorded, each only if its identity matches.
func (e *env) cleanup() {
	if err := testenv.StopHosts(e.owned, []string{e.dir}, 10*time.Second); err != nil {
		e.t.Errorf("cleanup: %v", err)
	}
	e.killOwned()
	os.RemoveAll(e.root)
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

func (e *env) start(extra ...string) {
	e.t.Helper()
	e.extra = extra
	envv := append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned)
	envv = append(envv, extra...)
	if err := host.Launch(e.dir, []string{e.bin, "__host", "--dir", e.dir}, envv); err != nil {
		e.t.Fatal(err)
	}
	e.eventually("host socket", func() bool { _, err := e.hello(); return err == nil })
}

func (e *env) socket() string { return filepath.Join(e.dir, host.SocketFile) }

func (e *env) call(method string, params, result any) error {
	l, err := host.Dial(e.socket())
	if err != nil {
		return err
	}
	defer l.Close()
	limit := 30 * time.Second
	if method == host.MethodPrompt {
		// A prompt may start an adapter and set up its session, which
		// the host bounds itself (setupTimeout, 2 min). Under -race at
		// load such a prompt ran past 30 s after the adapter had
		// started; the host's own bound, not the test's, ends a stall.
		limit = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return l.Call(ctx, method, params, result)
}

func (e *env) hello() (host.Hello, error) {
	var h host.Hello
	return h, e.call(host.MethodHello, struct{}{}, &h)
}

// approval reads one approval in full over the link.
func (e *env) approval(id string) host.ApprovalView {
	e.t.Helper()
	var a host.ApprovalView
	if err := e.call(host.MethodApproval, host.ApprovalParams{ApprovalID: id}, &a); err != nil {
		e.t.Fatalf("approval %s: %v", id, err)
	}
	return a
}

func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s; journal:\n%s", what, e.dump())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) phase(want ...string) host.TurnView {
	e.t.Helper()
	var v host.TurnView
	e.eventually("phase "+strings.Join(want, "|"), func() bool {
		h, err := e.hello()
		if err != nil || h.Turn == nil {
			return false
		}
		v = *h.Turn
		for _, w := range want {
			if v.Phase == w {
				return true
			}
		}
		return false
	})
	return v
}

// phaseAdvancing waits for a phase, as phase does, for a turn that journals
// in steps: it fails only when the journal head stays still for 20 s, not at
// a total. Under -race at load a flood of 1500 calls ran past 20 s while
// still journaling.
func (e *env) phaseAdvancing(want ...string) host.TurnView {
	e.t.Helper()
	var head int64
	for since := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if h, err := e.hello(); err == nil {
			if h.Head != head {
				head, since = h.Head, time.Now()
			}
			if h.Turn != nil && slices.Contains(want, h.Turn.Phase) {
				return *h.Turn
			}
		}
		if time.Since(since) > 20*time.Second {
			e.t.Fatalf("no journal record for 20s waiting for phase %s; journal:\n%s", strings.Join(want, "|"), e.dump())
		}
	}
}

// stopped waits until no process holds the session's ownership lock.
func (e *env) stopped() error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		running, err := host.Running(e.dir)
		if err != nil || !running {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the ownership lock of %s is still held after 10s", e.dir)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) waitStopped() {
	e.t.Helper()
	if err := e.stopped(); err != nil {
		e.t.Fatalf("%v; journal:\n%s", err, e.dump())
	}
}

func (e *env) killHost() {
	e.t.Helper()
	h, err := e.hello()
	if err != nil {
		e.t.Fatal(err)
	}
	e.signal(h.PID, syscall.SIGKILL)
	e.waitStopped()
}

func ctl(task, attempt string) host.Control {
	return host.Control{Incarnation: "inc_test", TaskID: task, AttemptID: attempt}
}

func (e *env) prompt(task, attempt, nonce, text string) (host.TurnView, error) {
	var v host.TurnView
	err := e.call(host.MethodPrompt, host.PromptParams{Control: ctl(task, attempt), Nonce: nonce, Text: text}, &v)
	return v, err
}

func (e *env) mustPrompt(task, attempt, nonce, text string) host.TurnView {
	e.t.Helper()
	v, err := e.prompt(task, attempt, nonce, text)
	if err != nil {
		e.t.Fatalf("prompt: %v\n%s", err, e.dump())
	}
	return v
}

func (e *env) records() []host.Record {
	rs, _, _ := host.ScanJournal(e.dir)
	return rs
}

func (e *env) count(typ string) int {
	n := 0
	for _, r := range e.records() {
		if r.Type == typ {
			n++
		}
	}
	return n
}

func (e *env) last(typ string) map[string]any {
	var out map[string]any
	for _, r := range e.records() {
		if r.Type == typ {
			out = map[string]any{}
			_ = json.Unmarshal(r.Data, &out)
		}
	}
	return out
}

func (e *env) dump() string {
	var b strings.Builder
	for _, r := range e.records() {
		fmt.Fprintf(&b, "%d %s t%d %s\n", r.Seq, r.Type, r.Turn, clipText(string(r.Data), 200))
	}
	if log, err := os.ReadFile(filepath.Join(e.dir, "host.log")); err == nil {
		b.WriteString("host.log: " + string(log))
	}
	// A fake adapter's panic or runtime fatal error (exit status 2) lands here.
	if log, err := os.ReadFile(filepath.Join(e.dir, "adapter.stderr")); err == nil {
		if len(log) > 16<<10 {
			log = log[len(log)-16<<10:]
		}
		b.WriteString("\nadapter.stderr: " + string(log))
	}
	return b.String()
}

// text is the whole journal, unclipped, for assertions.
func (e *env) text() string {
	b, _ := os.ReadFile(filepath.Join(e.dir, host.JournalFile))
	return string(b)
}

func clipText(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// promptsSent counts how often the fake agent received a prompt with nonce.
func (e *env) promptsSent(nonce string) int {
	b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
	return strings.Count(string(b), "Receipt nonce: "+nonce)
}

func rpcCode(err error) int {
	var r *acp.RPCError
	if errors.As(err, &r) {
		return r.Code
	}
	return 0
}

// A turn that reports through the bridge ends without idle; a turn without a
// report produces the idle observation. The prompt states the attempt id.
func TestPromptReportAndIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Effort = "high"
		s.Profile.AutoAllow = []string{"fake__cuejack__task_done"}
	})
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-report-1", "do it fake:report")
	v := e.phase(host.PhaseEnded)
	if v.ReportSeq == 0 || v.Idle {
		t.Fatalf("turn 1 = %+v\n%s", v, e.dump())
	}
	rep := e.last(host.RecReport)
	if rep["late"] != false || rep["report"].(map[string]any)["attemptId"] != "att-1" {
		t.Fatalf("report = %v", rep)
	}
	e.mustPrompt("task-2", "att-2", "nonce-plain-2", "just answer")
	v = e.phase(host.PhaseEnded)
	if !v.Idle || v.ReportSeq != 0 || v.StopReason != "end_turn" {
		t.Fatalf("turn 2 = %+v", v)
	}
	intent := e.last(host.RecPromptIntent)
	if sent := intent["sent"].(string); !strings.Contains(sent, "Cuejack attempt: att-2") || !strings.Contains(sent, "Receipt nonce: nonce-plain-2") {
		t.Fatalf("sent prompt = %q", sent)
	}
	if s := e.last(host.RecSettingsApplied); s["applied"].(map[string]any)["thought_level"] != "high" {
		t.Fatalf("settings = %v", s)
	}
	// A permission request whose tool name (not title) is listed in
	// autoAllow is allowed by policy.
	e.mustPrompt("task-3", "att-3", "nonce-permit-3", "fake:report-permit")
	v = e.phase(host.PhaseEnded)
	if v.ReportSeq == 0 || e.last(host.RecApprovalDecided)["by"] != "policy" {
		t.Fatalf("turn 3 = %+v\n%s", v, e.dump())
	}
}

// A profile setting the adapter does not offer is an explicit error.
func TestUnsupportedSettingFailsExplicitly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Model = "not-offered" })
	e.start()
	_, err := e.prompt("task-1", "att-1", "nonce-model-1", "hi")
	if rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), `the session does not offer model "not-offered"`) {
		t.Fatalf("err = %v", err)
	}
	if e.count(host.RecPromptIntent) != 0 {
		t.Fatal("prompt intent recorded although the session could not start")
	}
	// ACP settings are not transactional: the failed setup records what
	// holds, what is unmet, and the error; nothing is rolled back.
	rec := e.last(host.RecSettingsApplied)
	if rec["error"] == nil || fmt.Sprint(rec["unmet"]) != "[model]" || fmt.Sprint(rec["applied"]) != "map[mode:default model:fake-a thought_level:low]" ||
		!strings.Contains(err.Error(), `model "not-offered" unmet`) {
		t.Fatalf("settings record = %v (%v)", rec, err)
	}
	// A failed setup is no state to restore: the next adapter tries again.
	if _, err := e.prompt("task-1", "att-1", "nonce-model-1", "hi"); rpcCode(err) != host.CodeUnavailable {
		t.Fatalf("again: %v", err)
	}
}

// A new nonce is refused before its intent when the session's directory is
// gone (a context worktree deleted); a recorded nonce still returns its turn.
func TestPromptRefusedWithoutCwd(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	first := e.mustPrompt("task-1", "att-1", "nonce-cwd-1", "hello")
	e.phase(host.PhaseEnded)
	if err := os.RemoveAll(e.spec.Cwd); err != nil {
		t.Fatal(err)
	}
	if _, err := e.prompt("task-2", "att-2", "nonce-cwd-2", "hello"); rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), "working directory") {
		t.Fatalf("new nonce without a cwd: %v", err)
	}
	if e.count(host.RecPromptIntent) != 1 {
		t.Fatal("an intent was recorded for the refused prompt")
	}
	if again, err := e.prompt("task-1", "att-1", "nonce-cwd-1", "hello"); err != nil || again.Turn != first.Turn {
		t.Fatalf("recorded nonce = %+v %v", again, err)
	}
}

func TestDuplicatePromptReturnsOriginal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	first := e.mustPrompt("task-1", "att-1", "nonce-dup-1", "hello")
	e.phase(host.PhaseEnded)
	// A repeat whose files note says more is the same prompt.
	var noted host.TurnView
	if err := e.call(host.MethodPrompt, host.PromptParams{Control: ctl("task-1", "att-1"), Nonce: "nonce-dup-1", Text: "hello", FilesNote: "gone"}, &noted); err != nil || noted.Turn != first.Turn {
		t.Fatalf("repeat with a note = %+v %v", noted, err)
	}
	again := e.mustPrompt("task-1", "att-1", "nonce-dup-1", "hello")
	if again.Turn != first.Turn || again.Phase != host.PhaseEnded {
		t.Fatalf("repeat = %+v", again)
	}
	if _, err := e.prompt("task-1", "att-1", "nonce-dup-1", "changed"); rpcCode(err) != host.CodeConflict {
		t.Fatalf("changed text: %v", err)
	}
	if _, err := e.prompt("task-1", "att-1", "nonce-dup-2", "hello"); rpcCode(err) != host.CodeConflict {
		t.Fatalf("reused attempt: %v", err)
	}
	if n := e.promptsSent("nonce-dup-1"); n != 1 {
		t.Fatalf("prompt sent %d times", n)
	}
}

func TestStaleControlsRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	if _, err := e.call2(host.MethodPrompt, host.PromptParams{Control: host.Control{Incarnation: "inc_old", TaskID: "t", AttemptID: "a"}, Nonce: "nonce-stale-0", Text: "x"}); rpcCode(err) != host.CodeStale {
		t.Fatalf("old incarnation: %v", err)
	}
	e.mustPrompt("task-1", "att-1", "nonce-stale-1", "fake:permit")
	e.eventually("approval", func() bool { h, _ := e.hello(); return len(h.Approvals) == 1 })
	for name, c := range map[string]host.Control{"other attempt": ctl("task-1", "att-9"), "other task": ctl("task-9", "att-1"), "old incarnation": {Incarnation: "inc_old", TaskID: "task-1", AttemptID: "att-1"}} {
		// An unknown attempt without its nonce cannot even be cancelled before
		// receipt; either way nothing acts.
		if _, err := e.call2(host.MethodCancel, c); rpcCode(err) != host.CodeStale && rpcCode(err) != acp.CodeInvalidParams {
			t.Fatalf("cancel %s: %v", name, err)
		}
		if _, err := e.call2(host.MethodDecide, host.DecideParams{Control: c, ApprovalID: "apr_1", OptionID: "allow"}); rpcCode(err) != host.CodeStale {
			t.Fatalf("decide %s: %v", name, err)
		}
		if _, err := e.call2(host.MethodClose, c); rpcCode(err) != host.CodeStale && rpcCode(err) != host.CodeBusy {
			t.Fatalf("close %s: %v", name, err)
		}
	}
	for name, r := range map[string]host.Report{"missing attempt": {Outcome: "succeeded", Summary: "x"}, "unknown attempt": {AttemptID: "att-9", Outcome: "succeeded", Summary: "x"},
		"long list item": {AttemptID: "att-1", Outcome: "succeeded", Summary: "x", Checks: []string{strings.Repeat("c", 1<<10+1)}}} {
		if _, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: r}); rpcCode(err) != host.CodeRejected {
			t.Fatalf("report %s: %v", name, err)
		}
	}
	if h, _ := e.hello(); e.approval("apr_1").State != "pending" || h.Turn.Phase != host.PhaseRunning {
		t.Fatalf("a stale control acted: %+v", h)
	}
	if _, err := e.call2(host.MethodDecide, host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: "apr_1", OptionID: "reject"}); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	// A control for a finished turn is stale once another turn runs.
	e.mustPrompt("task-2", "att-2", "nonce-stale-2", "fake:slow")
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); rpcCode(err) != host.CodeStale {
		t.Fatalf("cancel of an earlier task: %v", err)
	}
	if v := e.phase(host.PhaseRunning); v.AttemptID != "att-2" {
		t.Fatalf("turn = %+v", v)
	}
}

func (e *env) call2(method string, params any) (json.RawMessage, error) {
	var out json.RawMessage
	err := e.call(method, params, &out)
	return out, err
}

// The approval stays held by the host while no daemon link is connected.
func TestApprovalHeldAcrossLinkDisconnect(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	l, err := host.Dial(e.socket())
	if err != nil {
		t.Fatal(err)
	}
	var v host.TurnView
	if err := l.Call(context.Background(), host.MethodPrompt, host.PromptParams{Control: ctl("task-1", "att-1"), Nonce: "nonce-held-1", Text: "fake:permit"}, &v); err != nil {
		t.Fatal(err)
	}
	l.Close()
	e.eventually("approval", func() bool { h, _ := e.hello(); return len(h.Approvals) == 1 })
	time.Sleep(300 * time.Millisecond)
	h, _ := e.hello()
	if e.approval("apr_1").State != "pending" || h.Turn.Phase != host.PhaseRunning {
		t.Fatalf("after disconnect: %+v", h)
	}
	d := host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: "apr_1", OptionID: "allow"}
	if _, err := e.call2(host.MethodDecide, d); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if _, err := e.call2(host.MethodDecide, d); err != nil {
		t.Fatalf("repeated decision: %v", err)
	}
	d.OptionID = "reject"
	if _, err := e.call2(host.MethodDecide, d); rpcCode(err) != host.CodeConflict {
		t.Fatalf("changed decision: %v", err)
	}
	if !strings.Contains(e.text(), "permission allowed") {
		t.Fatalf("decision did not reach the agent:\n%s", e.dump())
	}
}

// Cancel answers held approvals cancelled, and the turn needs stop evidence.
func TestCancelWithPendingApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-cpa-1", "fake:permit")
	e.eventually("approval", func() bool { h, _ := e.hello(); return len(h.Approvals) == 1 })
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	v := e.phase(host.PhaseCancelled)
	if v.StopReason != "cancelled" || v.Idle {
		t.Fatalf("turn = %+v", v)
	}
	if d := e.last(host.RecApprovalDecided); d["by"] != "cancel" || d["outcome"] != "cancelled" {
		t.Fatalf("decision = %v", d)
	}
	if e.count(host.RecStopEvidence) != 1 {
		t.Fatalf("no stop evidence:\n%s", e.dump())
	}
	// The next turn starts a fresh adapter that loads the session.
	e.mustPrompt("task-2", "att-2", "nonce-cpa-2", "next")
	e.phase(host.PhaseEnded)
	if e.last(host.RecSessionLoaded)["purpose"] != "resume" {
		t.Fatalf("no resume load:\n%s", e.dump())
	}
}

// The adapter forces a cancelled stop while work continues; its late report
// is attributed by attempt id within the drain window, and the turn counts
// as stopped only after the adapter group is gone. A slow ps does not delay
// the journaled end of a cancelled turn past the report: only idle lists the
// background processes.
func TestLateReportAfterForcedCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.DrainMillis = 1500 })
	psDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte("#!/bin/sh\nsleep 0.5\nexec /bin/ps \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	e.mustPrompt("task-1", "att-1", "nonce-force-1", "fake:force-cancel fake:late=50")
	e.phase(host.PhaseRunning)
	e.eventually("work started", func() bool { return strings.Contains(e.text(), "working") })
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseDraining)
	v := e.phase(host.PhaseCancelled)
	rep := e.last(host.RecReport)
	if v.ReportSeq == 0 || rep["late"] != true {
		t.Fatalf("late report missing: %+v\n%s", v, e.dump())
	}
	var endSeq, reportSeq, evidenceSeq int64
	for _, r := range e.records() {
		switch r.Type {
		case host.RecTurnEnd:
			endSeq = r.Seq
		case host.RecReport:
			reportSeq = r.Seq
		case host.RecStopEvidence:
			evidenceSeq = r.Seq
		}
	}
	if !(endSeq < reportSeq && reportSeq < evidenceSeq) {
		t.Fatalf("order end=%d report=%d evidence=%d", endSeq, reportSeq, evidenceSeq)
	}
	if e.count(host.RecIdle) != 0 {
		t.Fatal("a cancelled turn produced idle")
	}
}

// Host death mid-turn: the restarted host finds the adapter group gone,
// loads the session, finds the nonce and hands over the partial activity.
func TestRestartRecoveryFindsNonce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-restart-1", "fake:slow")
	e.phase(host.PhaseRunning)
	// The agent persists the prompt before logging it; killing earlier would
	// rightly leave the turn uncertain.
	e.eventually("prompt persisted", func() bool { return e.promptsSent("nonce-restart-1") == 1 })
	e.killHost()
	e.start()
	v := e.phase(host.PhaseInterrupted)
	rec := e.last(host.RecRecovery)
	if rec["nonceFound"] != true || rec["terminated"] != true {
		t.Fatalf("recovery = %v", rec)
	}
	if n := e.promptsSent("nonce-restart-1"); n != 1 {
		t.Fatalf("prompt sent %d times", n)
	}
	if v.Idle {
		t.Fatal("interrupted turn reported idle")
	}
	e.mustPrompt("task-2", "att-2", "nonce-restart-2", "next")
	e.phase(host.PhaseEnded)
}

func TestLaunchOwnsSessionAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	gate := filepath.Join(e.root, "gate")
	if err := os.Mkdir(gate, 0o700); err != nil {
		t.Fatal(err)
	}
	envv := append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned, "CUEJACK_TEST_START_BARRIER="+gate)
	if err := host.Launch(e.dir, []string{e.bin, "__host", "--dir", e.dir}, envv); err != nil {
		t.Fatal(err)
	}
	e.eventually("host held at its start", func() bool {
		_, err := os.Stat(filepath.Join(gate, "start.wait"))
		return err == nil
	})
	if running, err := host.Running(e.dir); err != nil || !running {
		t.Fatalf("Running while the launched host starts = %v %v, want true", running, err)
	}
	if err := host.Launch(e.dir, []string{e.bin, "__host", "--dir", e.dir}, envv); !errors.Is(err, host.ErrHostRunning) {
		t.Fatalf("second launch while the first host starts = %v, want ErrHostRunning", err)
	}
	if err := os.WriteFile(filepath.Join(gate, "start.go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("host socket", func() bool { _, err := e.hello(); return err == nil })
	owned, err := testenv.ReadOwned(e.owned)
	if err != nil {
		t.Fatal(err)
	}
	hosts := 0
	for _, o := range owned {
		if o.Role == "host" {
			hosts++
		}
	}
	if hosts != 1 {
		t.Fatalf("%d host starts for one session start", hosts)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "host.log")); strings.Contains(string(b), "another host owns") {
		t.Fatalf("host.log: %s", b)
	}
}

func TestAcceptFailureEndsHost(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	trigger := filepath.Join(e.root, "accept-fail")
	e.start("CUEJACK_TEST_ACCEPT_FAIL=" + trigger)
	e.mustPrompt("task-1", "att-1", "nonce-accept-1", "fake:slow")
	e.phase(host.PhaseRunning)
	e.eventually("prompt persisted", func() bool { return e.promptsSent("nonce-accept-1") == 1 })
	if err := os.WriteFile(trigger, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.hello(); err == nil {
		t.Fatal("hello answered over the failed accept")
	}
	e.waitStopped()
	if b, _ := os.ReadFile(filepath.Join(e.dir, "host.log")); !strings.Contains(string(b), "host: the link stopped accepting connections: accept unix: accept: too many open files") {
		t.Fatalf("host.log does not say why:\n%s", b)
	}
	if n := e.count(host.RecHostStopped); n != 0 {
		t.Fatalf("the crash-like end journaled %d host_stopped records", n)
	}
	e.start()
	e.phase(host.PhaseInterrupted)
	if n := e.promptsSent("nonce-accept-1"); n != 1 {
		t.Fatalf("prompt sent %d times", n)
	}
}

// Host death after the intent but before the prompt reached the adapter: the
// nonce is missing from history, so the attempt is uncertain and blocks.
func TestRestartRecoveryWithoutNonce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("CUEJACK_TEST_CRASH_AT=" + host.RecPromptIntent)
	if _, err := e.prompt("task-1", "att-1", "nonce-missing-1", "hello"); err == nil || !strings.HasPrefix(err.Error(), "the link to the host closed before it answered: acp: peer disconnected: EOF") {
		t.Fatalf("prompt over the crashed host: %v", err)
	}
	e.waitStopped()
	e.start()
	e.phase(host.PhaseUncertain)
	if rec := e.last(host.RecRecovery); rec["nonceFound"] != false {
		t.Fatalf("recovery = %v", rec)
	}
	if e.promptsSent("nonce-missing-1") != 0 {
		t.Fatal("recovery sent the prompt")
	}
	if _, err := e.prompt("task-2", "att-2", "nonce-missing-2", "next"); rpcCode(err) != host.CodeBlocked {
		t.Fatalf("next prompt: %v", err)
	}
	if h, _ := e.hello(); !h.Blocked {
		t.Fatal("hello does not report the block")
	}
}

// Owner resolution unblocks an uncertain turn on the owner's word. It names
// the uncertain turn, needs a reason, repeats idempotently and survives a
// restart; the next prompt then starts a fresh adapter.
func TestOwnerResolutionUnblocksUncertainTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-resolve-0", "hello")
	e.phase(host.PhaseEnded)
	resolve := func(task, attempt, reason string) (host.TurnView, error) {
		var v host.TurnView
		err := e.call(host.MethodResolve, host.ResolveParams{Control: ctl(task, attempt), Reason: reason}, &v)
		return v, err
	}
	if _, err := resolve("task-1", "att-1", "verified"); rpcCode(err) != host.CodeConflict {
		t.Fatalf("resolve of an ended turn: %v", err)
	}
	e.mustPrompt("task-2", "att-2", "nonce-resolve-1", "fake:crash-early")
	e.phase(host.PhaseUncertain)
	if _, err := resolve("task-1", "att-1", "verified"); rpcCode(err) != host.CodeStale {
		t.Fatalf("resolve of another turn: %v", err)
	}
	if _, err := resolve("task-2", "att-2", " "); rpcCode(err) != acp.CodeInvalidParams {
		t.Fatalf("resolve without a reason: %v", err)
	}
	for i := 0; i < 2; i++ {
		if v, err := resolve("task-2", "att-2", "owner checked the process table"); err != nil || v.Phase != host.PhaseResolved {
			t.Fatalf("resolve %d: %+v %v", i, v, err)
		}
	}
	if n := e.count(host.RecResolved); n != 1 {
		t.Fatalf("resolved records = %d", n)
	}
	e.killHost()
	e.start()
	if h, _ := e.hello(); h.Blocked || h.Turn.Phase != host.PhaseResolved {
		t.Fatalf("hello after restart = %+v", h)
	}
	e.mustPrompt("task-3", "att-3", "nonce-resolve-2", "next")
	e.phase(host.PhaseEnded)
	if e.promptsSent("nonce-resolve-1") != 0 {
		t.Fatal("resolution resent the uncertain prompt")
	}
}

// A cancel for a prompt the host never received records cancellation evidence
// by attempt and nonce; the prompt is then refused, also after a restart, and
// never reaches the adapter. A received prompt's cancel acts on its own turn only.
func TestCancelBeforeReceiptNeverSends(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	cancel := func(task, attempt, nonce string) (host.TurnView, error) {
		var v host.TurnView
		err := e.call(host.MethodCancel, host.CancelParams{Control: ctl(task, attempt), Nonce: nonce}, &v)
		return v, err
	}
	for i := 0; i < 2; i++ {
		if v, err := cancel("task-1", "att-1", "nonce-never-1"); err != nil || v.Phase != host.PhaseNeverSent {
			t.Fatalf("cancel before receipt %d: %+v %v", i, v, err)
		}
	}
	if _, err := cancel("task-1", "att-1", "nonce-other-1"); rpcCode(err) != host.CodeConflict {
		t.Fatalf("cancel with another nonce: %v", err)
	}
	if _, err := e.prompt("task-1", "att-1", "nonce-never-1", "fake:report"); rpcCode(err) != host.CodeCancelled {
		t.Fatalf("prompt after cancel: %v", err)
	}
	e.killHost()
	e.start()
	if _, err := e.prompt("task-1", "att-2", "nonce-never-1", "fake:report"); rpcCode(err) != host.CodeCancelled {
		t.Fatalf("cancelled nonce after restart: %v", err)
	}
	if e.promptsSent("nonce-never-1") != 0 || e.count(host.RecPromptIntent) != 0 || e.count(host.RecPromptCancelled) != 1 {
		t.Fatalf("the cancelled prompt was sent:\n%s", e.dump())
	}
	// A received prompt: cancel names its turn, and an earlier turn is left alone.
	e.mustPrompt("task-2", "att-3", "nonce-recv-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustPrompt("task-3", "att-4", "nonce-recv-2", "fake:slow")
	if _, err := cancel("task-2", "att-3", "nonce-recv-1"); rpcCode(err) != host.CodeStale {
		t.Fatalf("cancel of an earlier turn: %v", err)
	}
	if e.count(host.RecCancelRequested) != 0 {
		t.Fatal("cancel of an earlier turn acted on the running one")
	}
	if _, err := cancel("task-3", "att-4", "nonce-recv-2"); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseCancelled)
}

// Resolve requires the uncertain turn's execution processes to be gone: while
// the orphaned adapter group lives it conflicts and the turn keeps blocking.
func TestResolveNeedsExecutionGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 300 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-linger-r", "fake:slow fake:linger")
	e.phase(host.PhaseRunning)
	// As in TestOrphanAdapterGroupKeepsTurnUncertain: a host killed before
	// the adapter read the prompt leaves no orphan, so recovery proves
	// termination and the first resolve correctly succeeds.
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-linger-r") == 1 })
	e.killHost()
	e.start()
	e.phase(host.PhaseUncertain)
	resolve := func() error {
		var v host.TurnView
		return e.call(host.MethodResolve, host.ResolveParams{Control: ctl("task-1", "att-1"), Reason: "owner says stopped"}, &v)
	}
	if err := resolve(); rpcCode(err) != host.CodeConflict || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("resolve with a live adapter: %v", err)
	}
	// Visible live processes are refused even with the owner's assertion.
	var v host.TurnView
	if err := e.call(host.MethodResolve, host.ResolveParams{Control: ctl("task-1", "att-1"), Reason: "trust me", ConfirmStopped: true}, &v); rpcCode(err) != host.CodeConflict {
		t.Fatalf("asserted resolve with a live adapter: %v", err)
	}
	if h, _ := e.hello(); !h.Blocked || e.count(host.RecResolved) != 0 {
		t.Fatal("a refused resolve unblocked the session")
	}
	e.killOwned("agent")
	e.eventually("resolve after the adapter is gone", func() bool { return resolve() == nil })
	if rec := e.last(host.RecResolved); rec["basis"] != host.BasisVerified {
		t.Fatalf("resolved = %v", rec)
	}
	if h, _ := e.hello(); h.Blocked || h.Turn.Phase != host.PhaseResolved {
		t.Fatalf("hello = %+v", h)
	}
}

// A visible recorded process refuses resolution, also with the owner's
// assertion, when another recorded process cannot be read: each process is
// judged alone, also when ps exits 1 after valid rows.
func TestResolveRefusesVisibleBesideUnreadable(t *testing.T) {
	for _, status := range []int{0, 1} {
		t.Run(fmt.Sprintf("ps exit %d", status), func(t *testing.T) { hostResolveVisibleBesideUnreadable(t, status) })
	}
}

func hostResolveVisibleBesideUnreadable(t *testing.T, status int) {
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 300 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-mixed-1", "fake:escape")
	escaped := e.waitPID("escape.pid")
	e.eventually("escaped child journaled", func() bool {
		b, _ := os.ReadFile(filepath.Join(e.dir, host.JournalFile))
		return strings.Contains(string(b), fmt.Sprintf(`"pid":%d,`, escaped))
	})
	e.killHost()
	// The adapter's group goes; its escaped child stays visible. Another
	// recorded process runs that ps will not list.
	group := int(e.last(host.RecAdapterStarted)["pgid"].(float64))
	e.killOwned("agent")
	e.eventually("adapter group gone", func() bool { return syscall.Kill(-group, 0) == syscall.ESRCH })
	hidden, _ := sleeper(t)
	j, _, err := host.OpenJournal(filepath.Join(e.dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(host.RecAdapterProcesses, 0, map[string]any{"adapterPid": group, "procs": []host.Proc{hidden}}); err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
	j.Close()
	e.start("PATH=" + hidePS(t, hidden.PID, status) + ":/usr/bin:/bin")
	e.phase(host.PhaseUncertain)
	var v host.TurnView
	err = e.call(host.MethodResolve, host.ResolveParams{Control: ctl("task-1", "att-1"), Reason: "trust me", ConfirmStopped: true}, &v)
	if rpcCode(err) != host.CodeConflict || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("asserted resolve with a visible escaped child: %v", err)
	}
	if e.count(host.RecResolved) != 0 {
		t.Fatal("the turn was resolved")
	}
}

// hidePS puts a ps on PATH that leaves pid out of its listing, as procps
// does with a /proc entry it cannot read, and exits with status.
func hidePS(t *testing.T, pid, status int) string {
	t.Helper()
	dir := t.TempDir()
	stub := fmt.Sprintf("#!/bin/sh\n/bin/ps \"$@\" | /usr/bin/grep -v '^ *%d '\nexit %d\n", pid, status)
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// sleeper starts a /bin/sleep this test owns and returns its identity and
// a stop that kills and reaps it.
func sleeper(t *testing.T) (host.Proc, func()) {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { cmd.Process.Kill(); cmd.Wait() }
	t.Cleanup(stop)
	ids, err := host.Identify(cmd.Process.Pid)
	if err != nil || len(ids) != 1 {
		t.Fatalf("identify sleeper: %v", err)
	}
	return ids[0], stop
}

// A stop whose process listing failed is unverifiable. An
// escaped child in its own group survives the adapter; the empty snapshot
// proves nothing, so resolve conflicts until the owner asserts the stop, which
// is journaled as owner evidence.
func TestUnverifiableStopNeedsOwnerAssertion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.DrainMillis = 100 })
	psDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	e.mustPrompt("task-1", "att-1", "nonce-unver-1", "fake:escape")
	pid := e.waitPID("escape.pid")
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseUncertain)
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the escaped child did not survive")
	}
	resolve := func(confirm bool) error {
		var v host.TurnView
		return e.call(host.MethodResolve, host.ResolveParams{Control: ctl("task-1", "att-1"), Reason: "owner killed the escaped child", ConfirmStopped: confirm}, &v)
	}
	if err := resolve(false); rpcCode(err) != host.CodeConflict || !strings.Contains(err.Error(), "unverifiable") {
		t.Fatalf("resolve of an unverifiable stop: %v", err)
	}
	// The flag survives a restart: it is replayed from the journal.
	e.killHost()
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	if err := resolve(false); rpcCode(err) != host.CodeConflict {
		t.Fatalf("resolve after restart: %v", err)
	}
	if h, _ := e.hello(); !h.Blocked {
		t.Fatal("a refused resolve unblocked the session")
	}
	e.signal(pid, syscall.SIGKILL)
	if err := resolve(true); err != nil {
		t.Fatalf("owner-asserted resolve: %v", err)
	}
	if rec := e.last(host.RecResolved); rec["basis"] != host.BasisOwnerAsserted || rec["reason"] != "owner killed the escaped child" {
		t.Fatalf("resolved = %v", rec)
	}
}

// An adapter crash mid-turn is recovered by the live host like a restart.
func TestAdapterCrashIsInterruptedWithPartialActivity(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:crash")
	v := e.phase(host.PhaseInterrupted)
	if !strings.Contains(strings.Join(v.Activity, "\n"), "partial before crash") {
		t.Fatalf("activity = %v", v.Activity)
	}
	if rec := e.last(host.RecRecovery); !strings.Contains(fmt.Sprint(rec["activity"]), "partial before crash") {
		t.Fatalf("recovery record lacks partial activity: %v", rec)
	}
	e.mustPrompt("task-2", "att-2", "nonce-crash-2", "fake:crash-early")
	e.phase(host.PhaseUncertain)
}

// An adapter group that outlives its host keeps the turn uncertain, and the
// new host starts no second adapter on the session.
func TestOrphanAdapterGroupKeepsTurnUncertain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 300 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-orphan-1", "fake:slow fake:linger")
	e.phase(host.PhaseRunning)
	// The prompt write is asynchronous: a host killed before the adapter
	// read it leaves an adapter that exits at stdin EOF, not an orphan.
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-orphan-1") == 1 })
	e.killHost()
	e.start()
	e.phase(host.PhaseUncertain)
	if rec := e.last(host.RecRecovery); rec["terminated"] != false {
		t.Fatalf("recovery = %v", rec)
	}
	if n := e.count(host.RecAdapterStarted); n != 1 {
		t.Fatalf("adapters started = %d", n)
	}
}

// Between turns too, a new adapter never opens the session while the
// previous adapter's group survives its host.
func TestOrphanAdapterGroupBlocksNextAdapter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 300 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-linger-1", "hi fake:linger")
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start()
	_, err := e.prompt("task-2", "att-2", "nonce-linger-2", "next")
	if rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), "could not be attributed") || strings.Contains(err.Error(), "End ") {
		t.Fatalf("prompt = %v", err)
	}
	if n := e.count(host.RecAdapterStarted); n != 1 {
		t.Fatalf("adapters started = %d", n)
	}
}

// A slow journal slows the adapter stream; nothing disconnects or drops, and
// message text is coalesced into few records.
func TestSlowJournalAppliesBackpressure(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("CUEJACK_TEST_WRITE_DELAY=1ms")
	start := time.Now()
	e.mustPrompt("task-1", "att-1", "nonce-flood-1", "fake:calls=1500")
	if v := e.phaseAdvancing(host.PhaseEnded); v.StopReason != "end_turn" {
		t.Fatalf("turn = %+v", v)
	}
	if n := e.count(host.RecActivity); n < 1500 {
		t.Fatalf("activity records = %d, want every tool call", n)
	}
	if time.Since(start) < 1500*time.Millisecond {
		t.Fatal("the journal was not the bottleneck")
	}
	before, flood := e.count(host.RecActivity), time.Now()
	e.mustPrompt("task-2", "att-2", "nonce-flood-2", "fake:flood=3000")
	if v := e.phaseAdvancing(host.PhaseEnded); v.Turn != 2 || v.StopReason != "end_turn" {
		t.Fatalf("turn = %+v", v)
	}
	// Buffered text is journaled at 4 KiB and on the host's 200 ms tick:
	// the 3000 chunks (about 32 KB) take at most a record per 4 KiB and
	// one per tick the flood ran, plus the turn end's. A flood slowed by
	// load runs more ticks; a fixed bound failed it at load 150 (-race).
	text := 0
	for i := range 3000 {
		text += len(fmt.Sprintf("chunk %d\n", i))
	}
	limit := text/(4<<10) + int(time.Since(flood)/(200*time.Millisecond)) + 3
	if n := e.count(host.RecActivity) - before; n > limit {
		t.Fatalf("text not coalesced: %d records for 3000 chunks, at most %d", n, limit)
	}
	if e.count(host.RecAdapterExited) != 0 {
		t.Fatal("adapter connection was lost")
	}
}

func TestUnknownKindsJournaledVerbatim(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-unknown-1", "fake:unknown")
	e.phase(host.PhaseEnded)
	found := map[string]string{}
	for _, r := range e.records() {
		if r.Type == host.RecActivity {
			var a struct {
				Kind string          `json:"kind"`
				Raw  json.RawMessage `json:"raw"`
				Text string          `json:"text"`
			}
			_ = json.Unmarshal(r.Data, &a)
			if len(a.Raw) > 0 {
				found[a.Kind] = string(a.Raw)
			}
		}
	}
	if found["future_kind"] != `{"payload":{"nested":[1,2]},"sessionUpdate":"future_kind"}` {
		t.Fatalf("future_kind = %q", found["future_kind"])
	}
	if !strings.Contains(found["compaction_update"], `"compactionId":"c1"`) || !strings.Contains(found["agent_message_chunk"], "future_block") {
		t.Fatalf("activity = %v", found)
	}
}

func TestCloseRefusedWhileActive(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-close-1", "fake:slow")
	e.phase(host.PhaseRunning)
	if _, err := e.call2(host.MethodClose, ctl("task-1", "att-1")); rpcCode(err) != host.CodeBusy {
		t.Fatalf("close while running: %v", err)
	}
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseCancelled)
	if _, err := e.call2(host.MethodClose, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	if running, _ := host.Running(e.dir); running {
		t.Fatal("host still running after close")
	}
	// A closed session never starts again, and its relaunch says why.
	if err := host.Launch(e.dir, []string{e.bin, "__host", "--dir", e.dir}, append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned)); err != nil {
		t.Fatal(err)
	}
	e.eventually("closed relaunch logged", func() bool {
		b, _ := os.ReadFile(filepath.Join(e.dir, "host.log"))
		return strings.Contains(string(b), "host: the session is closed")
	})
	e.waitStopped()
	if _, err := os.Stat(e.socket()); err == nil {
		t.Fatal("closed session served again")
	}
}

// A relaunch while the previous owner still holds the lock never no-ops
// silently: Launch reports it, and a host started anyway exits non-zero,
// says why and journals nothing. Once the lock is free the relaunch works.
func TestRelaunchWhileOwnerExiting(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	locker := exec.Command(e.bin, e.dir)
	locker.Env = append(os.Environ(), roleEnv+"=locker")
	stdin, err := locker.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := locker.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	locker.Stderr = os.Stderr
	if err := locker.Start(); err != nil {
		t.Fatal(err)
	}
	defer locker.Process.Kill()
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "locked\n" {
		t.Fatalf("locker: %q %v", line, err)
	}

	err = host.Launch(e.dir, []string{e.bin, "__host", "--dir", e.dir}, append(os.Environ(), roleEnv+"=host"))
	if !errors.Is(err, host.ErrHostRunning) {
		t.Fatalf("launch while the lock is held = %v, want ErrHostRunning", err)
	}
	h := exec.Command(e.bin, "__host", "--dir", e.dir)
	h.Env = append(os.Environ(), roleEnv+"=host")
	msg, err := h.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(msg), "another host owns the session directory") {
		t.Fatalf("host without ownership: %v %q", err, msg)
	}
	if n := e.count(host.RecHostStarted); n != 0 {
		t.Fatalf("host_started written %d times without ownership", n)
	}

	stdin.Close()
	if err := locker.Wait(); err != nil {
		t.Fatal(err)
	}
	e.start()
	if n := e.count(host.RecHostStarted); n != 1 {
		t.Fatalf("host_started = %d after the lock was released", n)
	}
}

// The ownership probe holds the lock only while it runs, even while the
// process forks: a child forked during the probe must not keep the lock.
func TestRunningProbeDoesNotLeakLockIntoForks(t *testing.T) {
	dir := t.TempDir()
	// A bounded number of forks keeps pid churn low under the full suite.
	forks := make(chan struct{}, 400)
	for range cap(forks) {
		forks <- struct{}{}
	}
	close(forks)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range forks {
				_ = exec.Command("/usr/bin/true").Run()
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	held, probes := 0, 0
	for forking := true; forking; probes++ {
		select {
		case <-done:
			forking = false
		default:
		}
		running, err := host.Running(dir)
		if err != nil {
			t.Fatal(err)
		}
		if running {
			held++
		}
	}
	if held != 0 {
		t.Fatalf("%d of %d probes found the lock held by a child forked during an earlier probe", held, probes)
	}
}

// crashCase drives the host to one durable record type, crashes it there,
// restarts it, and checks the recovery invariants.
type crashCase struct {
	drive func(e *env) // reaches the record; the host exits during it
	after func(e *env) // assertions after restart
}

// notCrashPoints are record types without a crash case, with the reason.
var notCrashPoints = map[string]string{
	host.RecActivity:          "a timeline record: it waits for a sync (journal.R9); covered by later crash points and TestPowerCutTakesOnlyUnsyncedTimelineRecords",
	host.RecAdapterOutput:     "a timeline record: it waits for a sync (journal.R9)",
	host.RecHostStarted:       "precedes all work; a crash there is a plain restart",
	host.RecSleepStoppedWork:  "the safety net while a sleep stops its adapter; a restart then clears the wakes as at any restart (TestWorkAfterTheCloseIsStoppedAndTold)",
	host.RecSleepAborted:      "nothing was written to the adapter; a restart leaves it running or gone as at any restart (TestFrameDuringTheCheckRefusesTheSleep)",
	host.RecHostStopped:       "written while stopping",
	host.RecAdapterExited:     "written after the adapter is already gone",
	host.RecApprovalWithdrawn: "agent-initiated; recovery treats it like a decided approval",
	host.RecApprovalLost:      "written during recovery; recovery repeats it idempotently",
	host.RecClosed:            "terminal; a crash after it leaves a closed session",
	host.RecSessionDeleted:    "written after closed: a crash leaves a closed session, whose harness session a purge deletes again (host.R45)",
	host.RecSessionKept:       "written after closed: a crash leaves a closed session, which a purge lists (host.R45)",
	host.RecAdapterProcesses:  "an observation synced at its write; checked by restart recovery",
	host.RecResolved:          "safe to repeat; TestOwnerResolutionUnblocksUncertainTurn restarts after it",
	host.RecPromptCancelled:   "safe to repeat; TestCancelBeforeReceiptNeverSends restarts after it",
	host.RecProcessesSettled:  "written only by the delete-only host before it starts anything; a crash leaves a closed session that a confirmed purge settles again (TestLegacyEvidenceOfAClosedSessionNeedsPurgeConfirmation)",
	host.RecSteerOverdue:      "an observation; a restart records the open steer unknown (the steer_intent case)",
	host.RecSettingsChanged:   "an observation of the adapter's report; a restart's setup applies the targets again and reads them back (TestSpeedAdjustAndRestore)",
	host.RecQuestionRefused:   "an observation; the refusal's write dies with the adapter, which a restart replaces",
	host.RecQuestionWithdrawn: "adapter- or turn-end-initiated; recovery treats it like an answered question",
	host.RecQuestionCompleted: "an observation from the adapter; nothing depends on it",
	host.RecQuestionLost:      "written during recovery; recovery repeats it idempotently",
	host.RecWakes:             "an observation synced at its write; a restart clears them (TestWakesClearedWithTheirProcess)",
	host.RecReportProcesses:   "an observation synced at its write, after its report; a lost one leaves the count unknown (host.R36)",
}

func plain(e *env) { _, _ = e.prompt("task-1", "att-1", "nonce-crash-1", "hello") }

func permitThenDecide(e *env) {
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:permit")
	e.eventually("approval", func() bool { h, err := e.hello(); return err == nil && len(h.Approvals) == 1 })
	_, _ = e.call2(host.MethodDecide, host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: "apr_1", OptionID: "allow"})
}

func slowThenCancel(e *env) {
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:slow")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-crash-1") == 1 })
	_, _ = e.call2(host.MethodCancel, ctl("task-1", "att-1"))
}

func steerableThenSteer(e *env) {
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:steerable")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-crash-1") == 1 })
	_, _ = e.steer("task-1", "att-1", "msg_1", "steered text")
}

func slowThenFollowUp(e *env) {
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:slow")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-crash-1") == 1 })
	_, _ = e.followUp("task-1", "att-1", "msg_1", "follow-up text")
}

// afterFollowUpCrash checks a followUp after the restart: still held (and
// shown when wantShown), and a report of the recovered turn is recorded
// late, never refused again.
func afterFollowUpCrash(wantShown bool) func(e *env) {
	return func(e *env) {
		settled(e)
		v, err := e.followUp("task-1", "att-1", "msg_1", "follow-up text")
		if err != nil || !v.Held || v.Shown != wantShown || e.count(host.RecFollowUpHeld) != 1 {
			e.t.Fatalf("after the restart = %+v %v\n%s", v, err, e.dump())
		}
		if r, err := e.report("att-1", "done"); err != nil || !r.Late {
			e.t.Fatalf("report after the restart = %+v %v", r, err)
		}
	}
}

func settled(e *env) host.TurnView {
	return e.phase(host.PhaseEnded, host.PhaseCancelled, host.PhaseInterrupted, host.PhaseUncertain)
}

// retryable: the crash came before the prompt intent, so the same prompt is
// admitted afresh and sent exactly once.
func retryable(e *env) {
	if n := e.count(host.RecPromptIntent); n != 0 {
		e.t.Fatalf("intent recorded before the crash point")
	}
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "hello")
	settled(e)
}

// adjustedPrompt is the crash prompt with a next-turn adjustment.
func adjustedPrompt(e *env) (host.TurnView, error) {
	var v host.TurnView
	err := e.call(host.MethodPrompt, host.PromptParams{Control: ctl("task-1", "att-1"), Nonce: "nonce-crash-1", Text: "hello",
		Settings: &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-b"}}}, &v)
	return v, err
}

var crashCases = map[string]crashCase{
	// A crash during a sleep leaves what an idle host that is down leaves:
	// the session stays asleep, and the next prompt starts an adapter that
	// continues it.
	host.RecAdapterSleep: {func(e *env) {
		e.mustPrompt("task-1", "att-1", "nonce-crash-1", "hello")
		e.phase(host.PhaseEnded)
		e.eventually("the crash at the sleep", func() bool { r, err := e.sleep(1); return err != nil || r.Asleep })
	}, func(e *env) {
		if h, err := e.hello(); err != nil || h.Adapter != host.AdapterAsleep || h.Turn.Phase != host.PhaseEnded {
			e.t.Fatalf("hello after the restart: %+v %v", h, err)
		}
		e.mustPrompt("task-1", "att-2", "nonce-crash-2", "again")
		e.phase(host.PhaseEnded)
		if e.promptsSent("nonce-crash-2") != 1 {
			e.t.Fatalf("the wake did not run the turn\n%s", e.dump())
		}
	}},
	// A pre-wake journaled before its adapter starts: after the restart the
	// session still sleeps, and the next prompt wakes it.
	host.RecAdapterPrewake: {func(e *env) {
		e.mustPrompt("task-1", "att-1", "nonce-crash-1", "hello")
		e.phase(host.PhaseEnded)
		e.mustSleep()
		_, _ = e.wake(host.PrewakeRead)
	}, func(e *env) {
		if h, err := e.hello(); err != nil || h.Adapter != host.AdapterAsleep || !h.PrewokeAt.IsZero() {
			e.t.Fatalf("hello after the restart: %+v %v", h, err)
		}
		e.mustPrompt("task-1", "att-2", "nonce-crash-2", "again")
		e.phase(host.PhaseEnded)
		if h, _ := e.hello(); e.promptsSent("nonce-crash-2") != 1 || h.Prewakes[host.PrewakeRead] != (host.PrewakeCount{Count: 1, Used: 1}) {
			e.t.Fatalf("the wake did not run the turn: %v\n%s", h.Prewakes, e.dump())
		}
	}},
	// The adjustment is durable before the intent: the repeat starts the
	// turn once, without applying it twice, and the new adapter keeps it.
	host.RecSettingsAdjusted: {func(e *env) { _, _ = adjustedPrompt(e) }, func(e *env) {
		if n := e.count(host.RecPromptIntent); n != 0 {
			e.t.Fatalf("intent recorded before the crash point")
		}
		v, err := adjustedPrompt(e)
		if err != nil || v.SettingsRevision != 1 || v.Settings["model"] != "fake-b" {
			e.t.Fatalf("repeat = %+v %v", v, err)
		}
		settled(e)
		if n := e.count(host.RecSettingsAdjusted); n != 1 {
			e.t.Fatalf("adjustment applied %d times", n)
		}
		if s := e.last(host.RecSettingsApplied); s["applied"].(map[string]any)["model"] != "fake-b" {
			e.t.Fatalf("the new adapter dropped the adjustment: %v", s)
		}
	}},
	host.RecAdapterStarted:  {plain, retryable},
	host.RecAdapterReady:    {plain, retryable},
	host.RecSessionCreated:  {plain, retryable},
	host.RecSettingsApplied: {plain, retryable},
	host.RecPromptIntent: {plain, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseUncertain {
			e.t.Fatalf("phase = %s", v.Phase)
		}
	}},
	host.RecApprovalRequested: {func(e *env) { _, _ = e.prompt("task-1", "att-1", "nonce-crash-1", "fake:permit") }, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseInterrupted {
			e.t.Fatalf("phase = %s", v.Phase)
		}
		if a := e.approval("apr_1"); a.State != "lost" {
			e.t.Fatalf("approval = %+v", a)
		}
	}},
	host.RecQuestionRequested: {func(e *env) { _, _ = e.prompt("task-1", "att-1", "nonce-crash-1", "fake:ask") }, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseInterrupted {
			e.t.Fatalf("phase = %s", v.Phase)
		}
		if q := e.question("que_1"); q.State != "lost" {
			e.t.Fatalf("question = %+v", q)
		}
	}},
	// The answer is durable but never sent: the restart loses the
	// question with its adapter and does not answer it again.
	host.RecQuestionAnswered: {func(e *env) {
		e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:ask")
		e.eventually("question", func() bool { h, err := e.hello(); return err == nil && len(h.Questions) == 1 })
		_, _ = e.call2(host.MethodAnswer, host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "decline"})
	}, func(e *env) {
		settled(e)
		if strings.Contains(e.text(), "answered decline") || e.count(host.RecQuestionAnswered) != 1 {
			e.t.Fatalf("the answer was replayed or acted on:\n%s", e.dump())
		}
	}},
	host.RecApprovalDecided: {permitThenDecide, func(e *env) {
		settled(e)
		if strings.Contains(e.text(), "permission allowed") {
			e.t.Fatal("the agent acted on a decision whose answer was never sent")
		}
	}},
	host.RecCancelRequested: {slowThenCancel, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseInterrupted {
			e.t.Fatalf("phase = %s", v.Phase)
		}
	}},
	host.RecTurnEnd: {plain, func(e *env) {
		v := settled(e)
		if v.Phase != host.PhaseEnded || !v.Idle {
			e.t.Fatalf("turn = %+v", v)
		}
	}},
	host.RecIdle: {plain, func(e *env) {
		settled(e)
		if n := e.count(host.RecIdle); n != 1 {
			e.t.Fatalf("idle recorded %d times", n)
		}
	}},
	host.RecReport: {func(e *env) { _, _ = e.prompt("task-1", "att-1", "nonce-crash-1", "fake:report") }, func(e *env) {
		v := settled(e)
		if v.ReportSeq == 0 || e.count(host.RecReport) != 1 {
			e.t.Fatalf("turn = %+v", v)
		}
	}},
	// Journaled before the bridge hears back: its retry with the same send
	// id after the restart records nothing twice.
	host.RecSend: {func(e *env) { _, _ = e.prompt("task-1", "att-1", "nonce-crash-1", "fake:send=sib-000001 fake:report") }, func(e *env) {
		settled(e)
		if n := e.count(host.RecSend); n != 1 {
			e.t.Fatalf("send recorded %d times", n)
		}
	}},
	// The intent is durable before the request is written: after the
	// restart the steer is unknown, and a repeat never sends it again.
	host.RecSteerIntent: {steerableThenSteer, func(e *env) {
		settled(e)
		v, err := e.steer("task-1", "att-1", "msg_1", "steered text")
		if err != nil || v.Outcome != host.SteerUnknown || e.count(host.RecSteerIntent) != 1 {
			e.t.Fatalf("after the restart = %+v %v\n%s", v, err, e.dump())
		}
		if strings.Contains(e.steers(), "steered text") {
			e.t.Fatal("the steer reached the adapter after its intent crashed")
		}
	}},
	// The answer is durable: a repeat after the restart returns it.
	host.RecSteerResult: {steerableThenSteer, func(e *env) {
		settled(e)
		v, err := e.steer("task-1", "att-1", "msg_1", "steered text")
		if err != nil || v.Outcome != host.SteerSteered || e.count(host.RecSteerResult) != 1 || strings.Count(e.steers(), "steered text") != 1 {
			e.t.Fatalf("after the restart = %+v %v\n%s", v, err, e.dump())
		}
	}},
	// Held before the answer: the restart keeps it.
	host.RecFollowUpHeld: {slowThenFollowUp, afterFollowUpCrash(false)},
	// Shown before the refusal is answered: the restart knows it was shown.
	host.RecFollowUpShown: {func(e *env) {
		slowThenFollowUp(e)
		_, _ = e.report("att-1", "done")
	}, afterFollowUpCrash(true)},
	// Durable before any signal: the restart verifies the snapshot.
	host.RecStopSnapshot: {slowThenCancel, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseCancelled {
			e.t.Fatalf("phase = %s", v.Phase)
		}
	}},
	host.RecStopEvidence: {slowThenCancel, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseCancelled {
			e.t.Fatalf("phase = %s", v.Phase)
		}
	}},
	host.RecSessionLoaded: {func(e *env) {
		e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:crash")
	}, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseInterrupted {
			e.t.Fatalf("phase = %s", v.Phase)
		}
	}},
	host.RecRecovery: {func(e *env) {
		e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:crash")
	}, func(e *env) {
		if v := settled(e); v.Phase != host.PhaseInterrupted || e.count(host.RecRecovery) != 1 {
			e.t.Fatalf("phase = %s, recoveries = %d", v.Phase, e.count(host.RecRecovery))
		}
	}},
}

// Every durable record type is a crash point (or excluded with a reason).
// After the crash and a restart, no prompt is resent, no approval is decided
// by recovery, and the turn settles.
func TestCrashAtEachJournalStep(t *testing.T) {
	t.Parallel()
	for typ := range host.RecordClasses {
		if _, ok := crashCases[typ]; !ok && notCrashPoints[typ] == "" {
			t.Errorf("record type %s has no crash case", typ)
		}
	}
	for typ, c := range crashCases {
		typ, c := typ, c
		t.Run(typ, func(t *testing.T) {
			t.Parallel()
			// The restart waits for the crashed host's adapter to exit (it
			// lost its stdin) up to RecoveryMillis, which returns as soon as
			// it is gone: the production 5 s, as 1.5 s ran out under -race at
			// load 100.
			e := newEnv(t, func(s *host.Spec) {
				s.DrainMillis, s.RecoveryMillis = 100, 5000
				if typ == host.RecAdapterSleep || typ == host.RecAdapterPrewake {
					s.Profile.Provider = "claude" // only its sessions sleep
				}
			})
			e.start("CUEJACK_TEST_CRASH_AT=" + typ)
			c.drive(e)
			e.waitStopped()
			if e.count(typ) == 0 {
				t.Fatalf("crash point %s not reached:\n%s", typ, e.dump())
			}
			e.start()
			c.after(e)
			if n := e.promptsSent("nonce-crash-1"); n > 1 {
				t.Fatalf("prompt sent %d times", n)
			}
			// Recovery never decides an approval: every decision predates the restart.
			var restart int64
			for _, r := range e.records() {
				if r.Type == host.RecHostStarted {
					restart = r.Seq
				}
			}
			for _, r := range e.records() {
				if r.Type == host.RecApprovalDecided && r.Seq > restart {
					t.Fatalf("approval decided after the restart: %s", r.Data)
				}
			}
		})
	}
}

// A Codex profile starts its adapter with CODEX_PATH at the generated wrapper
// under the state root, which execs the real binary with the bridge flags and
// no features of Cuejack's own.
// Without a mode, Cuejack sets none.
func TestCodexProfileUsesWrapper(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo"
	})
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-codex-1", "hello")
	e.phase(host.PhaseEnded)
	b, err := os.ReadFile(filepath.Join(e.agent, "codex_path"))
	if err != nil {
		t.Fatal(err)
	}
	wrapper := strings.TrimSpace(string(b))
	if !strings.HasPrefix(wrapper, filepath.Join(e.root, "profiles", "fake", "codex-")) {
		t.Fatalf("CODEX_PATH = %s", wrapper)
	}
	out, err := exec.Command(wrapper, "app-server").Output()
	if err != nil || !strings.HasPrefix(string(out), "-c mcp_servers.cuejack_executor.") ||
		!strings.Contains(string(out), `-c mcp_servers.cuejack_executor.tools.task_done.approval_mode="approve" app-server`) {
		t.Fatalf("wrapper ran %q, %v", out, err)
	}
	// Codex gets the bridge from app-server config, not from session/new.
	sessions, _ := filepath.Glob(filepath.Join(e.agent, "fake-*.json"))
	if b, _ := os.ReadFile(sessions[0]); !strings.Contains(string(b), `"servers":[]`) && !strings.Contains(string(b), `"servers":null`) {
		t.Fatalf("session/new carried MCP servers: %s", b)
	}
	// No built-in mode: the adapter's own default applies.
	if s := e.last(host.RecSettingsApplied); s["applied"].(map[string]any)["mode"] != "default" {
		t.Fatalf("settings = %v", s)
	}
}

// waitPID waits until the fake agent's pid file holds a pid, and returns it.
func (e *env) waitPID(name string) int {
	e.t.Helper()
	var pid int
	e.eventually(name, func() bool { pid = parsePID(filepath.Join(e.agent, name)); return pid > 0 })
	return pid
}

// parsePID reads a pid file; zero while it is absent or holds no pid.
func parsePID(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var pid int
	if _, err := fmt.Sscan(strings.TrimSpace(string(b)), &pid); err != nil {
		return 0
	}
	return pid
}

// Finding 1: auto-allow matches the adapter's tool name, never the title.
// An Agent call titled as the bridge tool is rejected by the reject policy.
func TestForgedTitleIsNotAutoAllowed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Permissions = host.PermissionsReject
		s.Profile.Provider = "claude"
	})
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-forged-1", "fake:forged")
	e.phase(host.PhaseEnded)
	d := e.last(host.RecApprovalDecided)
	if d["optionId"] != "reject" || strings.Contains(e.text(), "permission allowed") {
		t.Fatalf("forged title decision = %v", d)
	}
}

// Finding 2: a tool process that left the adapter's process group is killed
// with the group, and stop evidence is recorded only after it is gone.
func TestEscapedDescendantKilledBeforeStopEvidence(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-escape-1", "fake:escape")
	pid := e.waitPID("escape.pid")
	if pgid, _ := syscall.Getpgid(pid); pgid == int(e.last(host.RecAdapterStarted)["pgid"].(float64)) {
		t.Fatal("the child did not leave the adapter's process group")
	}
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseCancelled)
	if syscall.Kill(pid, 0) == nil {
		t.Fatal("stop evidence recorded while the escaped child lives")
	}
}

// ps can stall past its bound under load.
func TestFailedIdentityReadStillStopsTheJob(t *testing.T) {
	t.Parallel()
	psDir := t.TempDir()
	once := filepath.Join(psDir, "fail-once")
	stub := "#!/bin/sh\nif [ \"$1\" = -p ] && rm \"" + once + "\" 2>/dev/null; then exit 1; fi\nexec /bin/ps \"$@\"\n"
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(s *host.Spec) { s.Profile.AutoAllow = []string{"fake__cuejack__task_done"} })
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	e.mustPrompt("task-1", "att-1", "nonce-bgf-1", "fake:background-report")
	e.phase(host.PhaseEnded)
	pid := e.waitPID("background.pid")
	e.eventually("the report's processes", func() bool { return e.count(host.RecReportProcesses) == 1 })
	if err := os.WriteFile(once, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.call2(host.MethodClose, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	if _, err := os.Stat(once); err == nil {
		t.Fatal("the stop read no identity")
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("the job outlived the stop\n%s", e.dump())
	}
}

// Finding 2, restart: descendants journaled by the dead host are checked;
// one that survives keeps the turn uncertain, and no adapter starts.
func TestRestartWithSurvivingDescendantIsUncertain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 300 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-escape-2", "fake:escape")
	pid := e.waitPID("escape.pid")
	e.eventually("descendants journaled", func() bool { return strings.Contains(e.text(), fmt.Sprintf(`"pid":%d`, pid)) })
	e.killHost()
	e.start()
	e.phase(host.PhaseUncertain)
	if n := e.count(host.RecAdapterStarted); n != 1 {
		t.Fatalf("adapters started = %d", n)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("recovery signalled a recorded process")
	}
}

// Finding 3: an adapter that stops reading stdin blocks the prompt write;
// cancel still stops it on its deadline, which breaks the pipe, and the
// turn settles without the prompt being resent.
func TestBlockedWriteCannotDelayCancel(t *testing.T) {
	// Serial: it measures time (its cancel must settle within 10 s).
	e := newEnv(t, func(s *host.Spec) {
		s.CancelMillis = 200
		s.Profile.Adapter.Env["FAKE_ACP_STOP_READ"] = "1"
	})
	e.start()
	start := time.Now()
	if _, err := e.prompt("task-1", "att-1", "nonce-blocked-1", strings.Repeat("x", 1<<20)); err != nil {
		t.Fatalf("prompt reply waited on the write: %v", err)
	}
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	v := e.phase(host.PhaseUncertain, host.PhaseInterrupted, host.PhaseCancelled)
	if time.Since(start) > 10*time.Second || e.count(host.RecAdapterExited) == 0 {
		t.Fatalf("turn = %+v after %s", v, time.Since(start))
	}
	if n := e.promptsSent("nonce-blocked-1"); n != 0 {
		t.Fatalf("prompt received %d times", n)
	}
}

// Finding 4: a reconnecting approver sees the exact command and patch.
func TestApprovalCarriesOperation(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-op-1", "fake:permit")
	e.eventually("approval", func() bool { h, _ := e.hello(); return len(h.Approvals) == 1 })
	h, err := e.hello() // a fresh link connection
	if err != nil {
		t.Fatal(err)
	}
	full := e.approval(h.Approvals[0].ApprovalID)
	if h.Approvals[0].Summary != "fixture command" || h.Approvals[0].RequestBytes != len(full.Request) {
		t.Fatalf("hello summary = %+v", h.Approvals[0])
	}
	// The detail comes from the call's own rawInput.
	if want := "command: printf fixture > effect-fixture"; h.Approvals[0].Detail != want || full.ToolCall.Detail != want {
		t.Fatalf("detail: hello %q, get %q", h.Approvals[0].Detail, full.ToolCall.Detail)
	}
	var req struct {
		ToolCall struct {
			Name     string `json:"name"`
			RawInput struct {
				Command string `json:"command"`
			} `json:"rawInput"`
			Content []struct {
				Path    string `json:"path"`
				NewText string `json:"newText"`
			} `json:"content"`
		} `json:"toolCall"`
	}
	if err := json.Unmarshal(full.Request, &req); err != nil {
		t.Fatal(err)
	}
	tc := req.ToolCall
	if tc.Name != "Bash" || tc.RawInput.Command != "printf fixture > effect-fixture" || len(tc.Content) != 1 || tc.Content[0].NewText != "FIXTURE_PATCH_BODY" {
		t.Fatalf("held approval request = %s", full.Request)
	}
	if rec := e.last(host.RecApprovalRequested); !strings.Contains(fmt.Sprint(rec["request"]), "FIXTURE_PATCH_BODY") {
		t.Fatalf("journal lacks the payload: %v", rec)
	}
	if _, err := e.call2(host.MethodDecide, host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: "apr_1", OptionID: "allow"}); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if h, _ := e.hello(); len(h.Approvals) != 0 || len(e.approval("apr_1").Request) != 0 {
		t.Fatal("a decided approval is still listed or carries its payload")
	}
}

// A described command: the call's step carries the agent's words and the command
// apart, its title untouched; the approval, which every surface reads from the
// hello and the request, shows the command and none of the words as its title.
func TestApprovalOfADescribedCommand(t *testing.T) {
	t.Parallel()
	const command = "printf fixture > effect-fixture"
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-dp-1", "fake:permit-described")
	e.eventually("approval", func() bool { h, _ := e.hello(); return len(h.Approvals) == 1 })
	h, err := e.hello()
	if err != nil {
		t.Fatal(err)
	}
	a := h.Approvals[0]
	if a.Summary != "fixture command" || a.Detail != "command: "+command+"\ndescription: Tidy the notes" {
		t.Errorf("approval = %+v", a)
	}
	if in := host.RequestInput(e.approval(a.ApprovalID).Request); in != a.Detail {
		t.Errorf("request input = %q", in)
	}
	var step, permission *host.EntryTool
	for _, r := range e.records() {
		entry, ok, err := host.TranscriptEntry(r)
		if err != nil {
			t.Fatal(err)
		}
		if ok && entry.Kind == "tool" {
			step = entry.Tool
		} else if ok && entry.Kind == "permission" {
			permission = entry.Tool
			if line, _, _ := host.TimelineLine(r); line != "permission requested: fixture command" {
				t.Errorf("line = %q", line)
			}
		}
	}
	if step == nil || step.Title != "fixture command" || step.Words != "Tidy the notes" || step.Command != command || step.Input != "" {
		t.Errorf("step = %+v", step)
	}
	if permission == nil || permission.Title != "fixture command" || permission.Words != "" || permission.Command != "" || permission.Input != a.Detail {
		t.Errorf("permission = %+v", permission)
	}
}

// A permission request too large to journal and relay whole is
// recorded without its params and refused by policy, never shown in part
// or approved.
func TestOversizedPermissionRequestIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-big-1", "fake:bigpermit")
	e.phase(host.PhaseEnded)
	req, dec := e.last(host.RecApprovalRequested), e.last(host.RecApprovalDecided)
	if omitted, _ := req["request"].(map[string]any); len(omitted) != 1 || omitted["omittedBytes"].(float64) < 2<<20 {
		t.Fatalf("request = %.200v", req["request"])
	}
	if dec["by"] != "policy" || dec["optionId"] != "reject" {
		t.Fatalf("decision = %v", dec)
	}
	if call, _ := req["toolCall"].(map[string]any); call["detail"] != nil {
		t.Fatalf("an oversized request shows a detail: %v", call)
	}
	if !strings.Contains(e.text(), "permission rejected") {
		t.Fatalf("the agent was not refused: %s", e.text())
	}
}

// 18 parallel permission requests of about 950 KB each
// (under the 1 MiB cap) are all held; hello lists them as bounded metadata,
// every body is read whole with its own call, and a decision and a cancel
// still flow.
func TestHelloStaysBoundedWithManyPendingApprovals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-many-1", "fake:permits=18:950000")
	// Each approval is a step: under -race at load 30 the 18 took over 20 s
	// together, so the wait fails only when none arrives for 20 s.
	for seen, since := 0, time.Now(); seen < 18; time.Sleep(20 * time.Millisecond) {
		if h, err := e.hello(); err == nil && len(h.Approvals) != seen {
			seen, since = len(h.Approvals), time.Now()
		}
		if time.Since(since) > 20*time.Second {
			t.Fatalf("no approval for 20s, %d of 18; journal:\n%s", seen, e.dump())
		}
	}
	h, err := e.hello()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(h); len(b) > 64<<10 {
		t.Fatalf("hello = %d bytes", len(b))
	}
	for _, s := range h.Approvals {
		a := e.approval(s.ApprovalID)
		if a.State != "pending" || len(a.Request) != s.RequestBytes || s.RequestBytes < 950000 || !strings.HasPrefix(s.Summary, "write file ") {
			t.Fatalf("approval %s: %d of %d bytes, %+v", s.ApprovalID, len(a.Request), s.RequestBytes, s)
		}
	}
	if _, err := e.call2(host.MethodDecide, host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: "apr_1", OptionID: "allow"}); err != nil {
		t.Fatal(err)
	}
	if h, _ := e.hello(); len(h.Approvals) != 17 || e.approval("apr_1").State == "pending" {
		t.Fatalf("after the decision: %d pending", len(h.Approvals))
	}
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	if v := e.phase(host.PhaseCancelled); v.StopReason != "cancelled" {
		t.Fatalf("turn = %+v", v)
	}
	if h, _ := e.hello(); len(h.Approvals) != 0 || e.count(host.RecApprovalDecided) != 18 {
		t.Fatalf("after cancel: %d pending, %d decided", len(h.Approvals), e.count(host.RecApprovalDecided))
	}
}

// Finding 5: SIGTERM while the adapter is still in initialize stops it.
func TestSignalDuringInitializeStopsAdapter(t *testing.T) {
	// Serial: it measures time (the adapter must be gone within 5 s).
	e := newEnv(t, func(s *host.Spec) { s.Profile.Adapter.Env["FAKE_ACP_BLOCK_INIT"] = "1" })
	e.start()
	h, _ := e.hello()
	go e.prompt("task-1", "att-1", "nonce-init-1", "hello")
	e.eventually("initialize blocked", func() bool { _, err := os.Stat(filepath.Join(e.agent, "init.wait")); return err == nil })
	pid := int(e.last(host.RecAdapterStarted)["pid"].(float64))
	e.signal(h.PID, syscall.SIGTERM)
	e.waitStopped()
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("adapter %d survived host shutdown during initialize", pid)
	}
	if e.count(host.RecPromptIntent) != 0 || e.count(host.RecHostStopped) != 1 {
		t.Fatalf("journal:\n%s", e.dump())
	}
}

// The stop snapshot is durable before any signal. A crash
// after the group kill, before the escaped child is killed, leaves a restart
// that finds the child alive and keeps the turn uncertain (never signalling it).
func TestStopSnapshotDurableBeforeSignals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) {
		s.DrainMillis = 50
		s.RecoveryMillis = 300
	})
	e.start("CUEJACK_TEST_CRASH_AT=stop:group-killed")
	e.mustPrompt("task-1", "att-1", "nonce-snap-1", "fake:escape")
	pid := e.waitPID("escape.pid")
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the escaped child died before the restart")
	}
	procs, _ := e.last(host.RecStopSnapshot)["procs"].([]any)
	if !slices.ContainsFunc(procs, func(p any) bool { return p.(map[string]any)["pid"] == float64(pid) }) {
		t.Fatalf("snapshot lacks the child: %v", e.last(host.RecStopSnapshot))
	}
	e.start()
	if v := e.phase(host.PhaseUncertain, host.PhaseCancelled); v.Phase != host.PhaseUncertain {
		t.Fatalf("restart recorded %s while the snapshotted child lives", v.Phase)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("recovery signalled a recorded process")
	}
}

// The output of ps is never evidence that a process is gone;
// only kill(pid, 0) returning ESRCH is. A restarted host whose ps -p exits 2,
// or exits 1 with no output (as procps does when it cannot read a live
// process's /proc entry), keeps the turn uncertain while the snapshotted
// child lives.
func TestFailedPSIsNotStopEvidence(t *testing.T) {
	t.Parallel()
	for _, code := range []int{1, 2} {
		t.Run(fmt.Sprintf("exit %d", code), func(t *testing.T) {
			e := newEnv(t, func(s *host.Spec) {
				s.DrainMillis = 50
				s.RecoveryMillis = 300
			})
			e.start("CUEJACK_TEST_CRASH_AT=stop:group-killed")
			e.mustPrompt("task-1", "att-1", "nonce-ps-2", "fake:escape")
			pid := e.waitPID("escape.pid")
			if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
				t.Fatal(err)
			}
			e.waitStopped()
			if syscall.Kill(pid, 0) != nil {
				t.Fatal("the escaped child died before the restart")
			}
			psDir := t.TempDir()
			stub := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = -p ]; then exit %d; fi\nexec /bin/ps \"$@\"\n", code)
			if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			e.start("PATH=" + psDir + ":/usr/bin:/bin")
			if v := e.phase(host.PhaseUncertain, host.PhaseCancelled); v.Phase != host.PhaseUncertain {
				t.Fatalf("restart recorded %s from a failed ps while the child lives", v.Phase)
			}
			if syscall.Kill(pid, 0) != nil {
				t.Fatal("recovery signalled a recorded process")
			}
		})
	}
}

// A stalled ps cannot delay the stop. The adapter group
// is still killed within the cancel deadline, and the turn is uncertain.
func TestHungPSStillStopsAdapter(t *testing.T) {
	// Serial: it measures time (the adapter must be gone within 1 s).
	e := newEnv(t, func(s *host.Spec) { s.CancelMillis = 100 })
	psDir := t.TempDir()
	// The stub hangs as this test binary, which records itself, so cleanup
	// can stop one that outlives its host.
	stub := "#!/bin/sh\n" + roleEnv + "=sleeper exec '" + e.bin + "'\n"
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	// Every listing stalls until its bound. The claim is that the stop goes
	// on past a listing that timed out, which does not depend on the bound's
	// length; a short one only paces the test.
	e.start("PATH="+psDir+":/usr/bin:/bin", "CUEJACK_TEST_PS_TIMEOUT=300ms")
	e.mustPrompt("task-1", "att-1", "nonce-ps-1", "fake:slow")
	pid := int(e.last(host.RecAdapterStarted)["pid"].(float64))
	e.signal(pid, syscall.SIGSTOP) // it ignores cancel now
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.eventually("unverifiable stop recorded", func() bool { return e.last(host.RecStopSnapshot)["unverifiable"] == true })
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatal("a stalled ps kept the adapter alive")
	}
	e.phase(host.PhaseUncertain)
}

// A test host stops once the test process that started it is gone, as when
// a package timeout kills the test binary before t.Cleanup runs: it never
// outlives its test. (Product hosts outlive the daemon; only the test
// binary's host role watches its parent.)
func TestTestHostStopsWithItsTestProcess(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	launcher := exec.Command(e.bin, "launch", e.dir)
	launcher.Env = append(os.Environ(), roleEnv+"=launcher", testenv.EnvOwned+"="+e.owned)
	in, err := launcher.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := launcher.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // a failed test still stops and reaps it
		_ = launcher.Process.Kill()
		_ = launcher.Wait()
	})
	line := make([]byte, 9)
	if _, err := io.ReadFull(out, line); err != nil || string(line) != "launched\n" {
		t.Fatalf("launcher: %q %v", line, err)
	}
	e.eventually("host socket", func() bool { _, err := e.hello(); return err == nil })
	in.Close() // the launcher's parent is gone, for all it can tell
	if err := launcher.Wait(); err != nil {
		t.Fatalf("launcher: %v", err)
	}
	e.eventually("the orphaned host stopped", func() bool {
		running, err := host.Running(e.dir)
		return err == nil && !running
	})
}

// The bridge's send is journaled under the turn that runs when it is called,
// before the bridge hears back; a repeated send id records nothing again, and
// with no turn running, or with text that cannot be a message, it is refused.
func TestSendIsJournaledUnderTheLastTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-send-1", "fake:send=sib-000001 then answer")
	e.phase(host.PhaseEnded)
	rec := e.last(host.RecSend)
	if rec["attemptId"] != "att-1" || rec["taskId"] != "task-1" || rec["to"] != "sib-000001" || rec["text"] != "hello from att-1" {
		t.Fatalf("send = %v\n%s", rec, e.dump())
	}
	again, err := e.call2(host.MethodSend, host.SendParams{Incarnation: "inc_test", SendID: rec["sendId"].(string), To: "other", Text: "x"})
	if err != nil || !strings.Contains(string(again), `"duplicate":true`) || e.count(host.RecSend) != 1 {
		t.Fatalf("repeat = %s %v", again, err)
	}
	// The turn ended idle: its attempt still sends (a background job may
	// have woken the executor), under that turn.
	e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
	if _, err := e.call2(host.MethodSend, host.SendParams{Incarnation: "inc_test", SendID: "snd_idle", To: "sib-000001", Text: "after idle"}); err != nil {
		t.Fatalf("send after idle: %v\n%s", err, e.dump())
	}
	if rec := e.last(host.RecSend); rec["attemptId"] != "att-1" || rec["text"] != "after idle" {
		t.Fatalf("send after idle = %v", rec)
	}
	// Its report makes the attempt stale: no later send.
	if _, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test",
		Report: host.Report{AttemptID: "att-1", Outcome: "succeeded", Summary: "done"}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []host.SendParams{
		{Incarnation: "inc_test", SendID: "snd_stale", To: "sib-000001", Text: "after the report"},
		{Incarnation: "inc_test", SendID: "snd_ctl", To: "sib-000001", Text: "bell\a"},
		{Incarnation: "inc_test", SendID: "snd_big", To: "sib-000001", Text: strings.Repeat("x", host.MaxSendText+1)},
		{Incarnation: "inc_test", SendID: "", To: "sib-000001", Text: "x"},
	} {
		if _, err := e.call2(host.MethodSend, p); rpcCode(err) != host.CodeRejected {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	if _, err := e.call2(host.MethodSend, host.SendParams{Incarnation: "inc_old", SendID: "snd_x", To: "a", Text: "x"}); rpcCode(err) != host.CodeStale {
		t.Fatal(err)
	}
}

// An idle turn end records the adapter's processes outside its group that
// still run (a background job), and none when there are none. Activity the
// adapter streams later stays under that turn.
func TestIdleRecordsBackgroundProcesses(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-plain-1", "just answer")
	e.phase(host.PhaseEnded)
	e.eventually("idle 1", func() bool { return e.count(host.RecIdle) == 1 })
	if idle := e.last(host.RecIdle); idle["background"] != nil || idle["backgroundUnknown"] != nil {
		t.Fatalf("idle without background = %v", idle)
	}
	e.mustPrompt("task-2", "att-2", "nonce-bg-2", "fake:background fake:wake")
	e.phase(host.PhaseEnded)
	pid := e.waitPID("background.pid")
	e.eventually("idle 2", func() bool { return e.count(host.RecIdle) == 2 })
	idle := e.last(host.RecIdle)
	procs, _ := idle["background"].([]any)
	if len(procs) != 1 || procs[0].(map[string]any)["pid"] != float64(pid) {
		t.Fatalf("idle background = %v, want pid %d\n%s", idle, pid, e.dump())
	}
	if err := os.WriteFile(filepath.Join(e.agent, "wake"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("activity after idle", func() bool {
		recs := e.records()
		for i, r := range recs {
			if r.Type == host.RecIdle && r.Turn == 2 {
				for _, later := range recs[i+1:] {
					if later.Type == host.RecActivity && later.Turn == 2 && strings.Contains(string(later.Data), "woke up") {
						return true
					}
				}
			}
		}
		return false
	})
	// The job still runs, but the next turn did not start it: it is not
	// that turn's (nor is a harness helper that ran before its prompt).
	e.mustPrompt("task-3", "att-3", "nonce-plain-3", "just answer")
	e.phase(host.PhaseEnded)
	e.eventually("idle 3", func() bool { return e.count(host.RecIdle) == 3 })
	if idle := e.last(host.RecIdle); idle["background"] != nil || idle["backgroundUnknown"] != nil || idle["harnessError"] != nil {
		t.Fatalf("idle 3 = %v, the job of turn 2 still runs: %v", idle, syscall.Kill(pid, 0))
	}
}

// A turn that ends at once on a harness error records it in its idle
// record, as one line: Codex's exact diagnostic as the last message (the
// model at capacity), or the RPC error the Claude adapter returns. An
// ordinary last message records none.
func TestIdleRecordsTheHarnessError(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-cap-1", "fake:capacity")
	e.phase(host.PhaseEnded)
	e.eventually("idle 1", func() bool { return e.count(host.RecIdle) == 1 })
	if idle := e.last(host.RecIdle); idle["harnessError"] != "Selected model is at capacity. Please try a different model." || idle["background"] != nil {
		t.Fatalf("idle = %v", idle)
	}
	e.mustPrompt("task-2", "att-2", "nonce-plain-2", "just answer")
	e.phase(host.PhaseEnded)
	e.eventually("idle 2", func() bool { return e.count(host.RecIdle) == 2 })
	if idle := e.last(host.RecIdle); idle["harnessError"] != nil {
		t.Fatalf("idle = %v", idle)
	}
	e.mustPrompt("task-3", "att-3", "nonce-api-3", "fake:api-error")
	e.eventually("idle 3", func() bool { return e.count(host.RecIdle) == 3 })
	if idle := e.last(host.RecIdle); idle["harnessError"] != "rpc error -32603: API Error: 529 Overloaded" {
		t.Fatalf("idle = %v", idle)
	}
}

// A refused turn's idle says so: Claude's typed stopReason refusal, with the
// classifier's explanation or silent after a progress message, quotes no
// message (its source is not known); Codex's whole cyber policy text as its
// diagnostic is the message. The same text followed by more plain text,
// and a plain turn, are not refused. The timeline line names the refusal.
func TestIdleRecordsTheRefusal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	for i, c := range []struct {
		prompt, want string
		refused      bool
	}{
		{"fake:refusal", "", true},
		{"fake:silent-refusal", "", true},
		{"fake:codex-refusal", codexFailed("cyberPolicy"), true},
		{"fake:codex-refusal-indented", codexFailed("cyberPolicy"), true},
		{"fake:codex-refusal-warning", codexFailed("cyberPolicy"), true},
		{"fake:codex-refusal-other", codexFailed("serverOverloaded"), false},
		{"fake:codex-refusal-end-turn", "", false},
		{"just answer", "", false},
	} {
		n := i + 1
		e.mustPrompt(fmt.Sprintf("task-%d", n), fmt.Sprintf("att-%d", n), fmt.Sprintf("nonce-ref-%d", n), c.prompt)
		e.eventually(c.prompt, func() bool { return e.count(host.RecIdle) == n })
		idle := e.last(host.RecIdle)
		end := e.last(host.RecTurnEnd)
		got, _ := idle["harnessError"].(string)
		if got != c.want || (idle["refused"] == true) != c.refused || (end["refused"] == true) != c.refused {
			t.Fatalf("%s: idle = %v, turn end = %v", c.prompt, idle, end)
		}
	}
	var tl []string
	for _, r := range e.records() {
		if line, ok, _ := host.TimelineLine(r); ok {
			tl = append(tl, line)
		}
	}
	lines := strings.Join(tl, "\n")
	if strings.Count(lines, "idle: the provider refused the turn") != 5 || strings.Count(lines, "idle: the turn ended without a report") != 3 {
		t.Fatalf("timeline:\n%s", lines)
	}
}

// codexFailed is the harness error of codex-acp's failed turn (fake:codex-refusal).
func codexFailed(info string) string {
	return `rpc error -32603: Internal error ({"codexErrorInfo":"` + info + `","message":"Codex turn failed."})`
}

func TestRecoveredIdleKeepsTheHarnessError(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ text, want string }{
		{"fake:api-error", "rpc error -32603: API Error: 529 Overloaded"},
		{"fake:capacity", "Selected model is at capacity. Please try a different model."},
		{"just answer", ""},
		{"older host", "Unknown. The host restarted before it recorded the turn's harness error"},
	} {
		c := c
		t.Run(c.text, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 5000 })
			e.start("CUEJACK_TEST_CRASH_AT=" + host.RecTurnEnd)
			text := c.text
			if text == "older host" {
				text = "fake:capacity"
			}
			_, _ = e.prompt("task-1", "att-1", "nonce-crash-1", text)
			e.waitStopped()
			if e.count(host.RecTurnEnd) != 1 || e.count(host.RecIdle) != 0 {
				t.Fatalf("crash point not reached:\n%s", e.dump())
			}
			if c.text == "older host" {
				path := filepath.Join(e.dir, host.JournalFile)
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				old := regexp.MustCompile(`,"harnessError":"[^"]*","classified":true`).ReplaceAll(b, nil)
				if bytes.Equal(old, b) {
					t.Fatalf("no classification in the journal:\n%s", b)
				}
				if err := os.WriteFile(path, old, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			e.killOwned("agent")
			e.start()
			e.eventually("recovered idle", func() bool { return e.count(host.RecIdle) == 1 })
			idle := e.last(host.RecIdle)
			if got, _ := idle["harnessError"].(string); got != c.want || idle["backgroundUnknown"] == nil {
				t.Fatalf("idle = %v", idle)
			}
		})
	}
}

func TestTurnEndRecordsTheLimit(t *testing.T) {
	t.Parallel()
	codex := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo"
		s.Profile.Adapter.Env["CODEX_HOME"] = "/u/work/"
	})
	codex.start()
	codex.mustPrompt("task-1", "att-1", "nonce-codex-1", "fake:codex-usage-limit")
	codex.eventually("idle 1", func() bool { return codex.count(host.RecIdle) == 1 })
	reset, err := time.ParseInLocation("Jan 2, 2006 3:04 PM", strings.Replace(acptest.CodexResetText, "9th", "9", 1), time.Local)
	if err != nil {
		t.Fatal(err)
	}
	end := codex.last(host.RecTurnEnd)
	limit, _ := end["limit"].(map[string]any)
	if limit["kind"] != "usage" || limit["scope"] != "account" || limit["source"] != "quotaExceeded" ||
		limit["resetsAt"] != reset.UTC().Format(time.RFC3339) || !strings.HasPrefix(limit["detail"].(string), "rpc error -32003") ||
		end["provider"] != "codex" || end["account"] != "/u/work" || end["model"] != "fake-a" || end["respondedAt"] != nil || end["home"] != nil {
		t.Fatalf("turn end = %v", end)
	}
	// Codex's capacity diagnostic arrives only as message text: not
	// detected (no limit from text).
	codex.mustPrompt("task-2", "att-2", "nonce-cap-2", "fake:capacity")
	codex.eventually("idle 2", func() bool { return codex.count(host.RecIdle) == 2 })
	if end := codex.last(host.RecTurnEnd); end["limit"] != nil || end["respondedAt"] != nil {
		t.Fatalf("turn end = %v", end)
	}
	before := time.Now()
	codex.mustPrompt("task-3", "att-3", "nonce-prose-3", "fake:prose-limit")
	codex.eventually("idle 3", func() bool { return codex.count(host.RecIdle) == 3 })
	end = codex.last(host.RecTurnEnd)
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(end["respondedAt"]))
	if end["limit"] != nil || err != nil || at.Before(before) || end["model"] != "fake-a" {
		t.Fatalf("model prose: turn end = %v", end)
	}
	// A plain message under codex is neither a limit nor a response.
	codex.mustPrompt("task-4", "att-4", "nonce-plain-4", "fake:plain-prose-limit")
	codex.eventually("idle 4", func() bool { return codex.count(host.RecIdle) == 4 })
	if end := codex.last(host.RecTurnEnd); end["respondedAt"] != nil || end["limit"] != nil {
		t.Fatalf("plain message under codex: turn end = %v", end)
	}

	claude := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	claude.start()
	claude.mustPrompt("task-1", "att-1", "nonce-claude-1", "fake:claude-usage-limit")
	claude.eventually("idle 1", func() bool { return claude.count(host.RecIdle) == 1 })
	end = claude.last(host.RecTurnEnd)
	limit, _ = end["limit"].(map[string]any)
	if limit["kind"] != "usage" || limit["source"] != "rateLimitEvent" || limit["name"] != "five_hour" || end["account"] != nil ||
		limit["resetsAt"] != time.Unix(acptest.ClaudeResetsAt, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("turn end = %v", end)
	}
	// The default account's identity is the config dir the adapter got, which
	// the account "" does not say.
	home := os.Getenv("CLAUDE_CONFIG_DIR")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".claude")
	}
	if end["home"] != home {
		t.Fatalf("turn end home = %v, want %s", end["home"], home)
	}
	claude.mustPrompt("task-2", "att-2", "nonce-report-2", "fake:report")
	claude.eventually("report", func() bool { return claude.count(host.RecReport) == 1 })
	claude.phase(host.PhaseEnded)
	if end := claude.last(host.RecTurnEnd); end["limit"] != nil || end["respondedAt"] == nil {
		t.Fatalf("reported: turn end = %v", end)
	}
}

func TestTurnEndHomeOfATrailingSeparator(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "claude-home")
	claude := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider = "claude"
		s.Profile.Adapter.Env["CLAUDE_CONFIG_DIR"] = dir + "/"
	})
	claude.start()
	claude.mustPrompt("task-1", "att-1", "nonce-claude-1", "fake:claude-usage-limit")
	claude.eventually("idle 1", func() bool { return claude.count(host.RecIdle) == 1 })
	end := claude.last(host.RecTurnEnd)
	if end["limit"] == nil || end["account"] != dir || end["home"] != dir {
		t.Fatalf("turn end = %v, want account and home %s", end, dir)
	}
}

func TestTurnEndRecordsTheRateLimits(t *testing.T) {
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider = "claude"
		s.Profile.Adapter.Env["CLAUDE_CONFIG_DIR"] = "/u/work/.claude"
	})
	e.start()
	before := time.Now()
	e.mustPrompt("task-1", "att-1", "nonce-rl-1", "fake:claude-rate-limits")
	e.eventually("idle 1", func() bool { return e.count(host.RecIdle) == 1 })
	end := e.last(host.RecTurnEnd)
	limits, _ := end["rateLimits"].([]any)
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(end["rateLimitsAt"]))
	if len(limits) != 2 || err != nil || at.Before(before) || end["provider"] != "claude" || end["account"] != "/u/work/.claude" || end["limit"] != nil {
		t.Fatalf("turn end = %v", end)
	}
	five, _ := limits[0].(map[string]any)
	week, _ := limits[1].(map[string]any)
	if five["rateLimitType"] != "five_hour" || five["utilization"] != 0.81 || five["resetsAt"] != float64(acptest.ClaudeResetsAt) ||
		week["rateLimitType"] != "seven_day" || week["utilization"] != 0.25 {
		t.Fatalf("rate limits = %v", limits)
	}
	e.mustPrompt("task-2", "att-2", "nonce-rl-2", "hello")
	e.eventually("idle 2", func() bool { return e.count(host.RecIdle) == 2 })
	if end := e.last(host.RecTurnEnd); end["rateLimits"] != nil || end["rateLimitsAt"] != nil {
		t.Fatalf("a turn without rate limits: %v", end)
	}
}

// ps can take seconds.
func TestLimitObservedBeforeTheProcessListing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo" })
	psDir := t.TempDir()
	sent, listed := filepath.Join(e.agent, "error.sent"), filepath.Join(e.agent, "listed")
	stub := fmt.Sprintf("#!/bin/sh\nif [ -e '%s' ]; then date -u +%%s > '%s'; /bin/sleep 1; fi\nexec /bin/ps \"$@\"\n", sent, listed)
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	e.mustPrompt("task-limit", "att-limit", "nonce-limit", "fake:timed-usage-limit")
	e.eventually("turn end", func() bool { return e.count(host.RecTurnEnd) == 1 })
	end := e.last(host.RecTurnEnd)
	limit, _ := end["limit"].(map[string]any)
	observed, err := time.Parse(time.RFC3339Nano, fmt.Sprint(limit["observedAt"]))
	if err != nil {
		t.Fatalf("turn end = %v", end)
	}
	raw, err := os.ReadFile(listed)
	if err != nil {
		t.Fatalf("the process listing did not run after the error: %v", err)
	}
	var listedAt int64
	fmt.Sscan(string(raw), &listedAt)
	var journaled time.Time
	for _, r := range e.records() {
		if r.Type == host.RecTurnEnd {
			journaled, _ = time.Parse(time.RFC3339Nano, r.At)
		}
	}
	if observed.Unix() > listedAt || !journaled.After(observed.Add(900*time.Millisecond)) {
		t.Fatalf("observed %s, listing started %d, journaled %s", observed, listedAt, journaled)
	}
}

func TestLimitResetInTheAdapterZone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		adapterTZ string
		want      string
	}{{"UTC", "2099-10-09T15:05:00Z"}, {"", "2099-10-09T07:05:00Z"}} {
		e := newEnv(t, func(s *host.Spec) {
			s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo"
			if c.adapterTZ != "" {
				s.Profile.Adapter.Env["TZ"] = c.adapterTZ
			}
		})
		e.start("TZ=Asia/Shanghai")
		e.mustPrompt("task-tz", "att-tz", "nonce-tz", "fake:codex-usage-limit")
		e.eventually("turn end", func() bool { return e.count(host.RecTurnEnd) == 1 })
		end := e.last(host.RecTurnEnd)
		if limit, _ := end["limit"].(map[string]any); limit["resetsAt"] != c.want {
			t.Errorf("host TZ=Asia/Shanghai, adapter TZ=%q: turn end = %v, want reset %s", c.adapterTZ, end, c.want)
		}
	}
}

func TestTurnEndWithoutProviderHasNoLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-codex-1", "fake:codex-usage-limit")
	e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
	if end := e.last(host.RecTurnEnd); end["limit"] != nil || end["respondedAt"] != nil || end["provider"] != nil {
		t.Fatalf("turn end = %v", end)
	}
}

func TestHeldJournalRead(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	h, err := e.hello()
	if err != nil {
		t.Fatal(err)
	}
	read := func(cursor int64, wait int) (host.JournalPage, time.Duration) {
		t.Helper()
		var p host.JournalPage
		began := time.Now()
		if err := e.call(host.MethodJournal, host.JournalParams{Cursor: cursor, Limit: 1, WaitMillis: wait}, &p); err != nil {
			t.Fatal(err)
		}
		return p, time.Since(began)
	}
	if p, took := read(h.Head, 300); len(p.Records) != 0 || took < 300*time.Millisecond {
		t.Fatalf("an empty held read ended after %s with %d records", took, len(p.Records))
	}
	if p, took := read(0, 30000); len(p.Records) != 1 || took > 10*time.Second {
		t.Fatalf("a read behind the head took %s with %d records", took, len(p.Records))
	}
	held := make(chan host.JournalPage, 1)
	go func() {
		var p host.JournalPage
		_ = e.call(host.MethodJournal, host.JournalParams{Cursor: h.Head, Limit: 1, WaitMillis: 30000}, &p)
		held <- p
	}()
	select {
	case p := <-held:
		t.Fatalf("the read was not held: %+v", p)
	case <-time.After(300 * time.Millisecond):
	}
	e.mustPrompt("task-1", "att-1", "nonce-held-1", "just answer")
	select {
	case p := <-held:
		if len(p.Records) != 1 || p.Next != h.Head+1 {
			t.Fatalf("held read = %+v", p)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the held read did not answer the new record")
	}
}

func TestSecondInvalidTypedReportIsRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-typed-1", "just answer")
	e.phase(host.PhaseEnded)
	bad := host.Report{AttemptID: "att-1", Outcome: "succeeded", Summary: "looks fine"}
	bad.Verdict = "go"
	_, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: bad})
	if rpcCode(err) != host.CodeRejected || !strings.Contains(err.Error(), "A second invalid call is recorded without the typed fields") {
		t.Fatalf("first: %v", err)
	}
	if e.count(host.RecReport) != 0 {
		t.Fatal("a refused report was journaled")
	}
	out, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: bad})
	var res host.ReportResult
	if err != nil || json.Unmarshal(out, &res) != nil || res.Seq == 0 || res.TypedUnknown != "verdict must be GO or NOGO" {
		t.Fatalf("second = %s %v", out, err)
	}
	if rep := e.last(host.RecReport)["report"].(map[string]any); rep["summary"] != "looks fine" || rep["verdict"] != "go" {
		t.Fatalf("journaled = %v", rep)
	}
	e.mustPrompt("task-2", "att-2", "nonce-typed-2", "just answer")
	e.phase(host.PhaseEnded)
	bad.AttemptID = "att-2"
	if _, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: bad}); rpcCode(err) != host.CodeRejected {
		t.Fatalf("another attempt: %v", err)
	}
}

func TestReportHeadIsChecked(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	work := e.spec.Cwd
	gitIn := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", work, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).Output()
		if err != nil {
			t.Fatal(args, err)
		}
		return strings.TrimSpace(string(out))
	}
	gitIn("init", "-q")
	gitIn("commit", "-q", "--allow-empty", "-m", "a")
	real := gitIn("rev-parse", "HEAD")
	gitIn("checkout", "-q", "-b", "side")
	gitIn("commit", "-q", "--allow-empty", "-m", "b")
	side := gitIn("rev-parse", "HEAD")
	gitIn("checkout", "-q", "-")
	gitIn("tag", "-a", "release", "-m", "tag", real)
	tag := gitIn("rev-parse", "refs/tags/release")
	e.start()
	report := func(attempt, head string) (host.ReportResult, error) {
		t.Helper()
		e.mustPrompt("task-"+attempt, attempt, "nonce-head-"+attempt, "just answer")
		e.phase(host.PhaseEnded)
		r := host.Report{AttemptID: attempt, Outcome: "succeeded", Summary: "done"}
		r.Head, r.HeadUnverified = head, "forged by the executor"
		if head != "" {
			r.Verdict = outputs.GO
		}
		out, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: r})
		var res host.ReportResult
		if err == nil {
			err = json.Unmarshal(out, &res)
		}
		return res, err
	}
	fake := real[:8] + strings.Repeat("0", 32)
	if _, err := report("att-1", fake); rpcCode(err) != host.CodeRejected || !strings.Contains(err.Error(), "head "+fake+" is not a commit in this repository. Run git rev-parse HEAD") ||
		e.count(host.RecReport) != 0 {
		t.Fatalf("fabricated head: %v", err)
	}
	r := host.Report{AttemptID: "att-1", Outcome: "succeeded", Summary: "done"}
	r.Verdict, r.Head = outputs.GO, fake
	out, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: r})
	var res host.ReportResult
	if err != nil || json.Unmarshal(out, &res) != nil || res.HeadUnverified != "not a commit in the repository of the work tree" || res.TypedUnknown != "" {
		t.Fatalf("second = %s %v", out, err)
	}
	rec := e.last(host.RecReport)
	if rep := rec["report"].(map[string]any); rep["head"] != fake || rep["headUnverified"] != res.HeadUnverified {
		t.Fatalf("journaled = %v", rec)
	}
	// An annotated tag's own sha is no commit, though git peels it to one.
	if _, err := report("att-6", tag); rpcCode(err) != host.CodeRejected || !strings.Contains(err.Error(), "head "+tag+" is not a commit") {
		t.Fatalf("tag object: %v", err)
	}
	for _, c := range []struct{ attempt, head string }{{"att-2", real}, {"att-3", side}} {
		if res, err := report(c.attempt, c.head); err != nil || res.HeadUnverified != "" {
			t.Fatalf("%s: %+v %v", c.head, res, err)
		}
		if rep := e.last(host.RecReport)["report"].(map[string]any); rep["head"] != c.head || rep["headUnverified"] != nil {
			t.Fatalf("journaled = %v", rep)
		}
	}
	if err := os.RemoveAll(filepath.Join(work, ".git")); err != nil {
		t.Fatal(err)
	}
	if res, err := report("att-4", fake); err != nil || !strings.HasPrefix(res.HeadUnverified, "git could not check it: ") {
		t.Fatalf("outside git: %+v %v", res, err)
	}
	// The executor cannot set the mark, even without a head.
	if res, err := report("att-5", ""); err != nil || res.HeadUnverified != "" || res.TypedUnknown != "" {
		t.Fatalf("forged mark: %+v %v", res, err)
	}
}

func TestSecondInvalidToolFeedbackIsRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-feedback-1", "just answer")
	e.phase(host.PhaseEnded)
	bad := host.Report{AttemptID: "att-1", Outcome: "succeeded", Summary: "done"}
	bad.ToolFeedback = slices.Repeat([]outputs.ToolFeedback{{Tool: "git", Problem: "slow", Suggestion: "cache"}}, outputs.MaxToolFeedback+1)
	if _, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: bad}); rpcCode(err) != host.CodeRejected ||
		!strings.Contains(err.Error(), "toolFeedback holds at most 5 items") || e.count(host.RecReport) != 0 {
		t.Fatalf("first: %v", err)
	}
	out, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: bad})
	var res host.ReportResult
	if err != nil || json.Unmarshal(out, &res) != nil || res.Seq == 0 || res.TypedUnknown != "toolFeedback holds at most 5 items" {
		t.Fatalf("second = %s %v", out, err)
	}
}

func TestGenericProfileReadsTheDeclaredAgent(t *testing.T) {
	t.Parallel()
	for agent, want := range map[string]any{
		"@agentclientprotocol/codex-acp":        "Selected model is at capacity. Please try a different model.",
		"@agentclientprotocol/claude-agent-acp": nil,
	} {
		e := newEnv(t, nil)
		e.start("FAKE_ACP_AGENT_NAME=" + agent)
		e.mustPrompt("task-1", "att-1", "nonce-cap-1", "fake:capacity")
		e.phase(host.PhaseEnded)
		e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
		if got := e.last(host.RecIdle)["harnessError"]; got != want {
			t.Errorf("%s: harness error %v, want %v", agent, got, want)
		}
	}
}

func TestHelloShowsTheTier(t *testing.T) {
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider = "claude"
		s.Profile.Adapter.Env["CLAUDE_CONFIG_DIR"] = "/u/work/.claude"
	})
	e.start()
	tier := func() host.TierNotice {
		t.Helper()
		h, err := e.hello()
		if err != nil || h.Tier == nil {
			t.Fatalf("hello = %+v, %v", h.Tier, err)
		}
		return *h.Tier
	}
	if h, err := e.hello(); err != nil || h.Tier != nil {
		t.Fatalf("before a notice: %+v, %v", h.Tier, err)
	}
	e.mustPrompt("task-1", "att-1", "nonce-tier-1", "fake:auth-status=account")
	e.eventually("idle 1", func() bool { return e.count(host.RecIdle) == 1 })
	first := tier()
	if first != (host.TierNotice{Provider: "claude", Account: "/u/work/.claude", Tier: "max", Seq: first.Seq}) || first.Seq < 1 {
		t.Fatalf("tier = %+v", first)
	}
	if end := e.last(host.RecTurnEnd); end["tier"] != nil || end["tierAt"] != nil {
		t.Fatalf("the turn end journals a tier: %v", end)
	}
	// No file of the host keeps an account detail, nor the tier.
	err := filepath.WalkDir(e.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSocket != 0 {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && (strings.Contains(string(raw), acptest.AuthEmail) || strings.Contains(string(raw), acptest.AuthOrg) || strings.Contains(string(raw), `"tier"`)) {
			t.Errorf("%s keeps an account detail", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e.mustPrompt("task-2", "att-2", "nonce-tier-2", "hello")
	e.eventually("idle 2", func() bool { return e.count(host.RecIdle) == 2 })
	if got := tier(); got != first {
		t.Fatalf("no new notice: %+v", got)
	}
	e.mustPrompt("task-3", "att-3", "nonce-tier-3", "fake:auth-status=none")
	e.eventually("idle 3", func() bool { return e.count(host.RecIdle) == 3 })
	if got := tier(); got.Tier != "" || got.Provider != "claude" || got.Seq <= first.Seq {
		t.Fatalf("signed out: %+v", got)
	}

	codex := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo" })
	codex.start()
	codex.mustPrompt("task-1", "att-1", "nonce-tier-c", "fake:auth-status=account")
	codex.eventually("idle", func() bool { return codex.count(host.RecIdle) == 1 })
	if h, err := codex.hello(); err != nil || h.Tier != nil {
		t.Fatalf("codex: %+v, %v", h.Tier, err)
	}
}
