package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
)

// A cursor reads back for its own originator only, with its history
// epoch, and never with another form.
func TestCursor(t *testing.T) {
	c := events.Cursor("joined:h1", "hep_1", 42)
	if epoch, seq, ok := events.ParseCursor("joined:h1", c); !ok || seq != 42 || epoch != "hep_1" {
		t.Fatalf("own cursor: %q %d %v", epoch, seq, ok)
	}
	if epoch, _, ok := events.ParseCursor("joined:h1", events.Cursor("joined:h1", "hep_2", 42)); !ok || epoch != "hep_2" {
		t.Fatalf("another history reads as its own epoch, for the ledger to judge: %q %v", epoch, ok)
	}
	for _, bad := range []string{events.Cursor("joined:h2", "hep_1", 42), "", "42", strings.Replace(c, ".42", ".-1", 1),
		strings.Replace(c, ".42", ".042", 1), strings.Replace(c, ".42", ".4x", 1), c + ".1", strings.Replace(c, ".hep_1.", "..", 1)} {
		if _, _, ok := events.ParseCursor("joined:h1", bad); ok {
			t.Errorf("%q read as a cursor", bad)
		}
	}
}

// A request is one JSON document with no member twice, at any depth.
func TestUnambiguous(t *testing.T) {
	for _, good := range []string{`{}`, `{"a":1,"b":{"a":2},"c":[{"a":1},{"a":2}]}`, ` {"cursor":null} `} {
		if err := events.Unambiguous(json.RawMessage(good)); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for _, bad := range []string{`{"cursor":null,"cursor":"x"}`, `{"arguments":{"handle":"a","handle":"b"}}`,
		`{"a":[{"k":1,"k":2}]}`, `{} {}`, `{"a":1}x`, `{"a":`} {
		if err := events.Unambiguous(json.RawMessage(bad)); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

// The event's arguments by shape: a joined handle's are
// {handle} and nothing else; an explicit originator's are none.
func TestShapeArguments(t *testing.T) {
	joined, plain := events.Shape{Handle: true}, events.Shape{}
	if a, canonical, err := joined.ParseArguments(json.RawMessage(`{"handle":"h"}`)); err != nil || a.Handle != "h" || canonical != `{"handle":"h"}` {
		t.Fatalf("joined: %+v %q %v", a, canonical, err)
	}
	for _, bad := range []string{``, `null`, `{}`, `{"handle":""}`, `{"handle":"h","x":1}`, `[]`} {
		if _, _, err := joined.ParseArguments(json.RawMessage(bad)); err == nil {
			t.Errorf("joined took %q", bad)
		}
	}
	for _, good := range []string{``, `null`, `{}`} {
		if _, _, err := plain.ParseArguments(json.RawMessage(good)); err != nil {
			t.Errorf("plain refused %q: %v", good, err)
		}
	}
	for _, bad := range []string{`{"handle":"h"}`, `[]`, `1`} {
		if _, _, err := plain.ParseArguments(json.RawMessage(bad)); err == nil {
			t.Errorf("plain took %q", bad)
		}
	}
	def := plain.Definitions()[0]
	if _, has := def["inputSchema"].(map[string]any)["required"]; has || def["name"] != events.EventName {
		t.Fatalf("plain definition: %v", def)
	}
}

// The terminated envelope: signed as an event, with the control id it is
// given (msg_terminated_ and 32 hex digits; anything else is refused),
// Forbidden and why; its answer counts as a push's.
func TestTerminate(t *testing.T) {
	var got []byte
	var header http.Header
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		header = r.Header.Clone()
		w.WriteHeader(status)
	}))
	defer srv.Close()
	target, _ := json.Marshal(map[string]string{"url": "https://example.com/cb", "secret": secret})
	w := events.NewWebhook(via(t, srv))
	sub := events.Subscription{ID: "sub_1", Handle: "h", Target: target}
	const id = "msg_terminated_0123456789abcdef0123456789abcdef"
	if err := w.Terminate(context.Background(), sub, "msg_1", "x"); !errors.Is(err, harness.ErrRejected) {
		t.Fatalf("an event's id for a control body: %v", err)
	}
	if err := w.Terminate(context.Background(), sub, id, "the handle ended"); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Type  string `json:"type"`
		Error struct {
			Code int               `json:"code"`
			Data map[string]string `json:"data"`
		} `json:"error"`
	}
	if json.Unmarshal(got, &body) != nil || body.Type != "terminated" || body.Error.Code != events.CodeForbidden || body.Error.Data["reason"] != "the handle ended" {
		t.Fatalf("body %s", got)
	}
	if header.Get("webhook-signature") == "" || header.Get("webhook-id") != id || header.Get("X-MCP-Subscription-Id") != "sub_1" {
		t.Fatalf("headers %v", header)
	}
	status = http.StatusGone
	if err := w.Terminate(context.Background(), sub, id, "x"); !errors.Is(err, harness.ErrRejected) {
		t.Fatalf("410: %v", err)
	}
}
