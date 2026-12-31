package harness

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestCheckChoice(t *testing.T) {
	perm := Prompt{ID: "p", Kind: PermissionPrompt, Options: []PromptOption{{ID: "allow"}, {ID: "deny"}}}
	q := Prompt{ID: "q", Kind: QuestionPrompt, Questions: []PromptQuestion{
		{Text: "Color?", Options: []PromptLabel{{Label: "Red"}, {Label: "Blue"}}, Other: true},
		{Text: "Tools?", Options: []PromptLabel{{Label: "Hammer"}, {Label: "Drill"}}, Multi: true},
	}}
	ok := func(s string) []string { return []string{s} }
	// A Codex-like form: a required and an optional field, submit, decline
	// and cancel.
	form := Prompt{ID: "f", Kind: QuestionPrompt, Questions: []PromptQuestion{
		{Text: "Region?", Options: []PromptLabel{{Label: "eu"}, {Label: "us"}}},
		{Text: "Note", Other: true, Optional: true},
	}, Actions: []PromptOption{{ID: "accept", Kind: ActionSubmit}, {ID: "decline", Kind: ActionDecline}, {ID: "cancel", Kind: ActionCancel}}}
	for _, c := range []struct {
		name string
		p    Prompt
		c    PromptChoice
		ok   bool
	}{
		{"listed option", perm, PromptChoice{Option: "allow"}, true},
		{"unlisted option", perm, PromptChoice{Option: "always"}, false},
		{"answers to a permission", perm, PromptChoice{Option: "allow", Answers: []PromptAnswer{{Text: "x"}}}, false},
		{"labels", q, PromptChoice{Answers: []PromptAnswer{{Labels: ok("Red")}, {Labels: []string{"Hammer", "Drill"}}}}, true},
		{"free text where Other is", q, PromptChoice{Answers: []PromptAnswer{{Text: "Green"}, {Labels: ok("Drill")}}}, true},
		{"free text without Other", q, PromptChoice{Answers: []PromptAnswer{{Labels: ok("Red")}, {Text: "Saw"}}}, false},
		{"two labels, single select", q, PromptChoice{Answers: []PromptAnswer{{Labels: []string{"Red", "Blue"}}, {Labels: ok("Drill")}}}, false},
		{"a label twice", q, PromptChoice{Answers: []PromptAnswer{{Labels: ok("Red")}, {Labels: []string{"Drill", "Drill"}}}}, false},
		{"unlisted label", q, PromptChoice{Answers: []PromptAnswer{{Labels: ok("Green")}, {Labels: ok("Drill")}}}, false},
		{"labels and text", q, PromptChoice{Answers: []PromptAnswer{{Labels: ok("Red"), Text: "x"}, {Labels: ok("Drill")}}}, false},
		{"an empty answer", q, PromptChoice{Answers: []PromptAnswer{{}, {Labels: ok("Drill")}}}, false},
		{"too few answers", q, PromptChoice{Answers: []PromptAnswer{{Labels: ok("Red")}}}, false},
		{"an option to a question", q, PromptChoice{Option: "allow"}, false},
		{"form submit, optional left empty", form, PromptChoice{Action: "accept", Answers: []PromptAnswer{{Labels: ok("eu")}, {}}}, true},
		{"form submit with the optional text", form, PromptChoice{Action: "accept", Answers: []PromptAnswer{{Labels: ok("us")}, {Text: "now"}}}, true},
		{"form submit, required empty", form, PromptChoice{Action: "accept", Answers: []PromptAnswer{{}, {Text: "now"}}}, false},
		{"form decline", form, PromptChoice{Action: "decline"}, true},
		{"form cancel", form, PromptChoice{Action: "cancel"}, true},
		{"form decline with answers", form, PromptChoice{Action: "decline", Answers: []PromptAnswer{{Labels: ok("eu")}, {}}}, false},
		{"form without an action", form, PromptChoice{Answers: []PromptAnswer{{Labels: ok("eu")}, {}}}, false},
		{"form unlisted action", form, PromptChoice{Action: "skip"}, false},
		{"an action to a question without actions", q, PromptChoice{Action: "accept", Answers: []PromptAnswer{{Labels: ok("Red")}, {Labels: ok("Drill")}}}, false},
		{"an action to a permission", perm, PromptChoice{Option: "allow", Action: "accept"}, false},
		{"a terminal-only prompt", Prompt{ID: "x", Kind: PermissionPrompt, Options: perm.Options, Note: InTerminal}, PromptChoice{Option: "allow"}, false},
	} {
		err := CheckChoice(c.p, c.c)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrBadChoice)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestSecretQuestionOnTheWire(t *testing.T) {
	b, err := json.Marshal(Prompt{ID: "q", Kind: QuestionPrompt, Title: "Token?", Questions: []PromptQuestion{
		{Text: "Token?", Options: []PromptLabel{}, Other: true, Secret: true}, {Text: "Name?", Options: []PromptLabel{}, Other: true}}})
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Questions []map[string]any `json:"questions"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Questions[0]["secret"] != true {
		t.Fatalf("secret question: %s", b)
	}
	if _, ok := back.Questions[1]["secret"]; ok {
		t.Fatalf("plain question: %s", b)
	}
}
