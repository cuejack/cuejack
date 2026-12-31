package claude

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// askCall is an AskUserQuestion call as Claude Code writes it (seen in
// transcripts), asked at 10:00.
func askCall(id, name string) string {
	return row(map[string]any{"type": "assistant", "timestamp": "2026-10-29T10:00:00Z", "message": map[string]any{"role": "assistant",
		"content": []map[string]any{{"type": "tool_use", "id": id, "name": name, "input": map[string]any{"questions": []map[string]any{
			{"question": "冷启动验收怎么做？", "header": "验收", "multiSelect": false, "options": []map[string]any{
				{"label": "开始，先不发群", "description": "d"}, {"label": "Yes, after the race suite", "description": "d"}}},
			{"question": "Which checks?", "header": "Checks", "multiSelect": true, "options": []map[string]any{
				{"label": "test, race", "description": "d"}, {"label": "ios-app", "description": "d"}}},
			{"question": "Anything else?", "header": "Else", "multiSelect": false, "options": []map[string]any{
				{"label": "No", "description": "d"}}},
		}}}}}})
}

// askResult is the result row, recorded at at, with Claude Code's own
// record of the answers.
func askResult(id, at string, record any, isError bool) string {
	return row(map[string]any{"type": "user", "timestamp": at, "toolUseResult": record,
		"message": map[string]any{"role": "user", "content": []map[string]any{
			{"type": "tool_result", "tool_use_id": id, "is_error": isError, "content": "The user answered: ..."}}}})
}

// answers is Claude Code's record: a label with a comma, a multi-select
// whose label has a comma (joined by ", " as Claude Code joins them), and
// typed text with a comma.
var answers = map[string]any{
	"questions": []any{},
	"answers": map[string]string{"冷启动验收怎么做？": "Yes, after the race suite", "Which checks?": "test, race, ios-app",
		"Anything else?": "Ship it, then rest"},
	"annotations": map[string]any{},
}

const wantAnswered = `[{"Text":"冷启动验收怎么做？","Answer":"Yes, after the race suite"},` +
	`{"Text":"Which checks?","Answer":"test, race, ios-app"},{"Text":"Anything else?","Answer":"Ship it, then rest"}]`

func questionsText(qs []harness.ConversationQuestion) string {
	b, _ := json.Marshal(qs)
	return string(b)
}

func TestQuestionCalls(t *testing.T) {
	e := newTranscriptEnv(t)
	e.write(t,
		askCall("q1", "AskUserQuestion"),
		askResult("q1", "2026-10-29T10:05:00Z", answers, false),
		askCall("q2", "AskUserQuestion"),
		askResult("q2", "2026-10-29T10:06:00Z", "User rejected tool use", true),
		strings.Replace(askCall("q3", "mcp__forms__AskUserQuestion"), `"content":[`,
			`"content":[{"type":"tool_use","id":"c1","name":"mcp__chrome-devtools__take_snapshot","input":{}},{"type":"tool_use","id":"c2","name":"Bash","input":{"command":"ls"}},`, 1),
		resultRow("q3", "ok", false),
		askCall("q4", "AskUserQuestion"),
	)
	items := tailRead(t, e).Items
	if len(items) != 6 {
		t.Fatalf("items = %q", texts(items))
	}
	if got := questionsText(items[0].Tool.Questions); got != wantAnswered || items[0].Tool.Name != "AskUserQuestion" ||
		items[0].Tool.AnsweredAt != "2026-10-29T10:05:00Z" || items[0].At != "2026-10-29T10:00:00Z" {
		t.Fatalf("answered:\n got %s %q\nwant %s", got, items[0].Tool.AnsweredAt, wantAnswered)
	}
	for _, it := range []harness.ConversationItem{items[1], items[5]} {
		qs := it.Tool.Questions
		if len(qs) != 3 || qs[0].Text != "冷启动验收怎么做？" || qs[0].Answer != "" || qs[1].Answer != "" || it.Tool.AnsweredAt != "" {
			t.Fatalf("not answered: %s %q", questionsText(qs), it.Tool.AnsweredAt)
		}
	}
	if items[1].Tool.Status != "failed" || items[5].Tool.Status != "in_progress" {
		t.Fatalf("statuses %s %s", items[1].Tool.Status, items[5].Tool.Status)
	}
	got := fmt.Sprint(items[2].Tool.Name, "|", items[3].Tool.Name, "|", items[4].Tool.Name)
	if got != "chrome-devtools · take_snapshot|Bash|forms · AskUserQuestion" {
		t.Fatalf("names %s", got)
	}
	for _, it := range items[2:5] {
		if it.Tool.Questions != nil || it.Tool.AnsweredAt != "" {
			t.Fatalf("an ordinary tool has questions: %+v", it.Tool)
		}
	}

	// A result read after its call (the call's page ended before it).
	b := newBuilder()
	b.addRow(0, parseRow(0, []byte(askCall("q5", "AskUserQuestion")), nil))
	b.attachResults(parseRow(0, []byte(askResult("q5", "2026-10-29T10:05:00Z", answers, false)), nil))
	if tool := b.items()[0].Tool; questionsText(tool.Questions) != wantAnswered || tool.AnsweredAt != "2026-10-29T10:05:00Z" {
		t.Fatalf("result after the call: %s %q", questionsText(tool.Questions), tool.AnsweredAt)
	}
	// A row with two results: its record is of neither.
	two := row(map[string]any{"type": "user", "toolUseResult": answers, "message": map[string]any{"role": "user", "content": []map[string]any{
		{"type": "tool_result", "tool_use_id": "a", "content": "x"}, {"type": "tool_result", "tool_use_id": "b", "content": "y"}}}})
	for _, x := range parseRow(0, []byte(two), nil) {
		if x.answers != nil {
			t.Fatalf("answers on a row of two results: %+v", x)
		}
	}
}
