package executor_test

import (
	"regexp"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/owntest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Synthetic providers that declare whether their sessions come back after
// their background work (capability H21), neither a Waker: an agent like
// Antigravity (yes) and one like Codex (no).
const (
	backYes = "ownback"
	backNo  = "ownnoback"
)

// newBackEnv is an env whose profile is a synthetic provider that is its
// own adapter (the fake ACP agent).
func newBackEnv(t *testing.T, provider string) *env {
	e := newEnv(t)
	e.shutdown()
	prof, err := host.Profile{Name: "fake", Purpose: "back after background work", Provider: provider, Path: e.bin,
		Adapter: host.AdapterCommand{Env: map[string]string{roleEnv: "agent", "FAKE_ACP_STATE": e.agent}}}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	cfg := host.ProfilesConfig(plugins, []host.Profile{prof})
	cfg.Seeds = map[string]harness.Catalog{provider: owntest.Plugin{}.Seed()}
	e.config, e.prof = &cfg, prof
	e.daemon()
	return e
}

// The turn leaves a command running on a harness declared to come back.
func TestOpenCallHoldsUntilTheReport(t *testing.T) {
	e := newBackEnv(t, backYes)
	tk := e.delegate("fake:open-call=2 fake:open-report")
	d := e.wait(tk, "the wait", waiting)
	if b := d.Background; len(b.Wakes) != 2 || b.Wakes[0].Kind != harness.WakeShell || b.Wakes[0].Label != "fake command 0" || b.Wakes[0].Due != "" {
		t.Fatalf("background = %+v", d.Background)
	}
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 0 {
		t.Fatalf("idle notices = %+v", n)
	}
	e.cycle()
	d = e.wait(tk, "the report", state(task.Completed))
	if d.Report == nil || d.Report.Summary != "report after the background command ended" {
		t.Fatalf("report = %+v", d.Report)
	}
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 0 {
		t.Fatalf("idle notices = %+v", n)
	}
	if n := e.noticesOf(tk, task.NoticeResult); len(n) != 1 {
		t.Fatalf("result notices = %+v", n)
	}
}

// A harness declared not to come back: its v1 stream is no complete evidence
// of its open work.
func TestOpenCallWithoutComeBackIsNoReport(t *testing.T) {
	e := newBackEnv(t, backNo)
	tk := e.delegate("fake:open-call=1 fake:open-stale")
	d := e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	if d.Background != nil || d.Waiting != "" {
		t.Fatalf("view = %+v %q", d.Background, d.Waiting)
	}
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 1 {
		t.Fatalf("idle notices = %+v", n)
	}
}

func TestOpenCallUndeclaredIsNoReport(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:open-call=1 fake:open-stale")
	d := e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	if d.Background != nil || d.Waiting != "" {
		t.Fatalf("view = %+v %q", d.Background, d.Waiting)
	}
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 1 {
		t.Fatalf("idle notices = %+v", n)
	}
}

func TestStaleOpenCallEndsAtAdapterExit(t *testing.T) {
	e := newBackEnv(t, backYes)
	tk := e.delegate("fake:open-call=1 fake:open-stale")
	d := e.wait(tk, "the wait", waiting)
	if !regexp.MustCompile(`^Waiting for its own background work: shell 'fake command 0' since \d\d:\d\d\.$`).MatchString(d.Waiting) {
		t.Fatalf("waiting = %q", d.Waiting)
	}
	e.cycle() // the fake agent exits
	d = e.wait(tk, "no report", state(task.InputRequired+"/"+task.ReasonNoReport))
	want := "The turn ended without a report. Its background work cannot wake it: the adapter exited. " + task.IdleMessage
	if n := e.noticesOf(tk, task.NoticeIdle); len(n) != 1 || n[0].Detail != want {
		t.Fatalf("idle notices = %+v (%s)", n, d.ReasonDetail)
	}
}

func TestStaleOpenCallTakesMessageAndCancel(t *testing.T) {
	e := newBackEnv(t, backYes)
	tk := e.delegate("fake:open-call=1 fake:open-stale")
	e.wait(tk, "the wait", waiting)
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:report"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "the report", state(task.Completed))
	next := e.delegate("fake:open-call=1 fake:open-stale", func(d *service.DelegateRequest) { d.ContextID = tk.ContextID; d.Profile = "" })
	e.wait(next, "the wait", waiting)
	c, err := e.svc.Cancel(e.ctx, service.Agent, next.ID, service.CancelRequest{Originator: "orig", Reason: "stop waiting"})
	if err != nil || c.State != task.Canceled {
		t.Fatalf("cancel = %+v %v", c, err)
	}
}
