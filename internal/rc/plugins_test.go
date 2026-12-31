package rc

import (
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
)

// plugins are the harness plugins of the internal tests.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
