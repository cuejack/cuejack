package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// Two raw inputs that a summary shows alike.
func TestApprovalInputsReadApart(t *testing.T) {
	view := func(raw string) *approvalView {
		return newApprovalView(service.Approval{Request: json.RawMessage(`{"toolCall":{"rawInput":` + raw + `}}`)})
	}
	a := view(`{"command":"echo safe\ndescription: $(printf executed)","timeout":1000}`)
	b := view(`{"command":"echo safe","description":"$(printf executed)","timeout":1000}`)
	if a.Input == b.Input {
		t.Fatalf("different executable inputs have the same view: %q", a.Input)
	}
}

func TestApprovalSelectedIDNamesShownRequest(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	id, ids := waitingTask(t, p, store, `{"command":"first operation"}`, `{"command":"second operation"}`)
	read := ok(t, use(t, p, "task", map[string]any{"taskId": id, "approvalId": ids[1]}, nil))
	shown := approvalOf(t, read)
	if read["approvalId"] == shown["approvalId"] {
		return
	}
	ok(t, use(t, p, "respond", map[string]any{"approvalId": read["approvalId"], "optionId": "allow", "reason": "approve the shown input"}, nil))
	first, _ := store.Approval(context.Background(), "me", ids[0])
	second, _ := store.Approval(context.Background(), "me", ids[1])
	t.Fatalf("shown=%v, task approvalId=%v; first=%q, second=%q", shown["input"], read["approvalId"], first.Decision, second.Decision)
}

func TestApprovalInvalidUTF8IsShown(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	id, ids := waitingTask(t, p, store, "{\"command\":\"before\xffafter\"}")
	a := approvalOf(t, ok(t, use(t, p, "task", map[string]any{"taskId": id}, nil)))
	if a["input"] != "{\"command\":\"before\uFFFDafter\"}" || a["inputReplacedBytes"] != 1.0 || a["inputNote"] != notUTF8 ||
		a["inputBytes"] != float64(len("{\"command\":\"before\uFFFDafter\"}")) {
		t.Fatalf("input = %v", a)
	}
	ok(t, use(t, p, "respond", map[string]any{"approvalId": ids[0], "optionId": "allow", "reason": "read it"}, nil))
	if saved, _ := store.Approval(context.Background(), "me", ids[0]); saved.Decision != "allow" {
		t.Fatalf("decision = %q", saved.Decision)
	}
}

// A cut page can parse as another JSON value.
func TestPageResultSaysJoinThenDecode(t *testing.T) {
	raw := "1e" + strings.Repeat("0", 30000) + "1"
	a := &approvalView{Input: raw, InputBytes: len(raw), whole: raw}
	a.ID = "apr_probe"
	a.InputOf = "rawInput"
	v := taskView{Approval: a}
	v.fit(func(v any) int { return (Call{}).size(structured(v)) })
	if a.InputCut == nil || !json.Valid([]byte(a.Input)) {
		t.Fatal("fixture is not a complete-looking cut JSON page")
	}
	result, _ := json.Marshal(structured(v).wire())
	text := strings.ToLower(string(result))
	if !strings.Contains(text, "join") || !strings.Contains(text, "decode") {
		t.Fatal("a complete-looking JSON page has no join-then-decode rule")
	}
	// The last page says it too.
	last := &approvalView{whole: raw, InputBytes: len(raw)}
	last.from(len(raw) - 10)
	if last.InputRule != pagesRule {
		t.Fatal("the last page has no rule")
	}
}
