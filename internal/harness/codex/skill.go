package codex

import (
	"github.com/cuejack/cuejack/internal/harness/skills"
)

// SkillDir is shared across all Codex homes. HOME chooses its location.
func SkillDir(_ string) string { dir, _ := skills.Dir(""); return dir }
func InspectSkill(home string) (string, error) {
	dir, err := skills.Dir("")
	if err != nil {
		return "", err
	}
	return skills.Inspect(dir)
}
func UninstallSkill(home string) (string, error) {
	dir, err := skills.Dir("")
	if err != nil {
		return "", err
	}
	return skills.Remove(dir, ConfigPath(home))
}
