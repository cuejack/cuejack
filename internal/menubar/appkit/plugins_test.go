package appkit

import (
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
)

// plugins are the harness plugins of these tests.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, antigravity.Plugin{})
