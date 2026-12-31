package codex

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// SessionBytes sums, for each thread id, the rollouts under
// $CODEX_HOME/sessions and $CODEX_HOME/archived_sessions whose name ends
// with the id: rollout-<time>-<id>.jsonl, or .jsonl.zst once Codex
// compressed a rollout older than seven days
// (codex-rs/rollout/src/compression.rs). It only reads.
func (Plugin) SessionBytes(_ harness.Launch, getenv func(string) string, ids []string) map[string]int64 {
	out := map[string]int64{}
	home := getenv("CODEX_HOME")
	if home == "" {
		if h := getenv("HOME"); filepath.IsAbs(h) {
			home = filepath.Join(h, ".codex")
		}
	}
	if !filepath.IsAbs(home) {
		return out
	}
	want := map[string]bool{}
	for _, id := range ids {
		if id != "" {
			want[id] = true
		}
	}
	for _, sub := range []string{"sessions", "archived_sessions"} {
		_ = filepath.WalkDir(filepath.Join(home, sub), func(_ string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			// A thread id is a UUID: the name's last 36 characters.
			name := strings.TrimSuffix(strings.TrimSuffix(d.Name(), ".zst"), ".jsonl")
			if strings.HasPrefix(name, "rollout-") && len(name) > 36 && want[name[len(name)-36:]] {
				if info, err := d.Info(); err == nil {
					out[name[len(name)-36:]] += info.Size()
				}
			}
			return nil
		})
	}
	return out
}
