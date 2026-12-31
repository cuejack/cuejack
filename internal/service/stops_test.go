package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// stopState is what the fake harness's Stop does: it records the turn,
// runs during (the test reads the ledger there), then answers err or
// waits for its context to end (block).
type stopState struct {
	mu      sync.Mutex
	stopped []string
	err     error
	block   bool
	during  func()
}

func (s *inputSession) Stop(ctx context.Context, turnID string) error {
	st := &s.stop
	st.mu.Lock()
	st.stopped = append(st.stopped, turnID)
	during, block, err := st.during, st.block, st.err
	st.mu.Unlock()
	if during != nil {
		during()
	}
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

func TestOwnerStopOfAPushSession(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	st := &sess.stop
	svc, store := openRoster(t, inputPush{sess})
	ctx := context.Background()
	to := pushSession(t, store, "t1")
	en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
	if err != nil {
		t.Fatal(err)
	}

	// Persisted before the effect: while the harness acts, the ledger
	// already holds the stop, with its device, claimed.
	var during task.OwnerStop
	st.during = func() {
		during, _, _ = store.RecordStop(ctx, task.OwnerStop{Key: "k1", DeviceID: dev.ID, To: to, TurnID: "turn-1"})
	}
	out, err := svc.SendStop(ctx, Owner, dev.ID, StopRequest{To: to, TurnID: "turn-1", Key: "k1"})
	if err != nil || out.State != task.StopEnded || out.DeviceID != dev.ID || out.TurnID != "turn-1" || len(st.stopped) != 1 || st.stopped[0] != "turn-1" {
		t.Fatal(out, err, st.stopped)
	}
	if during.ID != out.ID || during.State != task.StopUnknown || during.DeviceID != dev.ID {
		t.Fatal("not persisted and claimed before the harness acted", during)
	}
	st.during = nil
	again, err := svc.SendStop(ctx, Owner, dev.ID, StopRequest{To: to, TurnID: "turn-1", Key: "k1"})
	if err != nil || again.ID != out.ID || !again.Deduplicated || again.State != task.StopEnded || len(st.stopped) != 1 {
		t.Fatal("a repeat stopped again", again, err, st.stopped)
	}
	if _, err := svc.SendStop(ctx, Owner, dev.ID, StopRequest{To: to, TurnID: "turn-2", Key: "k1"}); CodeOf(err) != Conflict {
		t.Fatal("another turn under a used key", err)
	}

	// The turn moved on, or the harness proved it did not stop it.
	st.err = harness.ErrTurnMovedOn
	if out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-0", Key: "k2"}); err != nil || out.State != task.StopRefused ||
		out.Reason != "The turn moved on." {
		t.Fatal(out, err)
	}
	st.err = fmt.Errorf("%w: no active turn", harness.ErrRejected)
	if out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k3"}); err != nil || out.State != task.StopRefused ||
		!strings.Contains(out.Reason, "no active turn") {
		t.Fatal(out, err)
	}

	// No answer in time, or another error: unknown, never asked again.
	st.err, st.block = nil, true
	svc.SetWaits(Waits{Input: 50 * time.Millisecond})
	out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k4"})
	st.block = false
	svc.SetWaits(Waits{Input: inputTimeout})
	if err != nil || out.State != task.StopUnknown || !strings.Contains(out.Reason, "does not ask again") {
		t.Fatal(out, err)
	}
	asked := len(st.stopped)
	if again, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k4"}); err != nil || again.State != task.StopUnknown ||
		len(st.stopped) != asked {
		t.Fatal("an unknown stop was asked again", again, err)
	}
	st.err = errors.New("connection lost")
	if out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k5"}); err != nil || out.State != task.StopUnknown {
		t.Fatal(out, err)
	}
	st.err = nil
	if read, err := svc.Stop(ctx, Owner, out.ID); err != nil || read.State != task.StopUnknown {
		t.Fatal(read, err)
	}
	asked = len(st.stopped)

	// A crash between the record and the claim: a repeat acts on it then.
	rec, _, err := store.RecordStop(ctx, task.OwnerStop{Key: "kr", To: to, TurnID: "turn-1"})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "kr"}); err != nil || again.ID != rec.ID ||
		again.State != task.StopEnded || len(st.stopped) != asked+1 {
		t.Fatal(again, err, st.stopped)
	}
	asked++

	// A session that waits on its user, that cannot be opened, or whose
	// harness cannot stop: refused, nothing asked.
	sess.readyErr = errors.New("the Codex thread waits on its user (waitingOnApproval)")
	if out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k6"}); err != nil || out.State != task.StopRefused ||
		!strings.Contains(out.Reason, "waitingOnApproval") {
		t.Fatal(out, err)
	}
	sess.readyErr, sess.openErr = nil, errors.New("no control socket")
	if out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k7"}); err != nil || out.State != task.StopRefused ||
		!strings.Contains(out.Reason, "no control socket") {
		t.Fatal(out, err)
	}
	sess.openErr, sess.plain = nil, true
	if out, err = svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "turn-1", Key: "k8"}); err != nil || out.State != task.StopRefused ||
		!strings.Contains(out.Reason, "cannot stop a turn") {
		t.Fatal(out, err)
	}
	if len(st.stopped) != asked {
		t.Fatal("asked without a check", st.stopped)
	}
	for _, bad := range []StopRequest{{To: to, Key: "k"}, {To: to, TurnID: "t"}, {TurnID: "t", Key: "k"}} {
		if _, err := svc.SendStop(ctx, Owner, "", bad); CodeOf(err) != InvalidArgument {
			t.Fatal(bad, err)
		}
	}
	if _, err := svc.SendStop(ctx, Agent, "", StopRequest{To: to, TurnID: "t", Key: "ka"}); CodeOf(err) != PermissionDenied {
		t.Fatal("an agent stopped a turn", err)
	}
}

func TestOwnerStopOfAPullSession(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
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
	to := a[0].Handle
	out, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "t1", Key: "k1"})
	if err != nil || out.State != task.StopRecorded {
		t.Fatal(out, err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Stop != nil {
		t.Fatal("a driver that takes no stops was handed one", p, err)
	}
	w.Stops = true
	start := time.Now()
	p, err := svc.Poll(ctx, Agent, w, 5*time.Second)
	if err != nil || p.Stop == nil || p.Stop.ID != out.ID || p.Stop.TurnID != "t1" || time.Since(start) > 2*time.Second {
		t.Fatal(p, err)
	}
	report := func(id, waiter, outcome, reason string) (map[string]bool, error) {
		return svc.StopReport(ctx, Agent, StopReportRequest{Originator: "pull:s1", Waiter: waiter, StopID: id, Outcome: outcome, Reason: reason})
	}
	if r, err := report(out.ID, "w1", task.StopEnded, ""); err != nil || r["recorded"] {
		t.Fatal("ended without sending", r, err)
	}
	if _, err := report(out.ID, "old", "sending", ""); CodeOf(err) != Conflict {
		t.Fatal("a replaced waiter claimed the stop", err)
	}
	if r, err := report(out.ID, "w1", "sending", ""); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Stop != nil {
		t.Fatal("a claimed stop was handed over again", p, err)
	}
	if again, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "t1", Key: "k1"}); err != nil || again.State != task.StopUnknown {
		t.Fatal(again, err)
	}
	if r, err := report(out.ID, "w1", task.StopEnded, "ignored"); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if got, _ := svc.Stop(ctx, Owner, out.ID); got.State != task.StopEnded || got.Reason != "" {
		t.Fatal(got)
	}
	if _, err := report(out.ID, "w1", "stale", ""); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}

	// The driver proves the turn is not the running one: refused, never
	// claimed.
	moved, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "t0", Key: "k2"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := report(moved.ID, "w1", task.StopRefused, "The turn moved on."); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if got, _ := svc.Stop(ctx, Owner, moved.ID); got.State != task.StopRefused || got.Reason != "The turn moved on." {
		t.Fatal(got)
	}
	// The harness refuses the turn after the claim: refused from unknown.
	late, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "t5", Key: "k5"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := report(late.ID, "w1", "sending", ""); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if r, err := report(late.ID, "w1", task.StopRefused, "The turn moved on."); err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	if got, _ := svc.Stop(ctx, Owner, late.ID); got.State != task.StopRefused || got.Reason != "The turn moved on." {
		t.Fatal(got)
	}
	if r, err := report(late.ID, "w1", task.StopEnded, ""); err != nil || r["recorded"] {
		t.Fatal("a settled stop moved", r, err)
	}
	if _, err := svc.StopReport(ctx, Agent, StopReportRequest{Originator: "pull:other", Waiter: "w1", StopID: moved.ID, Outcome: "sending"}); CodeOf(err) != NotFound {
		t.Fatal("another session reported this stop", err)
	}

	// The session ends: a stop not acted on is refused; a new one is
	// refused before it is recorded.
	pending, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "t2", Key: "k3"})
	if err != nil || pending.State != task.StopRecorded {
		t.Fatal(pending, err)
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Stop(ctx, Owner, pending.ID); got.State != task.StopRefused || got.Reason != task.StopSessionEnded {
		t.Fatal(got)
	}
	if _, err := svc.SendStop(ctx, Owner, "", StopRequest{To: to, TurnID: "t2", Key: "k4"}); CodeOf(err) != Conflict {
		t.Fatal("a stop of an ended session", err)
	}

	// Executors: cancel the task instead.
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
			if _, err := svc.SendStop(ctx, Owner, "", StopRequest{To: e.Handle, TurnID: "t", Key: "k6"}); CodeOf(err) != InvalidArgument ||
				!strings.Contains(err.Error(), "Cancel the task instead") {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no executor entry")
}

// Stop reads one owner stop.
func (s *Service) Stop(ctx context.Context, role Role, id string) (StopView, error) {
	if err := require(role, Owner, "reading a stop"); err != nil {
		return StopView{}, err
	}
	rec, err := s.store.StopByID(ctx, id)
	if err != nil {
		return StopView{}, translate(err, messages{notFound: "No stop has this id."})
	}
	return stopView(rec), nil
}
