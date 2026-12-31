package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness/skills"
)

// installSkill is integrate codex's skill step.
func installSkill(home string) (string, error) {
	return skills.Install(SkillDir(home), ConfigPath(home))
}

func TestSkillInstallUpdateAndRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := SkillDir(home)
	if dir != filepath.Join(home, ".agents", "skills", "cuejack") {
		t.Fatal(dir)
	}
	state := func(want string) {
		t.Helper()
		if got, err := InspectSkill(home); err != nil || got != want {
			t.Fatalf("state = %q, %v; want %q", got, err, want)
		}
	}
	state(skill.Absent)
	if found, err := installSkill(home); err != nil || found != skill.Absent {
		t.Fatal(found, err)
	}
	state(skill.Current)
	if b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(b) != string(skill.Text) {
		t.Fatalf("SKILL.md = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, skills.Marker)); !strings.Contains(string(b), `"SKILL.md": "`) {
		t.Fatalf("marker = %s", b)
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Fatalf("temporary files left: %v", left)
	}
	if found, err := installSkill(home); err != nil || found != skill.Current {
		t.Fatal("repeat:", found, err)
	}

	// A copy from another version is replaced.
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	state(skill.Outdated)
	if found, err := installSkill(home); err != nil || found != skill.Outdated {
		t.Fatal("update:", found, err)
	}
	state(skill.Current)

	// Removal takes the files it wrote and keeps the owner's.
	notes := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(notes, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if found, err := UninstallSkill(home); err != nil || found != skill.Current {
		t.Fatal("remove:", found, err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 1 || left[0].Name() != "notes.md" {
		t.Fatalf("left %v", left)
	}
	state(skill.Foreign)
	os.Remove(notes)
	os.Remove(dir)
	installSkill(home)
	if _, err := UninstallSkill(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("skill directory left: %v", err)
	}
	if found, err := UninstallSkill(home); err != nil || found != skill.Absent {
		t.Fatal("repeat remove:", found, err)
	}
}

// A skills/cuejack that Cuejack did not write, a directory without the
// marker or a link, is reported foreign and left exactly as it was.
func TestForeignSkillIsLeftAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := SkillDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("the owner's"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func(string) (string, error){InspectSkill, installSkill, UninstallSkill} {
		if got, err := f(home); err != nil || got != skill.Foreign {
			t.Fatal(got, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(b) != "the owner's" {
		t.Fatalf("SKILL.md = %q", b)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("dir holds %v", left)
	}

	// A link to a directory is not one integrate made, even to its own files.
	other := t.TempDir()
	skills.Install(filepath.Join(other, "cuejack"), "test")
	os.RemoveAll(dir)
	if err := os.Symlink(filepath.Join(other, "cuejack"), dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func(string) (string, error){installSkill, UninstallSkill} {
		if got, err := f(home); err != nil || got != skill.Foreign {
			t.Fatal(got, err)
		}
	}
	if st, err := skills.Inspect(filepath.Join(other, "cuejack")); err != nil || st != skill.Current {
		t.Fatal("the link's target changed:", st, err)
	}
}
