package executor

import (
	"encoding/json"
	"strings"
	"testing"
)

// The forms that the hosted harnesses send.
func TestQuestionSummaryNamesTheQuestion(t *testing.T) {
	codex := `{"requestedSchema":{"type":"object","required":["db_choice"],"properties":{
"db_choice":{"type":"string","title":"Which database should the demo use?","description":"Database","enum":["SQLite (Recommended)","Postgres","No database","None of the above"]},
"db_choice_note":{"type":"string","title":"Additional answer or note"}}}}`
	claude := `{"requestedSchema":{"type":"object","properties":{
"question_0":{"type":"string","title":"Database","oneOf":[{"const":"SQLite","title":"SQLite"},{"const":"Postgres","title":"Postgres"},{"const":"No database","title":"No database"}]},
"question_0_custom":{"type":"string","title":"Other"}}}}`
	two := `{"requestedSchema":{"type":"object","properties":{
"a":{"type":"string","title":"First?","enum":["x","y"]},"b":{"type":"string","title":"Second?","enum":["z"]}}}}`
	long := `{"requestedSchema":{"type":"object","properties":{"a":{"type":"string","title":"Pick","enum":["` + strings.Repeat("v", 300) + `"]}}}}`
	free := `{"requestedSchema":{"type":"object","properties":{"name":{"type":"string","title":"Your name"}}}}`
	for _, c := range []struct{ name, mode, message, request, want string }{
		{"codex", "form", "Codex needs your input to continue.", codex,
			"Codex needs your input to continue. Which database should the demo use? Choices: SQLite (Recommended), Postgres, No database, None of the above."},
		{"claude", "form", "Which database should the demo use?", claude,
			"Which database should the demo use? Database. Choices: SQLite, Postgres, No database."},
		{"two questions", "form", "Two things.", two, "Two things. First? Choices: x, y. The form has more questions."},
		{"long choices", "form", "Choose.", long, "Choose. Pick."},
		{"one free field", "form", "Tell me.", free, "Tell me. Your name."},
		{"title in message", "form", "Your name", free, ""},
		{"url", "url", "Open it.", codex, ""},
		{"unreadable", "form", "Hm.", `{"requestedSchema":3}`, ""},
	} {
		if got := questionSummary(c.mode, c.message, json.RawMessage(c.request)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
