package claude

import (
	"context"
	"fmt"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// A call's step is its kind by its tool name and the file or page of its
// input; a result whose call is not in the page has none.
func TestConversationSteps(t *testing.T) {
	e := newTranscriptEnv(t)
	call := func(id, name string, input map[string]any) string {
		return agentRow(map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
	}
	e.write(t, userRow("go"),
		call("1", "Edit", map[string]any{"file_path": "/w/a.go", "old_string": "a"}), resultRow("1", "ok", false),
		call("2", "NotebookEdit", map[string]any{"notebook_path": "/w/n.ipynb"}),
		call("3", "Read", map[string]any{"file_path": "/w/中文.md"}), resultRow("3", "text", false),
		call("4", "Bash", map[string]any{"command": "cat /w/a.go"}), resultRow("4", "no", true),
		call("5", "WebFetch", map[string]any{"url": "https://example.com/a", "prompt": "p"}),
		call("6", "WebSearch", map[string]any{"query": "q"}),
		call("7", "mcp__chrome-devtools__take_screenshot", map[string]any{}),
		call("8", "NewTool", map[string]any{"file_path": "/w/a.go"}),
		resultRow("gone", "x", false))
	p, err := Plugin{}.Tail(context.Background(), e.target(e.path), e.query(""))
	if err != nil {
		t.Fatal(err)
	}
	var got []harness.ToolStep
	for _, it := range p.Items {
		if it.Tool != nil {
			got = append(got, it.Tool.Step)
		}
	}
	want := "[{edit [/w/a.go]} {edit [/w/n.ipynb]} {read [/w/中文.md]} {run []} {page [https://example.com/a]} {web []} {screenshot []} {other []} { []}]"
	if fmt.Sprint(got) != want {
		t.Fatalf("steps\n got %v\nwant %s", got, want)
	}
}
