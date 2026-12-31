package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
)

var (
	hookFixtures = filepath.Join("testdata", "usage-hook")
	hookAtTime   = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
)

const hookNonceValue = "0123456789abcdef0123456789abcdef"

// forwarded is the item a handler run forwards for the event fixture.
func forwarded(t *testing.T, name string) harness.HookReport {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(hookFixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	r, ok := (Plugin{}).ReadUsageHook(raw, false, hookNonceValue, hookAtTime)
	if !ok {
		t.Fatalf("%s: nothing to publish", name)
	}
	return r
}

// decodeFixture decodes the item a handler run forwards for the fixture.
func decodeFixture(t *testing.T, name string) harness.UsageItem {
	t.Helper()
	r := forwarded(t, name)
	kept, _, cut := Plugin{}.ReportProjection().Keep(r.Item, harness.MaxReportKept)
	if cut {
		t.Fatalf("%s is cut", name)
	}
	item, ok := Plugin{}.DecodeUsageReport(harness.ReportEnvelope{Session: r.Session, Projection: ReportProjectionID}, kept)
	if !ok {
		t.Fatalf("%s has no key", name)
	}
	return item
}

// A nonzero cache write is subtracted once: 100 / 40 / 60 / 10 gives 110 in
// all, not 170.
func TestCodexRequestDecode(t *testing.T) {
	m := decodeFixture(t, "cache-write.json").Usage.Models[0]
	if sum := m.Input.Value + m.CacheRead.Value + m.CacheWrite.Value + m.Output.Value; m.Input.Value != 0 || sum != 110 {
		t.Fatalf("cache write: %+v, sum %d", m, sum)
	}
	item := decodeFixture(t, "invalid-pair.json")
	m = item.Usage.Models[0]
	for _, c := range []harness.TokenCount{m.Input, m.CacheRead, m.CacheWrite} {
		if c.State != harness.TokensUnreadable {
			t.Fatalf("invalid pair: %+v", m)
		}
	}
	if m.Output != usagetest.Reported(10) || m.Reasoning != usagetest.Reported(5) || item.Usage.Check() != "" {
		t.Fatalf("invalid pair keeps output and reasoning: %+v (%s)", m, item.Usage.Check())
	}
	raw, _ := os.ReadFile(filepath.Join(hookFixtures, "invalid-pair.json"))
	over := strings.Replace(string(raw), `"reasoning_output_tokens":5`, `"reasoning_output_tokens":11`, 1)
	r, _ := (Plugin{}).ReadUsageHook([]byte(over), false, hookNonceValue, hookAtTime)
	kept, _, _ := Plugin{}.ReportProjection().Keep(r.Item, harness.MaxReportKept)
	item, _ = Plugin{}.DecodeUsageReport(harness.ReportEnvelope{Projection: ReportProjectionID}, kept)
	if m := item.Usage.Models[0]; m.Output.State != harness.TokensUnreadable || m.Reasoning.State != harness.TokensUnreadable ||
		item.Usage.Check() != harness.ReasonNoNumber {
		t.Fatalf("reasoning over output: %+v", item.Usage)
	}
	raw, _ = os.ReadFile(filepath.Join(hookFixtures, "null-usage.json"))
	if r, ok := (Plugin{}).ReadUsageHook(raw, false, hookNonceValue, hookAtTime); ok {
		t.Fatalf("null token_usage gives %+v", r)
	}
}

func TestTokenHookForwardsOnlyTheAllowlist(t *testing.T) {
	r := forwarded(t, "agent.json")
	if r.Session != "codex:00000000-0000-7000-8000-000000000010" || r.Cut {
		t.Fatalf("report %+v", r)
	}
	var item map[string]any
	if err := json.Unmarshal(r.Item, &item); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range item {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"agent_id", "at", "model", "nonce", "token_usage", "turn_id"}) || item["nonce"] != hookNonceValue {
		t.Fatalf("item members %v", keys)
	}
	if usage := item["token_usage"].(map[string]any); usage["total_tokens"] != nil || len(usage) != 5 {
		t.Fatalf("counts %v", usage)
	}
	for _, s := range []string{"/tmp/probe", "rollout", "completed", "agent_type"} {
		if strings.Contains(string(r.Item), s) {
			t.Fatalf("the item holds %q: %s", s, r.Item)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(hookFixtures, "root.json"))
	event := string(raw)
	for name, in := range map[string]string{
		"another event": strings.Replace(event, TokenHookEvent, "PreModelRequest", 1),
		"malformed":     event[:len(event)/2],
		"no session":    strings.Replace(event, `"session_id":"00000000-0000-7000-8000-000000000010"`, `"session_id":""`, 1),
		"two documents": event + event,
	} {
		if r, ok := (Plugin{}).ReadUsageHook([]byte(in), false, hookNonceValue, hookAtTime); ok {
			t.Fatalf("%s gives %+v", name, r)
		}
	}
	// A count that is not a number is left out: the decoder reads it as
	// unreadable, never as 0.
	r, _ = (Plugin{}).ReadUsageHook([]byte(strings.Replace(event, `"output_tokens":62`, `"output_tokens":"62"`, 1)), false, hookNonceValue, hookAtTime)
	if strings.Contains(string(r.Item), `"output_tokens"`) {
		t.Fatalf("a string count is forwarded: %s", r.Item)
	}
	// Over the input bound: the cut keeps the root's key and no item.
	long := strings.Replace(event, `"error":null`, `"error":"`+strings.Repeat("x", harness.MaxHookInput)+`"`, 1)
	if r, ok := (Plugin{}).ReadUsageHook([]byte(long[:harness.MaxHookInput]), true, hookNonceValue, hookAtTime); !ok || !r.Cut || r.Item != nil ||
		r.Session != "codex:00000000-0000-7000-8000-000000000010" {
		t.Fatalf("over the input bound: %+v %v", r, ok)
	}
	// An event cut before its session_id gives nothing to publish.
	if r, ok := (Plugin{}).ReadUsageHook([]byte(`{"cwd":"`+strings.Repeat("x", 100)), true, hookNonceValue, hookAtTime); ok {
		t.Fatalf("cut before the session: %+v", r)
	}
	// An item over the item bound (a long turn id): a cut, no item.
	big := strings.Replace(event, `"turn_id":"`, `"turn_id":"`+strings.Repeat("t", harness.MaxReportItemBytes), 1)
	if r, ok := (Plugin{}).ReadUsageHook([]byte(big), false, hookNonceValue, hookAtTime); !ok || !r.Cut || r.Item != nil {
		t.Fatalf("over the item bound: %+v %v", r, ok)
	}
}

func TestReportDeclaration(t *testing.T) {
	d := Plugin{}.ReportDeclares()
	if !d.AsObserved || !slices.Equal(d.Kinds, harness.TokenKinds[:]) || !d.PerModel ||
		!slices.Equal(d.NotCounted, []string{harness.NotCountedSideCalls, harness.NotCountedCompactions}) || d.Projection != ReportProjectionID {
		t.Fatalf("declaration = %+v", d)
	}
}

func TestHookFixturesMatchSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(hookFixtures, "model-request.command.input.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	type object struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	var schema struct {
		object
		OneOf       []object `json:"oneOf"`
		Definitions struct {
			TokenUsage object `json:"TokenUsage"`
		} `json:"definitions"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	post := schema.OneOf[1]
	if !strings.Contains(string(post.Properties["hook_event_name"]), TokenHookEvent) {
		t.Fatal("the second oneOf is not PostModelRequest")
	}
	for _, name := range []string{"root.json", "agent.json", "cache-write.json", "invalid-pair.json", "null-usage.json"} {
		var ev map[string]json.RawMessage
		b, _ := os.ReadFile(filepath.Join(hookFixtures, name))
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatal(name, err)
		}
		for k := range ev {
			if schema.Properties[k] == nil && post.Properties[k] == nil {
				t.Errorf("%s: %s is not in the schema", name, k)
			}
		}
		for _, k := range append(slices.Clone(schema.Required), post.Required...) {
			if ev[k] == nil {
				t.Errorf("%s: %s is required", name, k)
			}
		}
		if string(ev["token_usage"]) == "null" {
			continue
		}
		var usage map[string]json.RawMessage
		if err := json.Unmarshal(ev["token_usage"], &usage); err != nil {
			t.Fatal(name, err)
		}
		for k, v := range usage {
			var n int64
			if schema.Definitions.TokenUsage.Properties[k] == nil || json.Unmarshal(v, &n) != nil {
				t.Errorf("%s: token_usage.%s is not a TokenUsage integer", name, k)
			}
		}
		for _, k := range schema.Definitions.TokenUsage.Required {
			if usage[k] == nil {
				t.Errorf("%s: token_usage.%s is required", name, k)
			}
		}
	}
}

func TestParseVersion(t *testing.T) {
	for out, want := range map[string]Version{"codex-cli 0.167.1": {0, 167, 1}, "codex-cli 0.163.0\n": {0, 163, 0}, "0.170.2-alpha.1": {0, 170, 2}} {
		if got, err := ParseVersion(out); err != nil || got != want {
			t.Fatalf("%q: %v %v", out, got, err)
		}
	}
	if _, err := ParseVersion("codex"); err == nil {
		t.Fatal("no version parsed")
	}
	if !(Version{0, 163, 0}).Less(TokenHookMin) || (Version{0, 167, 1}).Less(TokenHookMin) {
		t.Fatal("minimum")
	}
}

// decodeCounts decodes an event with these token_usage members.
func decodeCounts(t *testing.T, counts string) harness.UsageItem {
	t.Helper()
	event := []byte(`{"hook_event_name":"PostModelRequest","session_id":"root","model":"m","token_usage":{` + counts + `}}`)
	p := Plugin{}
	r, ok := p.ReadUsageHook(event, false, "nonce", time.Unix(0, 0))
	if !ok || r.Cut {
		t.Fatal("event was not forwarded")
	}
	kept, _, cut := p.ReportProjection().Keep(r.Item, harness.MaxReportKept)
	if cut {
		t.Fatal("item was cut")
	}
	item, ok := p.DecodeUsageReport(harness.ReportEnvelope{Projection: ReportProjectionID}, kept)
	if !ok {
		t.Fatal("item has no identity")
	}
	return item
}

// Two caches that each fit int64 but whose sum does not are an impossible
// relation: input and both caches are unreadable and the valid output and
// reasoning stay. A cache sum exactly equal to the input gives input 0; one
// over is impossible; each count at MaxInt64 alone, in a valid relation,
// stays reported.
func TestCodexRequestDecodeCacheSumOverflow(t *testing.T) {
	const max = "9223372036854775807"
	m := decodeCounts(t, `"input_tokens":1,"cached_input_tokens":`+max+`,"cache_write_input_tokens":`+max+
		`,"output_tokens":10,"reasoning_output_tokens":5,"total_tokens":11`).Usage
	for _, c := range []harness.TokenCount{m.Models[0].Input, m.Models[0].CacheRead, m.Models[0].CacheWrite} {
		if c.State != harness.TokensUnreadable {
			t.Errorf("codex.R87: impossible cache sum was reported: %+v", c)
		}
	}
	if m.Models[0].Output != usagetest.Reported(10) || m.Models[0].Reasoning != usagetest.Reported(5) || m.Check() != "" {
		t.Fatalf("codex.R87: unrelated valid counts were lost: %+v", m)
	}
	r := usagetest.Reported
	const big = int64(9223372036854775807)
	unreadable := harness.TokenCount{State: harness.TokensUnreadable}
	for name, c := range map[string]struct {
		counts              string
		in, cr, cw, out, rs harness.TokenCount
	}{
		"sum equal to input": {`"input_tokens":` + max + `,"cached_input_tokens":9223372036854775806,"cache_write_input_tokens":1,"output_tokens":0,"reasoning_output_tokens":0`,
			r(0), r(big - 1), r(1), r(0), r(0)},
		"sum one over": {`"input_tokens":100,"cached_input_tokens":40,"cache_write_input_tokens":61,"output_tokens":10,"reasoning_output_tokens":5`,
			unreadable, unreadable, unreadable, r(10), r(5)},
		"input at max": {`"input_tokens":` + max + `,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0`,
			r(big), r(0), r(0), r(0), r(0)},
		"cache read at max": {`"input_tokens":` + max + `,"cached_input_tokens":` + max + `,"cache_write_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0`,
			r(0), r(big), r(0), r(0), r(0)},
		"cache write at max": {`"input_tokens":` + max + `,"cached_input_tokens":0,"cache_write_input_tokens":` + max + `,"output_tokens":0,"reasoning_output_tokens":0`,
			r(0), r(0), r(big), r(0), r(0)},
		"output at max": {`"input_tokens":0,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":` + max + `,"reasoning_output_tokens":0`,
			r(0), r(0), r(0), r(big), r(0)},
		"reasoning at max": {`"input_tokens":0,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":` + max + `,"reasoning_output_tokens":` + max,
			r(0), r(0), r(0), r(big), r(big)},
		"one over max": {`"input_tokens":9223372036854775808,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":1,"reasoning_output_tokens":0`,
			unreadable, r(0), r(0), r(1), r(0)},
	} {
		got := decodeCounts(t, c.counts).Usage.Models[0]
		if got.Input != c.in || got.CacheRead != c.cr || got.CacheWrite != c.cw || got.Output != c.out || got.Reasoning != c.rs {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
