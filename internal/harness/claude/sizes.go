package claude

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/harness"
)

// SessionBytes sums, for each session id, its transcript
// <config>/projects/<project>/<id>.jsonl and its sidecar directory
// <config>/projects/<project>/<id>/ (subagents, tool results) in any
// project directory: the files claude-agent-acp's session/delete removes.
// It only reads.
func (Plugin) SessionBytes(_ harness.Launch, getenv func(string) string, ids []string) map[string]int64 {
	out := map[string]int64{}
	dir := configDirOf(getenv)
	if dir == "" {
		return out
	}
	projects, err := os.ReadDir(filepath.Join(dir, "projects"))
	if err != nil {
		return out
	}
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		base := filepath.Join(dir, "projects", p.Name())
		for _, id := range ids {
			if id == "" || filepath.Base(id) != id {
				continue
			}
			if fi, err := os.Lstat(filepath.Join(base, id+".jsonl")); err == nil && fi.Mode().IsRegular() {
				out[id] += fi.Size()
			}
			if n, ok := treeBytes(filepath.Join(base, id)); ok {
				out[id] += n
			}
		}
	}
	return out
}

// treeBytes sums the regular files under dir, without following links.
func treeBytes(dir string) (int64, bool) {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return 0, false
	}
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n, true
}
