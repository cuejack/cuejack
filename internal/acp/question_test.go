package acp_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

// An elicitation is surfaced with its id and params verbatim, also when
// they do not decode, and never answered by the client; the answer and a
// refusal go out by its id; elicitation/complete is surfaced.
func TestQuestionCarriesRequestID(t *testing.T) {
	got := make(chan acp.Inbound, 4)
	c, ra := newRaw(t, func(in acp.Inbound) error {
		if in.Question != nil || in.Completed != "" {
			got <- in
		}
		return nil
	})
	ra.send(t, `{"jsonrpc":"2.0","id":"q-1","method":"elicitation/create","params":{"sessionId":"s","mode":"form","message":"Which?","requestedSchema":{"type":"object","properties":{}}}}`)
	q := (<-got).Question
	if string(q.ID) != `"q-1"` || q.Mode != "form" || q.Message != "Which?" || !strings.Contains(string(q.Raw), "requestedSchema") {
		t.Fatalf("question = %+v", q)
	}
	if m := ra.next(t, 100*time.Millisecond); m != nil {
		t.Fatalf("client answered on its own: %v", m)
	}
	if err := c.AnswerQuestion(q.ID, acp.ElicitationResponse{Action: "accept", Content: json.RawMessage(`{"a":"b"}`)}); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ra.next(t, time.Second))
	if string(b) != `{"id":"q-1","jsonrpc":"2.0","result":{"action":"accept","content":{"a":"b"}}}` {
		t.Fatalf("answer = %s", b)
	}
	ra.send(t, `{"jsonrpc":"2.0","id":"q-2","method":"elicitation/create","params":{"mode":7}}`)
	bad := (<-got).Question
	if bad.Invalid == "" || string(bad.ID) != `"q-2"` {
		t.Fatalf("undecodable = %+v", bad)
	}
	if err := c.RefuseQuestion(bad.ID, acp.CodeInvalidParams, "no"); err != nil {
		t.Fatal(err)
	}
	if m := ra.next(t, time.Second); m["error"].(map[string]any)["code"].(float64) != acp.CodeInvalidParams {
		t.Fatalf("refusal = %v", m)
	}
	ra.send(t, `{"jsonrpc":"2.0","method":"elicitation/complete","params":{"elicitationId":"e-1"}}`)
	if in := <-got; in.Completed != "e-1" {
		t.Fatalf("complete = %+v", in)
	}
}

func TestFormRules(t *testing.T) {
	form := json.RawMessage(`{"type":"object","required":["color"],"properties":{
"color":{"type":"string","title":"Color","oneOf":[{"const":"red","title":"Red"},{"const":"blue","title":"Blue"}]},
"tags":{"type":"array","items":{"anyOf":[{"const":"a","title":"A"},{"const":"b","title":"B"}]},"maxItems":1},
"n":{"type":"integer","minimum":1},
"mail":{"type":"string","format":"email"},
"code":{"type":"string","pattern":"(?<=x)y"},
"token":{"type":"string","_meta":{"codex":{"isSecret":true}}}}}`)
	f, err := acp.ParseForm(form)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range f.Fields {
		names = append(names, x.Name)
	}
	if strings.Join(names, ",") != "color,tags,n,mail,code,token" || strings.Join(f.Secret(), ",") != "token" {
		t.Fatalf("fields = %v secret = %v", names, f.Secret())
	}
	if h := f.Field("code").Hint(); !strings.Contains(h, "not checked by Cuejack: pattern") {
		t.Fatalf("hint = %s", h)
	}
	for content, want := range map[string]string{
		`{"color":"red","tags":["a"],"n":2,"mail":"a@b.c","code":"anything","token":"t"}`: "",
		`{"tags":["a"]}`:                   `field "color": give a value`,
		`{"color":"green"}`:                `"green" is not a choice`,
		`{"color":"red","tags":["a","b"]}`: "at most 1 items",
		`{"color":"red","n":1.5}`:          "give a whole number",
		`{"color":"red","n":0}`:            "at least 1",
		`{"color":"red","mail":"x"}`:       "email address",
		`{"color":"red","other":1}`:        `field "other" is not in the form`,
		`["red"]`:                          "content must be an object",
	} {
		err := f.Validate(json.RawMessage(content))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", content, err, want)
		}
	}
	for schema, want := range map[string]string{
		`{"type":"object","properties":{"a":{"type":"object","properties":{}}}}`:          "nested object",
		`{"type":"object","properties":{"a":{"type":"array","items":{"type":"object"}}}}`: "lists of strings",
		`{"type":"object","properties":{"a":{"type":"null"}}}`:                            `type "null"`,
		`{"type":"object"}`: "properties are not an object",
		`{"type":"object","properties":{"a":{"type":"string"}},"required":["b"]}`: `required field "b"`,
	} {
		if _, err := acp.ParseForm(json.RawMessage(schema)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", schema, err, want)
		}
	}
	secret, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"pin":{"type":"string","enum":["1234"],"_meta":{"codex":{"isSecret":true}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := secret.Validate(json.RawMessage(`{"pin":"9999"}`)); err == nil || strings.Contains(err.Error(), "9999") {
		t.Fatalf("a secret value in an error: %v", err)
	}
}

// The client advertises form and URL elicitation.
func TestAdvertisedCapabilities(t *testing.T) {
	b, _ := json.Marshal(acp.Advertised())
	if !strings.Contains(string(b), `"elicitation":{"form":{},"url":{}}`) {
		t.Fatalf("capabilities = %s", b)
	}
}

// null is no value of any field type, nor an item of a list.
func TestFormRejectsNull(t *testing.T) {
	for _, typ := range []string{"string", "number", "integer", "boolean", "array"} {
		items := ""
		if typ == "array" {
			items = `,"items":{"type":"string"}`
		}
		f, err := acp.ParseForm(json.RawMessage(`{"type":"object","required":["x"],"properties":{"x":{"type":"` + typ + `"` + items + `}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Validate(json.RawMessage(`{"x":null}`)); err == nil {
			t.Errorf("%s accepts null", typ)
		}
	}
	f, _ := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"x":{"type":"array","items":{"type":"string"}}}}`))
	for _, bad := range []string{`{"x":[null]}`, `{"x":["a",1]}`} {
		if err := f.Validate(json.RawMessage(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// A keyword the form check does not read is named as not checked, never
// dropped.
func TestUnknownKeywordsAreNamed(t *testing.T) {
	f, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"x":{"type":"number","multipleOf":2},
"y":{"type":"array","items":{"type":"string","maxLength":3},"uniqueItems":true},"z":{"type":"string","title":"Z","default":"a"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if h := f.Field("x").Hint(); !strings.Contains(h, "not checked by Cuejack: keyword multipleOf") {
		t.Fatalf("x hint = %s", h)
	}
	if h := f.Field("y").Hint(); !strings.Contains(h, "keyword uniqueItems") || !strings.Contains(h, "keyword items.maxLength") {
		t.Fatalf("y hint = %s", h)
	}
	if h := f.Field("z").Hint(); strings.Contains(h, "not checked") {
		t.Fatalf("z hint = %s", h)
	}
}

// Which keywords are checked depends on the field's type: anyOf on a
// string, a pattern on a number are named as not checked.
func TestCheckedKeywordsByType(t *testing.T) {
	f, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"s":{"type":"string","anyOf":[{"const":"red"}]},
"n":{"type":"number","pattern":"^1$","minimum":0},"a":{"type":"array","items":{"type":"string","oneOf":[{"const":"x"}]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"s": "keyword anyOf", "n": "keyword pattern", "a": "keyword items.oneOf"} {
		if h := f.Field(name).Hint(); !strings.Contains(h, "not checked by Cuejack: "+want) {
			t.Errorf("%s hint = %s", name, h)
		}
	}
	if h := f.Field("n").Hint(); strings.Contains(h, "minimum") {
		t.Errorf("a checked minimum is named: %s", h)
	}
}

func TestSecretMarkInAnyNamespace(t *testing.T) {
	for meta, want := range map[string]bool{
		`{"codex":{"isSecret":true}}`:                       true,
		`{"an-agent":{"isSecret":true}}`:                    true,
		`{"a":{"isSecret":false},"b":{"isSecret":true}}`:    true,
		`{"an-agent":{"isSecret":false}}`:                   false,
		`{"an-agent":{"isSecret":null}}`:                    false,
		`{"an-agent":{"other":true},"flag":true,"list":[]}`: false,
		// The key in any case, as encoding/json read it.
		`{"codex":{"IsSecret":true}}`:                  true,
		`{"codex":{"ISSECRET":true}}`:                  true,
		`{"codex":{"isSecret":false,"IsSecret":true}}`: true,
		`{"codex":{"IsSecret":true,"isSecret":false}}`: true,
		`{"codex":{"IsSecret":false}}`:                 false,
	} {
		f, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"token":{"type":"string","_meta":` + meta + `}}}`))
		if err != nil {
			t.Fatalf("%s: %v", meta, err)
		}
		if got := len(f.Secret()) == 1; got != want {
			t.Errorf("%s: secret %v, want %v", meta, got, want)
		}
	}
	for _, meta := range []string{`{"an-agent":{"isSecret":"yes"}}`, `{"an-agent":{"isSecret":1}}`} {
		_, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"token":{"type":"string","_meta":` + meta + `}}}`))
		if err == nil || !strings.Contains(err.Error(), "_meta.an-agent.isSecret is not a boolean") {
			t.Errorf("%s: %v", meta, err)
		}
	}
}

// A refused field is typed, and its problem never quotes a secret value.
func TestFieldErrorIsTyped(t *testing.T) {
	t.Parallel()
	f, err := acp.ParseForm(json.RawMessage(`{"type":"object","required":["port"],"properties":{"port":{"type":"integer","minimum":1024,"maximum":10000000},"n":{"type":"number"},"k":{"type":"string","format":"password","maxLength":3}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for content, want := range map[string]acp.FieldError{
		`{"port":80}`:                 {Field: "port", Problem: "give at least 1024"},
		`{"port":10000001}`:           {Field: "port", Problem: "give at most 10000000"},
		`{"port":"80"}`:               {Field: "port", Problem: "give a whole number"},
		`{"port":2000,"n":"x"}`:       {Field: "n", Problem: "give a number"},
		`{"n":1}`:                     {Field: "port", Problem: "give a value"},
		`{"port":2000,"k":"hunter2"}`: {Field: "k", Problem: "give at most 3 characters"},
	} {
		var got *acp.FieldError
		if err := f.Validate(json.RawMessage(content)); !errors.As(err, &got) || *got != want {
			t.Errorf("%s: %v, want %v", content, err, want)
		}
	}
}

// Only a default that the field takes is kept, and none of a secret field.
func TestFormDefaults(t *testing.T) {
	t.Parallel()
	for schema, want := range map[string]string{
		`{"type":"string","default":"main"}`:                                           `"main"`,
		`{"type":"string","default":5}`:                                                "",
		`{"type":"string","default":null}`:                                             "",
		`{"type":"string","enum":["a","b"],"default":"b"}`:                             `"b"`,
		`{"type":"string","enum":["a","b"],"default":"c"}`:                             "",
		`{"type":"string","maxLength":2,"default":"abc"}`:                              "",
		`{"type":"string","format":"date","default":"tomorrow"}`:                       "",
		`{"type":"string","format":"password","default":"x"}`:                          "",
		`{"type":"boolean","default":false}`:                                           "false",
		`{"type":"boolean","default":"false"}`:                                         "",
		`{"type":"integer","maximum":3,"default":3}`:                                   "3",
		`{"type":"integer","maximum":3,"default":4}`:                                   "",
		`{"type":"integer","default":1.5}`:                                             "",
		`{"type":"array","items":{"enum":["a","b"]},"default":["b"]}`:                  `["b"]`,
		`{"type":"array","items":{"enum":["a","b"]},"default":["c"]}`:                  "",
		`{"type":"array","items":{"enum":["a","b"]},"maxItems":1,"default":["a","b"]}`: "",
	} {
		f, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{"x":` + schema + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := string(f.Field("x").Default); got != want {
			t.Errorf("%s: default %s, want %s", schema, got, want)
		}
	}
}

func TestNamedSecret(t *testing.T) {
	t.Parallel()
	named := func(name, schema string) bool {
		t.Helper()
		b, _ := json.Marshal(name)
		f, err := acp.ParseForm(json.RawMessage(`{"type":"object","properties":{` + string(b) + `:` + schema + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		return f.Fields[0].NamedSecret
	}
	for _, name := range []string{"password", "db_password", "API key", "apiKey", "OPENAI_API_KEY", "APIKey", "GitHub token", "Password for build-bot", "数据库密码", "verification code"} {
		if !named(name, `{"type":"string"}`) {
			t.Errorf("%q is not named like a secret", name)
		}
	}
	for _, name := range []string{"key", "Primary key", "keyboard", "Token limit", "secret_name", "passwordPolicy", "Tokens", "tokenizer", "Code", "分支"} {
		if named(name, `{"type":"string"}`) {
			t.Errorf("%q is named like a secret", name)
		}
	}
	if !named("x", `{"type":"string","title":"API key"}`) {
		t.Error("the title does not count")
	}
	for _, schema := range []string{`{"type":"string","format":"password"}`, `{"type":"boolean"}`, `{"type":"string","enum":["old","new"]}`} {
		if named("password", schema) {
			t.Errorf("%s warns", schema)
		}
	}
}
