// Package skill holds the Cuejack skill: how an originator agent runs work
// through Cuejack. Go embeds one text for both integrations to install in
// ~/.agents/skills/cuejack; Claude Code reads it through a personal symlink.
package skill

import _ "embed"

// Name is the skill's directory name, as its frontmatter names it.
const Name = "cuejack"

// Text is SKILL.md.
//
//go:embed SKILL.md
var Text []byte

// States of an installed copy, as `cuejack integrate status` shows them.
const (
	Absent   = "absent"
	Current  = "current"
	Outdated = "outdated" // Cuejack wrote it, for another version
	Foreign  = "foreign"  // a skill of that name that Cuejack did not write
)
