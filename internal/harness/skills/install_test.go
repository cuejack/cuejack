package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/integrations/skill"
)

func TestSharedUseRemovalOrder(t *testing.T) {
	for _, order := range [][]string{{"codex-config", "claude-link"}, {"claude-link", "codex-config"}} {
		t.Run(order[0], func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cuejack")
			for _, use := range order {
				if _, err := Install(dir, use); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Remove(dir, order[0]); err != nil {
				t.Fatal(err)
			}
			if state, err := Inspect(dir); err != nil || state != skill.Current {
				t.Fatal(state, err)
			}
			if _, err := Remove(dir, order[1]); err != nil {
				t.Fatal(err)
			}
			if state, err := Inspect(dir); err != nil || state != skill.Absent {
				t.Fatal(state, err)
			}
		})
	}
}

func TestForeignPathsAndMarkerRecovery(t *testing.T) {
	for _, kind := range []string{"empty-directory", "directory", "file", "link", "marker-link"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "cuejack")
			target := filepath.Join(root, "owner")
			if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatal(err)
			}
			original := []byte("owner's skill")
			if err := os.WriteFile(filepath.Join(target, "SKILL.md"), original, 0o644); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "file":
				os.WriteFile(dir, original, 0o644)
			case "link":
				os.Symlink(target, dir)
			default:
				os.Mkdir(dir, 0o755)
				if kind != "empty-directory" {
					os.WriteFile(filepath.Join(dir, "SKILL.md"), original, 0o644)
				}
				if kind == "marker-link" {
					marker := filepath.Join(root, "marker")
					os.WriteFile(marker, []byte(`{"version":1,"files":{"SKILL.md":"x"}}`), 0o644)
					os.Symlink(marker, filepath.Join(dir, Marker))
				}
			}
			for _, operation := range []func() (string, error){func() (string, error) { return Inspect(dir) }, func() (string, error) { return Install(dir, "test") }, func() (string, error) { return Remove(dir, "test") }} {
				if state, err := operation(); err != nil || state != skill.Foreign {
					t.Fatal(state, err)
				}
			}
			if _, err := os.Lstat(dir); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(filepath.Join(target, "SKILL.md")); string(got) != string(original) {
				t.Fatalf("owner target changed: %q", got)
			}
			if kind == "directory" || kind == "marker-link" {
				if got, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(got) != string(original) {
					t.Fatalf("owner skill changed: %q", got)
				}
			}
		})
	}
	// A write interrupted after the marker remains owned and completes next time.
	dir := filepath.Join(t.TempDir(), "cuejack")
	os.Mkdir(dir, 0o755)
	os.WriteFile(filepath.Join(dir, Marker), []byte(`{"version":1,"files":{"SKILL.md":"old"},"uses":{"other":true}}`), 0o644)
	if state, err := Install(dir, "new"); err != nil || state != skill.Outdated {
		t.Fatal(state, err)
	}
	var marker managed
	b, _ := os.ReadFile(filepath.Join(dir, Marker))
	if err := json.Unmarshal(b, &marker); err != nil || !marker.Uses["other"] || !marker.Uses["new"] {
		t.Fatalf("receipts: %s %v", b, err)
	}
}

func TestLinkExactTargetAndRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cuejack")
	if _, err := Install(dir, "test"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"directory", "file", "elsewhere", "relative", "equivalent"} {
		t.Run(kind, func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "cuejack")
			switch kind {
			case "directory":
				os.Mkdir(link, 0o755)
			case "file":
				os.WriteFile(link, []byte("owner"), 0o644)
			case "elsewhere":
				os.Symlink("/missing/elsewhere", link)
			case "relative":
				os.Symlink("../cuejack", link)
			case "equivalent":
				os.Symlink(filepath.Dir(dir)+"/./cuejack", link)
			}
			if state, err := LinkState(link, dir); err != nil || state != skill.Foreign {
				t.Fatal(state, err)
			}
			if err := InstallLink(link, dir); err == nil {
				t.Fatal("foreign link overwritten")
			}
			if state, err := RemoveLink(link, dir); err != nil || state != skill.Foreign {
				t.Fatal(state, err)
			}
			if _, err := os.Lstat(link); err != nil {
				t.Fatal(err)
			}
		})
	}
	link := filepath.Join(t.TempDir(), "cuejack")
	if err := InstallLink(link, dir); err != nil {
		t.Fatal(err)
	}
	if state, err := LinkState(link, dir); err != nil || state != skill.Current {
		t.Fatal(state, err)
	}
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("old"), 0o644)
	if state, err := LinkState(link, dir); err != nil || state != skill.Outdated {
		t.Fatal(state, err)
	}
	if _, err := Remove(dir, "test"); err != nil {
		t.Fatal(err)
	}
	if state, err := LinkState(link, dir); err != nil || state != skill.Outdated {
		t.Fatal(state, err)
	}
	if _, err := RemoveLink(link, dir); err != nil {
		t.Fatal(err)
	}
}

func TestSkillUseLockAndPinnedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cuejack")
	if _, err := Install(dir, "one"); err != nil {
		t.Fatal(err)
	}
	unlock, err := Lock(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Install(dir, "two"); err == nil {
		t.Fatal("concurrent marker update accepted")
	}
	if _, err := Remove(dir, "one"); err == nil {
		t.Fatal("concurrent removal accepted")
	}
	unlock()
	// All writes use the pinned root even when its name is replaced by a link.
	root, _, _, err := open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	moved := dir + "-moved"
	os.Rename(dir, moved)
	foreign := filepath.Join(t.TempDir(), "foreign")
	os.Mkdir(foreign, 0o755)
	os.WriteFile(filepath.Join(foreign, "SKILL.md"), []byte("owner"), 0o644)
	os.Symlink(foreign, dir)
	if err := write(root, "SKILL.md", []byte("managed update")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(foreign, "SKILL.md")); string(got) != "owner" {
		t.Fatalf("write escaped pinned directory: %q", got)
	}
	if err := root.Remove("SKILL.md"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(foreign, "SKILL.md")); string(got) != "owner" {
		t.Fatalf("remove escaped pinned directory: %q", got)
	}
}
