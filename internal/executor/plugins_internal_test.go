package executor

import (
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/owntest"
)

// plugins are the harness plugins of the internal tests.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{})
