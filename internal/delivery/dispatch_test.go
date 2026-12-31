package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fakePlugin is a push plugin whose session is scripted by the test.
type fakePlugin struct {
	mu    sync.Mutex
	open  error // Open's answer
	ready error // Ready's answer
	busy  bool  // Ready reports a running turn
	// The running turn's id ("" none); turn statuses by id; Interrupt's
	// error (an unknown outcome when set, landing the interrupt when
	// lands); turns interrupted and deliveries steered; noTurns opens
	// sessions without turn controls.
	turn         string
	statuses     map[string]string
	interruptErr error
	lands        bool
	interrupted  []string
	steered      []harness.Delivery
	noTurns      bool
	receiptTurn  string // the turn ReceiptTurn names
	// recentDelay slows each session read (RecentTurns, TurnStatus);
	// recentCalls counts them.
	recentDelay time.Duration
	recentCalls int
	sendErr     error          // Send's answer
	record      bool           // whether a successful send lands in the session
	inbox       map[string]int // delivery id -> times recorded by the session
	sent        []harness.Delivery
	targets     []harness.Target
}

func newFake() *fakePlugin { return &fakePlugin{record: true, inbox: map[string]int{}} }

func (p *fakePlugin) Name() string       { return "fake" }
func (p *fakePlugin) Kind() harness.Kind { return harness.Push }
func (p *fakePlugin) CheckAddress(a json.RawMessage) error {
	return nil
}
func (p *fakePlugin) Open(_ context.Context, t harness.Target) (harness.Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.targets = append(p.targets, t)
	if p.open != nil {
		return nil, p.open
	}
	if p.noTurns {
		return basicSession{fakeSession{p}}, nil
	}
	return fakeSession{p}, nil
}

// basicSession is a push session without turn controls.
type basicSession struct{ s fakeSession }

func (b basicSession) Ready(ctx context.Context) (bool, error)            { return b.s.Ready(ctx) }
func (b basicSession) Send(ctx context.Context, d harness.Delivery) error { return b.s.Send(ctx, d) }
func (b basicSession) Received(ctx context.Context, id string) (bool, error) {
	return b.s.Received(ctx, id)
}
func (b basicSession) Close() {}

func (s fakeSession) Steer(_ context.Context, turnID string, d harness.Delivery) error {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	if turnID != s.p.turn || s.p.turn == "" {
		return fmt.Errorf("expected active turn id %s: %w", turnID, harness.ErrRejected)
	}
	s.p.steered = append(s.p.steered, d)
	s.p.inbox[d.ID]++
	return nil
}

func (s fakeSession) Interrupt(_ context.Context, turnID string) error {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	if turnID != s.p.turn || s.p.turn == "" {
		return fmt.Errorf("expected active turn id %s: %w", turnID, harness.ErrRejected)
	}
	if s.p.interruptErr != nil && !s.p.lands {
		return s.p.interruptErr
	}
	s.p.interrupted = append(s.p.interrupted, turnID)
	if s.p.statuses == nil {
		s.p.statuses = map[string]string{}
	}
	s.p.statuses[turnID], s.p.turn, s.p.busy = "interrupted", "", false
	return s.p.interruptErr
}

func (s fakeSession) RecentTurns(ctx context.Context) (map[string]string, error) {
	s.p.mu.Lock()
	s.p.recentCalls++
	delay := s.p.recentDelay
	out := map[string]string{}
	for id, st := range s.p.statuses {
		out[id] = st
	}
	if s.p.turn != "" {
		out[s.p.turn] = "inProgress"
	}
	s.p.mu.Unlock()
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return out, nil
}

func (s fakeSession) ReceiptTurn(string) string {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	return s.p.receiptTurn
}

func (s fakeSession) TurnStatus(ctx context.Context, turnID string) (string, error) {
	s.p.mu.Lock()
	s.p.recentCalls++ // a session read, like RecentTurns
	delay := s.p.recentDelay
	s.p.mu.Unlock()
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	if turnID == s.p.turn {
		return "inProgress", nil
	}
	return s.p.statuses[turnID], nil
}

type fakeSession struct{ p *fakePlugin }

func (s fakeSession) Ready(context.Context) (bool, error) {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	return !s.p.busy, s.p.ready
}

func (s fakeSession) Send(_ context.Context, d harness.Delivery) error {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	s.p.sent = append(s.p.sent, d)
	if s.p.record && !errors.Is(s.p.sendErr, harness.ErrRejected) {
		s.p.inbox[d.ID]++
	}
	return s.p.sendErr
}

func (s fakeSession) Received(_ context.Context, id string) (bool, error) {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	return s.p.inbox[id] == 1, nil
}

func (s fakeSession) Close() {}

func (p *fakePlugin) set(f func(p *fakePlugin)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakePlugin) sends() []harness.Delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]harness.Delivery(nil), p.sent...)
}

type env struct {
	t     *testing.T
	ctx   context.Context
	store *task.Store
	p     *fakePlugin
	seq   map[string]int64
	turns map[string]int
	stop  func()
}

const me = "fake:thread-1"

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}

// start runs the dispatcher with a fast interval until the test ends.
func start(t *testing.T, register bool) *env {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: context.Background(), store: store, p: newFake(), seq: map[string]int64{}, turns: map[string]int{}}
	if register {
		if _, err := store.RegisterOriginator(e.ctx, me, json.RawMessage(`{"where":"here"}`)); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := harness.NewRegistry(e.p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, store, reg, Options{Interval: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond})
	}()
	e.stop = func() { cancel(); <-done }
	t.Cleanup(func() { e.stop(); store.Close() })
	return e
}

// run delegates a task for me and sends its first turn.
func (e *env) run(key string) (taskID, session, attemptID string) {
	e.t.Helper()
	tk, _, err := e.store.Delegate(e.ctx, task.Delegate{Originator: me, Key: key, Profile: "fake", Brief: "do " + key, Cwd: "/work"})
	if err != nil {
		e.t.Fatal(err)
	}
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.store.SetIncarnation(e.ctx, c.SessionID, "inc"); err != nil {
		e.t.Fatal(err)
	}
	a, err := e.store.NextAttempt(e.ctx, c.SessionID, func(task.Framing) string { return "go" })
	if err != nil || a == nil {
		e.t.Fatal(a, err)
	}
	e.turns[c.SessionID]++
	e.observe(c.SessionID, task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: e.turns[c.SessionID]})
	return tk.ID, c.SessionID, a.ID
}

func (e *env) observe(session string, obs ...task.Observation) {
	e.t.Helper()
	from := e.seq[session]
	for i := range obs {
		obs[i].Seq = from + int64(i) + 1
	}
	if err := e.store.Import(e.ctx, session, from, from+int64(len(obs)), obs); err != nil {
		e.t.Fatal(err)
	}
	e.seq[session] = from + int64(len(obs))
}

func (e *env) report(session, attemptID string) {
	e.observe(session, task.Observation{Kind: task.ObsReport, AttemptID: attemptID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done " + attemptID}})
}

func (e *env) idle(session, attemptID string) {
	e.observe(session, task.Observation{Kind: task.ObsTurnEnd, Turn: e.turns[session], StopReason: "end_turn"},
		task.Observation{Kind: task.ObsIdle, AttemptID: attemptID})
}

func (e *env) pending() []task.Notice {
	e.t.Helper()
	n, err := e.store.Notices(e.ctx, me, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// until waits for a state the dispatcher reaches and keeps; it returns as
// soon as it holds, so only a failing wait spends the window. A pass is a
// few ledger transactions: under -race at load 60-100, 5 s missed a
// delivery.
func (e *env) until(what string, cond func() bool) {
	e.t.Helper()
	testenv.Eventually(e.t, what, 30*time.Second, cond)
}

func (e *env) status() string {
	o, err := e.store.OriginatorByID(e.ctx, me)
	if err != nil {
		return "unregistered"
	}
	return o.Status
}

func TestReceiptIsTheOnlyDelivery(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	// The session takes the input but does not show it yet.
	e.p.set(func(p *fakePlugin) { p.record = false })
	_, s, a := e.run("k1")
	e.report(s, a)
	e.until("a send", func() bool { return len(e.p.sends()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := e.pending(); len(n) != 1 {
		t.Fatalf("a send without receipt acknowledged: %+v", n)
	}
	d := e.p.sends()[0]
	if !strings.Contains(d.Text, "result") || strings.Contains(d.Text, me) {
		t.Fatalf("digest text = %q", d.Text)
	}
	// The receipt shows: now, and only now, the notice is acknowledged.
	e.p.set(func(p *fakePlugin) { p.inbox[d.ID] = 1 })
	e.until("receipt", func() bool { return len(e.pending()) == 0 })
	if got := len(e.p.sends()); got != 1 {
		t.Fatalf("sent %d times", got)
	}
	dg, err := e.store.DigestByID(e.ctx, d.ID)
	if err != nil || dg.Phase != task.DigestDelivered {
		t.Fatalf("digest = %+v, %v", dg, err)
	}
}

func TestLostReceiptIsNeverResent(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	// The send's outcome is unknown and the session never shows it.
	e.p.set(func(p *fakePlugin) { p.record, p.sendErr = false, fmt.Errorf("connection reset") })
	_, s, a := e.run("k1")
	e.report(s, a)
	e.until("a send", func() bool { return len(e.p.sends()) == 1 })
	e.p.set(func(p *fakePlugin) { p.sendErr = nil })
	time.Sleep(150 * time.Millisecond)
	if got := len(e.p.sends()); got != 1 {
		t.Fatalf("resent: %d sends", got)
	}
	// The notice stays readable by pull, and the digest says why it waits.
	if n := e.pending(); len(n) != 1 {
		t.Fatalf("pending = %+v", n)
	}
	dg, _ := e.store.DigestByID(e.ctx, e.p.sends()[0].ID)
	if dg.Phase != task.DigestSending || !strings.Contains(dg.Detail, "never sent again") {
		t.Fatalf("digest = %+v", dg)
	}
	// A new notice goes into a new digest; the lost one is still not resent.
	tk2, s2, a2 := e.run("k2")
	e.p.set(func(p *fakePlugin) { p.record = true })
	e.report(s2, a2)
	e.until("second digest", func() bool { return len(e.p.sends()) == 2 })
	second := e.p.sends()[1]
	if !strings.Contains(second.Text, tk2) || strings.Count(second.Text, "\n- ") != 1 {
		t.Fatalf("second digest = %q", second.Text)
	}
	// Handling the lost digest's notice through the stream closes it.
	if err := e.store.Ack(e.ctx, me, task.Refs([]string{dg.Notices[0].ID})); err != nil {
		t.Fatal(err)
	}
	e.until("closed digest", func() bool {
		d, _ := e.store.DigestByID(e.ctx, dg.ID)
		return d.Phase == task.DigestClosed
	})
	if got := len(e.p.sends()); got != 2 {
		t.Fatalf("sends = %d", got)
	}
}

// The status shows the latest observation: a reason stored while the session
// could not be opened is replaced once it is reached again, also when the
// pass only reconciles an open digest (nothing new to send).
func TestStatusFollowsTheLatestObservation(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	// A send whose outcome is unknown leaves an open digest and nothing unsent.
	e.p.set(func(p *fakePlugin) { p.record, p.sendErr = false, fmt.Errorf("connection reset") })
	_, s, a := e.run("k1")
	e.report(s, a)
	e.until("a send", func() bool { return len(e.p.sends()) == 1 })
	e.p.set(func(p *fakePlugin) { p.sendErr, p.open = nil, fmt.Errorf("no app-server control socket") })
	e.until("the open failure as status", func() bool { return strings.Contains(e.status(), "no app-server control socket") })
	// Reachable again, and the receipt shows: the stale reason goes.
	d := e.p.sends()[0]
	e.p.set(func(p *fakePlugin) { p.open, p.inbox[d.ID] = nil, 1 })
	e.until("delivered", func() bool {
		dg, _ := e.store.DigestByID(e.ctx, d.ID)
		return dg.Phase == task.DigestDelivered
	})
	e.until("the status cleared", func() bool { return e.status() == "" })
	if got := len(e.p.sends()); got != 1 {
		t.Fatalf("sends = %d", got)
	}
}

// A digest the owner released after confirming it never arrived is offered
// again, under the same id, and delivered by its receipt.
func TestOwnerReleaseOffersTheDigestAgain(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.record, p.sendErr = false, fmt.Errorf("connection reset") })
	_, s, a := e.run("k1")
	e.report(s, a)
	e.until("a send", func() bool { return len(e.p.sends()) == 1 })
	e.p.set(func(p *fakePlugin) { p.record, p.sendErr = true, nil })
	time.Sleep(50 * time.Millisecond)
	lost := e.p.sends()[0].ID
	if got := len(e.p.sends()); got != 1 {
		t.Fatalf("resent before the release: %d sends", got)
	}
	if _, err := e.store.OwnerReleaseDigest(e.ctx, lost, "the session shows no such input"); err != nil {
		t.Fatal(err)
	}
	e.until("delivery", func() bool { return len(e.pending()) == 0 })
	sends := e.p.sends()
	if len(sends) != 2 || sends[1].ID != lost {
		t.Fatalf("sends = %+v", sends)
	}
	if d, err := e.store.DigestByID(e.ctx, lost); err != nil || d.Phase != task.DigestDelivered {
		t.Fatalf("digest = %+v, %v", d, err)
	}
}

func TestDigestCoalescesWhileNotReady(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.ready = fmt.Errorf("thread is not loaded") })
	_, s1, a1 := e.run("k1")
	_, s2, a2 := e.run("k2")
	e.report(s1, a1)
	e.idle(s2, a2)
	e.until("visible status", func() bool { return e.status() == "thread is not loaded" })
	if len(e.p.sends()) != 0 {
		t.Fatal("sent while not ready")
	}
	e.p.set(func(p *fakePlugin) { p.ready = nil })
	e.until("delivery", func() bool { return len(e.pending()) == 0 })
	sends := e.p.sends()
	if len(sends) != 1 || strings.Count(sends[0].Text, "\n- ") != 2 || !strings.Contains(sends[0].Text, "idle") {
		t.Fatalf("sends = %+v", sends)
	}
	e.until("status cleared", func() bool { return e.status() == "" })
}

func TestLateReportAfterIdleArrivesAsUpdate(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	_, s, a := e.run("k1")
	e.idle(s, a)
	e.until("idle delivered", func() bool { return len(e.p.sends()) == 1 && len(e.pending()) == 0 })
	e.report(s, a)
	e.until("update delivered", func() bool { return len(e.p.sends()) == 2 && len(e.pending()) == 0 })
	if text := e.p.sends()[1].Text; !strings.Contains(text, "- update") {
		t.Fatalf("late report digest = %q", text)
	}
}

// The steps run by hand, so exactly one rejected and one accepted send
// happen, with no poll of a running dispatcher.
func TestRejectionReleasesForTheNextDigest(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.stop()
	e.p.set(func(p *fakePlugin) { p.sendErr = fmt.Errorf("bad params: %w", harness.ErrRejected) })
	_, s, a := e.run("k1")
	e.report(s, a)
	d := &dispatcher{store: e.store, opt: Options{Log: io.Discard}, pushers: map[string]harness.Pusher{"fake": e.p}}
	if d.step(e.ctx, &step{originator: me, pending: true}) {
		t.Fatal("a rejected send settled the step")
	}
	if len(e.p.sends()) != 1 || len(e.pending()) == 0 || !strings.Contains(e.status(), "rejected") {
		t.Fatalf("after the rejection: sends %d, status %q", len(e.p.sends()), e.status())
	}
	e.p.set(func(p *fakePlugin) { p.sendErr = nil })
	d.step(e.ctx, &step{originator: me, pending: true})
	sends := e.p.sends()
	if len(sends) != 2 || len(e.pending()) != 0 {
		t.Fatalf("sends %d, pending %d", len(sends), len(e.pending()))
	}
	if sends[0].ID != sends[1].ID {
		t.Fatal("the re-offered digest changed id")
	}
}

func TestDeliveryHeldBySettingsAndAddress(t *testing.T) {
	t.Parallel()
	e := start(t, false)
	_, s, a := e.run("k1")
	e.report(s, a)
	e.until("missing address status", func() bool { return strings.Contains(e.status(), "no delivery address") })
	set := func(p task.SettingsPatch) {
		cur, _ := e.store.Settings(e.ctx)
		p.Revision = &cur.Revision
		if _, err := e.store.UpdateSettings(e.ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	set(task.SettingsPatch{Originators: map[string]bool{"fake": false}})
	if _, err := e.store.RegisterOriginator(e.ctx, me, json.RawMessage(`{"where":"here"}`)); err != nil {
		t.Fatal(err)
	}
	e.until("disabled status", func() bool { return strings.Contains(e.status(), "disabled for fake") })
	if len(e.p.sends()) != 0 {
		t.Fatal("sent while held")
	}
	set(task.SettingsPatch{Originators: map[string]bool{"fake": true}})
	e.until("delivery", func() bool { return len(e.pending()) == 0 })
	e.p.mu.Lock()
	got := e.p.targets[len(e.p.targets)-1]
	e.p.mu.Unlock()
	if got.Native != "thread-1" || string(got.Address) != `{"where":"here"}` {
		t.Fatalf("target = %+v", got)
	}
}

func TestRegistryBindsByPrefix(t *testing.T) {
	t.Parallel()
	r, err := harness.NewRegistry(newFake())
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := r.For("fake:abc:def"); !ok || p.Name() != "fake" || harness.SessionNative("fake:abc:def") != "abc:def" {
		t.Fatal(p, ok)
	}
	for _, id := range []string{"fake:", "fake", "other:x", "orig"} {
		if _, ok := r.For(id); ok {
			t.Fatalf("%s bound to a plugin", id)
		}
	}
	if _, err := harness.NewRegistry(newFake(), newFake()); err == nil {
		t.Fatal("duplicate plugin accepted")
	}
	var none *harness.Registry
	if _, ok := none.For("fake:x"); ok || none.Names() != nil {
		t.Fatal("nil registry bound")
	}
}

func TestIdleEntryCarriesTheHostObservation(t *testing.T) {
	t.Parallel()
	plain := Tools(nil).entry(task.Notice{Kind: task.NoticeIdle, TaskID: "task_1"})
	if plain != "- idle, task task_1: The turn ended without a report. "+task.IdleMessage+"\n" {
		t.Fatalf("plain = %q", plain)
	}
	detail := task.IdleDetail(task.IdleView{Background: 2})
	got := Tools(nil).entry(task.Notice{Kind: task.NoticeIdle, TaskID: "task_1", Detail: detail})
	if got != "- idle, task task_1: "+detail+"\n" || detail != "The turn ended without a report. 2 background processes still run. "+task.IdleMessage {
		t.Fatalf("with detail = %q", got)
	}
	for _, notices := range [][]task.Notice{
		{{Kind: task.NoticeIdle, TaskID: "task_1"}},
		{{Kind: task.NoticeIdle, TaskID: "task_1", Detail: detail}},
	} {
		text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_i", Notices: notices}))
		if strings.Contains(text, "send to the task") || strings.Contains(text, "\nidle, ") || !strings.HasSuffix(text, "\n(digest dgt_i)") {
			t.Fatalf("idle only: %s", text)
		}
	}
	mixed := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_m", Notices: []task.Notice{
		{Kind: task.NoticeIdle, TaskID: "task_1", Detail: detail}, {Kind: task.NoticeIdle, TaskID: "task_2"}, {Kind: task.NoticeInterrupted, TaskID: "task_3"}}}))
	if !strings.Contains(mixed, "\ninterrupted, resolved: send to the task to continue, or cancel it.\n") || strings.Contains(mixed, "\nidle, ") ||
		strings.Count(mixed, task.IdleMessage) != 2 {
		t.Fatalf("mixed: %s", mixed)
	}
	if task.IdleDetail(task.IdleView{Background: 1}) != "The turn ended without a report. 1 background process still runs. "+task.IdleMessage || task.IdleDetail(task.IdleView{}) != "" {
		t.Fatal(task.IdleDetail(task.IdleView{Background: 1}))
	}
	if d := task.IdleDetail(task.IdleView{HarnessError: "Selected model is at capacity."}); d != "The turn ended without a report. Harness error: Selected model is at capacity. "+task.IdleMessage {
		t.Fatal(d)
	}
	// Without a process list it never reads as nothing running.
	if d := task.IdleDetail(task.IdleView{BackgroundUnknown: true}); d != "The turn ended without a report. Process list unavailable: background processes may still run. "+task.IdleMessage {
		t.Fatal(d)
	}
}

// A result the originator already read and accepted is settled at
// selection, never pushed: the digest carries only the other task's result.
func TestAcceptedResultIsNotPushed(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	// A turn runs, so nothing is pushed while the originator reads and accepts.
	e.p.set(func(p *fakePlugin) { p.busy = true })
	read, s1, a1 := e.run("k1")
	e.report(s1, a1)
	other, s2, a2 := e.run("k2")
	e.report(s2, a2)
	if _, _, err := e.store.Accept(e.ctx, me, read); err != nil {
		t.Fatal(err)
	}
	e.p.set(func(p *fakePlugin) { p.busy = false })
	e.until("a send", func() bool { return len(e.p.sends()) == 1 })
	d := e.p.sends()[0]
	if strings.Contains(d.Text, read) || !strings.Contains(d.Text, other) {
		t.Fatalf("digest text = %q", d.Text)
	}
	dg, err := e.store.DigestByID(e.ctx, d.ID)
	if err != nil || len(dg.Notices) != 1 || dg.Notices[0].TaskID != other {
		t.Fatalf("digest = %+v, %v", dg, err)
	}
	e.until("receipt", func() bool { return len(e.pending()) == 0 })
	time.Sleep(50 * time.Millisecond)
	if got := len(e.p.sends()); got != 1 {
		t.Fatalf("sent %d times", got)
	}
}

// Notices wait while a turn runs. What the originator handles meanwhile
// (acks after reading them with notices, or accepts their result) is left out
// at release, when the session is idle and the digest is begun: a digest of
// nothing is never begun or sent, the rest go in order, and an unchanged
// digest carries everything. The waiting status clears either way.
func TestNoticesHandledWhileHeldAreNotPushed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		handle func(e *env, tasks []string, notices []task.Notice)
		want   []int // the tasks the digest carries, by index; nil: no digest
	}{
		{"ack", func(e *env, _ []string, n []task.Notice) {
			if err := e.store.Ack(e.ctx, me, task.Refs([]string{n[0].ID, n[1].ID})); err != nil {
				e.t.Fatal(err)
			}
		}, nil},
		{"accept", func(e *env, tasks []string, _ []task.Notice) {
			for _, id := range tasks {
				if _, _, err := e.store.Accept(e.ctx, me, id); err != nil {
					e.t.Fatal(err)
				}
			}
		}, nil},
		{"partial", func(e *env, _ []string, n []task.Notice) {
			if err := e.store.Ack(e.ctx, me, task.Refs([]string{n[0].ID})); err != nil {
				e.t.Fatal(err)
			}
		}, []int{1}},
		{"unchanged", func(*env, []string, []task.Notice) {}, []int{0, 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := start(t, true)
			e.p.set(func(p *fakePlugin) { p.busy = true })
			var tasks []string
			for _, key := range []string{"k1", "k2"} {
				id, s, a := e.run(key)
				e.report(s, a)
				tasks = append(tasks, id)
			}
			e.until("the hold", func() bool { return e.status() == waitIdle })
			notices := e.pending()
			if len(notices) != 2 || notices[0].TaskID != tasks[0] {
				t.Fatalf("pending = %+v", notices)
			}
			c.handle(e, tasks, notices)
			e.p.set(func(p *fakePlugin) { p.busy = false })
			if c.want == nil {
				e.until("the hold cleared", func() bool { return e.status() == "" })
				time.Sleep(50 * time.Millisecond)
				open, err := e.store.OpenDigests(e.ctx, []string{"fake:"})
				if n := len(e.p.sends()); n != 0 || err != nil || len(open) != 0 || len(e.pending()) != 0 {
					t.Fatalf("sends = %d, open digests = %+v, %v", n, open, err)
				}
				return
			}
			e.until("delivery", func() bool { return len(e.p.sends()) == 1 && len(e.pending()) == 0 })
			dg, err := e.store.DigestByID(e.ctx, e.p.sends()[0].ID)
			if err != nil || dg.Phase != task.DigestDelivered || len(dg.Notices) != len(c.want) {
				t.Fatalf("digest = %+v, %v", dg, err)
			}
			for i, k := range c.want {
				if dg.Notices[i].TaskID != tasks[k] {
					t.Fatalf("digest notice %d is of %s, want %s", i, dg.Notices[i].TaskID, tasks[k])
				}
			}
			e.until("status cleared", func() bool { return e.status() == "" })
		})
	}
}
