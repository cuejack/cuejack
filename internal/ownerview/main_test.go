package ownerview

import (
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/testenv"
)

// TestMain isolates the tests and builds the ledger template before the
// first test starts, so no test's own clock pays for it.
func TestMain(m *testing.M) { testenv.Main(m) }

// plugins are the harness plugins of these tests.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, antigravity.Plugin{})
