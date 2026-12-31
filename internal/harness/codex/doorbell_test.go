package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func noCodex() (string, error) { return "", errors.New("not on PATH") }

func (s *appServer) adds() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any{}, s.queueAdds...)
}

// consume empties the thread's queue: Codex started the queued turns.
func (s *appServer) consume() { s.set(func(s *appServer) { s.queued = nil }) }

// outside is a thread the shared app-server has not loaded, with a doorbell
// plugin that never finds a codex binary.
func outside(t *testing.T) (*appServer, Plugin, harness.Target, error) {
	t.Helper()
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.status = "notLoaded" })
	cause := Probe(context.Background(), s.home, "thr-1")
	if cause == nil {
		t.Fatal("a thread the shared app-server has not loaded is reachable")
	}
	return s, Plugin{bells: newBells(noCodex, os.Environ)}, target(s.home, "thr-1"), cause
}

func ringFor(t *testing.T, p Plugin, tg harness.Target, cause error, s *appServer, newest int64, want string, adds int) {
	t.Helper()
	if got := p.Ring(context.Background(), tg, cause, newest); !strings.Contains(got, want) || len(s.adds()) != adds {
		t.Fatalf("notice %d: status %q (want %q), adds %d (want %d)", newest, got, want, len(s.adds()), adds)
	}
}

func TestDoorbellOncePerNewNotice(t *testing.T) {
	s, p, tg, cause := outside(t)
	got := p.Ring(context.Background(), tg, cause, 1)
	if !strings.Contains(got, "Cuejack queued a wake-up message") || !strings.Contains(got, "consumption and content-hook handoff are unverified") || len(s.adds()) != 1 {
		t.Fatalf("queue acceptance status = %q, adds %d", got, len(s.adds()))
	}

	add := s.adds()[0]
	input, _ := json.Marshal(add["input"])
	if add["threadId"] != "thr-1" || !strings.HasPrefix(add["clientUserMessageId"].(string), "cjbell_") ||
		string(input) != `[{"text":"`+Doorbell+`","text_elements":[],"type":"text"}]` {
		t.Fatalf("add = %v", add)
	}
	s.mu.Lock()
	caps, _ := s.inits[len(s.inits)-1]["capabilities"].(map[string]any)
	s.mu.Unlock()
	if caps["experimentalApi"] != true {
		t.Fatalf("initialize without the experimental API: %v", caps)
	}
	ringFor(t, p, tg, cause, s, 1, "for these notices", 1)
	s.consume()
	ringFor(t, p, tg, cause, s, 1, "for these notices", 1)
	// A newer notice while the doorbell is still queued: that doorbell's turn
	// takes it too.
	s.set(func(s *appServer) {
		s.queued = []map[string]any{{"id": "q", "input": add["input"], "clientUserMessageId": add["clientUserMessageId"]}}
	})
	ringFor(t, p, tg, cause, s, 2, "waits in the thread's queue", 1)
	s.consume()
	ringFor(t, p, tg, cause, s, 3, "Cuejack queued a wake-up message", 2)
	// The owner's own queued message is not a doorbell.
	s.set(func(s *appServer) {
		s.queued = []map[string]any{{"id": "o", "input": []any{map[string]any{"type": "text", "text": Doorbell}}, "clientUserMessageId": "mine"}}
	})
	ringFor(t, p, tg, cause, s, 4, "Cuejack queued a wake-up message", 3)
}

func TestDoorbellNeedsTheQueueList(t *testing.T) {
	s, p, tg, cause := outside(t)
	s.set(func(s *appServer) { s.listError = true })
	ringFor(t, p, tg, cause, s, 1, "could not read the thread's queue", 0)
	s.set(func(s *appServer) { s.listError = false })
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 1)
}

func TestDoorbellConsumedBeforeTheAddAnswer(t *testing.T) {
	s, p, tg, cause := outside(t)
	s.set(func(s *appServer) { s.consumeAdds = true })
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 1)
	ringFor(t, p, tg, cause, s, 2, "Cuejack queued a wake-up message", 2)
}

// cancelAtAdd ends a call once the server has the n-th add, whose answer
// never comes. The bound only ends a hang.
func cancelAtAdd(s *appServer, n int, cancel func()) {
	defer cancel()
	for end := time.Now().Add(20 * time.Second); len(s.adds()) < n && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
}

func TestDoorbellUnknownAndRefusedAdds(t *testing.T) {
	s, p, tg, cause := outside(t)
	s.set(func(s *appServer) { s.queueSilent = true })
	ctx, cancel := context.WithCancel(context.Background())
	go cancelAtAdd(s, 1, cancel)
	got := p.Ring(ctx, tg, cause, 1)
	cancel()
	if !strings.Contains(got, "outcome of the wake-up message is unknown") || len(s.adds()) != 1 {
		t.Fatalf("status = %q, adds = %d", got, len(s.adds()))
	}
	s.set(func(s *appServer) { s.queueSilent = false })
	got = p.Ring(context.Background(), tg, cause, 1)
	if !strings.Contains(got, "wake-up attempt was recorded") || !strings.Contains(got, "queue acceptance, consumption and content-hook handoff are unverified") || strings.Contains(got, "Cuejack queued") || len(s.adds()) != 1 {
		t.Fatalf("unknown repeat overclaims or retries: %q, adds %d", got, len(s.adds()))
	}

	ringFor(t, p, tg, cause, s, 2, "waits in the thread's queue", 1)
	s.consume()
	ringFor(t, p, tg, cause, s, 3, "Cuejack queued a wake-up message", 2)
	s.consume()
	s.set(func(s *appServer) { s.queueError = -32600 })
	ringFor(t, p, tg, cause, s, 4, "could not queue a wake-up message", 3)
	s.set(func(s *appServer) { s.queueError = 0 })
	ringFor(t, p, tg, cause, s, 4, "Cuejack queued a wake-up message", 4)
}

func TestDoorbellThroughThePrivateAppServer(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "cj-bell-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	log := filepath.Join(t.TempDir(), "requests.jsonl")
	t.Setenv(fakeAppServerEnv, log)
	t.Setenv("CODEX_SQLITE_HOME", "/elsewhere")
	ctx := context.Background()
	cause := Probe(ctx, home, "thr-9")
	var ns *notShared
	if !errors.As(cause, &ns) || ns.shared {
		t.Fatalf("no socket: %v", cause)
	}
	if got := (Plugin{bells: newBells(noCodex, os.Environ)}).Ring(ctx, target(home, "thr-9"), cause, 1); !strings.Contains(got, "no codex binary") {
		t.Fatalf("without codex: %q", got)
	}
	self, _ := os.Executable()
	p := Plugin{bells: newBells(func() (string, error) { return self, nil }, os.Environ)}
	if got := p.Ring(ctx, target(home, "thr-9"), cause, 1); !strings.Contains(got, "Cuejack queued a wake-up message") {
		t.Fatalf("status = %q", got)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var r struct {
			Method     string         `json:"method"`
			Params     map[string]any `json:"params"`
			CodexHome  string         `json:"codexHome"`
			SqliteHome string         `json:"sqliteHome"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if r.CodexHome != home || r.SqliteHome != "" {
			t.Fatalf("app-server env: home %q, sqlite home %q", r.CodexHome, r.SqliteHome)
		}
		if r.Method == "initialize" && r.Params["capabilities"].(map[string]any)["experimentalApi"] != true {
			t.Fatalf("initialize = %v", r.Params)
		}
		if strings.HasPrefix(r.Method, "thread/queue/") && r.Params["threadId"] != "thr-9" {
			t.Fatalf("%s = %v", r.Method, r.Params)
		}
		methods = append(methods, r.Method)
	}
	if strings.Join(methods, " ") != "initialize initialized thread/queue/list thread/queue/add" {
		t.Fatalf("requests = %v", methods)
	}
}

func TestOtherCausesNeverRing(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	p := Plugin{bells: newBells(noCodex, os.Environ)}
	other := errors.New("the Codex thread waits on its user (waitingOnApproval)")
	if got := p.Ring(ctx, target(s.home, "thr-1"), other, 1); got != other.Error() || len(s.adds()) != 0 {
		t.Fatalf("status = %q, adds = %d", got, len(s.adds()))
	}
	s.set(func(s *appServer) { s.status = "notLoaded" })
	cause := Probe(ctx, s.home, "thr-1")
	if got := (Plugin{}).Ring(ctx, target(s.home, "thr-1"), cause, 1); got != cause.Error() || len(s.adds()) != 0 {
		t.Fatalf("zero plugin: %q, adds = %d", got, len(s.adds()))
	}
}

func TestDispatcherRingsOnlyOutsideTheSharedServer(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.status = "notLoaded" })
	ctx, cancel := context.WithCancel(context.Background())
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	p := Plugin{bells: newBells(noCodex, os.Environ)}
	reg, _ := harness.NewRegistry(p)
	done := make(chan struct{})
	go func() {
		defer close(done)
		delivery.Run(ctx, store, reg, delivery.Options{Interval: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond})
	}()
	defer func() { cancel(); <-done; store.Close() }()
	me := "codex:thr-1"
	addr, _ := json.Marshal(Address{CodexHome: s.home})
	if _, err := store.RegisterOriginator(ctx, me, addr); err != nil {
		t.Fatal(err)
	}
	finish := func(key string) {
		t.Helper()
		tk, _, err := store.Delegate(ctx, task.Delegate{Originator: me, Key: key, Profile: "p", Brief: "b " + key, Cwd: "/w"})
		if err != nil {
			t.Fatal(err)
		}
		c, _ := store.Context(ctx, tk.ContextID)
		store.SetIncarnation(ctx, c.SessionID, "inc")
		a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "go" })
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
			{Seq: 2, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}); err != nil {
			t.Fatal(err)
		}
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	status := func() string { o, _ := store.OriginatorByID(ctx, me); return o.Status }

	finish("k1")
	until("the doorbell", func() bool { return len(s.adds()) == 1 && strings.Contains(status(), "queued a wake-up message") })
	// The queue took the doorbell, but the hook did not take the notices (not
	// trusted): no second doorbell for the same notices.
	s.consume()
	until("a later pass for the same notices", func() bool { return strings.Contains(status(), "for these notices") })
	if n := len(s.adds()); n != 1 {
		t.Fatalf("a second doorbell for the same notices: adds = %d", n)
	}
	finish("k2")
	until("a doorbell for the newer notice", func() bool { return len(s.adds()) == 2 })
	// The hook takes them; nothing is pending, so nothing rings.
	s.consume()
	if d, err := store.HandDigest(ctx, me, Name, "t1", task.DigestOptions{Fit: delivery.Tools(nil).Fit}); err != nil || d == nil {
		t.Fatal(d, err)
	}
	time.Sleep(150 * time.Millisecond)
	if n := len(s.adds()); n != 2 {
		t.Fatalf("a doorbell with nothing pending: adds = %d", n)
	}
	// On the shared app-server the thread takes a pushed digest, never a doorbell.
	s.set(func(s *appServer) { s.status = "idle" })
	finish("k3")
	until("the push", func() bool { return s.startCount() == 1 })
	if n := len(s.adds()); n != 2 {
		t.Fatalf("a doorbell into a thread on the shared app-server: adds = %d", n)
	}
}

func TestStdioTimeoutEndsOnlyItsOwnChild(t *testing.T) {
	dir := t.TempDir()
	pidFile, bin := filepath.Join(dir, "pid"), filepath.Join(dir, "fake-codex")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\necho $$ > %q\nexec /bin/sleep 300\n", pidFile)), 0o700); err != nil {
		t.Fatal(err)
	}
	other := exec.Command("/bin/sleep", "300")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { other.Process.Kill(); other.Wait() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel after the child records its identity, and time the call from that
	// cancel: a deadline from the start also covered the script's start.
	// Immediate cancellation kills it before Wait, so a fixed startup sleep
	// cannot prove that a child existed or that only its group was ended.
	var cancelled atomic.Int64
	go func() {
		defer func() { cancelled.Store(time.Now().UnixNano()); cancel() }()
		for wait := time.Now().Add(30 * time.Second); time.Now().Before(wait); time.Sleep(10 * time.Millisecond) {
			if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
				return
			}
		}
	}()
	_, err := newBells(func() (string, error) { return bin, nil }, os.Environ).stdio(ctx, dir)
	at := cancelled.Load()
	if at == 0 {
		t.Fatalf("the call ended before the child recorded its pid: %v", err)
	}
	if took := time.Since(time.Unix(0, at)); err == nil || took > 4*time.Second {
		t.Fatalf("timeout cleanup: %v %v after the cancel", err, took)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("the child %d still exists: %v", pid, err)
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("another process group was killed: %v", err)
	}
}

// Identify names the thread with no side effect; an
// ordinary call still joins and registers once.
func TestIdentifyKeepsBindsSideEffectsToBind(t *testing.T) {
	var joined, registered int
	b := &Binder{Home: t.TempDir(),
		Join:     func(context.Context, string, json.RawMessage) error { joined++; return nil },
		Register: func(context.Context, string, json.RawMessage) error { registered++; return nil }}
	call := harness.Call{Meta: json.RawMessage(`{"threadId":"child","sessionId":"root"}`), Arguments: json.RawMessage(`{"fixture":1}`)}
	for range 3 {
		if id, args, err := b.Identify(call); err != nil || id != "codex:child" || string(args) != string(call.Arguments) {
			t.Fatalf("Identify: %s %s %v", id, args, err)
		}
	}
	if joined != 0 || registered != 0 {
		t.Fatal("Identify had side effects")
	}
	for range 3 {
		if id, _, err := b.Bind(context.Background(), call); err != nil || id != "codex:child" {
			t.Fatalf("Bind: %s %v", id, err)
		}
	}
	if joined != 1 || registered != 1 {
		t.Fatalf("Bind: joined %d, registered %d", joined, registered)
	}
}

func (s *appServer) deleted() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any{}, s.deletes...)
}

func TestWithdrawDeletesOnlyOurDoorbell(t *testing.T) {
	s, p, tg, cause := outside(t)
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 1)
	ours := s.adds()[0]["clientUserMessageId"]
	s.set(func(s *appServer) {
		s.queued = append(s.queued,
			map[string]any{"id": "owner-same", "input": []any{map[string]any{"type": "text", "text": Doorbell}}, "clientUserMessageId": "mine"},
			map[string]any{"id": "owner-other", "input": []any{map[string]any{"type": "text", "text": "later"}}, "clientUserMessageId": "cjbell_x"})
	})
	if err := p.Withdraw(context.Background(), tg); err != nil {
		t.Fatal(err)
	}
	del := s.deleted()
	if len(del) != 1 || del[0]["threadId"] != "thr-1" || del[0]["queuedSubmissionId"] != "q1" {
		t.Fatalf("deletes = %v (ours was %v)", del, ours)
	}
	s.mu.Lock()
	left := len(s.queued)
	s.mu.Unlock()
	if left != 2 {
		t.Fatalf("an owner item was deleted: %d left", left)
	}
	// The same notices are still pending (the hook took others): ring again.
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 2)
}

func TestFailedWithdrawIsNotRetried(t *testing.T) {
	s, p, tg, cause := outside(t)
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 1)
	s.set(func(s *appServer) { s.deleteError = true })
	if err := p.Withdraw(context.Background(), tg); err == nil {
		t.Fatal("a failed delete was not reported")
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(s.deleted()); n != 1 {
		t.Fatalf("deletes = %d", n)
	}
	// The doorbell is still queued: no second one.
	ringFor(t, p, tg, cause, s, 1, "waits in the thread's queue", 1)
}

func TestQueueGateHonorsTheDeadline(t *testing.T) {
	s, p, tg, cause := outside(t)
	release, err := p.bells.acquire(context.Background(), tg.Originator)
	if err != nil {
		t.Fatal(err)
	}
	ended, end := context.WithCancel(context.Background())
	end()
	for _, call := range []func() string{
		func() string { return p.Ring(ended, tg, cause, 1) },
		func() string { return fmt.Sprint(p.Withdraw(ended, tg)) },
	} {
		done := make(chan string, 1)
		go func() { done <- call() }()
		select {
		case got := <-done:
			if got == "<nil>" {
				t.Fatal("a withdrawal past its time reported success")
			}
		case <-time.After(20 * time.Second):
			t.Fatal("a call past its time waited for the gate")
		}
	}
	release()
	// A live withdrawal holds the gate in its list; a Ring whose time ends
	// meanwhile returns at its deadline.
	hold, listed := make(chan struct{}), make(chan struct{})
	s.set(func(s *appServer) { s.listHold, s.listed = hold, listed })
	withdrawn := make(chan error, 1)
	go func() { withdrawn <- p.Withdraw(context.Background(), tg) }()
	select {
	case <-listed:
	case <-time.After(5 * time.Second):
		close(hold)
		t.Fatal("the withdrawal did not reach its list")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	start := time.Now()
	got := p.Ring(ctx, tg, cause, 1)
	cancel()
	if elapsed := time.Since(start); elapsed > 10*time.Second || !strings.Contains(got, "did not end in time") {
		t.Fatalf("ring behind a live withdrawal: %q after %v", got, elapsed)
	}
	close(hold)
	if err := <-withdrawn; err != nil {
		t.Fatal(err)
	}
	if len(s.adds()) != 0 || len(s.deleted()) != 0 {
		t.Fatalf("adds %d, deletes %d", len(s.adds()), len(s.deleted()))
	}
	// Nothing was marked: the next Ring for notice 1 adds.
	s.set(func(s *appServer) { s.listHold, s.listed = nil, nil })
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 1)
}

func TestUnreadableQueueEntriesFailTheList(t *testing.T) {
	for _, data := range []any{
		[]any{nil},
		[]any{map[string]any{}},
		[]any{map[string]any{"id": "q", "input": "text"}},
		[]any{map[string]any{"id": "q", "input": []any{map[string]any{}}}},
		[]any{map[string]any{"id": "", "input": []any{map[string]any{"type": "text", "text": Doorbell}}}},
		[]any{map[string]any{"id": "q", "clientUserMessageId": 7, "input": []any{map[string]any{"type": "text", "text": Doorbell}}}},
	} {
		s, p, tg, cause := outside(t)
		s.set(func(s *appServer) { s.listReply = map[string]any{"data": data, "nextCursor": nil} })
		ringFor(t, p, tg, cause, s, 1, "could not read the thread's queue", 0)
		if err := p.Withdraw(context.Background(), tg); err == nil || len(s.deleted()) != 0 {
			t.Fatalf("%v: withdraw = %v, deletes = %d", data, err, len(s.deleted()))
		}
	}
}

func TestNoticeBeforeTheWithdrawalRingsAgain(t *testing.T) {
	s, p, tg, cause := outside(t)
	ringFor(t, p, tg, cause, s, 1, "Cuejack queued a wake-up message", 1)
	ringFor(t, p, tg, cause, s, 2, "A wake-up message waits in the thread's queue", 1)
	if err := p.Withdraw(context.Background(), tg); err != nil || len(s.deleted()) != 1 {
		t.Fatalf("withdraw: %v, deletes %v", err, s.deleted())
	}
	ringFor(t, p, tg, cause, s, 2, "Cuejack queued a wake-up message", 2)
}
