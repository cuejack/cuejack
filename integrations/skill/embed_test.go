package skill

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The frontmatter is what Codex and Claude Code read to list the skill:
// its name is the directory name, and Codex refuses a name over 64
// characters and a description that is missing or over 1024. The MCP
// skills extension serves it as JSON: its reader takes one defined form
// and refuses every other key and scalar.
func TestFrontmatter(t *testing.T) {
	fields, err := Frontmatter()
	if err != nil {
		t.Fatal(err)
	}
	// The expected JSON is a file, kept by hand beside SKILL.md, not
	// made by Frontmatter.
	raw, err := os.ReadFile("testdata/frontmatter.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("frontmatter = %v, want %v", fields, want)
	}
	if fields["name"] != Name {
		t.Fatalf("name = %q", fields["name"])
	}
	if d, _ := fields["description"].(string); d == "" || len([]rune(d)) > 1024 {
		t.Fatalf("description of %d characters", len([]rune(d)))
	}
	good := "---\nname: a-b\ndescription: Text, with (some) words.\n---\n"
	if _, err := frontmatter([]byte(good)); err != nil {
		t.Fatalf("%q: %v", good, err)
	}
	for _, bad := range []string{
		"no frontmatter",
		"---\nname: a\ndescription: b\n",                     // not closed
		"---\nname: a\ndescription: b\nversion: 0x10\n---\n", // another key
		"---\nname: a\ndescription: 0x10\n---\n",             // YAML reads 16
		"---\nname: a\ndescription: 12\n---\n",               // a number
		"---\nname: a\ndescription: .inf\n---\n",             // a float
		"---\nname: a\ndescription: Yes\n---\n",              // a boolean
		"---\nname: a\ndescription: null\n---\n",             // null
		"---\nname: a\ndescription: \"b\"\n---\n",            // quoted
		"---\nname: a\ndescription: a: b\n---\n",             // a mapping
		"---\nname: a\ndescription: a #b\n---\n",             // a comment
		"---\nname: a\ndescription: b \n---\n",               // trailing space
		"---\nname: A\ndescription: b\n---\n",                // not a skill name
		"---\ndescription: b\nname: a\n---\n",                // order
		"---\nname: a\nname: a\n---\n",                       // twice
		"---\nname: a\ndescription:\n  - b\n---\n",           // a list
	} {
		if _, err := frontmatter([]byte(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

// The skill carries the guidance: when a followUp drops, who agents
// reaches, what an executor reads, the compact providers list, profiles as
// suggestions, interrupt and send delivery, and what close's cleanup
// removes; branch, the repository default base and the base in the result;
// delegation in general, the review loop as one use.
func TestSkillGuidance(t *testing.T) {
	text := strings.Join(strings.Fields(string(Text)), " ")
	for _, want := range []string{
		"Correct a running task**, or add scope to it, with `send` to its task id.",
		"Use `delivery: \"interrupt\"` when the executor works in a wrong direction and more output is waste; the changes the stopped turn made stay in the workspace.",
		"A running task keeps its settings: to change them, `delegate` with its `contextId` and the new values after it ended, or `cancel` it first.",
		"`agents` lists the sessions Cuejack knows: Claude Code sessions with the Cuejack plugin and Codex conversations on the shared app-server of a known Codex home.",
		"A Codex process that hosts its own conversation is listed only once it ran a Cuejack hook or tool; if it is not, `delegate` its work to an executor.",
		"An executor reads with `task` only your tasks in its workspace, and those that its `referenceTaskIds` name; those reports also go into its brief, cut to fit, and `task` reads them whole.",
		"`send` to a session goes into its running turn and can cut its current output. Use `delivery: \"queue\"` for a note that can wait, so that you do not disturb a session a person may be using.",
		"The cleanup removes the worktree with its ignored files (build output, caches, local artifacts): to keep something from an ignored path, copy it out first.",
		"choose a profile whose purpose fits the work. If none fits, give `provider` and your own `model`, `effort`, `mode` and `speed`.",
		"accept only `closable.closeTaskIds`, unless you keep a context for a follow-up.",
		"Any kind of work can be a task: research, writing, analysis, coding or review.",
		"Use this loop for any code change that must be reviewed before it merges.",
		"The handoff command is the owner's: do not run it yourself; give your user the exact command with its arguments.",
		"Profiles are the owner's: you do not change them yourself. Your user changes one with the profile commands; to show their flags, give your user this command: `cuejack profile --help`.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the skill does not say %q", want)
		}
	}
}
