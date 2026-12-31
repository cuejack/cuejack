package mcp

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// A refused delegate or message says each broken field in the tool result
// : the field, its value, the context's and the next step.
func TestToolRefusalNamesTheCause(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	first := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "work"}, nil))
	r := use(t, p, "delegate", map[string]any{"contextId": first["contextId"], "base": "merge/ip", "brief": "more"}, nil)
	fails(t, r, service.InvalidArgument)
	want := "invalid_argument: base merge/ip does not match this context's base main. A context keeps its base. " +
		"To work from another base, have the executor rebase, or delegate a new context."
	if r.Text != want || r.Structured["error"].(map[string]any)["message"] != strings.TrimPrefix(want, "invalid_argument: ") {
		t.Fatalf("base: %q\nwant %q", r.Text, want)
	}
	long := strings.Repeat("k", 300)
	r = use(t, p, "send", map[string]any{"to": first["taskId"], "text": "x", "key": long}, nil)
	fails(t, r, service.InvalidArgument)
	if want := "invalid_argument: key has 300 bytes. The limit is 256 bytes."; r.Text != want {
		t.Fatalf("message: %q\nwant %q", r.Text, want)
	}
}
