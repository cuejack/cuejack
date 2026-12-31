package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/local"
)

// The relay is the originator's caller-side reader: it
// reads a call's files and sends their bytes, the daemon names them by
// token, and an unreadable file is a tool error before anything is sent.
// The frame's id goes back exactly, above 2^53 too.
func TestRelayReadsFiles(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	c.initialize("probe", false)
	in := t.TempDir()
	note := filepath.Join(in, "note.txt")
	if err := os.WriteFile(note, []byte("look here"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := ok(t, toolOf(t, c.request("9007199254740993", "tools/call", map[string]any{"name": "delegate",
		"arguments": map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b", "worktree": false, "files": []string{note}}})))
	id, _ := out["taskId"].(string)
	if id == "" {
		t.Fatalf("delegate: %v", out)
	}
	view := ok(t, c.tool("2", "task", map[string]any{"taskId": id, "detail": true}, nil))
	files, _ := view["briefFiles"].(map[string]any)
	items, _ := files["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "note.txt" || items[0].(map[string]any)["path"] != nil {
		t.Fatalf("the sender's view of the brief files: %v", view["briefFiles"])
	}
	r := c.tool("3", "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b2", "worktree": false,
		"files": []string{filepath.Join(in, "missing.txt")}}, nil)
	if !r.IsError || !strings.HasPrefix(r.Text, "invalid_argument: cannot read file") || !strings.HasSuffix(r.Text, "Nothing was sent.") {
		t.Fatalf("unreadable file: %+v", r)
	}
	r = c.tool("4", "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b3", "worktree": false, "files": []string{"note.txt"}}, nil)
	if !r.IsError || !strings.Contains(r.Text, "not an absolute path") {
		t.Fatalf("relative path: %+v", r)
	}
	// An explicit null or empty list is refused, through the relay and by
	// the daemon: only an omitted files argument means none.
	for n, v := range []any{nil, []string{}} {
		r = c.tool(fmt.Sprint(5+n), "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b4", "worktree": false, "files": v}, nil)
		if !r.IsError || !strings.Contains(r.Text, "argument files") {
			t.Fatalf("files %v: %+v", v, r)
		}
	}
}
