package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
)

func reportRow(model, use string, in, out, read, write int64) harness.ModelUsage {
	r := usagetest.Reported
	from := harness.ModelFromAdapter
	if model == "" {
		from = harness.ModelFromUnknown
	}
	return harness.ModelUsage{Model: model, ModelFrom: from, Use: use, Input: r(in), Output: r(out), CacheRead: r(read), CacheWrite: r(write), Reasoning: usagetest.NotGiven}
}

// What the Mod's items hold, as declared data.
func TestReportDeclares(t *testing.T) {
	d := Plugin{}.ReportDeclares()
	if d.Projection != (Plugin{}).ReportProjection().ID || !d.PerModel || len(d.Kinds) != 4 ||
		!reflect.DeepEqual(d.NotCounted, []string{harness.NotCountedSideCalls, harness.NotCountedNestedCalls}) || !d.AsObserved {
		t.Fatalf("declaration = %+v", d)
	}
	reg, err := harness.NewRegistry(Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := reg.UsageReporterOf("claude:s1"); !ok || r.Name() != Name {
		t.Fatal("the claude session key does not reach the reporter")
	}
}

func TestClaudeItems(t *testing.T) {
	p := Plugin{}
	env := harness.ReportEnvelope{Session: "claude:s1", Projection: p.ReportProjection().ID}
	decode := func(raw string) (harness.UsageItem, bool) {
		kept, _, cut := p.ReportProjection().Keep(json.RawMessage(raw), harness.MaxReportKept)
		if cut {
			t.Fatalf("%s is cut", raw)
		}
		return p.DecodeUsageReport(env, kept)
	}
	counts := `"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4`
	main, _ := decode(`{"event":"turn.complete","turnId":"t1","usage":{` + counts + `,"model":"m"}}`)
	sub, _ := decode(`{"event":"turn.complete","turnId":"t1","agentId":"a1","usage":{` + counts + `,"model":"m"}}`)
	if main.Key == sub.Key || main.Usage.Models[0].Use != harness.UseTurn || sub.Usage.Models[0].Use != harness.UseSubagent || sub.Agent != "a1" {
		t.Fatalf("main %+v, subagent %+v", main, sub)
	}
	if !main.At.IsZero() || main.Usage.Caveat != "" || main.Usage.Check() != "" {
		t.Fatalf("main = %+v", main)
	}
	noModel, _ := decode(`{"event":"turn.complete","turnId":"t2","usage":{` + counts + `}}`)
	if m := noModel.Usage.Models[0]; m.Model != "" || m.ModelFrom != harness.ModelFromUnknown || m.Use != harness.UseTurn || noModel.Usage.Check() != "" {
		t.Fatalf("a turn without a model = %+v", m)
	}
	compact, _ := decode(`{"event":"session.compact","id":"load:1","agentId":"a2","usage":{` + counts + `}}`)
	if m := compact.Usage.Models[0]; compact.Key != "c:load:1" || compact.Agent != "a2" || compact.Turn != "" || m.Use != harness.UseCompaction || m.Model != "" {
		t.Fatalf("compaction = %+v", compact)
	}
	zero, _ := decode(`{"event":"turn.complete","turnId":"t3","usage":{"input_tokens":0,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"model":"m"}}`)
	if zero.Usage.Caveat != harness.CaveatZeroOrMissing || zero.Usage.Check() != "" {
		t.Fatalf("a reported 0 = %+v", zero.Usage)
	}
	for _, raw := range []string{
		`{"turnId":"t1","usage":{` + counts + `}}`,
		`{"event":"turn.complete","usage":{` + counts + `}}`,
		`{"event":"session.compact","usage":{` + counts + `}}`,
		`{"event":"turn.step","turnId":"t1","usage":{` + counts + `}}`,
	} {
		if item, ok := decode(raw); ok {
			t.Fatalf("%s has an identity: %+v", raw, item)
		}
	}
}

func TestReportCountBounds(t *testing.T) {
	r := usagetest.Reported
	for _, c := range []struct {
		in   string
		want harness.TokenCount
	}{
		{"9007199254740991", r(9007199254740991)},
		{"9007199254740992", harness.TokenCount{State: harness.TokensUnreadable}},
		{"9223372036854775807", harness.TokenCount{State: harness.TokensUnreadable}},
		{"9223372036854775808", harness.TokenCount{State: harness.TokensUnreadable}},
	} {
		item := reviewDecode(t, `{"event":"turn.complete","turnId":"t1","usage":{"input_tokens":`+c.in+`,"output_tokens":9007199254740991,"cache_read_input_tokens":5,"cache_creation_input_tokens":1,"model":"m"}}`)
		m := item.Usage.Models[0]
		if m.Input != c.want || m.Output != r(9007199254740991) || m.CacheRead != r(5) || m.CacheWrite != r(1) {
			t.Fatalf("input %s: %+v", c.in, m)
		}
	}
}

func reviewDecode(t *testing.T, raw string) harness.UsageItem {
	t.Helper()
	p := Plugin{}
	kept, _, cut := p.ReportProjection().Keep(json.RawMessage(raw), harness.MaxReportKept)
	if cut {
		t.Fatal("cut")
	}
	item, ok := p.DecodeUsageReport(harness.ReportEnvelope{Projection: p.ReportProjection().ID}, kept)
	if !ok {
		t.Fatal("no identity")
	}
	return item
}

func TestLastModelIsNotWholeTurnModel(t *testing.T) {
	mixed := reviewDecode(t, `{"event":"turn.complete","turnId":"mixed","usage":{"model":"model-B","input_tokens":300,"output_tokens":30,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`)
	m := mixed.Usage.Models[0]
	if m.Model != "" || m.ModelFrom != harness.ModelFromUnknown || m.Use != harness.UseTurn || m.Input != usagetest.Reported(300) || mixed.Usage.Check() != "" {
		t.Fatalf("whole-turn sum attributed to the last model: %+v", mixed.Usage)
	}
}

func TestUnsafeJSIntegerIsUnreadable(t *testing.T) {
	unsafe := reviewDecode(t, `{"event":"turn.complete","turnId":"unsafe","usage":{"model":"m","input_tokens":9007199254740992,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":9007199254740991}}`)
	m := unsafe.Usage.Models[0]
	if m.Input.State != harness.TokensUnreadable || m.Output != usagetest.Reported(2) || m.CacheWrite != usagetest.Reported(9007199254740991) {
		t.Fatalf("rounded JS input recorded as fact: %+v", m)
	}
}

func TestClaudeTurnModels(t *testing.T) {
	turnOf := func(models string, last string) string {
		return `{"event":"turn.complete","turnId":"t1","agentId":"a1","usage":{"input_tokens":300,"output_tokens":30,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"model":"` + last + `"}` + models + `}`
	}
	split := func(m string, in, out, read, write int) string {
		return `{"model":"` + m + `","input_tokens":` + strconv.Itoa(in) + `,"output_tokens":` + strconv.Itoa(out) +
			`,"cache_read_input_tokens":` + strconv.Itoa(read) + `,"cache_creation_input_tokens":` + strconv.Itoa(write) + `}`
	}
	a, b := split("A", 100, 10, 1, 2), split("B", 200, 20, 2, 2)
	two := reviewDecode(t, turnOf(`,"models":[`+a+`,`+b+`]`, "B"))
	want := []harness.ModelUsage{reportRow("A", harness.UseSubagent, 100, 10, 1, 2), reportRow("B", harness.UseSubagent, 200, 20, 2, 2)}
	if !reflect.DeepEqual(two.Usage.Models, want) || two.Usage.Check() != "" {
		t.Fatalf("two models: %+v", two.Usage)
	}
	one := reviewDecode(t, turnOf(`,"models":[`+split("B", 300, 30, 3, 4)+`]`, "B"))
	if !reflect.DeepEqual(one.Usage.Models, []harness.ModelUsage{reportRow("B", harness.UseSubagent, 300, 30, 3, 4)}) {
		t.Fatalf("one model: %+v", one.Usage)
	}
	unknown := []harness.ModelUsage{reportRow("", harness.UseSubagent, 300, 30, 3, 4)}
	for name, models := range map[string]string{
		"the last model not in it": `,"models":[` + split("A", 300, 30, 3, 4) + `]`,
		"a model twice":            `,"models":[` + split("B", 100, 10, 1, 2) + `,` + split("B", 200, 20, 2, 2) + `]`,
		"no model name":            `,"models":[` + split("", 300, 30, 3, 4) + `]`,
		"five models":              `,"models":[` + split("A", 100, 10, 1, 2) + `,` + split("B", 200, 20, 2, 2) + `,` + split("C", 0, 0, 0, 0) + `,` + split("D", 0, 0, 0, 0) + `,` + split("E", 0, 0, 0, 0) + `]`,
		"an unsafe count":          `,"models":[{"model":"A","input_tokens":9007199254740992,"output_tokens":10,"cache_read_input_tokens":1,"cache_creation_input_tokens":2},` + b + `]`,
		"a count missing":          `,"models":[{"model":"A","input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1},` + b + `]`,
		"no per-model sums at all": ``,
	} {
		got := reviewDecode(t, turnOf(models, "B"))
		if !reflect.DeepEqual(got.Usage.Models, unknown) || got.Usage.Check() != "" {
			t.Fatalf("%s: %+v", name, got.Usage)
		}
	}
	// A turn count that is not readable keeps the turn one row, without a
	// model, its other kinds reported, when it has no step sums.
	bad := reviewDecode(t, `{"event":"turn.complete","turnId":"t1","usage":{"input_tokens":-1,"output_tokens":30,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"model":"B"}}`)
	if m := bad.Usage.Models; len(m) != 1 || m[0].Model != "" || m[0].Input.State != harness.TokensUnreadable || m[0].Output != usagetest.Reported(30) {
		t.Fatalf("an unreadable turn count: %+v", bad.Usage)
	}
	// A compaction's item never has models: its row has no model.
	c := reviewDecode(t, `{"event":"session.compact","id":"l:1","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4},"models":[`+split("B", 1, 2, 3, 4)+`]}`)
	if c.Usage.Models[0].Model != "" || c.Usage.Models[0].Use != harness.UseCompaction {
		t.Fatalf("compaction: %+v", c.Usage)
	}
}

// The recorded shape of 2026-11-12, case 7 turn 3: turn.complete held
// only the step after an automatic compaction.
func TestClaudeStepsRule(t *testing.T) {
	step1 := `{"model":"claude-haiku-5-5","input_tokens":2,"output_tokens":139,"cache_read_input_tokens":28184,"cache_creation_input_tokens":7457}`
	sum := `{"model":"claude-haiku-5-5","input_tokens":4,"output_tokens":221,"cache_read_input_tokens":62785,"cache_creation_input_tokens":7727}`
	turn := func(usage, models string) harness.TurnUsage {
		return reviewDecode(t, `{"event":"turn.complete","turnId":"t3","capture":"checked","usage":`+usage+models+`}`).Usage
	}
	old := func(usage, models string) harness.TurnUsage {
		return reviewDecode(t, `{"event":"turn.complete","turnId":"t3","usage":`+usage+models+`}`).Usage
	}
	// An older Mod: differing sums are not used; equal sums split the turn.
	for name, u := range map[string]harness.TurnUsage{
		"no capture": old(step1, `,"models":[`+sum+`]`), "another capture": reviewDecode(t, `{"event":"turn.complete","turnId":"t3","capture":"x","usage":`+step1+`,"models":[`+sum+`]}`).Usage,
	} {
		if !reflect.DeepEqual(u.Models, []harness.ModelUsage{reportRow("", harness.UseTurn, 2, 139, 28184, 7457)}) || u.Source != harness.SourceUsage {
			t.Fatalf("%s: %+v", name, u)
		}
	}
	if u := old(sum, `,"models":[`+sum+`]`); u.Models[0].Model != "claude-haiku-5-5" || u.Source != harness.SourceUsage {
		t.Fatalf("an older Mod's equal sums: %+v", u)
	}
	after := turn(step1, `,"models":[`+sum+`]`)
	want := []harness.ModelUsage{reportRow("claude-haiku-5-5", harness.UseTurn, 4, 221, 62785, 7727)}
	if !reflect.DeepEqual(after.Models, want) || after.Source != harness.SourceModelUsage || after.Check() != "" {
		t.Fatalf("steps above turn.complete: %+v", after)
	}
	equal := turn(sum, `,"models":[`+sum+`]`)
	if !reflect.DeepEqual(equal.Models, want) || equal.Source != harness.SourceUsage {
		t.Fatalf("steps equal: %+v", equal)
	}
	// Steps below turn.complete (not seen live): the steps, marked.
	below := turn(sum, `,"models":[`+step1+`]`)
	if below.Models[0].CacheRead != usagetest.Reported(28184) || below.Source != harness.SourceModelUsage {
		t.Fatalf("steps below turn.complete: %+v", below)
	}
	// No sums (a missed start, a gap, a repeated index, a step with no
	// result: the Mod sends none): turn.complete's counts, model unknown.
	none := turn(step1, ``)
	if !reflect.DeepEqual(none.Models, []harness.ModelUsage{reportRow("", harness.UseTurn, 2, 139, 28184, 7457)}) || none.Source != harness.SourceUsage {
		t.Fatalf("no sums: %+v", none)
	}
}

func TestClaudeNestedCalls(t *testing.T) {
	u := `"usage":{"model":"m","input_tokens":3,"output_tokens":120,"cache_read_input_tokens":30000,"cache_creation_input_tokens":500}`
	for doc, want := range map[string]string{
		`{"event":"turn.complete","turnId":"t","partial":"nested_calls",` + u + `}`:                harness.PartialNestedCalls,
		`{"event":"turn.complete","turnId":"t","agentId":"a1","partial":"nested_calls",` + u + `}`: harness.PartialNestedCalls,
		`{"event":"turn.complete","turnId":"t","partial":"advisor",` + u + `}`:                     "",
		`{"event":"session.compact","id":"c1","partial":"nested_calls",` + u + `}`:                 "",
	} {
		got := reviewDecode(t, doc).Usage
		if got.Partial != want || got.Check() != "" {
			t.Fatalf("%s: %+v", doc, got)
		}
	}
}

func TestReportModelUnknown(t *testing.T) {
	d := Plugin{}.ReportDeclares()
	for _, use := range []string{harness.UseTurn, harness.UseSubagent, harness.UseCompaction} {
		if d.ModelUnknown[use] == "" {
			t.Fatalf("no reason for %s: %+v", use, d.ModelUnknown)
		}
	}
	for use := range d.ModelUnknown {
		if !harness.ValidUse(use) {
			t.Fatalf("%q is not a use", use)
		}
	}
}

// An item of an older Mod has sums without the index check.
// testdata/oldmod/repeat.json is made by an older Mod's logic.js from the same step 0 response noted twice: its sums are 200
// for a true 100.
func TestOldModRepeatNeverOvercounts(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "oldmod", "repeat.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := Plugin{}
	doc, _ := p.ReadUsageHook(b, false, "probe", time.Now())
	if len(doc.Item) == 0 {
		t.Fatalf("no item: %+v", doc)
	}
	kept, _, cut := p.ReportProjection().Keep(doc.Item, harness.MaxReportKept)
	if cut {
		t.Fatal("cut")
	}
	it, ok := p.DecodeUsageReport(harness.ReportEnvelope{Session: "claude:s1", Projection: p.ReportProjection().ID}, kept)
	if !ok || it.Usage.Check() != "" {
		t.Fatalf("bad decode %+v", it)
	}
	var total int64
	for _, m := range it.Usage.Models {
		total += m.Input.Value
	}
	if total > 100 || it.Usage.Source != harness.SourceUsage {
		t.Fatalf("overcount: input %d, true response sum 100, source %s", total, it.Usage.Source)
	}
}
