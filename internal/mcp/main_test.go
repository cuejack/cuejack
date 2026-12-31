package mcp

import (
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// plugins are the registry these tests pass.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{})

// TestMain keeps these tests away from the owner's harnesses: temporary
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, and failing claude and codex stubs
// first on PATH.
func TestMain(m *testing.M) {
	// No test reaches the public relay, the default.
	task.DefaultRelayURL = "ws://127.0.0.1:1"
	testenv.Main(m)
}
