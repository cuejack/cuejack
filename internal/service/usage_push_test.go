package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// openPush is a service with the usage fake (codex) and the Claude plugin,
// whose usage is pushed, with a Claude profile on another config dir. HOME
// is a temporary directory and CLAUDE_CONFIG_DIR unset, so the default
// config dir is HOME/.claude.
func openPush(t *testing.T) (*Service, *task.Store, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	s := openFresh(t)
	reg, err := newRegistry(newUsageFake(), claude.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	p := fixtureProfile
	p.Name, p.Provider, p.Path = "work", "claude", "/bin/sh"
	p.Adapter.Env = map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/work"}
	return New(s, host.ProfilesConfig(plugins, []host.Profile{p}), reg), s, home
}

func modReport(t *testing.T, configDir string, windows ...map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"configDir": configDir, "rateLimits": windows})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPushedUsageSourceWithoutAReading(t *testing.T) {
	// Serial: openPush sets the environment (t.Setenv).
	svc, _, _ := openPush(t)
	list := usageOf(t, svc, StatusRequest{})
	for _, account := range []string{"", "/cfg/work"} {
		c := find(list, "claude", account)
		if !c.Supported || c.ObservedAt != "" || c.Reading || len(c.Windows) != 0 ||
			c.Error != NoUsageReading+": "+(claude.Plugin{}).NoUsage() || !strings.Contains(c.Error, "since the daemon started") {
			t.Fatalf("claude %q = %+v", account, c)
		}
	}
	got, err := svc.Providers(context.Background(), Agent)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got.Providers {
		if p.Name == "claude" && (p.Usage == nil || p.Usage.Note != NoUsageReading) {
			t.Fatalf("claude usage = %+v", p.Usage)
		}
	}
}

func TestModUsageReports(t *testing.T) {
	// Serial: openPush sets the environment (t.Setenv).
	svc, _, home := openPush(t)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "claude:s1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	five := map[string]any{"kind": "five_hour", "percentUsed": 41.6, "resetsAt": "2099-01-01T05:00:00.000Z"}
	in := UsageReportRequest{Originator: "claude:s1", Waiter: "w1", Usage: modReport(t, filepath.Join(home, ".claude"), five)}
	if _, err := svc.ReportUsage(ctx, Role(0), in); CodeOf(err) != PermissionDenied {
		t.Fatalf("a report without a role: %v", err)
	}
	stale := in
	stale.Waiter = "w0"
	if _, err := svc.ReportUsage(ctx, Agent, stale); CodeOf(err) != Conflict {
		t.Fatalf("a replaced waiter's report: %v", err)
	}
	gone := in
	gone.Originator = "claude:s2"
	if _, err := svc.ReportUsage(ctx, Agent, gone); CodeOf(err) != NotFound {
		t.Fatalf("a report without a registered waiter: %v", err)
	}
	codex := in
	codex.Originator = "codex:thr"
	if _, err := svc.ReportUsage(ctx, Agent, codex); CodeOf(err) != InvalidArgument {
		t.Fatalf("a report for a plugin without pushes: %v", err)
	}
	if out, err := svc.ReportUsage(ctx, Agent, in); err != nil || !out.Recorded {
		t.Fatalf("report: %+v %v", out, err)
	}
	week := map[string]any{"kind": "seven_day", "percentUsed": 12}
	if _, err := svc.ReportUsage(ctx, Agent, UsageReportRequest{Originator: "claude:s1", Waiter: "w1", Usage: modReport(t, filepath.Join(home, ".claude"), week)}); err != nil {
		t.Fatal(err)
	}
	if out, err := svc.ReportUsage(ctx, Agent, UsageReportRequest{Originator: "claude:s1", Waiter: "w1", Usage: modReport(t, "/cfg/work")}); err != nil || out.Recorded {
		t.Fatalf("an empty report: %+v %v", out, err)
	}
	if _, err := svc.ReportUsage(ctx, Agent, UsageReportRequest{Originator: "claude:s1", Waiter: "w1", Usage: modReport(t, "cfg", week)}); CodeOf(err) != InvalidArgument {
		t.Fatalf("a relative config dir: %v", err)
	}
	list := usageOf(t, svc, StatusRequest{})
	d := find(list, "claude", "")
	if !d.Supported || d.Source != "mod" || d.Error != "" || len(d.Windows) != 2 ||
		d.Windows[0] != (UsageWindowView{UsageWindow: harness.UsageWindow{ID: "five_hour", Label: "5h", WindowMinutes: 300, UsedPercent: 42, ResetsAt: "2099-01-01T05:00:00Z"}}) ||
		d.Windows[1].ID != "seven_day" || d.Windows[1].Label != "week" || d.Windows[1].UsedPercent != 12 {
		t.Fatalf("default = %+v", d)
	}
	if w := find(list, "claude", "/cfg/work"); w.ObservedAt != "" || !strings.HasPrefix(w.Error, NoUsageReading) {
		t.Fatalf("work = %+v", w)
	}
}

func TestExecutorUsagePushes(t *testing.T) {
	// Serial: openPush sets the environment (t.Setenv).
	svc, store, _ := openPush(t)
	setProviders(svc, map[string]host.Provider{"claude": {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh"}})
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "claude", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	endTurn(t, store, tk, task.ObservedLimit{Provider: "claude", Account: "/cfg/work", Kind: task.LimitUsage, Scope: task.ScopeAccount, Source: "errorKind"})
	before, err := store.Limits(ctx, "claude")
	if err != nil || len(before) != 1 {
		t.Fatalf("limit: %v %v", before, err)
	}
	at := time.Now().Add(-time.Minute)
	svc.ExecutorUsage("claude", "/cfg/work", json.RawMessage(`[{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.915,"resetsAt":4070912400}]`), at)
	svc.ExecutorUsage("claude", "/cfg/work", json.RawMessage(`[{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.1}]`), at.Add(-time.Second))
	svc.ExecutorUsage("claude", "/cfg/work", json.RawMessage(`[{"status":"allowed"}]`), at.Add(time.Second))
	svc.ExecutorUsage("codex", "", json.RawMessage(`[{"rateLimitType":"five_hour","utilization":0.5}]`), at)
	w := find(usageOf(t, svc, StatusRequest{}), "claude", "/cfg/work")
	if w.Source != "executor" || w.ObservedAt != at.UTC().Format(time.RFC3339) || len(w.Windows) != 1 ||
		w.Windows[0].UsedPercent != 92 || w.Windows[0].Label != "5h" || w.Windows[0].ResetsAt != "2099-01-01T01:00:00Z" {
		t.Fatalf("work = %+v", w)
	}
	if c := find(usageOf(t, svc, StatusRequest{}), "codex", ""); c.Source == "executor" {
		t.Fatalf("a push for a provider without pushes was taken: %+v", c)
	}
	if after, err := store.Limits(ctx, "claude"); err != nil || len(after) != 1 || after[0] != before[0] {
		t.Fatalf("a push changed the limit: %v %v", after, err)
	}
}

func TestExecutorTierIsThePlan(t *testing.T) {
	// Serial: openPush sets the environment (t.Setenv).
	svc, _, _ := openPush(t)
	svc.ExecutorTier("claude", "/cfg/work", "max")
	if w := find(usageOf(t, svc, StatusRequest{}), "claude", "/cfg/work"); w.Plan != "" || w.ObservedAt != "" {
		t.Fatalf("a tier without a reading: %+v", w)
	}
	at := time.Now().Add(-time.Minute)
	svc.ExecutorUsage("claude", "/cfg/work", json.RawMessage(`[{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.5}]`), at)
	svc.ExecutorTier("claude", "/cfg/work", "max")
	w := find(usageOf(t, svc, StatusRequest{}), "claude", "/cfg/work")
	if w.Plan != "max" || w.ObservedAt != at.UTC().Format(time.RFC3339) || w.Source != "executor" {
		t.Fatalf("work = %+v", w)
	}
	svc.ExecutorTier("claude", "/cfg/work", "")
	if w := find(usageOf(t, svc, StatusRequest{}), "claude", "/cfg/work"); w.Plan != "" {
		t.Fatalf("cleared: %+v", w)
	}
	svc.ExecutorTier("codex", "", "pro")
	if c := find(usageOf(t, svc, StatusRequest{}), "codex", ""); c.Plan == "pro" {
		t.Fatalf("a tier for a provider without pushes was taken: %+v", c)
	}
}

// "max", then a notice of no tier (sent after the Mac's clock stepped back a
// minute), then its repeat: the plan is cleared, and the reading's time stays
// its own.
func TestTierClearAfterClockStepBack(t *testing.T) {
	// Serial: openPush sets the environment (t.Setenv).
	svc, _, _ := openPush(t)
	at := time.Now().Add(-time.Minute)
	svc.ExecutorUsage("claude", "", json.RawMessage(`[{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.5}]`), at)
	svc.ExecutorTier("claude", "", "max")
	svc.ExecutorTier("claude", "", "")
	svc.ExecutorTier("claude", "", "")
	if w := find(usageOf(t, svc, StatusRequest{}), "claude", ""); w.Plan != "" || w.ObservedAt != at.UTC().Format(time.RFC3339) {
		t.Fatalf("after the clear: %+v", w)
	}
}

// The harnesses as built: Claude only pushes; Codex and Antigravity are read.
func TestReadingArrivalIsThePath(t *testing.T) {
	// Serial: openPush sets the environment (t.Setenv).
	svc, _, home := openPush(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Minute)
	svc.ExecutorUsage("claude", "/cfg/work", json.RawMessage(`[{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.5}]`), at)
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "claude:s1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	five := map[string]any{"kind": "five_hour", "percentUsed": 41.6, "resetsAt": "2099-01-01T05:00:00.000Z"}
	if out, err := svc.ReportUsage(ctx, Agent, UsageReportRequest{Originator: "claude:s1", Waiter: "w1", Usage: modReport(t, filepath.Join(home, ".claude"), five)}); err != nil || !out.Recorded {
		t.Fatalf("report: %+v %v", out, err)
	}
	list := usageOf(t, svc, StatusRequest{})
	for _, account := range []string{"", "/cfg/work"} {
		if c := find(list, "claude", account); c.Arrival != harness.UsagePushed {
			t.Fatalf("claude %q = %+v", account, c)
		}
	}
	// The codex fake: its read says "pushed" and the service still knows
	// the read is its own.
	f := newUsageFake()
	f.answer[""] = func() harness.Usage { u := reading; u.Arrival = harness.UsagePushed; return u }()
	pull, _ := openUsage(t, f)
	if c := find(usageOf(t, pull, StatusRequest{}), "codex", ""); c.Arrival != harness.UsagePulled {
		t.Fatalf("read = %+v", c)
	}
	f.merge("", harness.Usage{Source: "app-server", Arrival: harness.UsagePushed, ObservedAt: time.Now().Add(time.Second),
		Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 55}}})
	if c := find(usageOf(t, pull, StatusRequest{}), "codex", ""); c.Arrival != harness.UsagePulled || c.Windows[0].UsedPercent != 55 {
		t.Fatalf("watched = %+v", c)
	}
	// The plugins as built.
	for _, p := range []struct {
		plugin     harness.Plugin
		push, read bool
	}{{claude.Plugin{}, true, false}, {codex.Plugin{}, false, true}, {antigravity.Plugin{}, false, true}} {
		_, push := p.plugin.(harness.UsagePusher)
		_, read := p.plugin.(harness.UsageReader)
		if push != p.push || read != p.read {
			t.Errorf("%s: pushes %v, is read %v", p.plugin.Name(), push, read)
		}
	}
}
