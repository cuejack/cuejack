package local

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// plugins are the registry these tests pass.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{})

// hostedOnly is a plugin's hosted side alone.
type hostedOnly struct{ harness.Hosted }

// TestMain keeps these tests away from the owner's harnesses: temporary
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, and failing claude and codex stubs
// first on PATH.
func TestMain(m *testing.M) {
	// No test reaches the public relay, the default.
	task.DefaultRelayURL = "ws://127.0.0.1:1"
	testenv.Main(m)
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshLedger puts a copy of a fresh ledger, with its own machine identity,
// at dir/tasks.db for the daemon to open, so the daemons of one test are
// distinct machines.
func freshLedger(t *testing.T, dir string) {
	t.Helper()
	fresh.CopyLedger(t, filepath.Join(dir, "tasks.db"))
}

// ObserveAgent posts an attached session's activity (the Claude Mod's
// call) on the agent socket.
func (c *Client) ObserveAgent(ctx context.Context, in service.ObserveRequest) (service.Observed, error) {
	var out service.Observed
	return out, c.Call(ctx, "POST", "/v1/agents/observe", in, &out)
}
