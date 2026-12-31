package executor

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/acp"
)

// Bounds of a question summary's choice list: more or longer choices are
// read with the task.
const (
	summaryChoices    = 8
	summaryChoiceText = 200
	summaryMax        = 1024
)

// questionSummary is a form question's notice summary. An adapter's message
// can be generic ("Codex needs your input to continue."), so the notice says
// what is asked without a task read.
func questionSummary(mode, message string, request json.RawMessage) string {
	if mode != "form" {
		return ""
	}
	var req struct {
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}
	if json.Unmarshal(request, &req) != nil {
		return ""
	}
	form, err := acp.ParseForm(req.RequestedSchema)
	if err != nil {
		return ""
	}
	var field *acp.Field
	asked := 0
	for i := range form.Fields {
		if len(form.Fields[i].Choices) > 0 {
			asked++
			if field == nil {
				field = &form.Fields[i]
			}
		}
	}
	if field == nil && len(form.Fields) == 1 {
		field = &form.Fields[0]
	}
	if field == nil {
		return ""
	}
	parts := []string{strings.TrimSpace(message)}
	if title := strings.TrimSpace(field.Title); title != "" && !strings.Contains(message, title) {
		if !strings.ContainsAny(title[len(title)-1:], ".?!:") {
			title += "."
		}
		parts = append(parts, title)
	}
	if n := len(field.Choices); n > 0 && n <= summaryChoices {
		values := make([]string, n)
		for i, c := range field.Choices {
			values[i] = c.Value
		}
		if list := strings.Join(values, ", "); utf8.RuneCountInString(list) <= summaryChoiceText {
			parts = append(parts, "Choices: "+list+".")
		}
	}
	if asked > 1 {
		parts = append(parts, "The form has more questions.")
	}
	out := strings.TrimSpace(strings.Join(parts, " "))
	if out == strings.TrimSpace(message) {
		return ""
	}
	if len(out) > summaryMax {
		out = out[:summaryMax]
		for !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}
