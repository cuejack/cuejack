package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness/skills"
)

func TestSharedSkillLayout(t *testing.T) {
	user, codex := t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CODEX_HOME", codex)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state := t.TempDir()
	if out, _, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack"); err != nil {
		t.Fatal(out, err)
	}
	shared := filepath.Join(user, ".agents", "skills", "cuejack")
	if _, err := os.Stat(filepath.Join(shared, "SKILL.md")); err != nil {
		t.Fatalf("shared skill missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(codex, "skills", "cuejack")); !os.IsNotExist(err) {
		t.Fatalf("duplicate Codex skill: %v", err)
	}
}

func TestMultipleCodexHomesKeepSharedSkill(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	state := t.TempDir()
	homes := []string{t.TempDir(), t.TempDir()}
	for _, home := range homes {
		if out, _, err := run(state, "integrate", "codex", "--codex-home", home, "--command", "/opt/bin/cuejack"); err != nil {
			t.Fatal(out, err)
		}
	}
	if out, _, err := run(state, "integrate", "codex", "--codex-home", homes[0], "--remove"); err != nil || !strings.Contains(out, "kept the shared copy") {
		t.Fatal(out, err)
	}
	if out, _, err := run(state, "integrate", "codex", "--codex-home", homes[1], "--remove"); err != nil || !strings.Contains(out, "skill: removed") {
		t.Fatal(out, err)
	}
}

func TestSkillRootSharedByAlias(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	agents := filepath.Join(user, ".agents")
	if err := os.Mkdir(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "codex")
	if err := os.Symlink(agents, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", alias)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state := t.TempDir()
	args := []string{"integrate", "codex", "--command", "/opt/bin/cuejack"}
	if _, err := planOf(state, args...); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(state, args...); err != nil {
		t.Fatalf("single installer failed on an alias: %s %v", out, err)
	}
	if status, err := skills.Inspect(filepath.Join(agents, "skills/cuejack")); err != nil || status != skill.Current {
		t.Fatal(status, err)
	}
	if plan, err := planOf(state, args...); err != nil || len(plan.Changes) != 0 {
		t.Fatal("alias planned retirement", plan, err)
	}
	if out, _, err := run(state, args...); err != nil {
		t.Fatal(out, err)
	}
	shared := filepath.Join(agents, "skills/cuejack")
	if _, err := skills.Install(shared, "claude-use"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(state, "integrate", "codex", "--remove"); err != nil {
		t.Fatal(out, err)
	}
	if status, err := skills.Inspect(shared); err != nil || status != skill.Current {
		t.Fatal("alias removal lost another shared use", status, err)
	}
}
