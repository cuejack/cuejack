package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// hookDoc is the document the Mod writes for an item.
func hookDoc(item string) []byte {
	return []byte(`{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","item":` + item + `}`)
}

func readHook(t *testing.T, input []byte, over bool) harness.HookReport {
	t.Helper()
	r, ok := Plugin{}.ReadUsageHook(input, over, "nonce", time.Now())
	if !ok {
		t.Fatalf("nothing to publish for %.80s", input)
	}
	return r
}

func TestHookItemsPassTheTable(t *testing.T) {
	dir := filepath.Join("testdata", "reports")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("fixtures: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) != ".json" {
			continue // the directory's README
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		r := readHook(t, hookDoc(string(bytes.TrimSpace(raw))), false)
		if r.Session != "claude:sid-1" || r.Waiter != "load-1" || r.HarnessVersion != "2.1.322" || r.Integration != HookIntegration || r.Cut || r.LostAny {
			t.Fatalf("%s: report %+v", name, r)
		}
		var a, b any
		if json.Unmarshal(raw, &a) != nil || json.Unmarshal(r.Item, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("%s: the item changed:\n %s\n %s", name, raw, r.Item)
		}
	}
}

func TestHookReadsAnAllowlist(t *testing.T) {
	const secret = "PRIVATE-TEXT"
	counts := `"input_tokens":300,"output_tokens":30,"cache_read_input_tokens":3,"cache_creation_input_tokens":4`
	doc := `{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","prompt":"` + secret + `","env":{"TOKEN":"` + secret + `"},
"item":{"event":"turn.complete","turnId":"t1","agentId":"a1","at":"2026-11-12T10:00:00Z","answer":"` + secret + `","text":"` + secret + `",
"usage":{` + counts + `,"model":"B","note":"` + secret + `"},
"models":[{"model":"A","input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1,"cache_creation_input_tokens":2,"note":"` + secret + `"},
{"model":"B","input_tokens":200,"output_tokens":20,"cache_read_input_tokens":2,"cache_creation_input_tokens":2}]}}`
	r := readHook(t, []byte(doc), false)
	if strings.Contains(string(r.Item), secret) || strings.Contains(r.Session+r.Waiter+r.HarnessVersion+r.Integration, secret) {
		t.Fatalf("text outside the allowlist was published: %s", r.Item)
	}
	want := `{"event":"turn.complete","turnId":"t1","agentId":"a1","at":"2026-11-12T10:00:00Z","usage":{` + counts + `,"model":"B"},` +
		`"models":[{"model":"A","input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1,"cache_creation_input_tokens":2},` +
		`{"model":"B","input_tokens":200,"output_tokens":20,"cache_read_input_tokens":2,"cache_creation_input_tokens":2}]}`
	if string(r.Item) != want {
		t.Fatalf("item\n %s\nwant\n %s", r.Item, want)
	}
	// A count that is not a number, and an over-long model name.
	odd := readHook(t, hookDoc(`{"event":"turn.complete","turnId":"t1","usage":{"input_tokens":"`+secret+`","output_tokens":2,"cache_read_input_tokens":null,"cache_creation_input_tokens":[1],"model":"`+strings.Repeat("m", harness.MaxUsageString+1)+`"}}`), false)
	if string(odd.Item) != `{"event":"turn.complete","turnId":"t1","usage":{"output_tokens":2}}` {
		t.Fatalf("item %s", odd.Item)
	}
	// A compaction keeps no sums; five sums are not kept.
	sum := `{"model":"A",` + counts + `}`
	if c := readHook(t, hookDoc(`{"event":"session.compact","id":"l:1","usage":{`+counts+`},"models":[`+sum+`]}`), false); strings.Contains(string(c.Item), "models") {
		t.Fatalf("compaction %s", c.Item)
	}
	if f := readHook(t, hookDoc(`{"event":"turn.complete","turnId":"t1","usage":{`+counts+`},"models":[`+strings.Repeat(sum+",", 4)+sum+`]}`), false); strings.Contains(string(f.Item), "models") {
		t.Fatalf("five sums %s", f.Item)
	}
	for doc, want := range map[string]bool{
		`{"event":"turn.complete","turnId":"t1","partial":"nested_calls","usage":{` + counts + `}}`:   true,
		`{"event":"turn.complete","turnId":"t1","partial":"` + secret + `","usage":{` + counts + `}}`: false,
		`{"event":"session.compact","id":"l:1","partial":"nested_calls","usage":{` + counts + `}}`:    false,
	} {
		if p := readHook(t, hookDoc(doc), false); strings.Contains(string(p.Item), `"partial":"nested_calls"`) != want || strings.Contains(string(p.Item), secret) {
			t.Fatalf("partial %s", p.Item)
		}
	}
	for doc, want := range map[string]bool{
		`{"event":"turn.complete","turnId":"t1","capture":"checked","usage":{` + counts + `}}`:        true,
		`{"event":"turn.complete","turnId":"t1","capture":"` + secret + `","usage":{` + counts + `}}`: false,
		`{"event":"session.compact","id":"l:1","capture":"checked","usage":{` + counts + `}}`:         false,
	} {
		if p := readHook(t, hookDoc(doc), false); strings.Contains(string(p.Item), `"capture":"checked"`) != want || strings.Contains(string(p.Item), secret) {
			t.Fatalf("capture %s", p.Item)
		}
	}
}

func TestHookLossesAndBounds(t *testing.T) {
	if _, ok := (Plugin{}).ReadUsageHook(nil, false, "n", time.Now()); ok {
		t.Fatal("an empty stdin publishes")
	}
	if _, ok := (Plugin{}).ReadUsageHook([]byte(" \n"), false, "n", time.Now()); ok {
		t.Fatal("a blank stdin publishes")
	}
	counts := `"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4`
	turn := `{"event":"turn.complete","turnId":"t1","usage":{` + counts + `}}`
	long := strings.Repeat("x", maxHookID+1)
	lost := map[string][]byte{
		"loss any":            []byte(`{"loss":"any"}`),
		"not JSON":            []byte(`{"waiter":`),
		"another type":        []byte(`[1]`),
		"no session":          []byte(`{"waiter":"w","item":` + turn + `}`),
		"no waiter":           []byte(`{"session":"s","item":` + turn + `}`),
		"a long session":      []byte(`{"waiter":"w","session":"` + long + `","item":` + turn + `}`),
		"a control character": []byte(`{"waiter":"w","session":"a\u0000b","item":` + turn + `}`),
		"a long version":      []byte(`{"waiter":"w","session":"s","harnessVersion":"` + long + `","item":` + turn + `}`),
	}
	for name, in := range lost {
		if r := readHook(t, in, false); !r.LostAny || r.Session != "" || r.Cut || r.Item != nil {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	if r := readHook(t, hookDoc(turn), true); !r.LostAny {
		t.Fatalf("over the input bound: %+v", r)
	}
	huge := strings.Repeat("9", harness.MaxReportItemBytes)
	cuts := map[string][]byte{
		"loss cut":          []byte(`{"waiter":"load-1","session":"sid-1","loss":"cut"}`),
		"no item":           []byte(`{"waiter":"load-1","session":"sid-1"}`),
		"an item not JSON":  hookDoc(`"text"`),
		"another event":     hookDoc(`{"event":"turn.step","turnId":"t1","usage":{` + counts + `}}`),
		"no turn id":        hookDoc(`{"event":"turn.complete","usage":{` + counts + `}}`),
		"no compaction id":  hookDoc(`{"event":"session.compact","usage":{` + counts + `}}`),
		"a long turn id":    hookDoc(`{"event":"turn.complete","turnId":"` + long + `","usage":{` + counts + `}}`),
		"a typed turn id":   hookDoc(`{"event":"turn.complete","turnId":7,"usage":{` + counts + `}}`),
		"no usage":          hookDoc(`{"event":"turn.complete","turnId":"t1"}`),
		"over 1 KiB":        hookDoc(`{"event":"turn.complete","turnId":"t1","usage":{"input_tokens":` + huge + `}}`),
		"an unknown loss":   []byte(`{"waiter":"load-1","session":"sid-1","loss":"other","item":` + turn + `}`),
		"a long agent id":   hookDoc(`{"event":"turn.complete","turnId":"t1","agentId":"` + long + `","usage":{` + counts + `}}`),
		"a long time":       hookDoc(`{"event":"turn.complete","turnId":"t1","at":"` + long + `","usage":{` + counts + `}}`),
		"a control turn id": hookDoc(`{"event":"turn.complete","turnId":"a\u0007","usage":{` + counts + `}}`),
	}
	for name, in := range cuts {
		if r := readHook(t, in, false); !r.Cut || r.LostAny || r.Item != nil || r.Session != "claude:sid-1" || r.Waiter != "load-1" {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	// Sums that take the item over 1 KiB are left out: the turn is then
	// one row with the model unknown, not a cut.
	var sums []string
	for _, m := range []string{"A", "B", "C", "D"} {
		sums = append(sums, `{"model":"`+strings.Repeat(m, 120)+`","input_tokens":`+strings.Repeat("1", 15)+`,"output_tokens":`+strings.Repeat("1", 15)+`,"cache_read_input_tokens":`+strings.Repeat("1", 15)+`,"cache_creation_input_tokens":`+strings.Repeat("1", 15)+`}`)
	}
	big := readHook(t, hookDoc(`{"event":"turn.complete","turnId":"t1","usage":{`+counts+`,"model":"A"},"models":[`+strings.Join(sums, ",")+`]}`), false)
	if big.Cut || big.Item == nil || strings.Contains(string(big.Item), "models") || len(big.Item) > harness.MaxReportItemBytes {
		t.Fatalf("large sums: %+v", big)
	}
}

func TestHookStatesTheHome(t *testing.T) {
	item := `{"event":"turn.complete","turnId":"t1","at":"2026-11-18T10:00:00Z","usage":{"input_tokens":1,"output_tokens":2,"model":"claude-fable-5-2"}}`
	doc := func(dir string) []byte {
		b, _ := json.Marshal(dir)
		return []byte(`{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","configDir":` + string(b) + `,"item":` + item + `}`)
	}
	for dir, want := range map[string]string{
		"/u/.claude":                            "/u/.claude",
		"":                                      "",
		"rel/.claude":                           "",
		"/u/../u/.claude":                       "/u/.claude",
		"/u/.claude/":                           "/u/.claude",
		"/" + strings.Repeat("d", maxHomeBytes): "",
	} {
		if r := readHook(t, doc(dir), false); r.Home != want || len(r.Item) == 0 {
			t.Errorf("configDir %.40q: home %q, item %s", dir, r.Home, r.Item)
		}
	}
	if r := readHook(t, hookDoc(item), false); r.Home != "" {
		t.Errorf("no configDir: home %q", r.Home)
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"CLAUDE_CONFIG_DIR": "/u/work", "HOME": "/u"}, "/u/work"},
		{map[string]string{"HOME": "/u"}, "/u/.claude"},
		{map[string]string{"CLAUDE_CONFIG_DIR": "/u/work/"}, "/u/work"},
		{map[string]string{"HOME": "/u/"}, "/u/.claude"},
		{map[string]string{"CLAUDE_CONFIG_DIR": "rel"}, ""},
		{map[string]string{}, ""},
	} {
		if got := (Plugin{}).HomeOf(env(c.env)); got != c.want {
			t.Errorf("HomeOf(%v) = %q, want %q", c.env, got, c.want)
		}
	}
}
