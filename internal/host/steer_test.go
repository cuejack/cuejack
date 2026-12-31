package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// steer steers a message into the turn of attempt, asking again while the
// turn's prompt is still being written (CodeBusy).
func (e *env) steer(task, attempt, message, text string) (host.SteerView, error) {
	e.t.Helper()
	var v host.SteerView
	var err error
	e.eventually("steer admitted", func() bool {
		err = e.call(host.MethodSteer, host.SteerParams{Control: ctl(task, attempt), MessageID: message, Text: text}, &v)
		return rpcCode(err) != host.CodeBusy
	})
	return v, err
}

func (e *env) steers() string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "steers.log"))
	return string(b)
}

// A steer goes into the running turn of the attempt it names, once per
// message: the adapter takes it in that turn, which reports for it under
// the same attempt. A repeat returns the recorded outcome and sends nothing.
// Another attempt, another incarnation or an ended turn is never steered.
func TestSteerIntoRunningTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-steer-1", "fake:steerable")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-1") == 1 })
	var v host.SteerView
	if err := e.call(host.MethodSteer, host.SteerParams{Control: host.Control{Incarnation: "inc_other", TaskID: "task-1", AttemptID: "att-1"},
		MessageID: "msg_1", Text: "x"}, &v); rpcCode(err) != host.CodeStale {
		t.Fatalf("stale incarnation = %v", err)
	}
	if v, err := e.steer("task-1", "att-0", "msg_0", "not for this turn"); err != nil || v.Outcome != host.SteerQueued ||
		!strings.Contains(v.Reason, "did not run") {
		t.Fatalf("other attempt = %+v %v", v, err)
	}
	v, err := e.steer("task-1", "att-1", "msg_1", "please also fake:report")
	if err != nil || v.Outcome != host.SteerSteered || v.AttemptID != "att-1" {
		t.Fatalf("steer = %+v %v\n%s", v, err, e.dump())
	}
	again, err := e.steer("task-1", "att-1", "msg_1", "please also fake:report")
	if err != nil || again != v {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	if n := strings.Count(e.steers(), "please also"); n != 1 || e.count(host.RecSteerIntent) != 1 || e.count(host.RecSteerResult) != 2 {
		t.Fatalf("steered %d times, %d intents\n%s", n, e.count(host.RecSteerIntent), e.dump())
	}
	turn := e.phase(host.PhaseEnded)
	if turn.ReportSeq == 0 || turn.Idle {
		t.Fatalf("the steered turn did not report under its attempt: %+v", turn)
	}
	if v, err := e.steer("task-1", "att-1", "msg_2", "too late"); err != nil || v.Outcome != host.SteerQueued || v.Reason != "the turn ended first" {
		t.Fatalf("after the end = %+v %v", v, err)
	}
	if strings.Contains(e.steers(), "too late") || strings.Contains(e.steers(), "not for this turn") {
		t.Fatal("a refused steer reached the adapter")
	}
}

// An adapter that does not advertise steering is never sent one: the
// message goes back to the queue, saying why.
func TestSteerWithoutSupport(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_STEER=none")
	e.mustPrompt("task-1", "att-1", "nonce-steer-1", "fake:steerable")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-1") == 1 })
	v, err := e.steer("task-1", "att-1", "msg_1", "hello")
	if err != nil || v.Outcome != host.SteerQueued || !strings.Contains(v.Reason, "does not support steering") {
		t.Fatalf("steer = %+v %v", v, err)
	}
	if e.count(host.RecSteerIntent) != 0 || e.steers() != "" {
		t.Fatal("a steer reached an adapter without steering")
	}
}

// What the adapter answers decides the outcome: a refusal or codex-acp's
// failed is queued (not delivered); a turn that ended before the steer
// landed is a new turn no prompt owns (codex-acp), recorded as such.
func TestSteerOutcomes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ mode, outcome, reason string }{
		{"error", host.SteerQueued, "the adapter refused the steer"},
		{"failed", host.SteerQueued, "could not deliver"},
		{"late", host.SteerNewTurn, "no prompt owns"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, nil)
			e.start("FAKE_ACP_STEER=" + c.mode)
			e.mustPrompt("task-1", "att-1", "nonce-steer-1", "fake:steerable")
			e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-1") == 1 })
			v, err := e.steer("task-1", "att-1", "msg_1", "hello")
			if err != nil || v.Outcome != c.outcome || !strings.Contains(v.Reason, c.reason) {
				t.Fatalf("steer = %+v %v\n%s", v, err, e.dump())
			}
			if c.mode == "late" {
				// The new turn's activity lands under the ended turn.
				e.eventually("activity after the end", func() bool { return strings.Contains(e.text(), "a turn no prompt owns") })
			}
		})
	}
}

// A steer the adapter holds past the receipt wait stays open.
// It is pending, not unknown, and no new prompt is admitted until the
// adapter answers it, so it can never land in a later attempt's turn; its
// late answer is journaled as it is.
func TestHeldSteerBlocksTheNextPrompt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.SteerReceiptMillis = 200 })
	e.start("FAKE_ACP_STEER=hold")
	e.mustPrompt("task-1", "att-a", "nonce-steer-a", "fake:steerable")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-a") == 1 })
	v, err := e.steer("task-1", "att-a", "msg_1", "for attempt a only")
	if err != nil || v.Outcome != host.SteerPending {
		t.Fatalf("held steer = %+v %v", v, err)
	}
	// Attempt a ends while the adapter still holds the steer.
	if err := os.WriteFile(filepath.Join(e.agent, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	for range 5 {
		if _, err := e.prompt("task-2", "att-b", "nonce-steer-b", "hello"); rpcCode(err) != host.CodeBusy {
			t.Fatalf("attempt b admitted while the steer is open: %v\n%s", err, e.dump())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if e.promptsSent("nonce-steer-b") != 0 || e.count(host.RecSteerResult) != 0 {
		t.Fatalf("b sent or the steer settled early\n%s", e.dump())
	}
	if err := os.WriteFile(filepath.Join(e.agent, "steer.release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("the late answer", func() bool { return e.count(host.RecSteerResult) == 1 })
	if v, err := e.steer("task-1", "att-a", "msg_1", "for attempt a only"); err != nil || v.Outcome != host.SteerQueued || v.Reason != "the turn ended first" {
		t.Fatalf("late answer = %+v %v", v, err)
	}
	e.mustPrompt("task-2", "att-b", "nonce-steer-b", "hello")
	e.phase(host.PhaseEnded)
	// The adapter only held it: no turn, a's or b's, took the text.
	if strings.Count(e.steers(), "for attempt a only") != 1 || !strings.HasPrefix(e.steers(), "held: ") {
		t.Fatalf("steers = %s", e.steers())
	}
}

// An adapter that ends with a steer open never answers it: the steer is
// unknown, and the next turn starts with a new adapter.
func TestHeldSteerUnknownWhenTheAdapterEnds(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.SteerReceiptMillis = 200 })
	e.start("FAKE_ACP_STEER=hold")
	e.mustPrompt("task-1", "att-a", "nonce-steer-a", "fake:steerable")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-a") == 1 })
	if v, err := e.steer("task-1", "att-a", "msg_1", "held"); err != nil || v.Outcome != host.SteerPending {
		t.Fatalf("held steer = %+v %v", v, err)
	}
	var cv host.TurnView
	if err := e.call(host.MethodCancel, host.CancelParams{Control: ctl("task-1", "att-a"), Nonce: "nonce-steer-a"}, &cv); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseCancelled)
	e.eventually("the steer settled", func() bool { return e.count(host.RecSteerResult) == 1 })
	if v, err := e.steer("task-1", "att-a", "msg_1", "held"); err != nil || v.Outcome != host.SteerUnknown {
		t.Fatalf("after the adapter ended = %+v %v", v, err)
	}
	e.mustPrompt("task-2", "att-b", "nonce-steer-b", "hello")
	e.phase(host.PhaseEnded)
}

// An adapter that neither answers a steer nor ends would hold
// the session forever. Once the steer's turn has ended, the wait is shown
// (steer_overdue waiting) and bounded: past the bound the host stops its
// own adapter, records the steer unknown (never resent), and the next
// prompt starts a new adapter that loads the session.
func TestOverdueSteerStopsTheAdapter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.SteerReceiptMillis, s.SteerOverdueMillis = 200, 1000 })
	e.start("FAKE_ACP_STEER=hold")
	e.mustPrompt("task-1", "att-a", "nonce-steer-a", "fake:steerable")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-a") == 1 })
	if v, err := e.steer("task-1", "att-a", "msg_1", "never answered"); err != nil || v.Outcome != host.SteerPending {
		t.Fatalf("held steer = %+v %v", v, err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if _, err := e.prompt("task-2", "att-b", "nonce-steer-b", "hello"); rpcCode(err) != host.CodeBusy {
		t.Fatalf("attempt b admitted while the steer is open: %v", err)
	}
	e.eventually("the overdue steer settled", func() bool { return e.count(host.RecSteerResult) == 1 })
	v, err := e.steer("task-1", "att-a", "msg_1", "never answered")
	if err != nil || v.Outcome != host.SteerUnknown || !strings.Contains(v.Reason, "Cuejack stopped the adapter") {
		t.Fatalf("overdue steer = %+v %v\n%s", v, err, e.dump())
	}
	if e.count(host.RecSteerOverdue) != 2 || !strings.Contains(e.text(), `"stage":"waiting"`) || !strings.Contains(e.text(), `"stage":"stopping"`) {
		t.Fatalf("the wait and the stop are not recorded\n%s", e.dump())
	}
	e.mustPrompt("task-2", "att-b", "nonce-steer-b", "hello")
	e.phase(host.PhaseEnded)
	if e.count(host.RecAdapterStarted) != 2 || e.count(host.RecSessionLoaded) == 0 {
		t.Fatalf("the next turn did not start a new adapter on the session\n%s", e.dump())
	}
	if strings.Count(e.steers(), "never answered") != 1 || !strings.HasPrefix(e.steers(), "held: ") {
		t.Fatalf("steers = %s", e.steers())
	}
}

// An adapter that stops reading stdin blocks the
// steer's write itself. The deadline after the turn covers the write too:
// past it the host stops the adapter (closing its stdin ends the write),
// records the steer unknown and admits the next prompt on a new adapter.
func TestOverdueSteerWhoseWriteBlocks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.SteerReceiptMillis, s.SteerOverdueMillis = 200, 300 })
	e.start()
	e.mustPrompt("task-1", "att-a", "nonce-steer-a", "fake:steerable fake:deaf")
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-steer-a") == 1 })
	big := strings.Repeat("x", 256<<10)
	if v, err := e.steer("task-1", "att-a", "msg_1", big); err != nil || v.Outcome != host.SteerPending {
		t.Fatalf("blocked steer = %+v %v", v, err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if _, err := e.prompt("task-2", "att-b", "nonce-steer-b", "hello"); rpcCode(err) != host.CodeBusy {
		t.Fatalf("attempt b admitted while the steer is open: %v", err)
	}
	e.eventually("the overdue steer settled", func() bool { return e.count(host.RecSteerResult) == 1 })
	if v, err := e.steer("task-1", "att-a", "msg_1", big); err != nil || v.Outcome != host.SteerUnknown || !strings.Contains(v.Reason, "Cuejack stopped the adapter") {
		t.Fatalf("overdue steer = %+v %v\n%s", v, err, e.dump())
	}
	if e.count(host.RecSteerOverdue) != 2 {
		t.Fatalf("the wait and the stop are not recorded\n%s", e.dump())
	}
	e.mustPrompt("task-2", "att-b", "nonce-steer-b", "hello")
	e.phase(host.PhaseEnded)
	if e.count(host.RecAdapterStarted) != 2 || e.promptsSent("nonce-steer-b") != 1 {
		t.Fatalf("the next turn did not start on a new adapter\n%s", e.dump())
	}
}
