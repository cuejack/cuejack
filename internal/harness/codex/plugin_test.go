package codex

import (
	"path/filepath"
	"testing"
)

func TestNoProjectLabel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "Documents", "Codex")
	for _, tc := range []struct {
		path  string
		match bool
	}{
		{filepath.Join(root, "2026-11-01", "chat-name"), true},
		{filepath.Join(root, "2026-02-30", "chat-name"), false},
		{filepath.Join(root, "2026-11-01"), false},
		{filepath.Join(root, "project"), false},
		{filepath.Join(root+"-project", "2026-11-01", "chat-name"), false},
		{filepath.Join(root, "2026-11-01", "chat-name", "project"), false},
		{"relative/2026-11-01/chat", false},
	} {
		label := (Plugin{}).NoProjectLabel(tc.path)
		if (label != "") != tc.match || tc.match && label != "Codex chat · 2026-11-01" {
			t.Fatalf("%s: %q", tc.path, label)
		}
	}
}
