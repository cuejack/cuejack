package codex

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// rateLimitsAnswer is account/rateLimits/read's answer as Codex gives it
// (app-server-protocol v2/account.rs): the main bucket and a model bucket.
var rateLimitsAnswer = map[string]any{
	"ordinaryUsageAllowed": true,
	"rateLimits": map[string]any{"limitId": "codex", "limitName": nil,
		"primary":   map[string]any{"usedPercent": 42, "windowDurationMins": 300, "resetsAt": 1791558300},
		"secondary": map[string]any{"usedPercent": 71, "windowDurationMins": 10080, "resetsAt": 1791882000},
		"credits":   map[string]any{"hasCredits": true, "unlimited": false, "balance": "12.50"}, "planType": "pro",
		"rateLimitReachedType": "rate_limit_reached"},
	"rateLimitsByLimitId": map[string]any{
		"codex": map[string]any{"limitId": "codex",
			"primary":   map[string]any{"usedPercent": 42, "windowDurationMins": 300, "resetsAt": 1791558300},
			"secondary": map[string]any{"usedPercent": 71, "windowDurationMins": 10080, "resetsAt": 1791882000}, "planType": "pro"},
		"codex_bengalfox": map[string]any{"limitId": "codex_bengalfox", "limitName": "GPT-5.3-Codex-Spark",
			"primary": map[string]any{"usedPercent": 12, "windowDurationMins": 300, "resetsAt": nil}, "secondary": nil},
	},
}

func TestReadUsageFromTheSharedAppServer(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.rateLimits = rateLimitsAnswer })
	u, err := Plugin{}.ReadUsage(context.Background(), s.home)
	if err != nil {
		t.Fatal(err)
	}
	if u.Source != "app-server" || u.Plan != "pro" || u.Reached != "rate_limit_reached" || u.Credits == nil || u.Credits.Balance != "12.50" || !u.Credits.HasCredits ||
		time.Since(u.ObservedAt) > time.Minute {
		t.Fatalf("usage = %+v", u)
	}
	want := []harness.UsageWindow{
		{ID: "codex.primary", Label: "5h", WindowMinutes: 300, UsedPercent: 42, ResetsAt: time.Unix(1791558300, 0).UTC().Format(time.RFC3339)},
		{ID: "codex.secondary", Label: "week", WindowMinutes: 10080, UsedPercent: 71, ResetsAt: time.Unix(1791882000, 0).UTC().Format(time.RFC3339)},
		{ID: "codex_bengalfox.primary", Label: "GPT-5.3-Codex-Spark (5h)", WindowMinutes: 300, UsedPercent: 12},
	}
	if len(u.Windows) != len(want) {
		t.Fatalf("windows = %+v", u.Windows)
	}
	for i := range want {
		if u.Windows[i] != want[i] {
			t.Fatalf("window %d = %+v, want %+v", i, u.Windows[i], want[i])
		}
	}
	s.mu.Lock()
	params := s.rateLimitsParams
	s.mu.Unlock()
	if len(params) != 1 || params[0]["excludeResetCreditDetails"] != true {
		t.Fatalf("params = %v", params)
	}
}

func TestReadUsageSaysWhyThereIsNone(t *testing.T) {
	s := newAppServer(t, "thr-1")
	_, err := Plugin{}.ReadUsage(context.Background(), s.home)
	if err == nil || !strings.Contains(err.Error(), "chatgpt authentication required to read rate limits") {
		t.Fatalf("refusal = %v", err)
	}
	t.Setenv("CODEX_HOME", s.home)
	s.set(func(s *appServer) { s.rateLimits = rateLimitsAnswer })
	if u, err := (Plugin{}).ReadUsage(context.Background(), ""); err != nil || len(u.Windows) != 3 {
		t.Fatalf("default account: %+v %v", u, err)
	}
	if a, ok := (Plugin{}).UsageAccount(json.RawMessage(`{"codexHome":"` + s.home + `"}`)); !ok || a != "" {
		t.Fatalf("the default home's address = %q %v", a, ok)
	}
	if a, ok := (Plugin{}).UsageAccount(json.RawMessage(`{"codexHome":"/other/home"}`)); !ok || a != "/other/home" {
		t.Fatalf("another home's address = %q %v", a, ok)
	}
	if _, ok := (Plugin{}).UsageAccount(json.RawMessage(`{}`)); ok {
		t.Fatal("an empty address names an account")
	}
}

func TestRateLimitUpdatesOnHeldConnections(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.notifications = []any{map[string]any{"method": "account/rateLimits/updated", "params": map[string]any{"rateLimits": map[string]any{
			"limitId": "codex", "primary": map[string]any{"usedPercent": 55, "windowDurationMins": 300}, "secondary": nil, "planType": nil}}}}
	})
	var mu sync.Mutex
	var got []harness.Usage
	var accounts []string
	Plugin{}.WatchUsage(func(account string, u harness.Usage) {
		mu.Lock()
		defer mu.Unlock()
		got, accounts = append(got, u), append(accounts, account)
	})
	defer Plugin{}.WatchUsage(nil)
	ss, err := Plugin{}.Open(context.Background(), target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	if _, err := ss.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 || accounts[0] != s.home || len(got[0].Windows) != 1 || got[0].Windows[0].ID != "codex.primary" ||
		got[0].Windows[0].UsedPercent != 55 || got[0].Plan != "" || got[0].Credits != nil {
		t.Fatalf("merged %v %+v", accounts, got)
	}
}

func TestWindowLabel(t *testing.T) {
	for _, c := range []struct {
		minutes int
		want    string
	}{{300, "5h"}, {10080, "week"}, {2880, "2d"}, {90, "90m"}, {0, "primary"}} {
		if got := windowLabel(c.minutes, "primary"); got != c.want {
			t.Fatalf("windowLabel(%d) = %q, want %q", c.minutes, got, c.want)
		}
	}
}
