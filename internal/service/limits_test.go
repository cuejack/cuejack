package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// endTurn imports one turn of tk's session that ends proving l.
func endTurn(t *testing.T, s *task.Store, tk Task, l task.ObservedLimit) string {
	t.Helper()
	ctx := context.Background()
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatalf("attempt %v %v", a, err)
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1, At: at},
		{Kind: task.ObsTurnEnd, Turn: 1, At: at, Limit: &l}, {Kind: task.ObsIdle, AttemptID: a.ID, At: at}}); err != nil {
		t.Fatal(err)
	}
	return a.ID
}

func TestLimitsAreShownAndWarned(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	seed := harness.Catalog{DefaultModel: "opus", Models: []harness.CatalogModel{{ID: "opus"}, {ID: "sonnet"}}}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{
		"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}},
		"codex":  {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh"}},
		Seeds: map[string]harness.Catalog{"claude": seed}})
	ctx := context.Background()
	deleg := func(provider, model string) Task {
		t.Helper()
		out, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: provider, Model: model, Brief: "b " + provider + model,
			Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// A capacity limit on sonnet: only a delegate to sonnet hears of it.
	first := deleg("claude", "sonnet")
	if first.Limit != "" {
		t.Fatalf("warning before any limit: %q", first.Limit)
	}
	att := endTurn(t, s, first, task.ObservedLimit{Provider: "claude", Model: "sonnet", Kind: task.LimitCapacity, Scope: task.ScopeModel,
		Source: "errorKind", Detail: "rpc error -32603: API Error: 529 Overloaded"})
	if w := deleg("claude", "").Limit; w != "" {
		t.Fatalf("default model warned: %q", w)
	}
	second := deleg("claude", "sonnet")
	if !strings.HasPrefix(second.Limit, "claude model sonnet was at capacity at ") || second.ID == "" {
		t.Fatalf("warning = %q", second.Limit)
	}
	list, err := svc.Providers(ctx, Agent)
	if err != nil {
		t.Fatal(err)
	}
	if l := list.Providers[0].Limits; len(l) != 1 || l[0].Kind != "capacity" || l[0].State != LimitActive || l[0].Model != "sonnet" ||
		l[0].Provider != "" || l[0].AttemptID != "" || list.Providers[0].Unavailable != "" {
		t.Fatalf("claude limits = %+v", list.Providers[0])
	}
	// A model response on sonnet clears it; the status keeps what cleared it.
	cleared := endTurn(t, s, second, task.ObservedLimit{Provider: "claude", Model: "sonnet",
		RespondedAt: time.Now().UTC().Format(time.RFC3339Nano)})
	if w := deleg("claude", "sonnet").Limit; w != "" {
		t.Fatalf("warned after the clear: %q", w)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Limits) != 1 || st.Limits[0].State != LimitCleared || st.Limits[0].ClearedBy != cleared || st.Limits[0].AttemptID != att ||
		st.Limits[0].Provider != "claude" {
		t.Fatalf("status limits = %+v", st.Limits)
	}
	// An account-wide usage limit with a reset time warns for every model.
	third := deleg("claude", "")
	reset := time.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339)
	endTurn(t, s, third, task.ObservedLimit{Provider: "claude", Model: "opus", Kind: task.LimitUsage, Scope: task.ScopeAccount, ResetsAt: reset,
		Source: "rateLimitEvent", Name: "five_hour"})
	if w := deleg("claude", "sonnet").Limit; w == "" || !strings.Contains(w, "usage limit") || !strings.Contains(w, "It resets at "+reset+".") {
		t.Fatalf("warning = %q", w)
	}
	if w := deleg("codex", "").Limit; w != "" {
		t.Fatalf("codex warned: %q", w)
	}
	// Its reset time passed: may be lifted, and no warning.
	fourth := deleg("claude", "sonnet")
	endTurn(t, s, fourth, task.ObservedLimit{Provider: "claude", Model: "opus", Kind: task.LimitUsage, Scope: task.ScopeAccount,
		ResetsAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), Source: "rateLimitEvent"})
	if w := deleg("claude", "").Limit; w != "" {
		t.Fatalf("warned after the reset: %q", w)
	}
	list, _ = svc.Providers(ctx, Agent)
	if l := list.Providers[0].Limits; len(l) != 1 || l[0].State != LimitMayBeLifted {
		t.Fatalf("claude limits = %+v", l)
	}
}

func TestLimitState(t *testing.T) {
	t.Parallel()
	now := time.Now()
	old := now.Add(-ShortLimit - time.Second).UTC().Format(time.RFC3339Nano)
	fresh := now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	for _, c := range []struct {
		l    task.ProviderLimit
		want string
	}{
		{task.ProviderLimit{Kind: task.LimitRate, SeenAt: fresh}, LimitActive},
		{task.ProviderLimit{Kind: task.LimitCapacity, SeenAt: old}, LimitMayBeLifted},
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: old}, LimitActive},
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: old, ResetsAt: now.Add(-time.Second).UTC().Format(time.RFC3339)}, LimitMayBeLifted},
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: fresh, ClearedAt: fresh, ClearedBy: "att"}, LimitCleared},
	} {
		if got := limitState(c.l, now); got != c.want {
			t.Errorf("%+v: %s, want %s", c.l, got, c.want)
		}
	}
}

func TestUnknownResetEndsAtTheBound(t *testing.T) {
	t.Parallel()
	now := time.Now()
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	for _, c := range []struct {
		l    task.ProviderLimit
		want string
	}{
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: at(2 * 24 * time.Hour)}, LimitActive},
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: at(UnknownReset - time.Second)}, LimitActive},
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: at(UnknownReset)}, LimitMayBeLifted},
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: at(30 * 24 * time.Hour)}, LimitMayBeLifted},
		// A known reset after the bound keeps it active: the reset is its end.
		{task.ProviderLimit{Kind: task.LimitUsage, SeenAt: at(UnknownReset), ResetsAt: now.Add(time.Hour).UTC().Format(time.RFC3339)}, LimitActive},
	} {
		if got := limitState(c.l, now); got != c.want {
			t.Errorf("%+v: %s, want %s", c.l, got, c.want)
		}
	}
}

// A usage limit an executor saw under the alias "fable" on config dir
// /u/.claude.
func TestJoinedTurnEndsAnAliasLimit(t *testing.T) {
	svc, s := open(t)
	plugins, err := newRegistry(claude.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc.plugins = plugins
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{
		"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}}})
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "claude", Model: "fable", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	seen := time.Now().UTC()
	endTurn(t, s, tk, task.ObservedLimit{Provider: "claude", Model: "fable", Home: "/u/.claude", Kind: task.LimitUsage, Scope: task.ScopeAccount,
		Source: "errorKind", ObservedAt: seen.Format(time.RFC3339Nano)})
	if _, _, err := s.RegisterSessionWaiter(ctx, "claude:j1", "w1", &task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "j1"}); err != nil {
		t.Fatal(err)
	}
	turn := func(n int, home, model string, at time.Time) {
		t.Helper()
		item := fmt.Sprintf(`{"event":"turn.complete","turnId":"t%d","at":%q,"usage":{"input_tokens":3,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"model":%q},"models":[{"model":%q,"input_tokens":3,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}]}`,
			n, at.Format(time.RFC3339Nano), model, model)
		in := TokensReport{Session: "claude:j1", Integration: claude.HookIntegration, HarnessVersion: "2.1.322", Projection: "claude-mod.1", Home: home,
			Items: []json.RawMessage{json.RawMessage(item)}}
		if out, refused, _, err := svc.recordTokens(ctx, "w1", spoolName(n), in, false); err != nil || refused != "" || out[0].State != task.ItemRecorded {
			t.Fatalf("turn %d: %s %q %v", n, resultsOf(out), refused, err)
		}
	}
	state := func() LimitView {
		t.Helper()
		list, err := s.Limits(ctx, "claude")
		if err != nil || len(list) == 0 || list[len(list)-1].Model != "fable" {
			t.Fatalf("limits %+v %v", list, err)
		}
		return wireLimit(list[len(list)-1], time.Now())
	}
	after := seen.Add(time.Second)
	turn(1, "/u/.claude", "claude-fable-5-2", seen.Add(-time.Second)) // before the limit
	turn(2, "/u/.claude", "claude-opus-5-5", after)
	turn(3, "/u/work", "claude-fable-5-2", after)
	turn(4, "", "claude-fable-5-2", after)
	if v := state(); v.State != LimitActive {
		t.Fatalf("limit = %+v", v)
	}
	turn(5, "/u/.claude", "claude-fable-5-2", after)
	if v := state(); v.State != LimitCleared || v.ClearedBySession != "claude:j1" || v.ClearedBy != "" {
		t.Fatalf("limit = %+v", v)
	}
	old, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "claude", Brief: "b2", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, old, task.ObservedLimit{Provider: "claude", Account: "/u/old", Model: "claude-opus-5-5", Kind: task.LimitUsage, Scope: task.ScopeModel,
		Source: "errorKind"})
	if err := svc.RekeyLimits(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := s.Limits(ctx, "claude")
	if err != nil || len(list) != 2 || list[0].Model != "opus" || list[0].Account != "/u/old" {
		t.Fatalf("after the rekey: %+v %v", list, err)
	}
}
