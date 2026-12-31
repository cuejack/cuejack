package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

var testShapes = UsageShapes{
	{ // an older adapter: no cache write count, no flat count
		ID:       "fake.1",
		Adapters: []string{"fake-acp"},
		Model:    "rows.*.model",
		Rows:     UsageKinds{Input: "rows.*.in", Output: "rows.*.out", CacheRead: "rows.*.read"},
	},
	{
		ID:       "fake.2",
		Adapters: []string{"fake-acp", "fake-acp-next"},
		Model:    "rows.*.model",
		Rows:     UsageKinds{Input: "rows.*.in", Output: "rows.*.out", CacheRead: "rows.*.read", CacheWrite: "rows.*.write"},
		Flat:     UsageKinds{Input: "flat.in", Output: "flat.out"},
	},
}

func keep(t *testing.T, p UsageProjection, result string) []UsageValue {
	t.Helper()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	values, _, cut := p.Keep(json.RawMessage(result), 256)
	if cut {
		t.Fatal("cut")
	}
	return values
}

func TestUsageShapeProjection(t *testing.T) {
	p := testShapes.Projection()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, path := range p.Paths {
		paths = append(paths, path.Path+":"+path.Type)
	}
	want := "rows.*.model:string rows.*.in:number rows.*.out:number rows.*.read:number rows.*.write:number flat.in:number flat.out:number"
	if p.ID != "fake.2" || strings.Join(paths, " ") != want {
		t.Fatalf("projection %s = %v", p.ID, paths)
	}
}

func TestKindCoverage(t *testing.T) {
	kept := keep(t, testShapes.Projection(), `{"rows":[
 {"model":"a","in":10,"out":"many","read":-1,"write":0},
 {"model":"b","in":1.5,"out":2}]}`)
	u := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2"}, kept)
	if !u.Usable() || u.Decoder != "fake.2" || u.Source != SourceModelUsage || len(u.Models) != 2 {
		t.Fatalf("usage = %+v", u)
	}
	a, b := u.Models[0], u.Models[1]
	if a.Model != "a" || a.ModelFrom != ModelFromAdapter || a.Input != (TokenCount{TokensReported, 10}) || a.Output.State != TokensUnreadable ||
		a.CacheRead.State != TokensUnreadable || a.CacheWrite != (TokenCount{TokensReported, 0}) || a.Reasoning.State != TokensNotGiven {
		t.Fatalf("model a = %+v", a)
	}
	if b.Input.State != TokensUnreadable || b.Output != (TokenCount{TokensReported, 2}) || b.CacheRead.State != TokensUnreadable || b.CacheWrite.State != TokensUnreadable {
		t.Fatalf("model b = %+v", b)
	}
	for _, m := range u.Models {
		for _, k := range m.Kinds() {
			if k.State != TokensReported && k.Value != 0 {
				t.Fatalf("a kind without a report has a number: %+v", m)
			}
		}
	}
}

func TestOlderProjection(t *testing.T) {
	result := `{"rows":[{"model":"a","in":10,"out":20,"read":30,"write":40}],"flat":{"in":1,"out":2}}`
	old := keep(t, testShapes[0].Projection(), result)
	u := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.1"}, old)
	if !u.Usable() || u.Decoder != "fake.1" || u.Models[0].CacheRead.Value != 30 || u.Models[0].CacheWrite.State != TokensNotGiven {
		t.Fatalf("under its own shape: %+v", u)
	}
	// The same kept values under the newer shape: the write count was not
	// kept.
	if m := testShapes[1].Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.1"}, old).Models[0]; m.CacheWrite != (TokenCount{State: TokensUnreadable}) || m.Input.Value != 10 {
		t.Fatalf("old values under the new shape: %+v", m)
	}
	if u := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.0"}, old); u.Check() != ReasonUnknownProjection || u.Decoder != "" || len(u.Models) != 0 {
		t.Fatalf("unknown projection: %+v", u)
	}
}

func TestOneSourcePerTurn(t *testing.T) {
	p := testShapes.Projection()
	both := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2", Model: "env-model"},
		keep(t, p, `{"rows":[{"model":"a","in":10,"out":20,"read":0,"write":0}],"flat":{"in":1000,"out":2000}}`))
	if both.Source != SourceModelUsage || len(both.Models) != 1 || both.Models[0].Model != "a" || both.Models[0].Input.Value != 10 {
		t.Fatalf("rows and flat: %+v", both)
	}
	flat := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2", Model: "env-model"}, keep(t, p, `{"rows":[],"flat":{"in":1000,"out":2000}}`))
	if flat.Source != SourceUsage || len(flat.Models) != 1 || flat.Models[0].Model != "env-model" || flat.Models[0].ModelFrom != ModelFromTurnEnd ||
		flat.Models[0].Input.Value != 1000 || flat.Models[0].CacheRead.State != TokensNotGiven {
		t.Fatalf("flat only: %+v", flat)
	}
	unknown := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2"}, keep(t, p, `{"flat":{"in":1}}`))
	if unknown.Models[0].Model != "" || unknown.Models[0].ModelFrom != ModelFromUnknown || !unknown.Usable() || unknown.Models[0].Output.State != TokensUnreadable {
		t.Fatalf("flat without a model: %+v", unknown)
	}
}

func TestTurnUsageUsable(t *testing.T) {
	row := func(model string) string { return fmt.Sprintf(`{"model":%q,"in":1}`, model) }
	rows := func(models ...string) TurnUsage {
		var list []string
		for _, m := range models {
			list = append(list, row(m))
		}
		return testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2"}, keep(t, testShapes.Projection(), `{"rows":[`+strings.Join(list, ",")+`]}`))
	}
	var many []string
	for i := 0; i <= MaxUsageModels; i++ {
		many = append(many, fmt.Sprint("m", i))
	}
	if !rows("a", "b").Usable() || !rows(many[:MaxUsageModels]...).Usable() {
		t.Fatal("valid rows are not usable")
	}
	for _, m := range rows("a", "b").Models {
		if m.Use != UseTurn || !ValidUse(m.Use) {
			t.Fatalf("row use = %q", m.Use)
		}
	}
	if rows(many...).Usable() || rows("a", "a").Usable() {
		t.Fatal("17 rows or a repeated model is usable")
	}
	// A row whose model the adapter did not name still has its use: the
	// tokens are kept under no model. Two of them are the same row twice.
	unnamed := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2"}, keep(t, testShapes.Projection(), `{"rows":[{"model":7,"in":1}]}`))
	if !unnamed.Usable() || unnamed.Models[0].Model != "" || unnamed.Models[0].ModelFrom != ModelFromUnknown || unnamed.Models[0].Use != UseTurn {
		t.Fatalf("a row without a model name: %+v", unnamed)
	}
	if u := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2"}, keep(t, testShapes.Projection(), `{"rows":[{"in":1},{"in":2}]}`)); u.Check() != ReasonRepeatedRow {
		t.Fatalf("two rows without a model are usable: %+v", u)
	}
	// Neither a model nor a use, and no readable kind.
	if (TurnUsage{Source: SourceUsage, Models: []ModelUsage{{ModelFrom: ModelFromUnknown, Input: TokenCount{State: TokensReported, Value: 1}}}}).Usable() || ValidUse("") || ValidUse("other") {
		t.Fatal("a row without a model and a use is usable")
	}
	if u := testShapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "fake.2"}, keep(t, testShapes.Projection(), `{"rows":[{"model":"a","in":"x"}]}`)); u.Usable() {
		t.Fatalf("a row without a readable kind is usable: %+v", u)
	}
}

func TestFlatModelSlot(t *testing.T) {
	shapes := UsageShapes{{ID: "flat.1", Adapters: []string{"fake-acp"}, Flat: UsageKinds{Input: "usage.in", Output: "usage.out"}, FlatModel: "usage.model"}}
	p := shapes.Projection()
	if d := shapes.Declaration(); !d.PerModel || !d.Fallback || strings.Join(d.Kinds, " ") != "input output" {
		t.Fatalf("declaration = %+v", d)
	}
	u := shapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "flat.1", Model: "env-model"}, keep(t, p, `{"usage":{"model":"its-model","in":3,"out":4,"note":"x"}}`))
	if !u.Usable() || u.Source != SourceUsage || len(u.Models) != 1 {
		t.Fatalf("usage = %+v", u)
	}
	if m := u.Models[0]; m.Model != "its-model" || m.ModelFrom != ModelFromAdapter || m.Use != UseTurn || m.Input.Value != 3 || m.Output.Value != 4 {
		t.Fatalf("row = %+v", m)
	}
	u = shapes.Decode(TurnEnvelope{Adapter: "fake-acp", Projection: "flat.1", Model: "env-model"}, keep(t, p, `{"usage":{"in":3,"out":4}}`))
	if m := u.Models[0]; m.Model != "env-model" || m.ModelFrom != ModelFromTurnEnd {
		t.Fatalf("row without its model = %+v", m)
	}
}

func TestDecoderNeedsItsAdapter(t *testing.T) {
	kept := keep(t, testShapes.Projection(), `{"rows":[{"model":"a","in":10,"out":20,"read":0,"write":0}]}`)
	for _, adapter := range []string{"fake-acp", "fake-acp-next"} {
		u := testShapes.Decode(TurnEnvelope{Adapter: adapter, AdapterVersion: "9.9.9", Projection: "fake.2"}, kept)
		if !u.Usable() || u.Decoder != "fake.2" {
			t.Fatalf("adapter %s: %+v", adapter, u)
		}
	}
	// fake.1 names only the first adapter.
	for adapter, projection := range map[string]string{"": "fake.2", "other-acp": "fake.2", "fake-acp-next": "fake.1"} {
		u := testShapes.Decode(TurnEnvelope{Adapter: adapter, Projection: projection}, kept)
		if u.Check() != ReasonAdapterMismatch || u.Decoder != "" || len(u.Models) != 0 {
			t.Fatalf("adapter %q under %s is read: %+v", adapter, projection, u)
		}
	}
	if d := testShapes.Declaration(); d.Projection != "fake.2" || strings.Join(d.Adapters, " ") != "fake-acp fake-acp-next" {
		t.Fatalf("declaration = %+v", d)
	}
}

func TestTurnUsageCheck(t *testing.T) {
	good := func() TurnUsage {
		return TurnUsage{Decoder: "d", Source: SourceModelUsage, Models: []ModelUsage{{Model: "m", ModelFrom: ModelFromAdapter, Use: UseTurn,
			Input: TokenCount{TokensReported, 1}, Output: TokenCount{State: TokensUnreadable}, CacheRead: TokenCount{State: TokensNotGiven},
			CacheWrite: TokenCount{State: TokensNotGiven}, Reasoning: TokenCount{State: TokensNotGiven}}}}
	}
	if reason := good().Check(); reason != "" {
		t.Fatal(reason)
	}
	for name, c := range map[string]struct {
		edit func(*TurnUsage)
		want string
	}{
		"a decoder's reason":           {func(u *TurnUsage) { u.Reason = ReasonAdapterMismatch }, ReasonAdapterMismatch},
		"no rows":                      {func(u *TurnUsage) { u.Models = nil }, ReasonNoRows},
		"an empty model from adapter":  {func(u *TurnUsage) { u.Models[0].Model = "" }, ReasonInvalidRow},
		"a named model of no origin":   {func(u *TurnUsage) { u.Models[0].ModelFrom = "" }, ReasonInvalidRow},
		"a named model called unknown": {func(u *TurnUsage) { u.Models[0].ModelFrom = ModelFromUnknown }, ReasonInvalidRow},
		"no model and no use": {func(u *TurnUsage) {
			u.Models[0].Model, u.Models[0].ModelFrom, u.Models[0].Use = "", ModelFromUnknown, ""
		}, ReasonUnattributed},
		"a use outside the vocabulary": {func(u *TurnUsage) { u.Models[0].Use = "other" }, ReasonInvalidRow},
		"a model over the bound":       {func(u *TurnUsage) { u.Models[0].Model = strings.Repeat("m", MaxUsageString+1) }, ReasonInvalidRow},
		"a negative count":             {func(u *TurnUsage) { u.Models[0].Input.Value = -1 }, ReasonInvalidRow},
		"a number without a report":    {func(u *TurnUsage) { u.Models[0].Output.Value = 5 }, ReasonInvalidRow},
		"a kind without a state":       {func(u *TurnUsage) { u.Models[0].Reasoning.State = "" }, ReasonInvalidRow},
		"a source outside the names":   {func(u *TurnUsage) { u.Source = "other" }, ReasonInvalidRow},
		"a partial outside the names":  {func(u *TurnUsage) { u.Partial = "other" }, ReasonInvalidRow},
		"no reported kind":             {func(u *TurnUsage) { u.Models[0].Input = TokenCount{State: TokensUnreadable} }, ReasonNoNumber},
		"the same row twice":           {func(u *TurnUsage) { u.Models = append(u.Models, u.Models[0]) }, ReasonRepeatedRow},
	} {
		u := good()
		c.edit(&u)
		if got := u.Check(); got != c.want || u.Usable() {
			t.Fatalf("%s: %q, want %q", name, got, c.want)
		}
	}
	// A model without a use and a use without a model are both records.
	u := good()
	u.Models[0].Use = ""
	v := good()
	v.Models[0].Model, v.Models[0].ModelFrom = "", ModelFromUnknown
	if u.Check() != "" || v.Check() != "" {
		t.Fatalf("%q %q", u.Check(), v.Check())
	}
	for _, p := range []string{PartialSubagents, PartialNestedCalls} {
		w := good()
		w.Partial = p
		if w.Check() != "" {
			t.Fatalf("partial %q: %q", p, w.Check())
		}
	}
}
