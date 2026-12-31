package claude

import (
	"context"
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

// editRecords are Claude Code's records of edits, by what they tell.
var editRecords = []struct{ name, tool, record, want string }{
	{"an edit of two places", "Edit", `{"filePath":"/w/a.go","oldString":"x","newString":"y","originalFile":"x\nx\n","replaceAll":true,"structuredPatch":[
		{"oldStart":1,"oldLines":2,"newStart":1,"newLines":3,"lines":[" a","-x","+y","+--z"]},{"oldStart":9,"oldLines":1,"newStart":10,"newLines":1,"lines":["-x","\\ No newline at end of file","+y"]}]}`,
		`+3 -2 /w/a.go @@ -1,2 +1,3 @@| a|-x|+y|+--z|@@ -9,1 +10,1 @@|-x|\ No newline at end of file|+y`},
	{"an edit without its patch", "Edit", `{"filePath":"/w/a.go","oldString":"x","newString":"y","originalFile":"x","structuredPatch":[]}`, "not known"},
	{"an edit that waits for a review", "Edit", `{"filePath":"/w/a.go","staged":true,"structuredPatch":[{"lines":["+y"]}]}`, "not known"},
	{"a new file", "Write", `{"type":"create","filePath":"/w/b","content":"one\ntwo\n","structuredPatch":[],"originalFile":null}`, "+2 -0 /w/b +one|+two"},
	{"a file written over", "Write", `{"type":"update","filePath":"/w/b","content":"one","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":1,"lines":["-two","+one"]}],"originalFile":"two"}`,
		"+1 -1 /w/b @@ -1,1 +1,1 @@|-two|+one"},
	{"a file written over, the old text not known", "Write", `{"type":"update","filePath":"/w/b","content":"one","structuredPatch":[],"originalFile":null}`, "not known"},
	{"a file written over, not compared in time", "Write", `{"type":"update","filePath":"/w/b","content":"one","structuredPatch":[],"originalFile":"two"}`, "+1 -1 /w/b -two|+one"},
	{"a hunk with a line less", "Edit", `{"filePath":"/w/a.go","structuredPatch":[{"oldStart":1,"oldLines":2,"newStart":1,"newLines":2,"lines":["-x","+y"]}]}`, "not known"},
	{"a Write that does not say which", "Write", `{"filePath":"/w/b","content":"one","structuredPatch":[]}`, "not known"},
	{"a cell replaced, the new text not there", "NotebookEdit", `{"notebook_path":"/w/n.ipynb","edit_mode":"replace","old_source":"a"}`, "not known"},
	{"a file written as it was", "Write", `{"type":"update","filePath":"/w/b","content":"one","structuredPatch":[],"originalFile":"one"}`, "+0 -0 /w/b "},
	{"a cell replaced", "NotebookEdit", `{"notebook_path":"/w/n.ipynb","edit_mode":"replace","cell_id":"c1","old_source":"a\nb","new_source":"a\nc\nd"}`, "+2 -1 /w/n.ipynb @@ cell c1 replace @@| a|-b|+c|+d"},
	{"a cell replaced, the old text not known", "NotebookEdit", `{"notebook_path":"/w/n.ipynb","edit_mode":"replace","new_source":"a"}`, "not known"},
	{"a cell added", "NotebookEdit", `{"notebook_path":"/w/n.ipynb","edit_mode":"insert","new_source":"a\nb"}`, "+2 -0 /w/n.ipynb @@ cell insert @@|+a|+b"},
	{"a cell deleted", "NotebookEdit", `{"notebook_path":"/w/n.ipynb","edit_mode":"delete","old_source":"a","new_source":""}`, "+0 -1 /w/n.ipynb @@ cell delete @@|-a"},
	{"a cell not found", "NotebookEdit", `{"notebook_path":"/w/n.ipynb","edit_mode":"insert","new_source":"a","error":"no cell"}`, "not known"},
	{"a tool that edits nothing", "Read", `{"filePath":"/w/a","type":"create","content":"a"}`, "not known"},
	{"an error text", "Edit", `"Error: String to replace not found"`, "not known"},
}

// An attached session's edits are what the result rows record, on every way
// that a call and its result meet.
func TestTranscriptEdits(t *testing.T) {
	call := func(i int, tool string) string {
		return agentRow(map[string]any{"type": "tool_use", "id": fmt.Sprint("c", i), "name": tool, "input": map[string]any{"file_path": "/w/a"}})
	}
	result := func(i int, record string) string {
		return row(map[string]any{"type": "user", "toolUseResult": json.RawMessage(record), "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": fmt.Sprint("c", i), "content": "ok"}}}})
	}
	for i, c := range editRecords {
		e := newTranscriptEnv(t)
		e.write(t, userRow("go"), call(i, c.tool))
		live := tailRead(t, e)
		e.append(t, result(i, c.record))
		newest := func(p harness.ConversationPage) *harness.ConversationTool { return p.Items[len(p.Items)-1].Tool }
		if got := editText(newest(liveRead(t, e, live.After)).Edit); got != c.want {
			t.Errorf("%s, live\n got %s\nwant %s", c.name, got, c.want)
		}
		tail := tailRead(t, e)
		if got := editText(newest(tail).Edit); got != c.want {
			t.Errorf("%s, a page\n got %s\nwant %s", c.name, got, c.want)
		}
		tool, ok, err := Plugin{}.Item(context.Background(), e.target(e.path), e.query(""), tail.Items[len(tail.Items)-1].ID)
		if err != nil || !ok || editText(tool.Edit) != c.want || tool.Status != "completed" {
			t.Errorf("%s, opened: %s %q %v %v", c.name, editText(tool.Edit), tool.Status, ok, err)
		}
		// The page that ends before the result finds it after its end.
		q := e.query("")
		q.Limit = 1
		e.append(t, agentRow(map[string]any{"type": "text", "text": "done"}))
		if p, err := (Plugin{}).Tail(context.Background(), e.target(e.path), q); err != nil {
			t.Fatal(err)
		} else if got := editText(newest(olderRead(t, e, p.Before)).Edit); got != c.want {
			t.Errorf("%s, an older page\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// A text that a row over the line's bound left out is not counted.
func TestTranscriptEditOfAShrunkRow(t *testing.T) {
	big := strings.Repeat("line\n", 300_000)
	for want, record := range map[string]map[string]any{
		"not known":                     {"type": "create", "filePath": "/w/a", "content": big},
		"+1 -0 /w/a @@ -0,0 +1,1 @@|+x": {"type": "update", "filePath": "/w/a", "content": big, "originalFile": big, "structuredPatch": []any{map[string]any{"oldStart": 0, "oldLines": 0, "newStart": 1, "newLines": 1, "lines": []string{"+x"}}}},
	} {
		e := newTranscriptEnv(t)
		e.write(t, userRow("go"), agentRow(map[string]any{"type": "tool_use", "id": "c", "name": "Write", "input": map[string]any{"file_path": "/w/a"}}),
			row(map[string]any{"type": "user", "toolUseResult": record, "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "c", "content": "ok"}}}}))
		p := tailRead(t, e)
		if got := editText(p.Items[len(p.Items)-1].Tool.Edit); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

// An executor's edits are the same records, from the hook's update; the diffs
// that the adapter makes from the input are not read.
func TestHostedEdits(t *testing.T) {
	for _, c := range editRecords {
		u := fmt.Sprintf(`{"sessionUpdate":"tool_call_update","toolCallId":"c","_meta":{"claudeCode":{"toolName":%q,"toolResponse":%s}},"content":[]}`, c.tool, c.record)
		if got := editText(Plugin{}.HostedEdit(&harness.EditCall{}, json.RawMessage(u))); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	start := `{"sessionUpdate":"tool_call","toolCallId":"c","name":"Write","kind":"edit","_meta":{"claudeCode":{"toolName":"Write"}},"content":[{"type":"diff","path":"/w/a","oldText":null,"newText":"a"}]}`
	call := &harness.EditCall{}
	if e := (Plugin{}).HostedEdit(call, json.RawMessage(start)); e != nil {
		t.Errorf("a Write's start counts %+v", e)
	}
	// An update without the record leaves it.
	_ = Plugin{}.HostedEdit(call, json.RawMessage(`{"_meta":{"claudeCode":{"toolName":"Write","toolResponse":`+editRecords[3].record+`}}}`))
	if got := editText(Plugin{}.HostedEdit(call, json.RawMessage(start))); got != editRecords[3].want {
		t.Errorf("after the end: %s", got)
	}
}
