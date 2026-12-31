package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// The purge report's size of a Claude session is its transcript and its
// sidecar directory in any project directory; other files do not count.
func TestSessionBytes(t *testing.T) {
	home := t.TempDir()
	write := func(rel string, n int) {
		p := filepath.Join(home, ".claude", "projects", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("-gone-worktree/aaa.jsonl", 10)
	write("-gone-worktree/aaa/subagents/agent-1.jsonl", 5)
	write("-other/bbb.jsonl", 7)
	write("-other/unrelated.jsonl", 100)
	env := map[string]string{"HOME": home}
	got := Plugin{}.SessionBytes(harness.Launch{}, func(k string) string { return env[k] }, []string{"aaa", "bbb", "missing", "../x"})
	if len(got) != 2 || got["aaa"] != 15 || got["bbb"] != 7 {
		t.Fatalf("sizes = %v", got)
	}
	env["CLAUDE_CONFIG_DIR"] = filepath.Join(home, "elsewhere")
	if got := (Plugin{}).SessionBytes(harness.Launch{}, func(k string) string { return env[k] }, []string{"aaa"}); len(got) != 0 {
		t.Fatalf("CLAUDE_CONFIG_DIR ignored: %v", got)
	}
}
