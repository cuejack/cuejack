package acp_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
)

func parsed(t *testing.T, properties, required string) acp.Form {
	t.Helper()
	f, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{` + properties + `},"required":[` + required + `]}`))
	if err != nil {
		t.Fatal(properties, err)
	}
	return f
}

// shown is a control in a few words: kind, label, limits, choices, default.
func shown(c acp.Control) string {
	s := c.Kind
	add := func(mark, v string) {
		if v != "" {
			s += mark + v
		}
	}
	add(" ", c.Label)
	if c.Required {
		s += "*"
	}
	add(" | ", c.Limits)
	for i, o := range c.Choices {
		add(map[bool]string{true: " [", false: ","}[i == 0], o.Label)
	}
	if len(c.Choices) > 0 {
		s += "]"
	}
	if c.Text != nil {
		s += " =" + *c.Text
	}
	if c.Picks != nil {
		b, _ := json.Marshal(c.Picks)
		s += " =" + string(b)
	}
	return s
}

// What a field shows, and what an untouched, a cleared and a filled control
// sends; "!" starts a refusal.
func TestFormControls(t *testing.T) {
	t.Parallel()
	const pair = `"b":{"type":"boolean"}`
	for _, c := range []struct {
		name, field, required, shows string
		sends                        map[string]string // inputs of position 0 -> content
	}{
		{"text", `"x":{"type":"string","title":"Name","minLength":3,"maxLength":10,"default":"main"}`, "", "text Name | 3 to 10 characters =main", map[string]string{
			``: `{"x":"main"}`, `"text":""`: `{}`, `"text":" a <b>\n"`: `{"x":" a \u003cb\u003e\n"}`, `"text":"   "`: `{"x":"   "}`, `"text":"ab"`: "!give at least 3 characters", `"picks":[0]`: "!give text"}},
		{"inherited names", `"__proto__":{"type":"array","items":{"enum":["a","b"]}}`, "", "several __proto__ [a,b]", map[string]string{``: `{}`, `"picks":[1]`: `{"__proto__":["b"]}`}},
		{"a method's name", `"constructor":{"type":"string"}`, "", "text constructor", map[string]string{``: `{}`, `"text":"x"`: `{"constructor":"x"}`}},
		{"a large integer", `"x":{"type":"integer","minimum":9007199254740993,"maximum":9007199254740993,"default":9007199254740993}`, "", "number x | 9007199254740993 =9007199254740993", map[string]string{
			``: `{"x":9007199254740993}`, `"text":"9007199254740992"`: "!give at least 9007199254740993", `"text":" 9007199254740993 "`: `{"x":9007199254740993}`}},
		{"a default above the limit", `"x":{"type":"integer","maximum":9007199254740992,"default":9007199254740993}`, "", "number x | At most 9007199254740992", map[string]string{``: `{}`}},
		{"a small number", `"x":{"type":"number","default":1e-7}`, "", "number x =1e-7", map[string]string{``: `{"x":1e-7}`, `"text":"0x10"`: "!give a number", `"text":"1e999999999"`: "!give a number", `"text":"5\"}"`: "!give a number"}},
		{"many digits", `"x":{"type":"integer"}`, "", "number x | A whole number", map[string]string{
			`"text":"100000000000000000000000000000000000001"`:         `{"x":100000000000000000000000000000000000001}`,
			`"text":"12345678901234567890123456789012345678901234567"`: `{"x":12345678901234567890123456789012345678901234567}`,
			`"text":"1.5"`: "!give a whole number", `"text":""`: `{}`}},
		{"an empty choice", `"x":{"type":"string","enum":["","none"]}`, `"x"`, "one x* [(empty),none]", map[string]string{``: "!give a value", `"picks":[0]`: `{"x":""}`, `"picks":[]`: "!give a value", `"picks":[0,1]`: "!pick one", `"picks":[2]`: "!pick from the choices", `"text":"none"`: "!pick from the choices"}},
		{"an optional choice", `"x":{"type":"string","enum":["a","b"],"default":"b"}`, "", "one x [a,b] =[1]", map[string]string{``: `{"x":"b"}`, `"picks":[]`: `{}`}},
		{"yes or no", `"x":{"type":"boolean","default":false}`, "", "yesno x [Yes,No] =[1]", map[string]string{``: `{"x":false}`, `"picks":[]`: `{}`, `"picks":[0]`: `{"x":true}`}},
		{"no default", `"x":{"type":"boolean"}`, `"x"`, "yesno x* [Yes,No]", map[string]string{``: "!give a value"}},
		{"any or none", `"x":{"type":"array","minItems":0,"items":{"enum":["a","b"]}}`, `"x"`, "several x* | Pick any, or none [a,b]", map[string]string{``: `{"x":[]}`, `"picks":[]`: `{"x":[]}`, `"picks":[1,0]`: `{"x":["a","b"]}`, `"picks":[1,1]`: "!pick from the choices"}},
		{"none at all", `"x":{"type":"array","maxItems":0,"items":{"enum":["a"]}}`, "", "several x | Pick at most 0 [a]", map[string]string{``: `{}`, `"picks":[]`: `{"x":[]}`, `"picks":[0]`: "!give at most 0 items"}},
		{"at least one", `"x":{"type":"array","minItems":1,"items":{"enum":["a","b"]},"default":["b"]}`, "", "several x | Pick at least 1 [a,b] =[1]", map[string]string{``: `{"x":["b"]}`, `"picks":[]`: `{}`}},
		{"a repeated default", `"x":{"type":"array","items":{"enum":["a","b"]},"default":["b","b"]}`, "", "several x [a,b]", map[string]string{``: `{}`}},
		{"a free list", `"x":{"type":"array","items":{"type":"string"},"default":["a, b","c"]}`, "", "list x | One item on each line =a, b\nc", map[string]string{``: `{"x":["a, b","c"]}`, `"text":"p\n\n q"`: `{"x":["p"," q"]}`, `"text":""`: `{"x":[]}`}},
		{"a list with pasted lines", `"x":{"type":"array","items":{"type":"string"},"default":[" a ","b"]}`, "", "list x | One item on each line = a \nb", map[string]string{``: `{"x":[" a ","b"]}`, `"text":" dog \r\ncat\r\n\r\n\tcow\r\n"`: `{"x":[" dog ","cat","\tcow"]}`, `"text":"dog\r\ncat\nowl"`: `{"x":["dog","cat","owl"]}`, `"text":"\r\n"`: `{"x":[]}`}},
		{"a default with CRLF", `"x":{"type":"array","items":{"type":"string"},"default":["a\r","b"]}`, "", "list x | One item on each line", map[string]string{``: `{}`}},
		{"a list that may be empty", `"x":{"type":"array","items":{"type":"string"}}`, `"x"`, "list x* | One item on each line, or none", map[string]string{``: `{"x":[]}`, `"text":""`: `{"x":[]}`, `"text":"\n"`: `{"x":[]}`, `"text":"a"`: `{"x":["a"]}`}},
		{"a list of nothing", `"x":{"type":"array","maxItems":0,"items":{"type":"string"}}`, `"x"`, "list x* | One item on each line, at most 0 items", map[string]string{``: `{"x":[]}`, `"text":"a"`: "!give at most 0 items"}},
		{"a list with a default, cleared", `"x":{"type":"array","items":{"type":"string"},"default":["a"]}`, `"x"`, "list x* | One item on each line, or none =a", map[string]string{``: `{"x":["a"]}`, `"text":""`: `{"x":[]}`}},
		{"a list that may not be empty", `"x":{"type":"array","minItems":1,"items":{"type":"string"}}`, `"x"`, "list x* | One item on each line, at least 1 items", map[string]string{``: "!give a value", `"text":""`: "!give a value"}},
		{"a list with an empty item", `"x":{"type":"array","items":{"type":"string"},"default":["a","","b"]}`, "", "list x | One item on each line", map[string]string{``: `{}`}},
		{"a list as long by chance", `"x":{"type":"array","items":{"type":"string"},"default":["a\nb",""]}`, "", "list x | One item on each line", map[string]string{``: `{}`}},
		{"choices in another order", `"x":{"type":"array","items":{"enum":["a","b"]},"default":["b","a"]}`, "", "several x [a,b]", map[string]string{``: `{}`}},
		{"a constraint that is not checked", `"x":{"type":"integer","maximum":100,"multipleOf":5,"default":7}`, "", "number x | At most 100. Not checked by Cuejack: multipleOf 5", map[string]string{``: `{}`, `"text":"10"`: `{"x":10}`}},
		{"items that are not checked", `"x":{"type":"array","items":{"type":"string","pattern":"^a"},"default":["b"]}`, "", "list x | One item on each line. Not checked by Cuejack: items.pattern ^a", map[string]string{``: `{}`}},
		{"a list no box shows", `"x":{"type":"array","items":{"type":"string"},"default":["a\nb"]}`, "", "list x | One item on each line", map[string]string{``: `{}`}},
		{"the year 0", `"x":{"type":"string","format":"date","default":"0000-01-01"}`, "", "date x", map[string]string{``: `{}`, `"text":" "`: "!give a date as YYYY-MM-DD"}},
		{"a leap day", `"x":{"type":"string","format":"date","default":"2028-02-29"}`, "", "date x =2028-02-29", map[string]string{``: `{"x":"2028-02-29"}`}},
		{"text no box shows", `"x":{"type":"string","default":"a\r\nb"}`, "", "text x", map[string]string{``: `{}`}},
		{"text that turns", `"x":{"type":"string","default":"a\u202eb"}`, "", "text x", map[string]string{``: `{}`}},
		{"a secret", `"x":{"type":"integer","_meta":{"codex":{"isSecret":true}},"default":5}`, "", "secret x", map[string]string{``: `{}`, `"text":"42"`: `{"x":42}`, `"text":"hunter2"`: "!give a whole number"}},
		{"equal titles", `"x":{"type":"string","oneOf":[{"const":"skip","title":"OK"},{"const":"go","title":"OK\u200b"},{"const":"no","title":"No"}]}`, "", `one x [OK ("skip"),OK` + "\u200b" + ` ("go"),No]`, map[string]string{`"picks":[1]`: `{"x":"go"}`}},
		{"spaces", `"x":{"type":"string","enum":["a","a "]}`, "", `one x [a,"a "]`, map[string]string{`"picks":[1]`: `{"x":"a "}`}},
		{"one letter in two ways", `"x":{"type":"string","enum":["\u00e9","e\u0301"]}`, "", "one x [\u00e9,e\u0301 (\"e\\u0301\")]", map[string]string{`"picks":[0]`: "{\"x\":\"\u00e9\"}", `"picks":[1]`: "{\"x\":\"e\u0301\"}"}},
	} {
		// A second field, so that the first has its label.
		f := parsed(t, c.field+","+pair, c.required)
		list, err := f.Controls()
		if err != nil || len(list) != 2 {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := shown(list[0]); got != c.shows {
			t.Errorf("%s: shows %q, want %q", c.name, got, c.shows)
		}
		for input, want := range c.sends {
			var in []acp.Input
			if input != "" {
				if err := json.Unmarshal([]byte(`[{"at":0,`+input+`}]`), &in); err != nil {
					t.Fatal(c.name, err)
				}
			}
			got, err := f.Answer(in)
			var refused *acp.FieldError
			if problem, bad := strings.CutPrefix(want, "!"); bad {
				if !errors.As(err, &refused) || refused.Problem != problem || f.Position(refused.Field) != 0 {
					t.Errorf("%s: %s refused as %v, want %q", c.name, input, err, problem)
				}
			} else if err != nil || string(got) != want {
				t.Errorf("%s: %s sends %s %v, want %s", c.name, input, got, err, want)
			}
		}
	}
}

// A position is one integer, given once: nothing else becomes position 0.
func TestInputIsStrict(t *testing.T) {
	t.Parallel()
	for raw, good := range map[string]bool{
		`{"at":0,"text":""}`: true, `{"picks":[],"at":1}`: true, `{"at":1,"picks":[0,2]}`: true,
		`{"text":"x"}`: false, `{"at":null,"text":"x"}`: false, `{"at":"0","text":"x"}`: false, `{"at":0.5,"text":"x"}`: false,
		`{"at":0,"at":1,"text":"x"}`: false, `{"at":0,"At":1,"text":"x"}`: false, `{"At":0,"text":"x"}`: false, `{"at":0,"text":"x","text":"y"}`: false,
		`{"at":0,"picks":[null]}`: false, `{"at":0,"picks":["1"]}`: false, `{"at":0,"picks":null}`: false, `{"at":0,"text":null}`: false,
		`{"at":0}`: false, `{"at":0,"text":"x","picks":[0]}`: false, `{"at":0,"text":"x","more":1}`: false, `null`: false, `[]`: false,
	} {
		in := []acp.Input{{At: 7}}
		if err := json.Unmarshal([]byte("["+raw+"]"), &in); (err == nil) != good || !good && !errors.Is(err, acp.ErrInput) {
			t.Errorf("%s: %+v %v", raw, in, err)
		}
	}
}

// Fields that have one name for a reader of Unicode text are two positions.
func TestControlsByPosition(t *testing.T) {
	t.Parallel()
	f := parsed(t, `"\u00e9":{"type":"string"},"e\u0301":{"type":"string"},"n":{"type":"string","title":"n"},"m":{"type":"string","title":"n"}`, "")
	list, err := f.Controls()
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, c := range list {
		labels = append(labels, c.Label)
	}
	if got := strings.Join(labels, "|"); got != "\u00e9|e\u0301 (\"e\\u0301\")|n (\"n\")|n (\"m\")" {
		t.Errorf("labels %q", got)
	}
	one := "1"
	got, err := f.Answer([]acp.Input{{At: 1, Text: &one}})
	if err != nil || string(got) != "{\"e\u0301\":\"1\"}" {
		t.Errorf("%s %v", got, err)
	}
	for _, in := range [][]acp.Input{{{At: 4, Text: &one}}, {{At: -1, Text: &one}}, {{At: 0}}, {{At: 0, Text: &one, Picks: []int{}}}, {{At: 0, Text: &one}, {At: 0, Text: &one}}} {
		if got, err := f.Answer(in); err == nil {
			t.Errorf("%+v gives %s", in, got)
		}
	}
	// A lone field without a title: the question is its label.
	if list, _ := parsed(t, `"x":{"type":"string"}`, "").Controls(); list[0].Label != "" {
		t.Errorf("label %q", list[0].Label)
	}
	if got, err := parsed(t, "", "").Answer([]acp.Input{}); err != nil || string(got) != "{}" {
		t.Errorf("no fields: %s %v", got, err)
	}
}

// A recorded answer in words: by label, as recorded, a secret as its mark.
func TestAnsweredInWords(t *testing.T) {
	t.Parallel()
	f := parsed(t, `"\u00e9":{"type":"string"},"e\u0301":{"type":"string","format":"password"},"n":{"type":"number"},"o":{"type":"string","title":"One","oneOf":[{"const":"a","title":"A"},{"const":"b","title":"B"}]},"s":{"type":"array","items":{"anyOf":[{"const":"a","title":"A"},{"const":"b","title":"B"}]}},"l":{"type":"array","items":{"type":"string"}},"z":{"type":"array","items":{"enum":["a"]}},"y":{"type":"boolean"},"u":{"type":"string"}`, "")
	var got []string
	for _, a := range f.Answered(json.RawMessage("{\"\u00e9\":\"x\\ny\",\"e\u0301\":\"[secret]\",\"n\":1e-07,\"o\":\"b\",\"s\":[\"a\",\"b\"],\"l\":[\"p, q\",\"r\"],\"z\":[],\"y\":false}")) {
		got = append(got, a.Label+"="+a.Text)
	}
	if want := "\u00e9=x\ny|e\u0301 (\"e\\u0301\")=[secret]|n=1e-07|One=B|s=A, B|l=p, q\nr|z=None|y=No"; strings.Join(got, "|") != want {
		t.Errorf("%q, want %q", strings.Join(got, "|"), want)
	}
	// A form that controls cannot show has its field names.
	f = parsed(t, `"x":{"type":"string","enum":["a","a"]},"y":{"type":"boolean"}`, "")
	if got := f.Answered(json.RawMessage(`{"x":"a","y":true}`)); len(got) != 2 || got[0] != (acp.Answered{Label: "x", Text: "a"}) || got[1].Text != "true" {
		t.Errorf("%+v", got)
	}
}

// A form that controls would bend is not shown.
func TestFormNotShown(t *testing.T) {
	t.Parallel()
	const secret = `,"_meta":{"codex":{"isSecret":true}}`
	for _, field := range []string{
		`{"type":"string","enum":["a"]` + secret + `}`,
		`{"type":"array","items":{"enum":["a"]}` + secret + `}`,
		`{"type":"array","items":{"type":"string"}` + secret + `}`,
		`{"type":"boolean"` + secret + `}`,
		`{"type":"string","enum":["a","a"]}`,
		`{"type":"array","items":{"anyOf":[{"const":"a","title":"A"},{"const":"a","title":"B"}]}}`,
	} {
		f := parsed(t, `"x":`+field, "")
		if list, err := f.Controls(); !errors.Is(err, acp.ErrNotShown) || list != nil {
			t.Errorf("%s: %v %v", field, list, err)
		}
		if _, err := f.Answer([]acp.Input{}); !errors.Is(err, acp.ErrNotShown) {
			t.Errorf("%s: answered: %v", field, err)
		}
	}
}
