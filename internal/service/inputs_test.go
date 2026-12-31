package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// inputPush is a push plugin whose sessions take owner inputs (or, with
// plain, do not); Ready and Input answer what the test sets.
type inputPush struct{ s *inputSession }

type inputSession struct {
	mu          sync.Mutex
	timed       bool
	plain       bool
	openErr     error
	readyErr    error
	inputErr    error
	block       bool // Input waits for its context to end
	given       []string
	givenText   []string
	givenImages [][]string
	entered     chan string   // gets the id of each input as it is given, with hold
	hold        chan struct{} // when set, Input answers after its close
	stop        stopState     // Stop (stops_test.go)
}

func (inputPush) Name() string                       { return "inp" }
func (inputPush) Kind() harness.Kind                 { return harness.Push }
func (inputPush) CheckAddress(json.RawMessage) error { return nil }
func (p inputPush) Open(context.Context, harness.Target) (harness.Session, error) {
	if p.s.openErr != nil {
		return nil, p.s.openErr
	}
	if p.s.plain {
		return plainSession{p.s}, nil
	}
	if p.s.timed {
		return timedInputSession{p.s}, nil
	}
	return p.s, nil
}

type plainSession struct{ s *inputSession }

func (p plainSession) Ready(ctx context.Context) (bool, error)         { return p.s.Ready(ctx) }
func (plainSession) Send(context.Context, harness.Delivery) error      { return errors.New("no") }
func (plainSession) Received(context.Context, string) (bool, error)    { return false, nil }
func (plainSession) Close()                                            {}
func (s *inputSession) Ready(context.Context) (bool, error)            { return true, s.readyErr }
func (s *inputSession) Send(context.Context, harness.Delivery) error   { return errors.New("no") }
func (s *inputSession) Received(context.Context, string) (bool, error) { return false, nil }
func (s *inputSession) Close()                                         {}
func (s *inputSession) Input(ctx context.Context, id string, in harness.UserInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.given = append(s.given, id)
	s.givenText = append(s.givenText, in.Text)
	s.givenImages = append(s.givenImages, in.Images)
	if s.hold != nil {
		s.entered <- id
		<-s.hold
	}
	if s.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.inputErr
}

func pushSession(t *testing.T, s *task.Store, native string) string {
	t.Helper()
	a, err := s.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: native})
	if err != nil {
		t.Fatal(err)
	}
	return a.Handle
}

func TestOwnerInputToAPushSession(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, inputPush{sess})
	ctx := context.Background()
	to := pushSession(t, store, "t1")

	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "stop and summarize", Key: "k1"})
	if err != nil || out.State != task.InputDelivered || out.Deduplicated || len(sess.given) != 1 || sess.given[0] != out.ID ||
		sess.givenText[0] != "[From the user]\n\nstop and summarize" {
		t.Fatal(out, err, sess.given, sess.givenText)
	}
	again, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "stop and summarize", Key: "k1"})
	if err != nil || again.ID != out.ID || !again.Deduplicated || again.State != task.InputDelivered || len(sess.given) != 1 {
		t.Fatal("a repeat gave the input again", again, err, sess.given)
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "other", Key: "k1"}); CodeOf(err) != Conflict {
		t.Fatal("other text under a used key", err)
	}

	// From a paired device: the ledger keeps the device, and the session
	// sees its name.
	en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
	if err != nil {
		t.Fatal(err)
	}
	out, err = svc.SendInput(ctx, Owner, dev.ID, InputRequest{To: to, Text: "status?", Key: "kd"})
	if err != nil || out.State != task.InputDelivered || out.DeviceID != dev.ID ||
		sess.givenText[len(sess.givenText)-1] != "[From the user, phone]\n[The user's phone shows ```mermaid blocks as diagrams.]\n\nstatus?" {
		t.Fatal(out, err, sess.givenText)
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "status?", Key: "kd"}); CodeOf(err) != Conflict {
		t.Fatal("the same key from another caller", err)
	}
	// After the device is purged the input keeps its source: the
	// same key from another caller is still a conflict, and the input still
	// names the device.
	if gone, err := svc.PurgeDevices(ctx, time.Now().Add(DeviceRetention+time.Hour)); err != nil || len(gone) != 1 {
		t.Fatal("purge", gone, err)
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "status?", Key: "kd"}); CodeOf(err) != Conflict {
		t.Fatal("the same key from another caller after the purge", err)
	}
	if again, err := svc.SendInput(ctx, Owner, dev.ID, InputRequest{To: to, Text: "status?", Key: "kd"}); err != nil || !again.Deduplicated ||
		again.DeviceID != dev.ID {
		t.Fatal("the device's own repeat after the purge", again, err)
	}
	if list, err := svc.Devices(ctx, Owner); err != nil || len(list.Devices) != 0 {
		t.Fatal("a purged device is listed", list, err)
	}
	if _, err := svc.RelayPeer(ctx, Owner, strings.Repeat("ab", 32)); !errors.Is(err, ErrDeviceUnknown) {
		t.Fatal("a purged device's key", err)
	}

	// The session waits on its user (an approval, a question): nothing is
	// given, and the reason says why.
	sess.readyErr = errors.New("the thread waits on its user (waitingOnApproval)")
	out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "yes", Key: "k2"})
	if err != nil || out.State != task.InputRefused || !strings.Contains(out.Reason, "waitingOnApproval") || len(sess.given) != 2 {
		t.Fatal(out, err, sess.given)
	}
	sess.readyErr = nil

	// A proven rejection is refused; any other error is unknown and is
	// never given again, also on a repeat.
	sess.inputErr = fmt.Errorf("%w: no active turn", harness.ErrRejected)
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "a", Key: "k3"}); err != nil || out.State != task.InputRefused ||
		!strings.Contains(out.Reason, "no active turn") {
		t.Fatal(out, err)
	}
	// The harness does not answer in time: the input reads back unknown.
	sess.block = true
	svc.SetWaits(Waits{Input: 50 * time.Millisecond})
	out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "slow", Key: "k3s"})
	sess.block = false
	svc.SetWaits(Waits{Input: inputTimeout})
	if err != nil || out.State != task.InputUnknown || out.Reason != inputUnknown+" The session gave no answer in time." {
		t.Fatal(out, err)
	}
	sess.inputErr = errors.New("connection lost")
	out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "b", Key: "k4"})
	if err != nil || out.State != task.InputUnknown || out.Reason != inputUnknown+" connection lost" {
		t.Fatal(out, err)
	}
	given := len(sess.given)
	sess.inputErr = nil
	if again, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "b", Key: "k4"}); err != nil || again.State != task.InputUnknown ||
		len(sess.given) != given {
		t.Fatal("an unknown input was given again", again, err)
	}
	if read, err := svc.Input(ctx, Owner, out.ID); err != nil || read.State != task.InputUnknown || read.Text != "b" {
		t.Fatal(read, err)
	}

	// A crash between the record and the claim leaves it recorded: a
	// repeat of the key gives it then, once.
	rec, _, err := store.RecordInput(ctx, task.OwnerInput{Key: "kr", To: to, Text: "after a crash"})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "after a crash", Key: "kr"}); err != nil || again.ID != rec.ID ||
		!again.Deduplicated || again.State != task.InputDelivered || len(sess.given) != given+1 || sess.given[given] != rec.ID {
		t.Fatal(again, err, sess.given)
	}
	given++

	// A session that cannot be opened, or a harness without input, is
	// refused before anything is given.
	sess.openErr = errors.New("no control socket")
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "c", Key: "k5"}); err != nil || out.State != task.InputRefused ||
		!strings.Contains(out.Reason, "no control socket") {
		t.Fatal(out, err)
	}
	sess.openErr, sess.plain = nil, true
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "d", Key: "k6"}); err != nil || out.State != task.InputRefused ||
		!strings.Contains(out.Reason, "takes no input") {
		t.Fatal(out, err)
	}
	if len(sess.given) != given {
		t.Fatal("given without a check", sess.given)
	}
}

func TestOwnerInputToAPullSession(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, store := openRoster(t, pullFake{names: &sync.Map{}}, inputPush{&inputSession{}})
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir()}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentsOf(ctx, "pull:s1")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	to := a[0].Handle
	if _, err := svc.SendInput(ctx, Agent, "", InputRequest{To: to, Text: "x", Key: "k0"}); CodeOf(err) != PermissionDenied {
		t.Fatal("an agent sent owner input", err)
	}
	for _, bad := range []InputRequest{{To: to, Text: "", Key: "k"}, {To: to, Text: "x"}, {Text: "x", Key: "k"}, {To: to, Text: "a\x00", Key: "k"}} {
		if _, err := svc.SendInput(ctx, Owner, "", bad); CodeOf(err) != InvalidArgument {
			t.Fatal(bad, err)
		}
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: "pull-cli-ffffff", Text: "x", Key: "k"}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "hello", Key: "k1"})
	if err != nil || out.State != task.InputRecorded {
		t.Fatal(out, err)
	}
	// A repeat of the key reads it as it is, still waiting for the driver
	// (the owner page reads a recorded input this way).
	if again, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "hello", Key: "k1"}); err != nil || again.ID != out.ID ||
		!again.Deduplicated || again.State != task.InputRecorded {
		t.Fatal(again, err)
	}
	// A driver that does not say it takes inputs is never handed one.
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Input != nil {
		t.Fatal(p, err)
	}
	w.Inputs = true
	start := time.Now()
	p, err := svc.Poll(ctx, Agent, w, 5*time.Second)
	if err != nil || p.Input == nil || p.Input.ID != out.ID || p.Input.Text != "[From the user · "+out.ID[4:12]+"]\n\nhello" || time.Since(start) > 2*time.Second {
		t.Fatal(p, err)
	}
	report := func(waiter, outcome string) (map[string]bool, error) {
		return svc.InputReport(ctx, Agent, InputReportRequest{Originator: "pull:s1", Waiter: waiter, InputID: out.ID, Outcome: outcome, Reason: "r"})
	}
	if _, err := report("w1", "delivered"); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Input(ctx, Owner, out.ID); got.State != task.InputRecorded {
		t.Fatal("delivered without sending", got)
	}
	if _, err := report("old", "sending"); CodeOf(err) != Conflict {
		t.Fatal("a replaced waiter claimed the input", err)
	}
	if r, err := report("w1", "sending"); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Input != nil {
		t.Fatal("an input given was handed over again", p, err)
	}
	if r, err := report("w1", "sending"); err != nil || r["recorded"] {
		t.Fatal("claimed twice", r, err)
	}
	if r, err := report("w1", "delivered"); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if r, err := report("w1", "refused"); err != nil || r["recorded"] {
		t.Fatal("a settled input moved", r, err)
	}
	if got, _ := svc.Input(ctx, Owner, out.ID); got.State != task.InputDelivered {
		t.Fatal(got)
	}
	if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "pull:other", Waiter: "w1", InputID: out.ID, Outcome: "sending"}); CodeOf(err) != NotFound {
		t.Fatal("another session reported this input", err)
	}

	// A peer's send never takes this path: it is a notice whose digest says
	// it comes from another agent, never an input.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:sender", Waiter: "ws", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:sender", To: to, Text: "do it now", Delivery: task.DeliveryQueue}); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.Poll(ctx, Agent, w, time.Second); err != nil || p.Input != nil || len(p.Notices) != 1 || !strings.Contains(p.Text, "comes from an agent your user runs") {
		t.Fatal(p, err)
	}

	// The session ends: an input not given yet is refused, and a new one
	// is refused before it is recorded.
	pending, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "later", Key: "k2"})
	if err != nil || pending.State != task.InputRecorded {
		t.Fatal(pending, err)
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Input(ctx, Owner, pending.ID); got.State != task.InputRefused || got.Reason != task.InputEnded {
		t.Fatal(got)
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "x", Key: "k3"}); CodeOf(err) != Conflict {
		t.Fatal("input to an ended session", err)
	}

	// Executors are view-only here.
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s2", Key: "d", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	all, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Kind == task.KindExecutor && e.NativeKey == tk.ContextID {
			if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: e.Handle, Text: "x", Key: "k4"}); CodeOf(err) != InvalidArgument ||
				!strings.Contains(err.Error(), "executor") {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no executor entry")
}

func TestOwnerInputReportsNeedTheCurrentWaiter(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir()}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentsOf(ctx, "pull:s1")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: a[0].Handle, Text: "hello", Key: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	report := func(waiter, outcome string) (map[string]bool, error) {
		return svc.InputReport(ctx, Agent, InputReportRequest{Originator: "pull:s1", Waiter: waiter, InputID: out.ID, Outcome: outcome})
	}
	state := func() string {
		got, err := store.InputByID(ctx, out.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}
	if r, err := report("", "sending"); CodeOf(err) != InvalidArgument || r["recorded"] || state() != task.InputRecorded {
		t.Fatal("a report without a waiter claimed the input", r, err, state())
	}
	if r, err := report("w1", "sending"); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	// A newer load registers: the old waiter's final report changes nothing.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: w.Cwd}); err != nil {
		t.Fatal(err)
	}
	if r, err := report("w1", "delivered"); CodeOf(err) != Conflict || r["recorded"] || state() != task.InputUnknown {
		t.Fatal("a replaced waiter settled the input", r, err, state())
	}
	if moved, err := store.ReportInput(ctx, out.ID, "pull:s1", "w1", task.InputRefused, "x"); !errors.Is(err, task.ErrSuperseded) || moved {
		t.Fatal(moved, err)
	}
	if r, err := report("w2", "delivered"); err != nil || !r["recorded"] || state() != task.InputDelivered {
		t.Fatal(r, err, state())
	}
}

// The ledger says unknown from before the hand-over. While this daemon still
// gives the input, every read says that it is on its way; a new daemon on the
// same ledger does not know it, and says unknown.
func TestInputOnItsWayIsNotAWarning(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	state := func(svc *Service, to, id, key string) string {
		t.Helper()
		one, err := svc.Input(ctx, Owner, id)
		if err != nil {
			t.Fatal(err)
		}
		all, err := svc.Inputs(ctx, Owner, InputsRequest{Handle: to, Keys: []string{key}})
		if err != nil || len(all.Inputs) != 1 || all.Keys[0].Input == nil {
			t.Fatal(all, err)
		}
		if one.State != all.Inputs[0].State || one.State != all.Keys[0].Input.State || one.Reason != all.Inputs[0].Reason ||
			(one.State == task.InputRecorded) != (one.Reason == "" && all.Inputs[0].OpenUntil == "") && one.State != task.InputDelivered {
			t.Fatal("the reads differ", one, all)
		}
		return one.State
	}

	sess := &inputSession{hold: make(chan struct{}), entered: make(chan string, 1), inputErr: errors.New("connection lost")}
	svc, store := openRoster(t, inputPush{sess})
	to := pushSession(t, store, "t1")
	sent := make(chan InputView, 1)
	go func() {
		v, _ := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "x", Key: "k"})
		sent <- v
	}()
	id := <-sess.entered
	if in, err := store.InputByID(ctx, id); err != nil || in.State != task.InputUnknown {
		t.Fatal("not claimed before the hand-over", in, err)
	}
	if got := state(svc, to, id, "k"); got != task.InputRecorded {
		t.Fatal("a push input on its way reads", got)
	}
	// A repeat meanwhile gives nothing, and does not end the mark.
	if v, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "x", Key: "k"}); err != nil || v.State != task.InputRecorded || !v.Deduplicated {
		t.Fatal(v, err)
	}
	if got := state(svc, to, id, "k"); got != task.InputRecorded {
		t.Fatal("after a repeat", got)
	}
	if got := state(New(store, host.Config{}, svc.plugins), to, id, "k"); got != task.InputUnknown {
		t.Fatal("after a restart", got)
	}
	close(sess.hold)
	if v := <-sent; v.State != task.InputUnknown || state(svc, to, id, "k") != task.InputUnknown || len(sess.given) != 1 {
		t.Fatal("not confirmed", v, sess.given)
	}

	// A pull session: from the driver's claim to its report, at most the time
	// that a push session has.
	svc, store = openRoster(t, pullFake{names: &sync.Map{}})
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentsOf(ctx, "pull:s1")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	give := func(key string) string {
		v, err := svc.SendInput(ctx, Owner, "", InputRequest{To: a[0].Handle, Text: key, Key: key})
		if err != nil {
			t.Fatal(err)
		}
		return v.ID
	}
	report := func(id, outcome string) {
		t.Helper()
		if r, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "pull:s1", Waiter: "w1", InputID: id, Outcome: outcome}); err != nil || !r["recorded"] {
			t.Fatal(r, err)
		}
	}
	id = give("p1")
	report(id, "sending")
	if got := state(svc, a[0].Handle, id, "p1"); got != task.InputRecorded {
		t.Fatal("a pull input on its way reads", got)
	}
	report(id, "delivered")
	if got := state(svc, a[0].Handle, id, "p1"); got != task.InputDelivered {
		t.Fatal(got)
	}
	if _, err := store.MarkInputItems(ctx, "pull:s1", []string{id}); err != nil {
		t.Fatal(err)
	}
	svc.SetWaits(Waits{Input: time.Millisecond})
	id = give("p2")
	report(id, "sending")
	for deadline := time.Now().Add(5 * time.Second); svc.giving.has(id); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a driver that never reported still reads on its way")
		}
	}
	if got := state(svc, a[0].Handle, id, "p2"); got != task.InputUnknown {
		t.Fatal("after the driver's time", got)
	}
	// A replaced load's claim gives nothing, so it marks nothing.
	svc.SetWaits(Waits{Input: time.Minute})
	if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "pull:s1", Waiter: "w0", InputID: id, Outcome: "sending"}); CodeOf(err) != Conflict || svc.giving.has(id) {
		t.Fatal("a refused claim marked the input", err)
	}
}

// queuePush is inputPush whose harness also queues input for a session out
// of Cuejack's reach.
type queuePush struct {
	inputPush
	queued *[]string
	err    *error
}

func (p queuePush) QueueInput(_ context.Context, t harness.Target, id string, in harness.UserInput) error {
	text := in.Text
	*p.queued = append(*p.queued, t.Native+" "+id+" "+text)
	return *p.err
}

// A session out of Cuejack's reach (Open or Ready fails with
// ErrOutOfReach).
func TestOwnerInputToASessionOutOfReach(t *testing.T) {
	t.Parallel()
	sess := &inputSession{openErr: fmt.Errorf("no shared app-server: %w", harness.ErrOutOfReach)}
	var queued []string
	var qerr error
	svc, store := openRoster(t, queuePush{inputPush{sess}, &queued, &qerr})
	ctx := context.Background()
	to := pushSession(t, store, "t1")
	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "hello", Key: "k1"})
	if err != nil || out.State != task.InputDelivered || len(queued) != 1 || queued[0] != "t1 "+out.ID+" [From the user]\n\nhello" ||
		len(sess.given) != 0 {
		t.Fatal(out, err, queued, sess.given)
	}
	sess.openErr, sess.readyErr = nil, fmt.Errorf("not loaded: %w", harness.ErrOutOfReach)
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "two", Key: "k2"}); err != nil || out.State != task.InputDelivered ||
		len(queued) != 2 || len(sess.given) != 0 {
		t.Fatal("Ready out of reach", out, err, queued)
	}
	qerr = fmt.Errorf("%w: no rollout", harness.ErrRejected)
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "three", Key: "k3"}); err != nil || out.State != task.InputRefused ||
		!strings.Contains(out.Reason, "no rollout") {
		t.Fatal("a refused add", out, err)
	}
	qerr = errors.New("connection lost")
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "four", Key: "k4"}); err != nil || out.State != task.InputUnknown {
		t.Fatal("an add with no answer", out, err)
	}
	sess.readyErr, sess.openErr = nil, errors.New("cannot reach the app-server")
	if out, err = svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "five", Key: "k5"}); err != nil || out.State != task.InputRefused ||
		len(queued) != 4 {
		t.Fatal("another Open error", out, err, queued)
	}

	plain := &inputSession{openErr: fmt.Errorf("no shared app-server: %w", harness.ErrOutOfReach)}
	svc2, store2 := openRoster(t, inputPush{plain})
	to2 := pushSession(t, store2, "t2")
	if out, err = svc2.SendInput(ctx, Owner, "", InputRequest{To: to2, Text: "x", Key: "k1"}); err != nil || out.State != task.InputRefused ||
		!strings.Contains(out.Reason, "no shared app-server") {
		t.Fatal("no queue", out, err)
	}
	// Its stop is refused in one short line: only the place it runs stops
	// it, and nothing says which place that is.
	st, err := svc2.SendStop(ctx, Owner, "", StopRequest{To: to2, TurnID: "turn-1", Key: "s1"})
	if err != nil || st.State != task.StopRefused || st.Reason != "Not stopped: Cuejack cannot stop this session's turn. Stop it where it runs." {
		t.Fatal("stop", st, err)
	}
}

// The daemon stopped between the record and the claim: the input is refused with a
// reason and never given, for a newer message may have replaced it. A new one, an
// unknown one and a pull session's are left alone.
func TestPushInputNotGivenIsRefused(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, inputPush{sess})
	ctx := t.Context()
	to := pushSession(t, store, "t1")
	record := func(key string) task.OwnerInput {
		t.Helper()
		in, _, err := store.RecordInput(ctx, task.OwnerInput{Key: key, To: to, Text: key})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	start, unknown := record("start"), record("unknown")
	if ok, err := store.ClaimInput(ctx, unknown.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	stop, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Key: "stop", Text: "stop"})
	if err != nil {
		t.Fatal(err)
	}
	states := func(at time.Duration, state, reason string) {
		t.Helper()
		if err := svc.refuseNotGiven(ctx, time.Now().Add(at)); err != nil {
			t.Fatal(err)
		}
		if in, err := store.InputByID(ctx, start.ID); err != nil || in.State != state || in.Reason != reason {
			t.Fatal(in, err)
		}
		if in, err := store.InputByID(ctx, unknown.ID); err != nil || in.State != task.InputUnknown {
			t.Fatal(in, err)
		}
	}
	states(-time.Minute, task.InputRecorded, "")
	states(0, task.InputRefused, inputNotGiven)
	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Key: "start", Text: "start"})
	if err != nil || out.State != task.InputRefused || !slices.Equal(sess.given, []string{stop.ID}) {
		t.Fatal("given after a newer one", out, sess.given, err)
	}

	pull, _, _, handle := pullSession(t)
	in, err := pull.SendInput(ctx, Owner, "", InputRequest{To: handle, Key: "k", Text: "x"})
	if err == nil {
		err = pull.refuseNotGiven(ctx, time.Now())
	}
	if got, e := pull.Input(ctx, Owner, in.ID); err != nil || e != nil || got.State != task.InputRecorded {
		t.Fatal("a pull session's", got, err, e)
	}
}

// The owner hides the session before the claim: a repeat of the key gives nothing
// and says recorded.
func TestHiddenSessionIsGivenNothing(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, inputPush{sess})
	ctx := t.Context()
	to := pushSession(t, store, "t1")
	if _, _, err := store.RecordInput(ctx, task.OwnerInput{Key: "k", To: to, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: to, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Key: "k", Text: "x"})
	if err != nil || out.State != task.InputRecorded || len(sess.given) != 0 {
		t.Fatal(out, sess.given, err)
	}
}

// A timed push path receives exactly the persisted timing and turn. A
// concurrent retry or an unknown result cannot run the control twice.
type timedInputSession struct{ *inputSession }

func (s timedInputSession) InputAt(ctx context.Context, id string, in harness.UserInput, timing, turnID string) error {
	if timing == "queue" {
		return fmt.Errorf("%w: fixture queue is on the plugin", harness.ErrRejected)
	}
	return s.Input(ctx, id, harness.UserInput{Text: timing + ":" + turnID + ":" + in.Text, Images: in.Images})
}

func TestOwnerInputTimingIsPartOfTheReceiptAndKey(t *testing.T) {
	t.Parallel()
	sess := &inputSession{timed: true}
	svc, store := openRoster(t, inputPush{sess})
	ctx := context.Background()
	to := pushSession(t, store, "timed")
	for _, timing := range []string{"steer", "interrupt"} {
		req := InputRequest{To: to, Text: "user words", Key: timing, Timing: timing, TurnID: "turn-1"}
		sess.inputErr = errors.New("lost answer")
		v, err := svc.SendInput(ctx, Owner, "", req)
		if err != nil || v.State != task.InputUnknown || v.Timing != timing || v.TurnID != req.TurnID {
			t.Fatal(v, err)
		}
		n := len(sess.given)
		v, err = svc.SendInput(ctx, Owner, "", req)
		if err != nil || !v.Deduplicated || len(sess.given) != n {
			t.Fatal("repeat acted again", v, err)
		}
		for _, change := range []InputRequest{
			{To: to, Text: req.Text, Key: req.Key, Timing: "queue", TurnID: req.TurnID},
			{To: to, Text: req.Text, Key: req.Key, Timing: timing, TurnID: "turn-2"},
		} {
			if _, err := svc.SendInput(ctx, Owner, "", change); CodeOf(err) != Conflict {
				t.Fatal("key ignored timing or turn", err)
			}
		}
		if !strings.HasPrefix(sess.givenText[n-1], timing+":turn-1:[From the user]") {
			t.Fatal(sess.givenText)
		}
	}
}

func TestOwnerInputTimingDoesNotFallBackOutOfReach(t *testing.T) {
	t.Parallel()
	p := queuePush{inputPush: inputPush{&inputSession{openErr: harness.ErrOutOfReach}}}
	svc, store := openRoster(t, p)
	to := pushSession(t, store, "timed-unreachable")
	for _, timing := range []string{"steer", "interrupt"} {
		v, err := svc.SendInput(context.Background(), Owner, "", InputRequest{To: to, Text: "hi", Key: timing, Timing: timing, TurnID: "t1"})
		if err != nil || v.State != task.InputRefused || len(p.s.given) != 0 {
			t.Fatal(v, err)
		}
	}
}

type timedPull struct{ pullFake }

func (timedPull) InputTimings(harness.Target) []string {
	return []string{"queue", "steer", "interrupt"}
}

func TestOwnerInputTimingNeedsANewPullDriver(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, timedPull{pullFake{names: &sync.Map{}}})
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:timed", Waiter: "w1", Cwd: t.TempDir(), Inputs: true}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	agents, _ := store.AgentsOf(ctx, w.Originator)
	req := InputRequest{To: agents[0].Handle, Text: "owner words", Key: "timing", Timing: "interrupt", TurnID: "turn-1"}
	v, err := svc.SendInput(ctx, Owner, "", req)
	if err != nil || v.State != task.InputRecorded {
		t.Fatal(v, err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Input != nil {
		t.Fatal("old driver got a control", p, err)
	}
	w.TimedInputs = true
	p, err := svc.Poll(ctx, Agent, w, 0)
	if err != nil || p.Input == nil || p.Input.Timing != req.Timing || p.Input.TurnID != req.TurnID {
		t.Fatal(p, err)
	}
}

func TestOwnerInputQueueNeverSteersAControlledSession(t *testing.T) {
	t.Parallel()
	queued := []string{}
	var result error
	p := queuePush{inputPush: inputPush{&inputSession{}}, queued: &queued, err: &result}
	svc, store := openRoster(t, p)
	to := pushSession(t, store, "queue-controlled")
	req := InputRequest{To: to, Text: "after this turn", Key: "queue-controlled", Timing: "queue"}
	v, err := svc.SendInput(context.Background(), Owner, "", req)
	if err != nil || v.State != task.InputDelivered || len(queued) != 1 || len(p.s.given) != 0 {
		t.Fatal(v, err, queued, p.s.given)
	}
	if _, err := svc.SendInput(context.Background(), Owner, "", req); err != nil || len(queued) != 1 {
		t.Fatal(err, queued)
	}
}

func TestOwnerInputCapabilitiesAreSessionOnly(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t)
	o := harness.Observation{Status: task.StatusIdle, InputTimings: []string{"queue", "steer", "interrupt"}}
	for _, a := range []task.Agent{
		{Kind: task.KindSession, State: task.AgentActive},
		{Kind: task.KindExecutor, State: task.AgentActive},
		{Kind: task.KindSession, State: task.AgentGone, ReleasedAt: "ended"},
	} {
		v := svc.statusAgent(a, o, nil)
		want := a.Kind == task.KindSession && a.State == task.AgentActive
		if (len(v.InputTimings) == 3) != want {
			t.Fatal(a, v.InputTimings)
		}
	}
}

func TestOwnerInputControlsPassQueuedPullInput(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, timedPull{pullFake{names: &sync.Map{}}})
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:priority", Waiter: "w1", Cwd: t.TempDir(), Inputs: true, TimedInputs: true}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	agents, _ := store.AgentsOf(ctx, w.Originator)
	to := agents[0].Handle
	queue, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "after", Key: "after", Timing: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	now, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "now", Key: "now", Timing: "steer", TurnID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, w, 0)
	if err != nil || p.Input == nil || p.Input.ID != now.ID {
		t.Fatal("queue held a steer", p, err)
	}
	w.TimedInputs = false
	p, err = svc.Poll(ctx, Agent, w, 0)
	if err != nil || p.Input == nil || p.Input.ID != queue.ID {
		t.Fatal("old driver did not receive its queued input", p, err)
	}
}

// The phone's note goes with each input from a paired device until one was
// delivered, in whatever order they are recorded, handed over and refused.
func TestFirstDeviceInput(t *testing.T) {
	t.Parallel()
	const note = "[The user's phone shows ```mermaid blocks as diagrams.]\n"
	svc, store := openRoster(t, timedPull{pullFake{names: &sync.Map{}}})
	ctx := context.Background()
	en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
	if err != nil {
		t.Fatal(err)
	}
	session := func(name string) (WaiterRequest, string) {
		w := WaiterRequest{Originator: "pull:" + name, Waiter: "w1", Cwd: t.TempDir(), Inputs: true, TimedInputs: true}
		if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
			t.Fatal(err)
		}
		agents, _ := store.AgentsOf(ctx, w.Originator)
		return w, agents[0].Handle
	}
	w, to := session("one")
	send := func(to, device, key, timing string) string {
		t.Helper()
		in, err := svc.SendInput(ctx, Owner, device, InputRequest{To: to, Text: key, Key: key, Timing: timing})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	// next is the input that the session gets, and what it reports.
	next := func(w WaiterRequest, id string, noted bool, outcomes ...string) {
		t.Helper()
		p, err := svc.Poll(ctx, Agent, w, 0)
		if err != nil || p.Input == nil || p.Input.ID != id || strings.Contains(p.Input.Text, note) != noted {
			t.Fatalf("%+v, %v, want %s with the note %v", p.Input, err, id, noted)
		}
		for _, o := range outcomes {
			if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: w.Originator, Waiter: w.Waiter, InputID: id, Outcome: o}); err != nil {
				t.Fatal(err)
			}
		}
	}
	next(w, send(to, "", "local", ""), false, "sending", task.InputDelivered)
	next(w, send(to, dev.ID, "lost", ""), true, "sending")
	// A steer passes the queued one before it, which is refused later.
	a, b := send(to, dev.ID, "a", "queue"), send(to, dev.ID, "b", "steer")
	next(w, b, true, "sending", task.InputDelivered)
	next(w, a, false, "sending", task.InputRefused)
	if again := send(to, dev.ID, "b", "steer"); again != b {
		t.Fatal(again)
	}
	next(w, send(to, dev.ID, "c", "queue"), false)
	other, there := session("two")
	next(other, send(there, dev.ID, "d", ""), true, "sending", task.InputRefused)
	next(other, send(there, dev.ID, "e", ""), true, "sending", task.InputDelivered)
	next(other, send(there, dev.ID, "f", ""), false)
}
