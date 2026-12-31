package claude

import (
	"encoding/json"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// displayName is a tool's name to show: an MCP tool mcp__<server>__<tool> is
// "<server> · <tool>"; any other name stays.
func displayName(name string) string {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return name
	}
	server, tool, ok := strings.Cut(rest, "__")
	if !ok || server == "" || tool == "" {
		return name
	}
	return server + " · " + tool
}

// askAnswers are the answers Claude Code records on the result's row
// (toolUseResult), by question text: the labels chosen (a multi-select's
// joined by ", ") or the text typed, kept as recorded.
type askAnswers struct {
	Answers map[string]string `json:"answers"`
}

// answersOf reads the answers a row's toolUseResult records, nil when it
// records none.
func answersOf(raw json.RawMessage) map[string]string {
	var a askAnswers
	if len(raw) == 0 || json.Unmarshal(raw, &a) != nil {
		return nil
	}
	return a.Answers
}

// ask sets a tool's questions when x is a call of the built-in question
// tool, by its name: each question with its answer as Claude Code
// recorded it (answers, read from the result row at at), and the time of
// that row when any question has an answer.
func ask(t *harness.ConversationTool, x block, answers map[string]string, at string) {
	t.Questions, t.AnsweredAt = nil, ""
	if x.name != toolAskUser {
		return
	}
	var in askInput
	if json.Unmarshal(x.input, &in) != nil || len(in.Questions) == 0 {
		return
	}
	for _, q := range in.Questions {
		a := answers[q.Question]
		t.Questions = append(t.Questions, harness.ConversationQuestion{Text: q.Question, Answer: a})
		if a != "" {
			t.AnsweredAt = at
		}
	}
}
