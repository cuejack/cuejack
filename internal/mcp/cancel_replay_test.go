package mcp

import (
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The cancel result renders a recorded kept close as history, also when a
// context view says closed: the record, its reason then, no next step.
func TestMCPShowsKeptOutcomeAfterLaterClose(t *testing.T) {
	out := contextLine(service.ContextClose{
		Context: service.Context{ID: "ctx_kept", Closed: true},
		Kept:    "waits",
	}, "")
	if out["kept"] != "waits" || out["closed"] != false || out["recorded"] != true || out["next"] != nil ||
		out["keptWhy"] != task.CloseWaits.Was() {
		t.Fatalf("MCP dropped the recorded kept outcome: %+v", out)
	}
}
