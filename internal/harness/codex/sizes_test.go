package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// The purge report's size of a Codex thread counts its rollouts, plain or
// compressed, live or archived.
func TestSessionBytes(t *testing.T) {
	home := t.TempDir()
	id := "00000000-0000-7000-8000-000000000001"
	other := "00000000-0000-7000-8000-000000000002"
	for rel, n := range map[string]int{
		"sessions/2026/10/07/rollout-2026-10-07T10-00-00-" + id + ".jsonl.zst": 10,
		"archived_sessions/rollout-2026-10-08T10-00-00-" + id + ".jsonl":       3,
		"sessions/2026/10/08/rollout-2026-10-08T11-00-00-" + other + ".jsonl":  50,
	} {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"CODEX_HOME": home}
	got := Plugin{}.SessionBytes(harness.Launch{}, func(k string) string { return env[k] }, []string{id, "missing"})
	if len(got) != 1 || got[id] != 13 {
		t.Fatalf("sizes = %v", got)
	}
}
