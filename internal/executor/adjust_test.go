package executor_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// An adjustment is applied before the context's next turn, through the
// session's config options, and the value the adapter reports in effect is
// what the task and context show. Once the session has reported what it
// offers, a value it does not offer fails at adjust time.
func TestAdjustAppliedBeforeNextTurn(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	c, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b", Effort: "high"})
	if err != nil || c.Adjustment.Revision != 1 || c.Adjustment.Applied != 0 {
		t.Fatalf("adjust = %+v %v", c, err)
	}
	next := e.delegate("fake:report two", inContext(tk))
	d := e.wait(next, "completed", state(task.Completed))
	a := d.Adjustment
	if a == nil || a.Applied != 1 || a.Effective["model"] != "fake-b" || a.Effective["effort"] != "high" || a.Error != "" {
		t.Fatalf("adjustment = %+v", a)
	}
	if !strings.Contains(strings.Join(d.Activity, "\n"), "settings: mode=default model=fake-b thought_level=high") {
		t.Fatalf("timeline = %v", d.Activity)
	}
	if len(a.SideEffects) != 0 {
		t.Fatalf("requested values listed as side effects: %v", a.SideEffects)
	}
	h, err := hello(e.hostDir(tk))
	if err != nil || h.Settings["model"] != "fake-b" {
		t.Fatalf("host settings = %v %v", h.Settings, err)
	}
	// The applied revision is not sent again.
	third := e.delegate("fake:report three", inContext(tk))
	e.wait(third, "completed", state(task.Completed))
	if n := count(e.hostDir(tk), host.RecSettingsAdjusted); n != 1 {
		t.Fatalf("adjustment applied %d times", n)
	}
	// The session reported its offer, so an unoffered value fails now.
	_, err = e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-z"})
	if service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), "does not offer model") {
		t.Fatalf("unoffered at adjust time: %v", err)
	}
}

// A setting the adapter changes along with a requested one (Claude's
// thinking moving with the model) is allowed when the profile does not
// constrain it, and shown as that adjustment's side effect until the next
// applied adjustment.
func TestAdjustSideEffectIsShown(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_MODEL_SETS_THINKING=1")
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b"}); err != nil {
		t.Fatal(err)
	}
	next := e.delegate("fake:report two", inContext(tk))
	a := e.wait(next, "completed", state(task.Completed)).Adjustment
	if a == nil || a.Effective["effort"] != "high" || strings.Join(a.SideEffects, "|") != "effort: high (changed by model switch)" {
		t.Fatalf("adjustment = %+v", a)
	}
	// A turn without an adjustment keeps the record; an adjustment that
	// requests the value clears it.
	third := e.delegate("fake:report three", inContext(tk))
	if a := e.wait(third, "completed", state(task.Completed)).Adjustment; len(a.SideEffects) != 1 {
		t.Fatalf("adjustment after a plain turn = %+v", a)
	}
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Effort: "low"}); err != nil {
		t.Fatal(err)
	}
	fourth := e.delegate("fake:report four", inContext(tk))
	if a := e.wait(fourth, "completed", state(task.Completed)).Adjustment; a.Effective["effort"] != "low" || len(a.SideEffects) != 0 {
		t.Fatalf("adjustment after requesting thinking = %+v", a)
	}
}

// Before the session has started nothing is known about its offer, so an
// unoffered value is refused when applied: the turn never starts, the task
// fails naming the setting, and the context shows the error. The failed
// revision is answered but not applied, and it keeps holding new turns,
// visibly, until a new adjust replaces it.
func TestAdjustRefusedAtApplyTime(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	s, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{e.prof}), nil)
	svc.SetWorktreeRoot(filepath.Join(e.root, "worktrees"))
	tk, err := svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "fake:report", Cwd: e.work})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-z"}); err != nil {
		t.Fatalf("adjust before the session started: %v", err)
	}
	s.Close()
	e.daemon()
	d := e.wait(tk, "failed", state(task.Failed))
	if d.Report == nil || d.Report.Source != "daemon" || !strings.Contains(d.Report.Summary, `the session does not offer model "fake-z"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture); fake-c (Fake C fixture)`) ||
		!strings.HasSuffix(d.Report.Summary, task.AdjustHeld) {
		t.Fatalf("report = %+v", d.Report)
	}
	if a := d.Adjustment; a == nil || a.Answered != 1 || a.Applied != 0 || !a.Blocking || !strings.Contains(a.Error, "fake-z") {
		t.Fatalf("adjustment = %+v", a)
	}
	if count(e.hostDir(tk), host.RecPromptIntent) != 0 {
		t.Fatal("the turn started without its settings")
	}
	next := e.delegate("fake:report next", inContext(tk))
	time.Sleep(time.Second)
	if d := e.task(next.ID); d.State != task.Submitted || d.Adjustment == nil || !d.Adjustment.Blocking {
		t.Fatalf("a turn ran past the failed adjustment: %+v", d)
	}
	// A new adjust replaces the failed revision, starting from the override
	// last applied (none): the held task runs with it.
	c, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b"})
	if err != nil || c.Adjust.Model != "fake-b" || c.Adjustment.Blocking {
		t.Fatalf("replacing adjust = %+v %v", c, err)
	}
	d = e.wait(next, "completed", state(task.Completed))
	if a := d.Adjustment; a.Applied != 2 || a.Effective["model"] != "fake-b" || a.Blocking {
		t.Fatalf("adjustment = %+v", a)
	}
}

// Thought levels depend on the model: an adjust that changes the model and
// the thinking together is not checked against the current model's offer
// (here none), but by the host against the new model's.
func TestAdjustEffortWithModelIsCheckedByHost(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-c"}); err != nil {
		t.Fatal(err)
	}
	next := e.delegate("fake:report two", inContext(tk))
	e.wait(next, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Effort: "high"}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("thinking alone on a model without levels: %v", err)
	}
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b", Effort: "high"}); err != nil {
		t.Fatalf("thinking with a model that offers it: %v", err)
	}
	third := e.delegate("fake:report three", inContext(tk))
	if d := e.wait(third, "completed", state(task.Completed)); d.Adjustment.Effective["effort"] != "high" || d.Adjustment.Effective["model"] != "fake-b" {
		t.Fatalf("adjustment = %+v", d.Adjustment)
	}
}

// A restore resolved a model the new session lists under another spelling:
// fake-b listed as fake-b-resolved, like Claude's fable and
// claude-fable-5-2.
func TestAdjustAfterResolvedRestore(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_RESOLVED_MODELS=1")
	withProvider(t, e)
	claude := func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude" }
	tk := e.delegate("fake:report one", claude)
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b"}); err != nil {
		t.Fatal(err)
	}
	two := e.delegate("fake:report two", inContext(tk))
	e.wait(two, "completed", state(task.Completed))
	e.killHostOf(tk, two)
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	three := e.delegate("fake:report three", inContext(tk))
	d := e.wait(three, "completed or failed", func(d service.TaskDetail) bool { return task.Terminal(d.State) })
	if d.State != task.Completed || d.Adjustment.Effective["model"] != "fake-b-resolved" || d.Adjustment.Effective["effort"] != "high" {
		t.Fatalf("task = %s %+v, adjustment %+v", d.State, d.Report, d.Adjustment)
	}
	if r := d.Options.Ran; r == nil || r.Sources["model"] != service.SourceAdjust {
		t.Fatalf("ran = %+v", r)
	}
}

func TestResolvedModelShowsAskedAndRan(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_ALIASES=1")
	withProvider(t, e)
	e.shutdown()
	e.config.Providers["claude"] = withModels(e.config.Providers["claude"], nil)
	e.daemon()
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "b" })
	d := e.wait(tk, "completed", state(task.Completed))
	if o := d.Options; o.Requested["model"] != "b" || o.Context.Effective["model"] != "fake-b" ||
		!strings.Contains(service.OptionsLine(o), "requested model b; ran mode default, model fake-b") {
		t.Fatalf("options = %+v %+v %q", o, o.Context, service.OptionsLine(o))
	}
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "c"}); err != nil {
		t.Fatalf("adjust with an alias: %v", err)
	}
	next := e.wait(e.delegate("fake:report two", inContext(tk)), "completed", state(task.Completed))
	if next.Adjustment.Effective["model"] != "fake-c" {
		t.Fatalf("adjustment = %+v", next.Adjustment)
	}
}

func TestResolvedModelSourceFollowsTheRequest(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_ALIASES=1")
	withProvider(t, e)
	e.shutdown()
	e.config.Providers["claude"] = withModels(e.config.Providers["claude"], nil)
	e.daemon()
	ran := func(d service.TaskDetail, model, source string) {
		t.Helper()
		r := d.Options.Ran
		if r == nil || r.Effective["model"] != model || r.Sources["model"] != source {
			t.Fatalf("ran = %+v", r)
		}
		if a := d.Attempts[len(d.Attempts)-1].Settings; a == nil || a.Sources["model"] != source {
			t.Fatalf("attempt settings = %+v", a)
		}
	}
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "b" })
	ran(e.wait(tk, "completed", state(task.Completed)), "fake-b", service.SourceCall)
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "c"}); err != nil {
		t.Fatal(err)
	}
	two := e.delegate("fake:report two", inContext(tk))
	ran(e.wait(two, "completed", state(task.Completed)), "fake-c", service.SourceAdjust)
	e.killHostOf(tk, two)
	three := e.delegate("fake:report three", inContext(tk))
	ran(e.wait(three, "completed", state(task.Completed)), "fake-c", service.SourceAdjust)
}

// Model b resolves to fake-b; a new session without fake-b defers the model
// to revision c+high, which fails; a mode-only revision follows.
func TestResolvedSourceSurvivesFailedModelRevision(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_ALIASES=1")
	withProvider(t, e)
	e.shutdown()
	e.config.Providers["claude"] = withModels(e.config.Providers["claude"], nil)
	e.daemon()
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "b" })
	if d := e.wait(tk, "completed", state(task.Completed)); d.Options.Ran == nil || d.Options.Ran.Sources["model"] != service.SourceCall {
		t.Fatalf("first ran = %+v", d.Options.Ran)
	}
	e.restartHosts(tk, "FAKE_ACP_DROP_MODEL=fake-b")
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "c", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	two := e.delegate("fake:report two", inContext(tk))
	if a := e.wait(two, "failed", state(task.Failed)).Adjustment; a == nil || a.Applied != 0 || a.Answered != 1 {
		t.Fatalf("revision 1 = %+v", a)
	}
	e.restartHosts(two)
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(e.delegate("fake:report three", inContext(tk)), "completed", state(task.Completed))
	if r := d.Options.Ran; r == nil || r.Effective["model"] != "fake-b" || r.Sources["model"] != service.SourceContext {
		t.Fatalf("three ran = %+v", r)
	}
}

func withModels(p host.Provider, models []string) host.Provider {
	p.Models = models
	return p
}

// The rebuilt session lists the last good model again; the next revision
// changes only the mode.
func TestFailedRevisionModelNeverRuns(t *testing.T) {
	e := newEnv(t)
	withProvider(t, e)
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "fake-b" })
	e.wait(tk, "completed", state(task.Completed))
	e.restartHosts(tk, "FAKE_ACP_DROP_MODEL=fake-b")
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-c", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	two := e.delegate("fake:report two", inContext(tk))
	failed := e.wait(two, "failed", state(task.Failed))
	if a := failed.Adjustment; a == nil || a.Applied != 0 || a.Answered != 1 {
		t.Fatalf("revision 1 = %+v", a)
	}
	e.restartHosts(two)
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(e.delegate("fake:report three", inContext(tk)), "completed", state(task.Completed))
	if r := d.Options.Ran; r == nil || r.Effective["model"] != "fake-b" || r.Effective["mode"] != "plan" {
		t.Fatalf("three ran = %+v", d.Options.Ran)
	}
}

// restartHosts rebuilds the context of last, a task that has finished:
// it waits until each of last's turns ended on the host (the attempt's
// phase comes from the host's journaled turn end, not from the report,
// which the ledger takes before the turn ends; boundary 3), or was never
// started (unsent). Then it stops the daemon and the context's host, and
// starts the daemon with the base host environment plus extra, so the
// next host starts a new adapter with it. A kill before the turn end would
// leave that turn uncertain, which recovery must then resolve.
func (e *env) restartHosts(last service.Task, extra ...string) {
	e.t.Helper()
	e.wait(last, "every turn ended on the host", func(d service.TaskDetail) bool {
		for _, a := range d.Attempts {
			if a.Phase != task.PhaseEnded && a.Phase != task.PhaseUnsent {
				return false
			}
		}
		return len(d.Attempts) > 0
	})
	dir := e.hostDir(last)
	e.shutdown()
	if h, err := hello(dir); err == nil {
		e.signal(h.PID, syscall.SIGKILL)
		testenv.Eventually(e.t, "host exit", 10*time.Second, func() bool { _, err := hello(dir); return err != nil })
	}
	if e.baseHostEnv == nil {
		e.baseHostEnv = append([]string{}, e.hostEnv...)
	}
	e.hostEnv = append(append([]string{}, e.baseHostEnv...), extra...)
	e.daemon()
}

func TestOwnerLimitsTheAskedModel(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_ALIASES=1")
	withProvider(t, e)
	e.shutdown()
	e.config.Providers["claude"] = withModels(e.config.Providers["claude"], []string{"b"})
	e.daemon()
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "b" })
	if d := e.wait(tk, "completed", state(task.Completed)); d.Options.Requested["model"] != "b" || d.Options.Context.Effective["model"] != "fake-b" {
		t.Fatalf("alias = %+v %+v", d.Options, d.Options.Context)
	}
	_, err := e.svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Provider: "claude", Model: "fake-b", Brief: "b", Cwd: e.work})
	if service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), `model "fake-b" is not allowed`) {
		t.Fatalf("concrete id outside the owner's list: %v", err)
	}
}

// killHostOf kills the host of tk's session and waits until it no longer
// serves; waiting is the task whose turn may relaunch it at once.
func (e *env) killHostOf(tk, waiting service.Task) {
	e.t.Helper()
	dir := e.hostDir(tk)
	h, err := hello(dir)
	if err != nil {
		e.t.Fatal(err)
	}
	e.signal(h.PID, syscall.SIGKILL)
	// The driver may relaunch at once (the turn had not ended), so the lock
	// can be free only briefly: wait until the killed host no longer serves.
	e.wait(waiting, "host exit", func(service.TaskDetail) bool { now, err := hello(dir); return err != nil || now.PID != h.PID })
}

func TestContextContinuesWhenItsModelIsGone(t *testing.T) {
	e := newEnv(t)
	withProvider(t, e)
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "fake-c" })
	if d := e.wait(tk, "completed", state(task.Completed)); d.Options.Context.Effective["model"] != "fake-c" {
		t.Fatalf("one = %+v", d.Options.Context)
	}
	// The next host starts a new adapter whose session lists no fake-c and
	// comes back on its default model.
	e.restartHosts(tk, "FAKE_ACP_DROP_MODEL=fake-c", "FAKE_ACP_LOAD_DEFAULTS=1")
	gone := e.delegate("fake:report two", inContext(tk))
	d := e.wait(gone, "failed", state(task.Failed))
	if d.Report == nil || !strings.Contains(d.Report.Summary, `the session does not offer model "fake-c"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture)`) ||
		count(e.hostDir(tk), host.RecPromptIntent) != 1 {
		t.Fatalf("gone = %+v", d.Report)
	}
	next := e.delegate("fake:report three", inContext(tk), func(in *service.DelegateRequest) { in.Model = "fake-b" })
	d = e.wait(next, "completed", state(task.Completed))
	if o := d.Options; o.Requested["model"] != "fake-b" || o.Context.Effective["model"] != "fake-b" || o.Ran == nil || o.Ran.Effective["model"] != "fake-b" {
		t.Fatalf("three = %+v %+v", o, o.Context)
	}
}

// A context whose first setup failed on a mode and effort the session does
// not offer is corrected by a continuation that names offered ones: the
// call's values replace the context's for the session it opens.
func TestContinuationReplacesUnofferedSettings(t *testing.T) {
	e := newEnv(t)
	body := `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["` + e.bin + `"],"env":{"` + roleEnv + `":"agent","FAKE_ACP_STATE":"` + e.agent + `"}},
		"modes":["default","plan","ghost"],"models":["fake-a","fake-b"],"efforts":["low","high","max"]}},"profiles":[]}`
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(plugins, path)
	if err != nil {
		t.Fatal(err)
	}
	e.shutdown()
	e.config = &cfg
	e.daemon()
	first := e.delegate("fake:report one", func(in *service.DelegateRequest) {
		in.Profile, in.Provider, in.Model, in.Mode, in.Effort = "", "claude", "fake-a", "ghost", "max"
	})
	d := e.wait(first, "failed", state(task.Failed))
	if d.Report == nil || !strings.Contains(d.Report.Summary, `mode "ghost" is not offered`) && !strings.Contains(d.Report.Summary, `does not offer mode "ghost"`) {
		t.Fatalf("first = %+v", d.Report)
	}
	next := e.delegate("fake:report two", inContext(first), func(in *service.DelegateRequest) { in.Mode, in.Effort = "plan", "high" })
	d = e.wait(next, "completed", state(task.Completed))
	if o := d.Options; o.Context.Effective["mode"] != "plan" || o.Context.Effective["effort"] != "high" || o.Ran == nil || o.Ran.Effective["mode"] != "plan" {
		t.Fatalf("two = %+v %+v %+v", o, o.Context, d.Report)
	}
	if n := count(e.hostDir(first), host.RecPromptIntent); n != 1 {
		t.Fatalf("%d work prompts, want the continuation's only", n)
	}
}

// A setup that left the context's mode to a revision that was then refused
// does not block the next one: a revision that names no mode sets the
// context's mode again, and the turn runs on it.
func TestRefusedRevisionKeepsTheContextMode(t *testing.T) {
	e := newEnv(t)
	withProvider(t, e)
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) {
		in.Profile, in.Provider, in.Model, in.Mode = "", "claude", "fake-b", "plan"
	})
	if d := e.wait(tk, "completed", state(task.Completed)); d.Options.Context.Effective["mode"] != "plan" {
		t.Fatalf("one = %+v", d.Options.Context)
	}
	// The next adapter loads the session in its default mode and no longer
	// lists fake-c.
	e.restartHosts(tk, "FAKE_ACP_DROP_MODEL=fake-c", "FAKE_ACP_LOAD_DEFAULTS=1")
	refused := e.delegate("fake:report two", inContext(tk), func(in *service.DelegateRequest) { in.Mode, in.Model = "default", "fake-c" })
	if d := e.wait(refused, "failed", state(task.Failed)); d.Report == nil || !strings.Contains(d.Report.Summary, `model "fake-c"`) {
		t.Fatalf("two = %+v", d.Report)
	}
	next := e.delegate("fake:report three", inContext(tk), func(in *service.DelegateRequest) { in.Effort = "high" })
	d := e.wait(next, "completed", state(task.Completed))
	if o := d.Options; o.Ran == nil || o.Ran.Effective["mode"] != "plan" || o.Ran.Effective["effort"] != "high" || o.Ran.Effective["model"] != "fake-b" {
		t.Fatalf("three = %+v %+v %+v", o, o.Context, d.Report)
	}
	plain := e.delegate("fake:report four", inContext(tk))
	d = e.wait(plain, "completed", state(task.Completed))
	if o := d.Options; o.Ran == nil || o.Ran.Effective["mode"] != "plan" || o.Ran.Effective["effort"] != "high" || o.Ran.Effective["model"] != "fake-b" {
		t.Fatalf("four = %+v %+v", o, d.Report)
	}
}

// An effort a successful model switch dropped is no target any more: a
// later revision that names only a mode does not ask for it back, and a
// plain continuation runs on what the last success left.
func TestModelSwitchDropsTheEffortTarget(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.prof.Effort = "low" // the profile's, so a side effect may change it
	e.daemon()
	tk := e.delegate("fake:report one")
	if d := e.wait(tk, "completed", state(task.Completed)); d.Options.Context.Effective["effort"] != "low" {
		t.Fatalf("one = %+v", d.Options.Context)
	}
	sw := e.delegate("fake:report two", inContext(tk), func(in *service.DelegateRequest) { in.Model = "fake-c" })
	if d := e.wait(sw, "completed", state(task.Completed)); d.Options.Ran == nil || d.Options.Ran.Effective["model"] != "fake-c" || d.Options.Ran.Effective["effort"] != "" {
		t.Fatalf("two = %+v %+v", d.Options, d.Report)
	}
	mode := e.delegate("fake:report three", inContext(tk), func(in *service.DelegateRequest) { in.Mode = "plan" })
	d := e.wait(mode, "completed", state(task.Completed))
	if o := d.Options; o.Ran == nil || o.Ran.Effective["mode"] != "plan" || o.Ran.Effective["model"] != "fake-c" || o.Ran.Effective["effort"] != "" {
		t.Fatalf("three = %+v %+v", o, d.Report)
	}
	plain := e.delegate("fake:report four", inContext(tk))
	d = e.wait(plain, "completed", state(task.Completed))
	if o := d.Options; o.Ran == nil || o.Ran.Effective["mode"] != "plan" || o.Ran.Effective["model"] != "fake-c" {
		t.Fatalf("four = %+v %+v", o, d.Report)
	}
}

// A restored model carries the effort target in the same call: the model
// setter may move the effort, so the effort is compared after it, as a
// setup does.
func TestRestoredModelKeepsItsEffort(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_MODEL_SETS_THINKING=1")
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Model, in.Effort = "fake-b", "low" })
	if d := e.wait(tk, "completed", state(task.Completed)); d.Options.Ran == nil || d.Options.Ran.Effective["model"] != "fake-b" || d.Options.Ran.Effective["effort"] != "low" {
		t.Fatalf("one = %+v %+v", d.Options, d.Report)
	}
	// The next adapter loads the session on fake-a with low.
	e.restartHosts(tk, "FAKE_ACP_LOAD_DEFAULTS=1")
	next := e.delegate("fake:report two", inContext(tk), func(in *service.DelegateRequest) { in.Mode = "plan" })
	d := e.wait(next, "completed", state(task.Completed))
	if o := d.Options; o.Ran == nil || o.Ran.Effective["mode"] != "plan" || o.Ran.Effective["model"] != "fake-b" || o.Ran.Effective["effort"] != "low" {
		t.Fatalf("two = %+v %+v", o, d.Report)
	}
}

// An effort the adapter moved as a side effect of a model switch is the
// target from then on, and its source is the harness, not the profile;
// an effort that stayed keeps its source.
func TestAdoptedEffortIsTheHarnessChoice(t *testing.T) {
	for _, c := range []struct {
		name, env, effort, source string
	}{
		{"moved", "FAKE_ACP_MODEL_SETS_THINKING=1", "high", service.SourceHarness},
		{"stayed", "FAKE_ACP_MODEL_SETS_THINKING=0", "low", host.ModeFromProfile},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.env)
			e.shutdown()
			e.prof.Effort = "low"
			e.daemon()
			tk := e.delegate("fake:report one")
			e.wait(tk, "completed", state(task.Completed))
			sw := e.delegate("fake:report two", inContext(tk), func(in *service.DelegateRequest) { in.Model = "fake-b" })
			e.wait(sw, "completed", state(task.Completed))
			mode := e.delegate("fake:report three", inContext(tk), func(in *service.DelegateRequest) { in.Mode = "plan" })
			d := e.wait(mode, "completed", state(task.Completed))
			if o := d.Options; o.Ran == nil || o.Ran.Effective["effort"] != c.effort || o.Ran.Sources["effort"] != c.source {
				t.Fatalf("three = %+v %+v", o.Ran, d.Report)
			}
		})
	}
}

// withHarness gives the service a claude harness entry for the fake agent:
// models fake-a, fake-b and fake-z (allowed by the owner, not offered by the
// agent; fake-c resets the mode), efforts low and high, modes default and
// plan, and a seed whose Cuejack default mode is default.
func withProvider(t *testing.T, e *env) {
	t.Helper()
	body := `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["` + e.bin + `"],"env":{"` + roleEnv + `":"agent","FAKE_ACP_STATE":"` + e.agent + `"}},
		"modes":["default","plan"],"models":["fake-a","fake-b","fake-c","fake-z"],"efforts":["low","high"]}},"profiles":[]}`
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(plugins, path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = map[string]harness.Catalog{"claude": {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}}}}
	e.shutdown()
	e.config = &cfg
	e.daemon()
}

// A harness delegation without a profile: the requested options show at
// once, resolved over the harness defaults; the effective ones only once the
// session applied them before its first turn, from the host's report, with
// what the setup changed besides (stage 2). The session starts from the
// snapshot recorded at delegation, not from the daemon's profiles.
func TestProviderDelegateRequestedThenEffective(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_MODEL_SETS_THINKING=1")
	withProvider(t, e)
	e.shutdown()
	e.daemon()
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "fake-b" })
	o := tk.Options
	if tk.Provider != "claude" || o == nil || o.Requested["model"] != "fake-b" || len(o.Requested) != 1 ||
		o.Context.Resolved["mode"] != "default" || o.Context.Resolved["model"] != "fake-b" || o.Context.Status != service.OptionsPending || o.Context.Effective != nil {
		t.Fatalf("delegate = %+v %+v", tk, o)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	o = d.Options
	if o.Context.Status != service.OptionsApplied || o.Context.Effective["model"] != "fake-b" || o.Context.Effective["mode"] != "default" ||
		o.Context.Effective["effort"] != "high" || strings.Join(o.Context.SideEffects, "|") != "effort: high (changed by mode and model switch)" {
		t.Fatalf("options = %+v %+v", o, o.Context)
	}
	if line := service.OptionsLine(o); !strings.Contains(line, "requested model fake-b; ran mode default, model fake-b, effort high") {
		t.Fatalf("options line = %q", line)
	}
	// Adjust within the owner's limits works; outside them it is refused,
	// naming the allowed values.
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Mode: "workspace-write"}); service.CodeOf(err) != service.InvalidArgument ||
		!strings.Contains(err.Error(), "The owner does not allow mode \"workspace-write\" for this session. It allows: default, plan.") {
		t.Fatalf("adjust outside the owner's limits: %v", err)
	}
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-a"}); err != nil {
		t.Fatal(err)
	}
	next := e.wait(e.delegate("fake:report two", inContext(tk)), "completed", state(task.Completed))
	if next.Options.Context.Effective["model"] != "fake-a" || next.Options.Context.Sources["model"] != service.SourceAdjust || next.Adjustment.Effective["model"] != "fake-a" {
		t.Fatalf("options %+v adjustment %+v", next.Options, next.Adjustment)
	}
}

// Stage 1: an option outside the owner's envelope is refused at delegate
// time, naming the allowed values; nothing is recorded. Stage 2: one the
// owner allows but the adapter does not offer fails the task before any
// work prompt, with the applied and unmet values, and no effective value is
// reported from the request.
func TestProviderOptionsValidatedInTwoStages(t *testing.T) {
	e := newEnv(t)
	withProvider(t, e)
	harness := func(model, effort string) func(*service.DelegateRequest) {
		return func(in *service.DelegateRequest) {
			in.Profile, in.Provider, in.Model, in.Effort = "", "claude", model, effort
		}
	}
	_, err := e.svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Provider: "claude", Model: "opus", Brief: "b", Cwd: e.work})
	if service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), `model "opus" is not allowed. The provider claude allows: fake-a, fake-b, fake-c, fake-z.`) {
		t.Fatalf("outside the envelope: %v", err)
	}
	if page, err := e.svc.Tasks(e.ctx, service.Agent, service.TasksQuery{Originator: "orig", All: true}); err != nil || len(page.Tasks) != 0 {
		t.Fatalf("refused delegation recorded: %+v %v", page, err)
	}
	tk := e.delegate("fake:report one", harness("fake-z", "high"))
	// The task fails at the host's refusal; the setup's record follows
	// with the journal import.
	d := e.wait(tk, "failed with options recorded", func(d service.TaskDetail) bool {
		return d.State == task.Failed && d.Options.Context.Status == service.OptionsFailed
	})
	o := d.Options
	if o.Context.Status != service.OptionsFailed || strings.Join(o.Context.Unmet, ",") != "model,thought_level" && strings.Join(o.Context.Unmet, ",") != "model,effort" || o.Context.Effective["model"] != "fake-a" ||
		!strings.Contains(o.Context.Error, `the session does not offer model "fake-z"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture); fake-c (Fake C fixture)`) {
		t.Fatalf("options = %+v", o)
	}
	if d.Report == nil || d.Report.Source != "daemon" || !strings.Contains(d.Report.Summary, `model "fake-z" unmet`) ||
		!strings.Contains(d.Report.Summary, `mode "default" applied`) {
		t.Fatalf("report = %+v", d.Report)
	}
	if n := count(e.hostDir(tk), host.RecPromptIntent); n != 0 {
		t.Fatalf("%d work prompts sent with an unmet option", n)
	}
	// A requested value holds exactly: fake-c resets the requested mode
	// plan, which the envelope allows, so the task fails before any work
	// with the mode unmet.
	drift := e.delegate("fake:report two", func(in *service.DelegateRequest) {
		in.Profile, in.Provider, in.Model, in.Mode = "", "claude", "fake-c", "plan"
	})
	d = e.wait(drift, "failed with options recorded", func(d service.TaskDetail) bool {
		return d.State == task.Failed && d.Options.Context.Status == service.OptionsFailed
	})
	if strings.Join(d.Options.Context.Unmet, ",") != "mode" || d.Options.Context.Effective["mode"] != "default" || count(e.hostDir(drift), host.RecPromptIntent) != 0 {
		t.Fatalf("drifted mode = %+v", d.Options)
	}
	catalog := `{"adapter":"fake@1","defaultModel":"fake-a","models":[{"id":"fake-a","name":"Fake A","description":"Fake A fixture","efforts":["low","high"]},` +
		`{"id":"fake-b","name":"Fake B","description":"Fake B fixture","efforts":["low","high","max"]}],"defaultMode":"default","modes":[{"id":"default"},{"id":"plan"}]}`
	if err := e.store.SaveCatalog(e.ctx, "claude", "fp", []byte(catalog)); err != nil {
		t.Fatal(err)
	}
	// The listing labels each value by source: the owner's, the adapter's
	// with when it was read, and fake-c, which only the last session
	// offered, with that session's time.
	list, err := e.svc.Providers(e.ctx, service.Agent)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list.Providers {
		switch p.Name {
		case "claude":
			if !p.Configured || p.Derived || !p.Available || p.Owner.Source != service.SourceOwner ||
				strings.Join(p.Owner.Models, ",") != "fake-a,fake-b,fake-c,fake-z" || p.DefaultMode == nil || p.DefaultMode.Mode != "default" ||
				p.DefaultMode.Source != host.ModeFromCuejack ||
				p.Adapter.Source != service.SourceAdapter || p.Adapter.ProbedAt == "" || p.Adapter.DefaultModel != "fake-a" ||
				len(p.Adapter.Models) != 3 || strings.Join(p.Adapter.Models[1].Efforts, ",") != "low,high,max" || p.Adapter.AdapterVersion != "fake@1" ||
				p.Adapter.Models[1].Source != "" || p.Adapter.Models[2].ID != "fake-c" || p.Adapter.Models[2].Source != service.SourceSession ||
				p.Adapter.Models[2].OfferedAt == "" || p.Adapter.Note != service.SessionModelsNote {
				t.Fatalf("claude = %+v", p)
			}
		case "codex":
			if p.Configured || p.Available || p.Adapter.Source != service.SourceUnknown {
				t.Fatalf("codex = %+v", p)
			}
		}
	}

}

// An agent may choose a high-permission mode; nothing blocks it. The task
// is marked from the delegation on (resolved mode), and after the session
// reported its mode (effective); the options line starts with the mark, and
// the executor's roster entry carries it. A later adjustment into such a
// mode marks the context's next task too. Here the seed marks "plan".
func TestHighPermissionModeIsMarked(t *testing.T) {
	e := newEnv(t)
	withProvider(t, e)
	e.shutdown()
	e.config.Seeds = map[string]harness.Catalog{"claude": {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "plan", HighPermission: true}}}}
	e.daemon()
	plain := e.delegate("fake:report plain", func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude" })
	if plain.HighPermission || plain.Options.HighPermission {
		t.Fatalf("default mode marked: %+v", plain.Options)
	}
	tk := e.delegate("fake:report high", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Mode = "", "claude", "plan" })
	if !tk.HighPermission || !strings.HasPrefix(service.OptionsLine(tk.Options), "HIGH-PERMISSION MODE; requested mode plan") {
		t.Fatalf("delegate in a high-permission mode = %+v %q", tk.Options, service.OptionsLine(tk.Options))
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if !d.HighPermission || d.Options.Context.Effective["mode"] != "plan" {
		t.Fatalf("task = %+v", d.Options)
	}
	list, err := e.svc.Agents(e.ctx, service.Owner, service.AgentsRequest{Scope: service.ScopeAll})
	if err != nil {
		t.Fatal(err)
	}
	var high, low int
	for _, a := range list.Agents {
		if a.Kind == task.KindExecutor && a.HighPermission {
			high++
		} else if a.Kind == task.KindExecutor {
			low++
		}
	}
	if high != 1 || low != 1 {
		t.Fatalf("roster marks = %+v", list.Agents)
	}
	// Adjusting the plain context into the marked mode marks its next task.
	e.wait(plain, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, plain.ContextID, service.AdjustRequest{Originator: "orig", Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	next := e.wait(e.delegate("fake:report after adjust", inContext(plain)), "completed", state(task.Completed))
	if !next.HighPermission || next.Adjustment.Effective["mode"] != "plan" {
		t.Fatalf("task after the adjustment = %+v %+v", next.Options, next.Adjustment)
	}
}

// Without a mode from the call, a profile or the owner, Cuejack sets its
// default explicitly: the delegate result names it,
// with its source and high-permission mark, at once; stage 2 holds the
// session to it, so a default the adapter does not offer fails the task
// before any work. Here the seed's Cuejack default is plan, marked.
func TestCuejackDefaultModeIsSetAndVerified(t *testing.T) {
	e := newEnv(t)
	start := func(cuejackDefault string) {
		body := `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["` + e.bin + `"],"env":{"` + roleEnv + `":"agent","FAKE_ACP_STATE":"` + e.agent + `"}}}},"profiles":[]}`
		path := filepath.Join(t.TempDir(), "profiles.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := host.LoadConfig(plugins, path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Seeds = map[string]harness.Catalog{"claude": {CuejackDefaultMode: cuejackDefault, Modes: []harness.Choice{{ID: "default"}, {ID: "plan", HighPermission: true}}}}
		e.shutdown()
		e.config = &cfg
		e.daemon()
	}
	start("plan")
	tk := e.delegate("fake:report default", func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude" })
	if tk.Options.Context.Resolved["mode"] != "plan" || tk.Options.Context.Sources["mode"] != host.ModeFromCuejack || !tk.HighPermission {
		t.Fatalf("delegate = %+v", tk.Options)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if d.Options.Context.Effective["mode"] != "plan" || !d.HighPermission {
		t.Fatalf("after the start = %+v", d.Options)
	}
	// A default the adapter does not offer: stage 2 fails the task.
	start("unknown-mode")
	bad := e.wait(e.delegate("fake:report never", func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude" }),
		"failed", state(task.Failed))
	if bad.Report == nil || !strings.Contains(bad.Report.Summary, `mode "unknown-mode" unmet`) || bad.Attempts[0].Phase != task.PhaseUnsent {
		t.Fatalf("an unoffered default = %+v %+v %+v", bad.Options, bad.Report, bad.Attempts)
	}
}

func TestContinuationKeepsAdjustedOptions(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	two := e.delegate("fake:report two", inContext(tk))
	if o := two.Options; o.Context.Resolved["model"] != "fake-b" || o.Context.Sources["model"] != service.SourceAdjust || o.Context.Sources["effort"] != service.SourceAdjust {
		t.Fatalf("two = %+v", o)
	}
	e.wait(two, "completed", state(task.Completed))
	three := e.delegate("fake:report three", inContext(tk))
	o := three.Options
	if o.Context.Effective["model"] != "fake-b" || o.Context.Effective["effort"] != "high" || o.Context.Sources["model"] != service.SourceAdjust ||
		o.Context.Effective["mode"] != "default" || o.Context.Sources["mode"] != service.SourceHarness {
		t.Fatalf("three = %+v", o)
	}
	e.wait(three, "completed", state(task.Completed))
	// A continuation that names a model: it runs with it; the others stay.
	four := e.delegate("fake:report four", inContext(tk), func(r *service.DelegateRequest) { r.Model = "fake-a" })
	if o := four.Options; o.Context.Resolved["model"] != "fake-a" || o.Context.Sources["model"] != service.SourceCall || o.Context.Resolved["effort"] != "high" {
		t.Fatalf("four = %+v", o)
	}
	d := e.wait(four, "completed", state(task.Completed))
	if o := d.Options; o.Context.Effective["model"] != "fake-a" || o.Context.Effective["effort"] != "high" || o.Requested["model"] != "fake-a" ||
		o.Ran == nil || o.Ran.Effective["model"] != "fake-a" || o.Ran.Sources["model"] != service.SourceCall || o.Ran.Sources["effort"] != service.SourceAdjust ||
		o.Ran.ModelName != "Fake A" {
		t.Fatalf("four = %+v %+v", o, o.Ran)
	}
	// An earlier task keeps what it ran with, each turn on its attempt; the
	// context's settings now are apart from it.
	d = e.task(two.ID)
	if r := d.Options.Ran; r == nil || r.Effective["model"] != "fake-b" || r.ModelName != "Fake B" || r.Effective["effort"] != "high" || r.Sources["model"] != service.SourceAdjust ||
		d.Options.Context.Effective["model"] != "fake-a" || len(d.Options.Requested) != 0 {
		t.Fatalf("two = %+v %+v", d.Options, d.Options.Ran)
	}
	if s := d.Attempts[0].Settings; s == nil || s.Effective["model"] != "fake-b" || s.ModelName != "Fake B" {
		t.Fatalf("two's attempt = %+v", d.Attempts[0])
	}
	// Naming the options in effect adjusts nothing; an unoffered one is
	// refused as adjust refuses it.
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	same := e.delegate("fake:report five", inContext(tk), func(r *service.DelegateRequest) { r.Model, r.Effort = "fake-a", "high" })
	if again, err := e.store.Context(e.ctx, tk.ContextID); err != nil || again.AdjustRevision != c.AdjustRevision || same.Options.Context.Sources["model"] != service.SourceCall {
		t.Fatalf("revision %d then %d, %v", c.AdjustRevision, again.AdjustRevision, err)
	}
	_, err = e.svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Brief: "b", ContextID: tk.ContextID, Model: "fake-z"})
	if service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), "does not offer model") {
		t.Fatalf("unoffered: %v", err)
	}
	// A new context starts from the profile.
	fresh := e.delegate("fake:report fresh")
	if d := e.wait(fresh, "completed", state(task.Completed)); d.Options.Context.Effective["model"] != "fake-a" || d.Options.Context.Effective["effort"] != "low" {
		t.Fatalf("fresh = %+v", d.Options)
	}
}
