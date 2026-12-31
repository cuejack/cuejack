package claude

import "github.com/cuejack/cuejack/internal/harness"

var _ harness.Surfaced = Plugin{}

// Title is Claude Code's display name.
func (Plugin) Title() string { return "Claude Code" }

// Surfaces are Claude Code's attached integrations: the CLI, and Claude Code
// inside the Claude Desktop app with the plugin and its Mod (the owner's option
// A); the Desktop chat that joins by MCP is the MCP connected agent. The Mod
// reports its surface at registration. CheckedWith is the version the newest
// dated record ran: the continuation acceptance ran 2.1.327. The records list
// the cells they confirm; none ran Claude Code in Claude Desktop, so that
// surface's cells are unknown.
func (Plugin) Surfaces() []harness.Surface {
	return []harness.Surface{
		{Name: "cli", Title: "Claude Code CLI", Command: "claude", CheckedWith: "2.1.327",
			Claims: []harness.Claim{
				{ID: "A8", Level: harness.Supported, Note: "the Mod's ring gives the step (Observation.Step)"},
				{ID: "A19", Level: harness.Supported, Note: "the Mod reports its surface at registration"},
				{ID: "A22", Level: harness.Supported, Note: "the Mod's report has the ended turn's answer (Observation.Reply)"},
			}},
		{Name: "desktop", Title: "Claude Code Desktop", Desktop: true,
			Claims: []harness.Claim{
				{ID: "A8", Level: harness.Supported, Note: "the Mod's ring gives the step (Observation.Step)"},
				{ID: "A11", Level: harness.Partial, Note: "image marks are terminal only"},
				{ID: "A12", Level: harness.Partial, Note: "the prompt hook opens only when the session record shows waiting, which a desktop host may not write (claude.R35)"},
				{ID: "A19", Level: harness.Supported, Note: "the Mod reports its surface at registration"},
				{ID: "A22", Level: harness.Supported, Note: "the Mod's report has the ended turn's answer (Observation.Reply)"},
			}},
	}
}

// Display: a usage reading comes from an attached session's Mod or from an
// executor's adapter.
func (Plugin) Display() harness.Display {
	return harness.Display{Name: "Claude Code", Short: "Claude", Logo: logo, ShortModel: harness.ModelFamilies("claude-", "opus", "sonnet", "haiku"),
		UsageFrom: map[string]string{sourceMod: "Claude Code", sourceExecutor: "Claude executor"}}
}
