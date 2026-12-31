package codex

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func editText(e *harness.Edit) string {
	if e == nil {
		return "not known"
	}
	out := fmt.Sprintf("+%d -%d", e.Added, e.Removed)
	for i, f := range e.Files {
		out += " " + f.Path + " " + strings.ReplaceAll(e.Diffs[i], "\n", "|")
	}
	return out
}

// A thread's file change counts its own diffs.
func TestFileChangeEdits(t *testing.T) {
	for _, c := range []struct{ name, changes, want string }{
		{"three files", `[{"path":"/w/new","kind":{"type":"add"},"diff":"one\n+two\n"},{"path":"/w/old","kind":{"type":"delete"},"diff":"gone\n"},
			{"path":"/w/a","kind":{"type":"update","move_path":null},"diff":"@@ -1,2 +1,2 @@\n same\n--- x\n+++ y\n"}]`,
			"+3 -2 /w/new +one|++two /w/old -gone /w/a @@ -1,2 +1,2 @@| same|--- x|+++ y"},
		{"the file's own head", `[{"path":"/w/a","kind":{"type":"update"},"diff":"--- a\n+++ b\n@@ -1 +1 @@\n-x\n+y\n"}]`, "+1 -1 /w/a @@ -1 +1 @@|-x|+y"},
		{"moved and changed", `[{"path":"/w/a","kind":{"type":"update","move_path":"/w/b"},"diff":"@@ -1 +1 @@\n-x\n+y\n\n\nMoved to: /w/b"}]`, "+1 -1 /w/b moved from /w/a|@@ -1 +1 @@|-x|+y"},
		{"moved only", `[{"path":"/w/a","kind":{"type":"update","move_path":"/w/b"},"diff":"\n\nMoved to: /w/b"}]`, "+0 -0 /w/b moved from /w/a"},
		{"an update without a hunk", `[{"path":"/w/a","kind":{"type":"update"},"diff":""}]`, "not known"},
		{"a kind that is not known", `[{"path":"/w/a","kind":{"type":"add"},"diff":"a\n"},{"path":"/w/b","kind":{"type":"link"},"diff":"a\n"}]`, "not known"},
		{"an added file without its text", `[{"path":"/w/a","kind":{"type":"add"}}]`, "not known"},
		{"a hunk with a line less", `[{"path":"/w/a","kind":{"type":"update"},"diff":"@@ -1,2 +1,2 @@\n-x\n+y\n"}]`, "not known"},
		{"a first hunk without ranges", `[{"path":"/w/a","kind":{"type":"update"},"diff":"@@\n-x\n+y\n@@ -8 +8 @@\n-a\n+b\n"}]`, "not known"},
		{"no change", `[]`, "not known"},
	} {
		var item codexItem
		if err := json.Unmarshal([]byte(`{"type":"fileChange","id":"f","changes":`+c.changes+`}`), &item); err != nil {
			t.Fatal(err)
		}
		if got := editText(convert(itemEntry{key: "k", decodedOK: true, decoded: item}, 1).Tool.Edit); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// Only Codex's own word says that a file change is done.
func TestFileChangeStatus(t *testing.T) {
	for status, want := range map[string]string{`"completed"`: "completed", `"declined"`: "failed", `"inProgress"`: "in_progress", `null`: "", `"interrupted"`: ""} {
		var item codexItem
		if err := json.Unmarshal([]byte(`{"type":"fileChange","id":"f","status":`+status+`}`), &item); err != nil {
			t.Fatal(err)
		}
		if got := convert(itemEntry{key: "k", decodedOK: true, decoded: item}, 1).Tool.Status; got != want {
			t.Errorf("%s: %q, want %q", status, got, want)
		}
	}
}

// An item with an error is not a success: its raw detail stays.
func TestFileChangeError(t *testing.T) {
	for _, failed := range []bool{false, true} {
		raw := `{"type":"fileChange","id":"f","status":"completed","changes":[{"path":"/w/a","kind":{"type":"add"},"diff":"a\n"}]`
		if failed {
			raw += `,"error":{"message":"no"}`
		}
		var item codexItem
		if err := json.Unmarshal([]byte(raw+"}"), &item); err != nil {
			t.Fatal(err)
		}
		tool := convert(itemEntry{key: "k", decodedOK: true, decoded: item}, 1).Tool
		if (tool.Changed() == nil) != failed || (tool.Output != "") != failed || !tool.HasOutput {
			t.Errorf("error %v: %+v", failed, tool)
		}
	}
}

// codex-acp gives the same changes as old and new texts, one for each hunk, and
// lists every file.
func TestHostedEdits(t *testing.T) {
	for _, c := range []struct{ name, listed, content, want string }{
		{"three files", "/w/a /w/new /w/old", `[{"type":"diff","path":"/w/new","oldText":null,"newText":"one\n+two\n","_meta":{"kind":"add"}},{"type":"diff","path":"/w/old","oldText":"gone\n","newText":"","_meta":{"kind":"delete"}},
			{"type":"diff","path":"/w/a","oldText":"same\n-- x\n","newText":"same\n++ y\n","_meta":{"kind":"update"}},{"type":"diff","path":"/w/a","oldText":"end","newText":"end\n","_meta":{"kind":"update"}}]`,
			"+4 -3 /w/new +one|++two /w/old -gone /w/a @@| same|--- x|+++ y|@@|-end|+end"},
		{"a file whose diff is left out", "/w/big /w/a", `[{"type":"diff","path":"/w/a","oldText":null,"newText":"ok\n","_meta":{"kind":"add"}}]`, "not known"},
		{"no list of files", "", `[{"type":"diff","path":"/w/a","oldText":null,"newText":"ok\n","_meta":{"kind":"add"}}]`, "not known"},
		{"moved", "/w/a /w/b", `[{"type":"diff","path":"/w/b","oldText":"","newText":"","_meta":{"kind":"update"}}]`, "not known"},
		{"no old text", "/w/b", `[{"type":"diff","path":"/w/b","newText":"b","_meta":{"kind":"update"}}]`, "not known"},
		{"no kind", "/w/b", `[{"type":"diff","path":"/w/b","oldText":"a","newText":"b"}]`, "not known"},
		{"no diff", "/w/b", `[{"type":"content","content":{"type":"text","text":"x"}}]`, "not known"},
	} {
		var listed []map[string]string
		for _, p := range strings.Fields(c.listed) {
			listed = append(listed, map[string]string{"path": p})
		}
		locations, _ := json.Marshal(listed)
		if got := editText(Plugin{}.HostedEdit(&harness.EditCall{}, json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"f","locations":`+string(locations)+`,"content":`+c.content+`}`))); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
