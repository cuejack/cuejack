package acp

import (
	"encoding/json"
	"testing"
)

func TestPlanV1(t *testing.T) {
	good := `{"entries":[{"content":"Run tests","status":"in_progress","priority":"medium","_meta":{"ignored":true}}]}`
	p, err := (Update{Kind: "plan", Raw: json.RawMessage(good)}).Plan()
	if err != nil || len(p) != 1 || p[0].Content != "Run tests" {
		t.Fatal(p, err)
	}
	p, err = (Update{Kind: "plan", Raw: json.RawMessage(`{"entries":[]}`)}).Plan()
	if err != nil || p == nil || len(p) != 0 {
		t.Fatal(p, err)
	}
	for _, raw := range []string{`{}`, `{"entries":null}`, `{"entries":{}}`, `{"entries":[null]}`, `{"entries":[{"content":"x","status":"pending"}]}`, `{"entries":[{"content":1,"status":"pending","priority":"low"}]}`, `{"entries":[{"content":"x","status":"done","priority":"low"}]}`, `{"entries":[{"content":"x","status":"pending","priority":"unknown"}]}`, `{"entries":[{"content":"x","status":"completed","priority":"high"},{}]}`} {
		if _, err := (Update{Kind: "plan", Raw: json.RawMessage(raw)}).Plan(); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
