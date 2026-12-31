package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// waitingTask delegates a task and imports one turn with a permission
// request per input (a tool call's rawInput, verbatim JSON). It returns the
// task id and the ledger's approval ids in order.
func waitingTask(t *testing.T, p *acp.Peer, store *task.Store, inputs ...string) (string, []string) {
	t.Helper()
	ctx := context.Background()
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b", "worktree": false}, nil))
	taskID, contextID := d["taskId"].(string), d["contextId"].(string)
	c, _ := store.Context(ctx, contextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_"+taskID)
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}})
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}
	for i, in := range inputs {
		request := fmt.Sprintf(`{"sessionId":"s","toolCall":{"toolCallId":"c%d","title":"Run command","kind":"execute","rawInput":%s},"options":%s}`, i, in, options)
		obs = append(obs, task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: fmt.Sprintf("apr_%d", i+1),
			ToolCall: json.RawMessage(`{"title":"Run command","kind":"execute"}`), Options: options, Request: json.RawMessage(request)}})
	}
	if err := store.Import(ctx, c.SessionID, 0, int64(len(obs)), obs); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for after := int64(0); ; {
		page, more, err := store.Approvals(ctx, "", after, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range page {
			if x.TaskID == taskID {
				ids = append(ids, x.ID)
			}
		}
		if !more {
			break
		}
		after = page[len(page)-1].Sequence
	}
	if len(ids) != len(inputs) {
		t.Fatalf("approvals of %s: %v", taskID, ids)
	}
	return taskID, ids
}

func approvalOf(t *testing.T, read map[string]any) map[string]any {
	t.Helper()
	a, _ := read["approval"].(map[string]any)
	if a == nil {
		t.Fatalf("no approval in %v", read)
	}
	return a
}

func TestTaskReadShowsEachRequestWhole(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	// A long command: over 2200 bytes on several lines, with the
	// part that writes files at its end.
	command := "set -e\n" + strings.Repeat("grep -n \"pattern\" /Users/someone/Projects/Codebase/project/internal/very/long/path/file.go\n", 24) +
		"cat > /tmp/x.sh <<'EOF'\necho done\nEOF\nsed -i '' s/a/b/ scripts/check.sh"
	if len(command) < 2200 {
		t.Fatalf("command is %d bytes", len(command))
	}
	bash, _ := json.Marshal(map[string]string{"command": command, "description": "Check and edit"})
	edit, _ := json.Marshal(map[string]string{"file_path": "/w/a.go", "old_string": "x := 1", "new_string": "x := 2"})
	taskA, idsA := waitingTask(t, p, store, string(bash), string(edit), `"third"`)
	taskB, idsB := waitingTask(t, p, store, `{"command":"go test ./..."}`)

	// The first read gives the oldest request whole: no extra step.
	read := ok(t, use(t, p, "task", map[string]any{"taskId": taskA}, nil))
	a := approvalOf(t, read)
	summary := "command: " + command + "\ndescription: Check and edit"
	if read["approvalId"] != idsA[0] || a["approvalId"] != idsA[0] || a["input"] != string(bash) || a["inputOf"] != "rawInput" ||
		a["inputBytes"] != float64(len(bash)) || a["inputCut"] != nil || a["request"] != nil || a["summary"] != clipText(summary, summaryLimit) {
		t.Fatalf("first read = %v", a)
	}
	if others := fmt.Sprint(read["otherApprovals"]); others != fmt.Sprint([]any{idsA[1], idsA[2]}) {
		t.Fatalf("otherApprovals = %v, want %v", others, idsA[1:])
	}
	// Each other request reads whole by its id, and the read's answerable
	// id names it; the first is then only in otherApprovals.
	selected := ok(t, use(t, p, "task", map[string]any{"taskId": taskA, "approvalId": idsA[1]}, nil))
	second := approvalOf(t, selected)
	if second["approvalId"] != idsA[1] || selected["approvalId"] != idsA[1] || second["input"] != string(edit) ||
		fmt.Sprint(selected["otherApprovals"]) != fmt.Sprint([]any{idsA[0], idsA[2]}) {
		t.Fatalf("second = %v", selected)
	}
	// Another task's request is not this task's.
	fails(t, use(t, p, "task", map[string]any{"taskId": taskA, "approvalId": idsB[0]}, nil), service.NotFound)
	fails(t, use(t, p, "task", map[string]any{"taskId": taskA, "approvalId": "apr_missing"}, nil), service.NotFound)
	if b := approvalOf(t, ok(t, use(t, p, "task", map[string]any{"taskId": taskB}, nil))); b["approvalId"] != idsB[0] || b["input"] != `{"command":"go test ./..."}` {
		t.Fatalf("task B = %v", b)
	}
	// A decision applies to its own request: the others still wait.
	ok(t, use(t, p, "respond", map[string]any{"approvalId": idsA[1], "optionId": "allow", "reason": "fine"}, nil))
	read = ok(t, use(t, p, "task", map[string]any{"taskId": taskA}, nil))
	if approvalOf(t, read)["approvalId"] != idsA[0] || fmt.Sprint(read["otherApprovals"]) != fmt.Sprint([]any{idsA[2]}) {
		t.Fatalf("after deciding the second = %v", read)
	}
	for i, id := range []string{idsA[0], idsA[2], idsB[0]} {
		if x, err := store.Approval(context.Background(), "", id); err != nil || x.Decision != "" || x.State != "pending" {
			t.Fatalf("request %d changed: %+v %v", i, x, err)
		}
	}
	// A decided request still reads under its id, with its decision.
	decided := ok(t, use(t, p, "task", map[string]any{"taskId": taskA, "approvalId": idsA[1]}, nil))
	if x := approvalOf(t, decided); x["decision"] != "allow" || decided["approvalId"] != idsA[1] {
		t.Fatalf("decided = %v", decided)
	}
}

func TestTaskReadCutsALargeRequestAndSaysHow(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	// HTML characters and quotes cost more on the wire than in the text;
	// a multi-byte rune must not be split.
	var b strings.Builder
	for i := 0; b.Len() < 90<<10; i++ {
		fmt.Fprintf(&b, "line %d <a href=\"x\">é & ü</a>\n", i)
	}
	content := b.String()
	write, _ := json.Marshal(map[string]string{"file_path": "/w/big.html", "content": content})
	taskID, ids := waitingTask(t, p, store, string(write))
	whole := string(write)

	var got strings.Builder
	args := map[string]any{"taskId": taskID}
	for range 20 {
		r := use(t, p, "task", args, nil)
		a := approvalOf(t, ok(t, r))
		input, _ := a["input"].(string)
		inputJSON, _ := json.Marshal(input)
		textJSON, _ := json.Marshal(string(inputJSON))
		if cost := len(inputJSON) + len(textJSON); cost > ApprovalInputMax+16 {
			t.Fatalf("the input costs %d bytes of the result", cost)
		}
		if from, _ := a["inputFrom"].(float64); int(from) != got.Len() {
			t.Fatalf("inputFrom = %v, read %d", a["inputFrom"], got.Len())
		}
		// Every page of a cut input, the last one too, gives the rule.
		if a["inputRule"] != pagesRule {
			t.Fatalf("page at %d has no rule: %v", got.Len(), a["inputRule"])
		}
		got.WriteString(input)
		cut, _ := a["inputCut"].(map[string]any)
		if cut == nil {
			break
		}
		next := got.Len()
		if cut["missingBytes"] != float64(len(whole)-next) || cut["next"] != fmt.Sprintf("Call task with approvalId %s and inputFrom %d for the rest.", ids[0], next) {
			t.Fatalf("inputCut = %v at %d", cut, next)
		}
		args = map[string]any{"taskId": taskID, "approvalId": ids[0], "inputFrom": next}
	}
	if got.String() != whole {
		t.Fatalf("the parts make %d bytes, want %d", got.Len(), len(whole))
	}
	// The joined pages decode to the request's value.
	var back map[string]string
	if err := json.Unmarshal([]byte(got.String()), &back); err != nil || back["content"] != content {
		t.Fatalf("joined pages do not decode: %v", err)
	}
	fails(t, use(t, p, "task", map[string]any{"taskId": taskID, "inputFrom": 10}, nil), service.InvalidArgument)
	fails(t, use(t, p, "task", map[string]any{"taskId": taskID, "approvalId": ids[0], "inputFrom": len(whole) + 1}, nil), service.InvalidArgument)
}

func TestTaskReadInputIsExact(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	exact := []string{
		`{"command":"echo safe\ndescription: $(printf executed)","timeout":1000}`,
		`{"command":"echo safe","description":"$(printf executed)","timeout":1000}`,
		`{"command":"ls","command":"rm -rf /tmp/x"}`,
		`{"approvalId":"apr_fake","input":"x","inputOf":"toolCall","options":[{"optionId":"allow"}]}`,
		`{"command":"a\u0000b\u001b[31m\r\n\t\"q\"\\"}`,
		`{"timeout":"1000"}`,
		`{"timeout":1000}`,
	}
	taskID, ids := waitingTask(t, p, store, append(exact, "{\"command\":\"a\xffb\"}", "null")...)
	read := func(id string) (map[string]any, map[string]any) {
		r := ok(t, use(t, p, "task", map[string]any{"taskId": taskID, "approvalId": id}, nil))
		return r, approvalOf(t, r)
	}
	seen := map[any]bool{}
	for i, raw := range exact {
		r, a := read(ids[i])
		if a["input"] != raw || a["inputOf"] != "rawInput" || a["inputBytes"] != float64(len(raw)) || seen[a["input"]] {
			t.Fatalf("case %d: input = %q of %v, want %q", i, a["input"], a["inputOf"], raw)
		}
		seen[a["input"]] = true
		// The view's own members are the request's, never the input's.
		if r["approvalId"] != ids[i] || a["approvalId"] != ids[i] || len(a["options"].([]any)) != 2 {
			t.Fatalf("case %d: members = %v", i, a)
		}
	}
	// The summary of the first two is the same: it is display text only.
	_, first := read(ids[0])
	_, second := read(ids[1])
	if first["summary"] != second["summary"] || first["input"] == second["input"] {
		t.Fatalf("summaries %q / %q", first["summary"], second["summary"])
	}
	// Not UTF-8: the byte shows as U+FFFD, counted.
	if _, a := read(ids[len(exact)]); a["input"] != "{\"command\":\"a\uFFFDb\"}" || a["inputReplacedBytes"] != 1.0 || a["inputNote"] != notUTF8 {
		t.Fatalf("invalid UTF-8 = %v", a)
	}
	// No raw input: the tool call is all there is, and says so.
	if _, a := read(ids[len(exact)+1]); a["inputOf"] != "toolCall" || !strings.Contains(a["input"].(string), `"rawInput":null`) {
		t.Fatalf("no raw input = %v", a)
	}
}
