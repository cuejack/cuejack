package claude

import (
	"regexp"
	"slices"
	"strings"
)

// ResolvesModels is true: claude-agent-acp resolves a model value its session
// does not list to the listed entry the value names. Which spellings a session
// lists depends on the owner's own Claude configuration, which discovery cannot
// see, so Cuejack lets the adapter decide.
func (Plugin) ResolvesModels() bool { return true }

// modelFamilies are the family aliases of claude-agent-acp
// (MODEL_FAMILY_ALIASES, dist/session-model.js, 0.109.0).
var modelFamilies = []string{"opus", "sonnet", "haiku", "fable"}

// familyID is a claude-<family>-<major>[-<minor>] id, the adapter's
// familyVersionOf: "claude-fable-5-2" is of the family fable.
var familyID = regexp.MustCompile(`^claude-([a-z]+)-[0-9]`)

// contextHint is a model name's context hint, "[1m]" or "-1m".
var contextHint = regexp.MustCompile(`(\[[0-9]+m\]|-[0-9]+m)$`)

// LimitModel is the family a model value names: the family alias ("fable") and
// each id of the family ("claude-fable-5-2", with a context hint or not) are
// one key, because the adapter lists a model under either
// (aliasResumedModelRow, dist/session-model.js:290-338), a joined session
// reports the resolved id, and Claude's limits are per family (seven_day_opus,
// "your Fable limit"). Another value ("default", a gateway id) is kept as it
// is.
func (Plugin) LimitModel(model string) string {
	v := contextHint.ReplaceAllString(strings.ToLower(strings.TrimSpace(model)), "")
	if m := familyID.FindStringSubmatch(v); m != nil {
		v = m[1]
	}
	if slices.Contains(modelFamilies, v) {
		return v
	}
	return model
}
