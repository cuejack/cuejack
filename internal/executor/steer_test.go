package executor_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func (e *env) running(tk service.Task, attempts int) service.TaskDetail {
	e.t.Helper()
	return e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == attempts && d.Attempts[attempts-1].Phase == task.PhaseRunning
	})
}

// runningCaps polls closely until the task's attempt n runs and returns
// its session's capabilities read right after: the ledger never shows a
// running attempt before its adapter's initialize answer.
func (e *env) runningCaps(tk service.Task, attempts int) json.RawMessage {
	e.t.Helper()
	d := e.poll(tk, fmt.Sprintf("attempt %d", attempts), time.Millisecond, func(d service.TaskDetail) bool {
		return len(d.Attempts) == attempts && d.Attempts[attempts-1].Phase != task.PhasePending
	})
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		e.t.Fatal(err)
	}
	ses, err := e.store.Session(e.ctx, c.SessionID)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(ses.Capabilities) == 0 {
		e.t.Fatalf("attempt %s is %s before its adapter's capabilities were imported", d.Attempts[attempts-1].ID, d.Attempts[attempts-1].Phase)
	}
	return ses.Capabilities
}

// adapterReadyBeforePrompt checks that the journal's latest adapter
// initialize answer precedes its latest prompt intent.
func adapterReadyBeforePrompt(t *testing.T, dir string, readies int) {
	t.Helper()
	ready, intent, n := 0, 0, 0
	for _, r := range records(dir) {
		switch r.Type {
		case host.RecAdapterReady:
			ready, n = int(r.Seq), n+1
		case host.RecPromptIntent:
			intent = int(r.Seq)
		}
	}
	if n != readies || ready == 0 || ready > intent {
		t.Fatalf("adapter_ready %d times, last at %d; last prompt intent at %d", n, ready, intent)
	}
}

// The ledger knows a session's adapter capabilities from the moment its
// first turn runs: the driver marks the attempt running from the journal,
// where the adapter's initialize answer comes first.
func TestCapabilitiesKnownWhenTheFirstTurnRuns(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:steerable")
	if caps := e.runningCaps(tk, 1); !acp.SteeringSupported(caps) {
		t.Fatalf("capabilities = %s", caps)
	}
	adapterReadyBeforePrompt(t, e.hostDir(tk), 1)
	e.release()
}

// A relaunched host starts a new adapter, whose capabilities (here: no
// steering) the ledger records before the next turn runs.
func TestCapabilitiesAfterHostRestart(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:slow")
	if caps := e.runningCaps(tk, 1); !acp.SteeringSupported(caps) {
		t.Fatalf("capabilities = %s", caps)
	}
	dir := e.hostDir(tk)
	h, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.shutdown()
	e.signal(h.PID, syscall.SIGKILL)
	e.hostEnv = append(e.hostEnv, "FAKE_ACP_STEER=none")
	e.daemon()
	e.wait(tk, "interrupted", state(task.InputRequired+"/"+task.ReasonNoReport))
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on fake:steerable"}); err != nil {
		t.Fatal(err)
	}
	if caps := e.runningCaps(tk, 2); acp.SteeringSupported(caps) {
		t.Fatalf("capabilities = %s, want the new adapter's", caps)
	}
	adapterReadyBeforePrompt(t, dir, 2)
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "more"})
	if err != nil || m.Delivery != task.DeliveryQueue || m.Steer != "" || !strings.Contains(m.DeliveryNote, "does not support steering") {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	e.release()
}

func (e *env) steers() string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "steers.log"))
	return string(b)
}

// executorHandle is the roster handle of a context's executor.
func (e *env) executorHandle(contextID string) string {
	e.t.Helper()
	list, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == task.KindExecutor && a.NativeKey == contextID {
			return a.Handle
		}
	}
	e.t.Fatal("no executor for", contextID)
	return ""
}

// release ends the fake's steerable turns.
func (e *env) release() {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.agent, "release"), nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// A message with no whenBusy to a task whose turn runs is steered into that
// turn: the receipt says so, the message is sent with that attempt, and the
// turn's report covers it. A repeat with the same key returns the original.
func TestMessageSteersIntoTheRunningTurn(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:steerable")
	d := e.running(tk, 1)
	att := d.Attempts[0].ID
	in := service.MessageRequest{Originator: "orig", Key: "steer-1", Text: "also check the docs fake:report"}
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, in)
	if err != nil || m.Delivery != task.DeliverySteer || m.Steer != task.SteerSteered || m.State != "sent" || m.AttemptID != att ||
		!strings.Contains(m.DeliveryNote, "Steered into the running turn of attempt "+att) {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	again, err := e.svc.Message(e.ctx, service.Agent, tk.ID, in)
	if err != nil || again.ID != m.ID || again.Steer != task.SteerSteered {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	d = e.wait(tk, "completed", state(task.Completed))
	if len(d.Attempts) != 1 || d.Report == nil || d.Report.AttemptID != att {
		t.Fatalf("the steered turn did not report as its attempt: %+v", d)
	}
	if n := strings.Count(e.steers(), "also check the docs"); n != 1 || count(e.hostDir(tk), host.RecSteerIntent) != 1 {
		t.Fatalf("steered %d times", n)
	}
	if s := e.steers(); !strings.Contains(s, "Message from the originator") || !strings.Contains(s, "part of attempt "+att) {
		t.Fatalf("steered text = %s", s)
	}
}

// A turn that ended before the steer landed (the Claude adapter answers
// promptRequired) leaves the message queued, and the next turn takes it.
func TestSteerWhenTheTurnEndedFirst(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=ended")
	tk := e.delegate("fake:steerable")
	e.running(tk, 1)
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report next"})
	if err != nil || m.Delivery != task.DeliveryQueue || m.Steer != task.SteerQueued || !strings.Contains(m.DeliveryNote, "the turn ended first") {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if len(d.Attempts) != 2 || d.Attempts[1].MessageID != m.ID || d.Messages[0].AttemptID != d.Attempts[1].ID {
		t.Fatalf("attempts = %+v messages = %+v", d.Attempts, d.Messages)
	}
	if e.prompts("fake:report next") != 1 {
		t.Fatal("the message was not delivered once")
	}
}

// An adapter that does not advertise steering never gets a steer: the
// message to a brand-new session's first turn is queued with a note, and
// the next turn takes it. Explicit followUp queues as before.
func TestSteerWithoutSupportQueues(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=none")
	tk := e.delegate("fake:steerable")
	e.runningCaps(tk, 1)
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report first"})
	// A brand-new session's running turn has its capabilities in the
	// ledger, which decides: the message is never bound as a steer.
	if err != nil || m.Delivery != task.DeliveryQueue || m.Steer != "" ||
		!strings.Contains(m.DeliveryNote, "does not support steering") {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	f, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "second", Delivery: task.DeliveryQueue})
	// Held by the host for the running turn's report.
	if err != nil || f.Delivery != task.DeliveryQueue || !strings.HasPrefix(f.DeliveryNote, "Held for the running turn") {
		t.Fatalf("followUp = %+v %v", f, err)
	}
	e.release()
	d := e.wait(tk, "completed", state(task.Completed))
	if len(d.Attempts) != 2 || d.Attempts[1].MessageID != m.ID || d.Messages[1].AttemptID != d.Attempts[1].ID {
		t.Fatalf("attempts = %+v", d.Attempts)
	}
	if count(e.hostDir(tk), host.RecSteerIntent) != 0 {
		t.Fatal("a steer was sent to an adapter without steering")
	}
}

// codex-acp starts a new turn when the turn ended before the steer landed:
// the message was delivered, so it is sent with the attempt and never
// again; the receipt says a turn no prompt owns took it.
func TestSteerIntoANewTurn(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=late")
	tk := e.delegate("fake:steerable")
	d := e.running(tk, 1)
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "late steer"})
	if err != nil || m.Steer != task.SteerNewTurn || m.State != "sent" || m.AttemptID != d.Attempts[0].ID ||
		!strings.Contains(m.DeliveryNote, "no prompt owns") {
		c, _ := e.store.Context(e.ctx, tk.ContextID)
		ses, _ := e.store.Session(e.ctx, c.SessionID)
		t.Fatalf("receipt = %+v %v caps=%s", m, err, ses.Capabilities)
	}
	d = e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	if len(d.Attempts) != 1 {
		t.Fatalf("a turn was started for the message: %+v", d.Attempts)
	}
}

// A sibling's send steers into its target's running turn, like the
// originator's message.
func TestSiblingSendSteers(t *testing.T) {
	e := newEnv(t)
	b := e.delegate("sibling work\nfake:steerable")
	bd := e.running(b, 1)
	hb := e.executorHandle(b.ContextID)
	a := e.delegate("fake:send=" + hb + " fake:report")
	e.wait(a, "completed", state(task.Completed))
	got := e.wait(b, "the steered message", func(d service.TaskDetail) bool {
		return len(d.Messages) == 1 && d.Messages[0].Steer == task.SteerSteered
	})
	if m := got.Messages[0]; m.State != "sent" || m.AttemptID != bd.Attempts[0].ID || m.Delivery != task.DeliverySteer {
		t.Fatalf("message = %+v", m)
	}
	if s := e.steers(); !strings.Contains(s, "from sibling executor "+e.executorHandle(a.ContextID)) {
		t.Fatalf("steered text = %s", s)
	}
}

// An open steer whose turn ended is shown on that attempt's timeline (the
// task view) while new turns wait, and its stop when the bound passes.
func TestOverdueSteerIsVisible(t *testing.T) {
	for stage, want := range map[string]string{
		"waiting":  "steer msg_1 unanswered after the turn: new turns wait; Cuejack stops the adapter at 2026-10-08T12:00:00Z",
		"stopping": "steer msg_1 unanswered: Cuejack stops the adapter; the next turn starts a new one",
	} {
		data := `{"taskId":"task_1","attemptId":"att_1","messageId":"msg_1","stage":"` + stage + `","deadline":"2026-10-08T12:00:00Z"}`
		o, ok, err := executor.Observe(plugins, host.Record{Seq: 7, Type: host.RecSteerOverdue, Turn: 1, Data: []byte(data)})
		if err != nil || !ok || o.Kind != task.ObsNote || o.AttemptID != "att_1" || !strings.Contains(o.Line, want) {
			t.Fatalf("%s: %+v %v %v", stage, o, ok, err)
		}
	}
}

func TestObserveTurnEndLimit(t *testing.T) {
	for _, c := range []struct {
		data string
		want *task.ObservedLimit
	}{
		{`{"stopReason":"end_turn","limit":{"kind":"usage","scope":"account","resetsAt":"2099-01-01T00:00:00Z","source":"codexErrorInfo","detail":"rpc error","observedAt":"2026-10-09T10:00:00.25Z"},"provider":"codex","account":"/alt","model":"m1","home":"/alt"}`,
			&task.ObservedLimit{Provider: "codex", Account: "/alt", Model: "m1", Home: "/alt", Kind: "usage", Scope: "account", ResetsAt: "2099-01-01T00:00:00Z",
				Source: "codexErrorInfo", Detail: "rpc error", ObservedAt: "2026-10-09T10:00:00.25Z"}},
		{`{"stopReason":"end_turn","respondedAt":"2026-10-09T10:00:00.5Z","provider":"claude","model":"m2"}`,
			&task.ObservedLimit{Provider: "claude", Model: "m2", RespondedAt: "2026-10-09T10:00:00.5Z"}},
		{`{"stopReason":"end_turn"}`, nil},
		{`{"stopReason":"end_turn","respondedAt":"2026-10-09T10:00:00.5Z"}`, nil},
	} {
		o, ok, err := executor.Observe(plugins, host.Record{Seq: 3, Type: host.RecTurnEnd, Turn: 1, Data: []byte(c.data)})
		if err != nil || !ok || o.Kind != task.ObsTurnEnd || (o.Limit == nil) != (c.want == nil) || o.Limit != nil && *o.Limit != *c.want {
			t.Errorf("%s: %+v %v %v", c.data, o.Limit, ok, err)
		}
	}
}

func TestTurnEndRateLimitsArePushed(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.prof.Provider, e.prof.Path = "claude", "/bin/sh"
	e.prof.Adapter.Env["CLAUDE_CONFIG_DIR"] = "/u/work"
	e.daemon()
	before := time.Now()
	tk := e.delegate("fake:claude-rate-limits")
	e.eventually("a usage push", func() bool { return len(e.pushes.all()) > 0 })
	p := e.pushes.all()[0]
	var limits []map[string]any
	if err := json.Unmarshal(p.limits, &limits); err != nil || p.provider != "claude" || p.account != "/u/work" || p.at.Before(before) ||
		len(limits) != 2 || limits[0]["utilization"] != 0.81 || limits[1]["rateLimitType"] != "seven_day" {
		t.Fatalf("push = %+v %s %v", p, p.limits, err)
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	e.eventually("the second turn's end", func() bool { return count(e.hostDir(tk), host.RecTurnEnd) == 2 })
	time.Sleep(200 * time.Millisecond) // a few driver passes
	if n := len(e.pushes.all()); n != 1 {
		t.Fatalf("pushes = %d", n)
	}
}

func TestTierFromTheHostsHello(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.prof.Provider, e.prof.Path = "claude", "/bin/sh"
	e.prof.Adapter.Env["CLAUDE_CONFIG_DIR"] = "/u/work"
	e.daemon()
	tk := e.delegate("fake:auth-status=account")
	e.eventually("a tier", func() bool { return len(e.pushes.allTiers()) > 0 })
	if got := e.pushes.allTiers(); len(got) != 1 || got[0] != "claude /u/work max" || len(e.pushes.all()) != 0 {
		t.Fatalf("tiers = %q, pushes = %d", got, len(e.pushes.all()))
	}
	e.wait(tk, "the turn ended", state(task.InputRequired+"/"+task.ReasonNoReport))
	// A new daemon; the host runs on, and its hello shows its notice.
	e.shutdown()
	e.daemon()
	next := e.delegate("fake:auth-status=none", func(in *service.DelegateRequest) { in.ContextID = tk.ContextID })
	e.wait(next, "the next turn ended", state(task.InputRequired+"/"+task.ReasonNoReport))
	e.eventually("the next notice", func() bool { return len(e.pushes.allTiers()) > 1 })
	// The restarted daemon gave the old "max" no second time.
	if got := e.pushes.allTiers(); len(got) != 2 || got[1] != "claude /u/work " {
		t.Fatalf("after the restart: tiers = %q", got)
	}
}

// A limit seen under the alias "fable", then a response of the resolved id
// "claude-fable-5-2" or with a context hint; also Codex ids, "default" and a
// generic profile's models.
func TestTurnEndModelIsItsLimitKey(t *testing.T) {
	for _, c := range []struct{ provider, model, want string }{
		{"claude", "fable", "fable"},
		{"claude", "claude-fable-5-2", "fable"},
		{"claude", "claude-fable-5-2[1m]", "fable"},
		{"claude", "claude-opus-5-5", "opus"},
		{"claude", "default", "default"},
		{"codex", "gpt-6.1-sol", "gpt-6.1-sol"},
		{"other", "claude-fable-5-2", "claude-fable-5-2"},
	} {
		data := fmt.Sprintf(`{"stopReason":"end_turn","respondedAt":"2026-11-18T10:00:00Z","provider":%q,"model":%q}`, c.provider, c.model)
		o, ok, err := executor.Observe(plugins, host.Record{Seq: 3, Type: host.RecTurnEnd, Turn: 1, Data: []byte(data)})
		if err != nil || !ok || o.Limit == nil || o.Limit.Model != c.want {
			t.Errorf("%s %s: %+v %v %v", c.provider, c.model, o.Limit, ok, err)
		}
	}
	limit := `{"stopReason":"end_turn","limit":{"kind":"usage","scope":"account","source":"errorKind"},"provider":"claude","model":"fable"}`
	response := `{"stopReason":"end_turn","respondedAt":"2026-11-18T10:00:00Z","provider":"claude","model":"claude-fable-5-2"}`
	l, _, _ := executor.Observe(plugins, host.Record{Seq: 3, Type: host.RecTurnEnd, Turn: 1, Data: []byte(limit)})
	r, _, _ := executor.Observe(plugins, host.Record{Seq: 4, Type: host.RecTurnEnd, Turn: 2, Data: []byte(response)})
	if l.Limit == nil || r.Limit == nil || l.Limit.Model != r.Limit.Model {
		t.Fatalf("limit %+v, response %+v", l.Limit, r.Limit)
	}
}
