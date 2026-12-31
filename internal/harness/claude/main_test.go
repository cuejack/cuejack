package claude

import (
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// TestMain keeps these tests away from the owner's harnesses: temporary
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, and failing claude and codex stubs
// first on PATH.
func TestMain(m *testing.M) { testenv.Main(m) }
