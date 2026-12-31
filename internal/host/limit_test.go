package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// event is a Claude rate limit event with every member, as JSON.
func event(status string, resetsAt float64, typ string) string {
	b, _ := json.Marshal(map[string]any{"status": status, "resetsAt": resetsAt, "rateLimitType": typ})
	return string(b)
}

// turnLimit ends turn 1 of a session of provider with rpc, after a usage
// update that carried the rate limit event rl (JSON) when rl is set: the
// host's path through the session plugin's limit reader.
func turnLimit(provider string, rpc *acp.RPCError, rl string, now time.Time, zone *time.Location) *harness.Limit {
	c := compactor{reader: limitReader(plugins, provider)}
	if rl != "" {
		c.add(1, acp.Update{Kind: "usage_update", Raw: json.RawMessage(`{"sessionUpdate":"usage_update","used":1,"size":2,"_meta":{"_claude/rateLimit":` + rl + `}}`)})
	}
	return c.limitOf(1, rpc, now, zone)
}

func rpcWith(message string, data map[string]any) *acp.RPCError {
	raw, _ := json.Marshal(data)
	return &acp.RPCError{Code: acp.CodeInternalError, Message: message, Data: raw}
}

// quotaWith is codex-acp's Quota exceeded error (2.14.0 QuotaExceededError):
// the readable Codex message, and data only when the adapter knew the pool.
func quotaWith(message string, data map[string]any) *acp.RPCError {
	e := &acp.RPCError{Code: acp.CodeQuotaExceeded, Message: message}
	if data != nil {
		e.Data, _ = json.Marshal(data)
	}
	return e
}

func TestLimitOfClassifiesHarnessErrors(t *testing.T) {
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.Local)
	today := time.Date(2026, 10, 9, 15, 5, 0, 0, time.Local).UTC().Format(time.RFC3339)
	later := time.Date(2026, 10, 10, 9, 30, 0, 0, time.Local).UTC().Format(time.RFC3339)
	rejected := event("rejected", 1791600000, "seven_day_opus")
	cases := []struct {
		name string
		rpc  *acp.RPCError
		last string
		rl   string
		want *harness.Limit
	}{
		{"codex usage, today", quotaWith("You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 3:05 PM.",
			map[string]any{"poolId": "codex"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded", ResetsAt: today}},
		{"codex usage, another day", quotaWith("You’ve hit your usage limit. Try again at Oct 10th, 2026 9:30 AM.", nil),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded", ResetsAt: later}},
		{"codex usage, the typed reset wins", quotaWith("You’ve hit your usage limit. Try again at 3:05 PM.",
			map[string]any{"poolId": "codex", "meterId": "secondary", "resetsAt": "2026-10-12T08:00:00.000Z"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded", ResetsAt: "2026-10-12T08:00:00Z"}},
		{"codex usage of one model", quotaWith("You’ve hit your usage limit for GPT-5.3-Codex-Spark. Switch to another model now, or try again later.", nil),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "quotaExceeded", Name: "GPT-5.3-Codex-Spark"}},
		{"codex usage, unreadable time", quotaWith("You’ve hit your usage limit. Try again at sometime.", map[string]any{"poolId": "codex", "resetsAt": "soon"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded"}},
		// The requested model's own pool (AccountQuota.ts exceededData: the
		// model's limit id when Codex keeps a bucket of that id) is that
		// model's limit, also when Codex's message names no model (a bucket
		// without a limit name, error.rs UsageLimitReachedError).
		{"codex scope_from_model_pool", quotaWith("You’ve hit your usage limit. Try again at 3:05 PM.",
			map[string]any{"poolId": "gpt-family-a", "meterId": "primary"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "quotaExceeded", Name: "gpt-family-a", ResetsAt: today}},
		{"codex model pool with the message's name", quotaWith("You’ve hit your usage limit for GPT-5.3-Codex-Spark. Switch to another model now, or try again later.",
			map[string]any{"poolId": "gpt-5.3-codex-spark"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "quotaExceeded", Name: "GPT-5.3-Codex-Spark"}},
		{"codex shared plan pool", quotaWith("You’ve hit your usage limit. Try again at 3:05 PM.", map[string]any{"poolId": "codex"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded", ResetsAt: today}},
		{"codex credits pool", quotaWith("You’ve hit your usage limit.", map[string]any{"poolId": "credits", "meterId": "balance"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded"}},
		// The adapter can attach the shared pool's stored reset, already
		// past at the refusal (AccountQuota.ts: no time check): the
		// message's future time stands.
		{"codex stale_shared_pool_time_on_a_named_model_refusal", quotaWith("You’ve hit your usage limit for GPT-5.3-Codex-Spark. Switch to another model now, or try again at 3:05 PM.",
			map[string]any{"poolId": "codex", "meterId": "primary", "resetsAt": time.Date(2026, 10, 9, 8, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "quotaExceeded", Name: "GPT-5.3-Codex-Spark", ResetsAt: today}},
		{"codex stale typed reset and no time in the message", quotaWith("You’ve hit your usage limit.",
			map[string]any{"poolId": "codex", "resetsAt": time.Date(2026, 10, 9, 8, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded"}},
		{"codex past time in the message", quotaWith("You’ve hit your usage limit. Try again at 9:05 AM.", nil),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded"}},
		{"codex spend limit without data", quotaWith("Quota exceeded", nil),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded"}},
		// codex-acp 2.13.0's shape: an internal error is no limit, whatever its data says.
		{"codex internal error with an error kind", rpcWith("Internal error", map[string]any{"codexErrorInfo": "usageLimitExceeded",
			"message": "You’ve hit your usage limit. Try again at 3:05 PM."}), "", "", nil},
		{"codex other kind", rpcWith("Internal error", map[string]any{"codexErrorInfo": map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 502}}}),
			"", "", nil},
		{"codex capacity as text", nil, "Selected model is at capacity. Please try a different model.\n\n", "", nil},
		{"codex usage as text", nil, "You’ve hit your usage limit. Try again at 3:05 PM.", "", nil},
		{"codex rate as text", nil, "rate limit exceeded: slow down", "", nil},
		{"codex quota as text", nil, "Quota exceeded. Check your plan and billing details.", "", nil},
		{"claude usage text", rpcWith("Internal error: You've hit your limit · resets 3pm", map[string]any{"errorKind": "rate_limit"}),
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "errorKind"}},
		{"claude rate limit", rpcWith("Internal error: API Error: 429", map[string]any{"errorKind": "rate_limit"}),
			"", "", &harness.Limit{Kind: harness.LimitRate, Scope: harness.ScopeAccount, Source: "errorKind"}},
		{"claude rejected event", rpcWith("Internal error: API Error: 429", map[string]any{"errorKind": "rate_limit"}), "", rejected,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "rateLimitEvent", Name: "seven_day_opus", ResetsAt: "2026-10-10T02:40:00Z"}},
		{"claude overloaded", rpcWith("Internal error: API Error: 529 Overloaded", map[string]any{"errorKind": "overloaded"}), "", rejected,
			&harness.Limit{Kind: harness.LimitCapacity, Scope: harness.ScopeModel, Source: "errorKind"}},
		{"claude billing", rpcWith("Internal error: Credit balance is too low", map[string]any{"errorKind": "billing_error"}), "", "",
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "errorKind"}},
		{"claude usage text without errorKind", &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: You’ve hit your limit · resets 3pm"},
			"", "", &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "text"}},
		{"claude usage text without errorKind, rejected event", &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: You've reached your usage limit"},
			"", event("rejected", 1791600000, "seven_day"),
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "rateLimitEvent", Name: "seven_day", ResetsAt: "2026-10-10T02:40:00Z"}},
		{"other rpc error", rpcWith("Internal error: boom", map[string]any{"errorKind": "invalid_request"}), "", "", nil},
		{"rpc error without data", &acp.RPCError{Code: acp.CodeInternalError, Message: "API Error: 529 Overloaded"}, "", "", nil},
		{"prose about a limit", nil, "I hit a rate limit exceeded: in the test, so I retried.", "", nil},
		{"claude a rejected event alone", nil, "done", rejected, nil},
		{"claude SDK text Fable", &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: Fable 5 requires usage credits"}, "", "",
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "text"}},
		{"claude SDK text Fable, rate_limit", rpcWith("Internal error: Fable 5 requires usage credits", map[string]any{"errorKind": "rate_limit"}), "", "",
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "errorKind"}},
		{"claude SDK text org", rpcWith("Internal error: Your org is out of usage · contact your admin", map[string]any{"errorKind": "rate_limit"}), "", "",
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "errorKind"}},
		{"claude text in the last message", nil, "You've hit your limit · resets 3pm", "", nil},
	}
	for _, c := range cases {
		// Each channel is its adapter's: the cases name it by their words.
		provider := "codex"
		if strings.Contains(c.name, "claude") {
			provider = "claude"
		}
		got := turnLimit(provider, c.rpc, c.rl, now, time.Local)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: limit = %+v, want %+v", c.name, got, c.want)
		}
		// The other adapter's channel is never read. Codex's quota message
		// starts as the Claude SDK's "You've hit your", which the Claude
		// reader takes from its own RPC message; a Claude session never
		// gets codex-acp's error, so that pair is not a channel.
		other := map[string]string{"codex": "claude", "claude": "codex"}[provider]
		codexQuota := c.rpc != nil && c.rpc.Code == acp.CodeQuotaExceeded
		if got := turnLimit(other, c.rpc, c.rl, now, time.Local); got != nil && !(codexQuota && other == "claude") {
			t.Errorf("%s as %s: limit = %+v", c.name, other, got)
		}
		if got := turnLimit("", c.rpc, c.rl, now, time.Local); got != nil {
			t.Errorf("%s without a provider: limit = %+v", c.name, got)
		}
	}
}

func TestProfileAccount(t *testing.T) {
	for _, c := range []struct {
		provider string
		env      map[string]string
		want     string
	}{
		{"codex", map[string]string{"CODEX_HOME": "/u/alt/.codex/"}, "/u/alt/.codex"},
		{"claude", map[string]string{"CLAUDE_CONFIG_DIR": "/u/work"}, "/u/work"},
		{"claude", map[string]string{"CODEX_HOME": "/u/alt"}, ""},
		{"codex", nil, ""},
		{"", map[string]string{"CODEX_HOME": "/u/alt"}, ""},
	} {
		p := Profile{Provider: c.provider, Adapter: AdapterCommand{Env: c.env}}
		if got := p.Account(plugins); got != c.want {
			t.Errorf("%s %v: account %q, want %q", c.provider, c.env, got, c.want)
		}
	}
	for _, c := range []struct{ provider, name string }{{"codex", "CODEX_HOME"}, {"claude", "CLAUDE_CONFIG_DIR"}} {
		for _, home := range []string{".account", "account", "~/x", ""} {
			p := Profile{Name: "relative", Purpose: "test", Provider: c.provider, Path: "/fake/" + c.provider,
				Adapter: AdapterCommand{Command: []string{"/fake/adapter"}, Env: map[string]string{c.name: home}}}
			if _, err := p.Effective(plugins); err == nil || !strings.Contains(err.Error(), c.name+" in the adapter env must be an absolute path") {
				t.Errorf("%s=%q: %v", c.name, home, err)
			}
		}
	}
}

func limitUpdate(t *testing.T, v map[string]any) acp.Update {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return acp.Update{Kind: v["sessionUpdate"].(string), Raw: raw}
}

// codex-acp sends a message without a messageId for its own errors and for
// model text alike (its review mode's exit, as the deployed adapter emits
// it).
func TestLimitNeverFromAgentOutput(t *testing.T) {
	texts := []string{"You’ve hit your usage limit in this test fixture, not on this account.",
		"rate limit exceeded: is the prefix your parser matches.", "Selected model is at capacity. Please try a different model."}
	reviewExit := json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"You’ve hit your usage limit in this test fixture, not on this account."}}`)
	for _, provider := range []string{"codex", "claude"} {
		c := compactor{reader: limitReader(plugins, provider)}
		c.add(1, acp.Update{Kind: "agent_message_chunk", Raw: reviewExit})
		if got := c.limitOf(1, nil, time.Now(), time.Local); got != nil {
			t.Errorf("%s: review exit text: %+v", provider, got)
		}
		for _, text := range texts {
			for _, u := range []map[string]any{
				{"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": acp.TextBlock(text)},
				{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed",
					"content": []any{map[string]any{"type": "content", "content": acp.TextBlock(text)}}},
				{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock(text + "\n\n")},
			} {
				c.add(1, limitUpdate(t, u))
				if got := c.limitOf(1, nil, time.Now(), time.Local); got != nil {
					t.Errorf("%s: %v: %+v", provider, u, got)
				}
			}
		}
	}
}

func TestRespondedAtIsTheModelOutput(t *testing.T) {
	var c compactor
	t0 := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
	c.observe(limitUpdate(t, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": acp.TextBlock("think")}), t0)
	c.turn = 1
	c.observe(limitUpdate(t, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed"}), t0.Add(time.Minute))
	if got := c.respondedAt(1, errorStreamers(plugins, "claude", nil), ""); !got.Equal(t0) {
		t.Fatalf("respondedAt = %v, want the thought's %v", got, t0)
	}
	c.observe(limitUpdate(t, map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("done")}), t0.Add(2*time.Minute))
	if got := c.respondedAt(1, errorStreamers(plugins, "claude", nil), ""); !got.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("respondedAt = %v, want the plain message's", got)
	}
	// Under codex a plain message is the adapter's own text.
	if got := c.respondedAt(1, errorStreamers(plugins, "codex", nil), ""); !got.Equal(t0) {
		t.Fatalf("codex: respondedAt = %v, want the thought's", got)
	}
	if got := c.respondedAt(1, errorStreamers(plugins, "claude", nil), "Selected model is at capacity."); !got.Equal(t0) {
		t.Fatalf("with a harness error, respondedAt = %v, want the thought's", got)
	}
	if got := c.respondedAt(2, errorStreamers(plugins, "claude", nil), ""); !got.IsZero() {
		t.Fatalf("another turn: %v", got)
	}
	c.reported(2, t0.Add(3*time.Minute))
	if got := c.respondedAt(2, errorStreamers(plugins, "codex", nil), ""); !got.Equal(t0.Add(3 * time.Minute)) {
		t.Fatalf("a report's turn: %v", got)
	}
}

// Codex formats its reset in the adapter's own zone, read from TZ by
// chrono::Local.
func TestZoneOf(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tzif := filepath.Join(dir, "utc.tzif")
	if data, err := os.ReadFile("/usr/share/zoneinfo/UTC"); err != nil {
		t.Logf("no system UTC zone file: %v", err)
		tzif = ""
	} else if err := os.WriteFile(tzif, data, 0o600); err != nil {
		t.Fatal(err)
	}
	notTZif := filepath.Join(dir, "plain")
	if err := os.WriteFile(notTZif, []byte("Asia/Shanghai\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	type zoneCase struct{ tz, want string } // want "": unknown
	cases := []zoneCase{
		{"TZ=Asia/Shanghai", "Asia/Shanghai"},
		{"TZ=:Asia/Shanghai", "Asia/Shanghai"},
		{"TZ=UTC", "UTC"},
		{"TZ=America/Argentina/Buenos_Aires", "America/Argentina/Buenos_Aires"},
		{"TZ=Etc/GMT+8", "Etc/GMT+8"},
		{"TZ=Local", ""},
		{"TZ=:Local", ""},
		{"TZ=:", ""},
		{"TZ=", ""},
		{"TZ=::Asia/Shanghai", ""},
		{"TZ=EST5EDT,M3.2.0,M11.1.0", ""},
		{"TZ=UTC0", ""},
		{"TZ=No/Such_Zone", ""},
		{"TZ=Asia/../Asia/Shanghai", ""},
		{"TZ=./Asia/Shanghai", ""},
		{"TZ=Asia/Shanghai ", ""},
		{"TZ=/no/such/zoneinfo", ""},
		{"TZ=" + notTZif, ""},
	}
	if tzif != "" {
		cases = append(cases, zoneCase{"TZ=" + tzif, tzif}, zoneCase{"TZ=:" + tzif, tzif})
	}
	for _, c := range cases {
		got := zoneOf([]string{"PATH=/bin", c.tz})
		switch {
		case c.want == "" && got != nil:
			t.Errorf("%q: %v, want unknown", c.tz, got)
		case c.want != "" && (got == nil || got.String() != c.want):
			t.Errorf("%q: %v, want %s", c.tz, got, c.want)
		}
	}
	if got := zoneOf([]string{"TZ=UTC", "TZ=Asia/Shanghai"}); got == nil || got.String() != "Asia/Shanghai" {
		t.Errorf("the last TZ wins: %v", got)
	}
	// No TZ for the adapter: the host's zone, only while the host has
	// no TZ either.
	t.Setenv("TZ", "")
	os.Unsetenv("TZ")
	if got := zoneOf([]string{"PATH=/bin"}); got != time.Local {
		t.Errorf("no TZ anywhere: %v, want the host's local zone", got)
	}
	t.Setenv("TZ", "UTC")
	if got := zoneOf([]string{"PATH=/bin"}); got != nil {
		t.Errorf("no TZ for the adapter, TZ for the host: %v, want unknown", got)
	}
	// The same text, read in the adapter's zone, not the host's.
	rpc := quotaWith("You’ve hit your usage limit. Try again at 11:05 PM.", map[string]any{"poolId": "codex"})
	now := time.Date(2026, 10, 9, 20, 0, 0, 0, time.UTC) // 2026-10-10 04:00 in Shanghai
	if l := turnLimit("codex", rpc, "", now, time.UTC); l.ResetsAt != "2026-10-09T23:05:00Z" {
		t.Errorf("UTC adapter: %+v", l)
	}
	if l := turnLimit("codex", rpc, "", now, shanghai); l.ResetsAt != "2026-10-10T15:05:00Z" {
		t.Errorf("Shanghai adapter, anchored to its own day: %+v", l)
	}
	if l := turnLimit("codex", rpc, "", now, nil); l == nil || l.Kind != harness.LimitUsage || l.ResetsAt != "" {
		t.Errorf("unknown zone: %+v", l)
	}
}

// Since claude-agent-acp 0.107.0 a rate_limit failure's RPC error data is
// {errorKind, rateLimit} (result-end.js turnErrorData), rateLimit being the
// turn's latest rate_limit_event info, of the shape of _claude/rateLimit.
func TestLimitFromTheErrorRateLimit(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	errorRL := map[string]any{"status": "rejected", "resetsAt": 1794700800, "rateLimitType": "five_hour",
		"utilization": 1, "isUsingOverage": false, "surpassedThreshold": 0.9}
	at := func(sec int64) string { return time.Unix(sec, 0).UTC().Format(time.RFC3339) }
	observed := event("rejected", 1794600000, "seven_day_opus")
	rate := &harness.Limit{Kind: harness.LimitRate, Scope: harness.ScopeAccount, Source: "errorKind"}
	cases := []struct {
		name string
		data map[string]any
		rl   string
		want *harness.Limit
	}{
		{"no earlier update", map[string]any{"errorKind": "rate_limit", "rateLimit": errorRL}, "",
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "rateLimitEvent", Name: "five_hour", ResetsAt: at(1794700800)}},
		{"an earlier update, the error's is newer", map[string]any{"errorKind": "rate_limit", "rateLimit": errorRL}, observed,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "rateLimitEvent", Name: "five_hour", ResetsAt: at(1794700800)}},
		{"an earlier update, the same event", map[string]any{"errorKind": "rate_limit",
			"rateLimit": map[string]any{"status": "rejected", "resetsAt": 1794600000, "rateLimitType": "seven_day_opus"}}, observed,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "rateLimitEvent", Name: "seven_day_opus", ResetsAt: at(1794600000)}},
		{"the newer event is not rejected", map[string]any{"errorKind": "rate_limit",
			"rateLimit": map[string]any{"status": "allowed_warning", "resetsAt": 1794700800, "rateLimitType": "five_hour"}}, observed, rate},
		{"without rateLimit", map[string]any{"errorKind": "rate_limit"}, "", rate},
		{"without rateLimit, an earlier update", map[string]any{"errorKind": "rate_limit"}, observed,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "rateLimitEvent", Name: "seven_day_opus", ResetsAt: at(1794600000)}},
		{"malformed rateLimit", map[string]any{"errorKind": "rate_limit", "rateLimit": "five_hour"}, "", rate},
		{"malformed member", map[string]any{"errorKind": "rate_limit", "rateLimit": map[string]any{"status": "rejected", "resetsAt": "soon"}}, "", rate},
		{"null rateLimit", map[string]any{"errorKind": "rate_limit", "rateLimit": nil}, "", rate},
		{"malformed rateLimit, an earlier update", map[string]any{"errorKind": "rate_limit", "rateLimit": []any{1}}, observed,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "rateLimitEvent", Name: "seven_day_opus", ResetsAt: at(1794600000)}},
		{"overloaded stays capacity", map[string]any{"errorKind": "overloaded", "rateLimit": errorRL}, "",
			&harness.Limit{Kind: harness.LimitCapacity, Scope: harness.ScopeModel, Source: "errorKind"}},
		{"no errorKind, no limit", map[string]any{"rateLimit": errorRL}, "", nil},
	}
	for _, c := range cases {
		got := turnLimit("claude", rpcWith("Internal error: API Error: 429", c.data), c.rl, now, time.UTC)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: limit = %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestLimitFromAPartialErrorRateLimit(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	const reset = 1794736800 // 2026-11-15T10:00:00Z
	observed := event("rejected", reset, "seven_day_opus")
	model := &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "rateLimitEvent", Name: "seven_day_opus", ResetsAt: "2026-11-15T10:00:00Z"}
	cases := []struct {
		name string
		rl   string
		want *harness.Limit
	}{
		// The reviewer's two fixtures.
		{"rejected, window and reset null", `{"status":"rejected","resetsAt":null,"rateLimitType":null}`, model},
		{"status null", `{"status":null,"resetsAt":1794736800,"rateLimitType":"five_hour"}`, model},
		{"status absent", `{"resetsAt":1794736800,"rateLimitType":"five_hour"}`, model},
		{"same window, reset null", `{"status":"rejected","resetsAt":null,"rateLimitType":"seven_day_opus"}`, model},
		{"same reset, window absent", `{"status":"rejected","resetsAt":1794736800}`, model},
		{"another window, reset null", `{"status":"rejected","resetsAt":null,"rateLimitType":"five_hour"}`,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "rateLimitEvent", Name: "five_hour"}},
		{"same window, another reset", `{"status":"rejected","resetsAt":1794740400,"rateLimitType":"seven_day_opus"}`,
			&harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeModel, Source: "rateLimitEvent", Name: "seven_day_opus", ResetsAt: "2026-11-15T11:00:00Z"}},
		{"another status, members null", `{"status":"allowed_warning","resetsAt":null,"rateLimitType":"seven_day_opus"}`,
			&harness.Limit{Kind: harness.LimitRate, Scope: harness.ScopeAccount, Source: "errorKind"}},
	}
	for _, c := range cases {
		rpc := &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: API Error: 429",
			Data: json.RawMessage(`{"errorKind":"rate_limit","rateLimit":` + c.rl + `}`)}
		got := turnLimit("claude", rpc, observed, now, time.UTC)
		if got == nil || *got != *c.want {
			t.Errorf("%s: limit = %+v, want %+v", c.name, got, c.want)
		}
	}

	// The usage-update path: a full event is kept as before; one without a
	// status is no event and leaves the last one; null members are absent.
	comp := compactor{reader: limitReader(plugins, "claude")}
	usage := func(rl string) acp.Update {
		return acp.Update{Kind: "usage_update", Raw: json.RawMessage(`{"sessionUpdate":"usage_update","used":1,"size":2,"_meta":{"_claude/rateLimit":` + rl + `}}`)}
	}
	comp.add(1, usage(`{"status":"rejected","resetsAt":1794736800,"rateLimitType":"seven_day_opus","utilization":1}`))
	comp.add(1, usage(`{"status":null,"resetsAt":1794740400,"rateLimitType":"five_hour"}`))
	rpc := rpcWith("Internal error: API Error: 429", map[string]any{"errorKind": "rate_limit"})
	if got := comp.limitOf(1, rpc, now, time.UTC); got == nil || *got != *model {
		t.Errorf("usage updates: limit = %+v, want %+v", got, model)
	}
	comp.add(1, usage(`{"status":"rejected","resetsAt":null,"rateLimitType":null}`))
	if got := comp.limitOf(1, rpc, now, time.UTC); got == nil || got.ResetsAt != "" || got.Name != "" || got.Kind != harness.LimitUsage {
		t.Errorf("usage update with null members: limit = %+v", got)
	}
}

func TestHostedLimitConformance(t *testing.T) {
	rows := map[string]struct {
		limits   *acp.RPCError // a typed limit error of the adapter; nil: reads no limits
		streamed string        // a failure text the adapter streams; "": streams none
		agent    string        // the agentInfo.name the adapter declares; "": not recognized
	}{
		"claude": {agent: "@agentclientprotocol/claude-agent-acp", limits: rpcWith("Internal error: API Error: 529 Overloaded", map[string]any{"errorKind": "overloaded"})},
		"codex": {agent: "@agentclientprotocol/codex-acp", limits: quotaWith("You’ve hit your usage limit. Try again at 3:05 PM.", map[string]any{"poolId": "codex"}),
			streamed: "Selected model is at capacity. Please try a different model."},
		// Reads no limits and streams none yet.
		"antigravity": {},
	}
	prose := []string{"I hit a rate limit exceeded: in the test, so I retried.", "The service is not at capacity.", "Done."}
	for _, name := range plugins.HostedNames() {
		row, ok := rows[name]
		if !ok {
			t.Errorf("hosted plugin %s has no conformance row", name)
			continue
		}
		h, _ := plugins.Hosted(name)
		r, isReader := h.(harness.LimitReader)
		if isReader != (row.limits != nil) {
			t.Errorf("%s: reads limits %v, the row says %v", name, isReader, row.limits != nil)
		}
		if isReader {
			l := r.TurnLimits().Classify(row.limits.Code, row.limits.Message, row.limits.Data, time.Now(), time.UTC)
			if l == nil || !slices.Contains([]string{harness.LimitUsage, harness.LimitRate, harness.LimitCapacity}, l.Kind) ||
				!slices.Contains([]string{harness.ScopeAccount, harness.ScopeModel}, l.Scope) || l.Source == "" || l.Detail != "" || l.ObservedAt != "" {
				t.Errorf("%s: limit %+v is not neutral", name, l)
			} else if l.ResetsAt != "" {
				if at, err := time.Parse(time.RFC3339, l.ResetsAt); err != nil || at.Location() != time.UTC {
					t.Errorf("%s: reset %q is not RFC 3339 UTC", name, l.ResetsAt)
				}
			}
			for _, text := range prose {
				tl := r.TurnLimits()
				msg := mustJSON(t, map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock(text)})
				if w, raw := tl.Update("agent_message_chunk", msg); w != "" || raw != nil {
					t.Errorf("%s: agent text %q names window %q", name, text, w)
				}
				if l := tl.Classify(acp.CodeInternalError, "Internal error: "+text, nil, time.Now(), time.UTC); l != nil && l.Source != "text" {
					t.Errorf("%s: an error without typed data: %+v", name, l)
				}
				if l := tl.Classify(acp.CodeInternalError, "", mustJSON(t, map[string]any{"message": text}), time.Now(), time.UTC); l != nil {
					t.Errorf("%s: prose in untyped data: %+v", name, l)
				}
			}
		}
		rec, isRecognizer := h.(harness.AgentRecognizer)
		if isRecognizer != (row.agent != "") {
			t.Errorf("%s: recognizes agents %v, the row says %v", name, isRecognizer, row.agent != "")
		}
		if isRecognizer {
			for other, o := range rows {
				if got := rec.RecognizesAgent(o.agent); got != (other == name) {
					t.Errorf("%s: recognizes %q: %v", name, o.agent, got)
				}
			}
			if rec.RecognizesAgent("cuejack-fake-agent") || rec.RecognizesAgent("") {
				t.Errorf("%s recognizes an agent that is not its own", name)
			}
		}
		s, isStreamer := h.(harness.ErrorStreamer)
		if isStreamer != (row.streamed != "") {
			t.Errorf("%s: streams errors %v, the row says %v", name, isStreamer, row.streamed != "")
		}
		if isStreamer {
			if !s.StreamedError(row.streamed) {
				t.Errorf("%s: its own failure text %q is not known", name, row.streamed)
			}
			for _, text := range prose {
				if s.StreamedError(text) {
					t.Errorf("%s: prose %q read as a failure", name, text)
				}
			}
		}
	}
}
