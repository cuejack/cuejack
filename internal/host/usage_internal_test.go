package host

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

func testProjection() *harness.UsageProjection {
	return &harness.UsageProjection{ID: "fake.1", Paths: []harness.UsagePath{
		{Path: "usage.inputTokens", Type: harness.SlotNumber},
		{Path: "usage.outputTokens", Type: harness.SlotNumber},
		{Path: "_meta.quota.model_usage.*.model", Type: harness.SlotString},
		{Path: "_meta.quota.model_usage.*.token_count.inputTokens", Type: harness.SlotNumber},
	}}
}

func TestUsageProjection(t *testing.T) {
	if err := testProjection().Validate(); err != nil {
		t.Fatal(err)
	}
	tree := testProjection()
	const secret = "PRIVATE-PROMPT-TEXT"
	result := `{"stopReason":"end_turn","note":"` + secret + `",
"usage":{"inputTokens":12,"outputTokens":"` + secret + `","` + secret + `":7,"words":["` + secret + `"]},
"_meta":{"` + secret + `":{"a":1},"quota":{"token_count":{"inputTokens":99},"model_usage":[
 {"model":"model-a","token_count":{"inputTokens":3,"extra":"` + secret + `"}},
 "` + secret + `",
 {"model":"` + strings.Repeat("m", harness.MaxUsageString+1) + `","token_count":{"inputTokens":-4}},
 {"model":["` + secret + `"],"token_count":{"inputTokens":{"deep":"` + secret + `"}}}]}}}`
	values, dropped, seen := projectUsage(tree, json.RawMessage(result))
	if seen != UsageKept {
		t.Fatalf("seen = %q", seen)
	}
	b, err := encode(values)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"p":"usage.inputTokens","n":12},` +
		`{"p":"_meta.quota.model_usage.*.model","i":[0],"s":"model-a"},` +
		`{"p":"_meta.quota.model_usage.*.token_count.inputTokens","i":[0],"n":3},` +
		`{"p":"_meta.quota.model_usage.*.token_count.inputTokens","i":[2],"n":-4}]`
	if string(b) != want {
		t.Fatalf("kept\n %s\nwant\n %s", b, want)
	}
	if strings.Contains(string(b), secret) || strings.Contains(string(b), "mmmm") {
		t.Fatalf("text outside a slot was kept: %s", b)
	}
	// stopReason, note, outputTokens (text), the secret key, words, the
	// secret _meta key, token_count, extra, the string row, the long model,
	// the array model, the object count.
	if dropped != 12 {
		t.Fatalf("dropped = %d, want 12", dropped)
	}

	// "*" is an array index only: an object key "0" or "*" is not a row.
	for _, doc := range []string{
		`{"_meta":{"quota":{"model_usage":{"0":{"model":"x"}}}}}`,
		`{"_meta":{"quota":{"model_usage":{"*":{"model":"x"}}}}}`,
		`{"usage":null}`, `{"usage":[1,2]}`, `"text"`, `{`, ``,
	} {
		if values, _, seen := projectUsage(tree, json.RawMessage(doc)); seen != UsageNone || values != nil {
			t.Fatalf("%s: seen %q, values %v", doc, seen, values)
		}
	}
	// No projection keeps nothing.
	if values, dropped, seen := projectUsage(nil, json.RawMessage(`{"usage":{"inputTokens":1}}`)); seen != UsageNone || values != nil || dropped != 0 {
		t.Fatalf("without a projection: %q %v %d", seen, values, dropped)
	}
}

// Control characters and U+2028 take six bytes each in the journal.
func TestUsageProjectionBounds(t *testing.T) {
	tree := testProjection()
	rows := func(n int, model string) json.RawMessage {
		var list []any
		for i := 0; i < n; i++ {
			list = append(list, map[string]any{"model": model, "token_count": map[string]any{"inputTokens": i}})
		}
		b, _ := json.Marshal(map[string]any{"_meta": map[string]any{"quota": map[string]any{"model_usage": list}}})
		return b
	}
	short := &harness.UsageProjection{ID: "fake.2", Paths: []harness.UsagePath{{Path: "r.*", Type: harness.SlotNumber}}}
	numbers := func(n int) json.RawMessage {
		return json.RawMessage(`{"r":[` + strings.TrimSuffix(strings.Repeat("1,", n), ",") + `]}`)
	}
	if values, _, seen := projectUsage(short, numbers(maxUsageValues)); seen != UsageKept || len(values) != maxUsageValues {
		t.Fatalf("256 values: seen %q, %d values", seen, len(values))
	}
	if values, _, seen := projectUsage(short, numbers(maxUsageValues+1)); seen != UsageCut || values != nil {
		t.Fatalf("257 values: seen %q, %d values", seen, len(values))
	}
	// Twelve rows whose names are 128 bytes each: 1.5 KiB of text as the
	// adapter sent it, over 8 KiB as the journal encodes it.
	for _, name := range []string{strings.Repeat("\x01", 128), strings.Repeat(" ", 42)} {
		if len(name) > harness.MaxUsageString {
			t.Fatalf("test name has %d bytes", len(name))
		}
		small, _, seen := projectUsage(tree, rows(4, name))
		if seen != UsageKept || len(small) != 8 {
			t.Fatalf("4 rows: seen %q, %d values", seen, len(small))
		}
		if b, _ := encode(small); len(b) > maxUsageBytes || len(b) < 4*6*len([]rune(name)) {
			t.Fatalf("4 rows encode to %d bytes", len(b))
		}
		n := 12
		if len([]rune(name)) < 100 {
			n = 30
		}
		if raw := n * len(name); raw >= maxUsageBytes {
			t.Fatalf("the raw text has %d bytes: the test would not show the encoded bound", raw)
		}
		if values, _, seen := projectUsage(tree, rows(n, name)); seen != UsageCut || values != nil {
			t.Fatalf("%d rows of %q...: seen %q, %d values", n, name[:1], seen, len(values))
		}
	}
	// A string slot's bound is bytes, not characters.
	for runes, kept := range map[int]int{42: 2, 43: 1} {
		values, _, _ := projectUsage(tree, rows(1, strings.Repeat("中", runes)))
		if len(values) != kept {
			t.Fatalf("%d three-byte characters: %d values, want %d", runes, len(values), kept)
		}
	}
}

func TestSpecRefusesBadProjection(t *testing.T) {
	bad := []harness.UsageProjection{
		{ID: "Bad Id", Paths: []harness.UsagePath{{Path: "a", Type: harness.SlotNumber}}},
		{ID: "x", Paths: nil},
		{ID: "x", Paths: []harness.UsagePath{{Path: "a.b.c.d.e.f.g", Type: harness.SlotNumber}}},
		{ID: "x", Paths: []harness.UsagePath{{Path: "a", Type: "text"}}},
		{ID: "x", Paths: []harness.UsagePath{{Path: "a b", Type: harness.SlotNumber}}},
		{ID: "x", Paths: []harness.UsagePath{{Path: "a", Type: harness.SlotNumber}, {Path: "a.b", Type: harness.SlotNumber}}},
	}
	var many harness.UsageProjection
	many.ID = "x"
	for i := 0; i <= harness.MaxUsagePaths; i++ {
		many.Paths = append(many.Paths, harness.UsagePath{Path: fmt.Sprintf("k%d", i), Type: harness.SlotNumber})
	}
	for _, p := range append(bad, many) {
		s := Spec{Session: "s1", Incarnation: "inc", Cwd: "/", Bridge: harness.Bridge{Command: "/bin/true"}, UsageProjection: &p}
		if err := s.validate(plugins); err == nil || !strings.Contains(err.Error(), "usage projection") {
			t.Fatalf("projection %+v: err = %v", p, err)
		}
	}
}

func TestReplayKeepsAdapterAndStart(t *testing.T) {
	st := NewState()
	seq := int64(0)
	apply := func(typ string, turn int, data any) {
		t.Helper()
		seq++
		b, err := encode(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Apply(Record{Seq: seq, Type: typ, Turn: turn, Data: b}); err != nil {
			t.Fatal(err)
		}
	}
	apply(RecAdapterReady, 0, adapterReady{ProtocolVersion: 1, AgentInfo: &acp.Implementation{Name: "an-adapter", Version: "1.2.3"}, Capabilities: json.RawMessage(`{}`)})
	apply(RecSessionCreated, 0, sessionRecord{SessionID: "x"})
	if st.AgentInfo == nil || st.AgentInfo.Version != "1.2.3" || st.AfterStart != "" {
		t.Fatalf("after a new session: %+v, afterStart %q", st.AgentInfo, st.AfterStart)
	}
	apply(RecSessionLoaded, 0, sessionRecord{SessionID: "x", Method: acp.MethodSessionResume})
	if st.AfterStart != harness.AfterResume {
		t.Fatalf("after a resume: %q", st.AfterStart)
	}
	apply(RecSessionLoaded, 0, sessionRecord{SessionID: "x"})
	if st.AfterStart != harness.AfterLoad {
		t.Fatalf("after a load: %q", st.AfterStart)
	}
	apply(RecPromptIntent, 1, promptIntent{TaskID: "t", AttemptID: "a", Nonce: "n"})
	apply(RecTurnEnd, 1, turnEnd{StopReason: "end_turn"})
	if st.AfterStart != "" {
		t.Fatalf("after the first end: %q", st.AfterStart)
	}
}
