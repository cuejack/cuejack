package codex

import "github.com/cuejack/cuejack/internal/harness"

var _ harness.Surfaced = Plugin{}

// Title is Codex's display name.
func (Plugin) Title() string { return "Codex" }

// outOfReach says why the desktop surface lacks a capability: its threads
// have no shared app-server socket.
const outOfReach = "out of reach: no shared app-server socket"

// limits says what the limit cards get of a joined Codex session.
const limits = "codexErrorInfo and streamed limit texts; no per-turn limit update"

// Surfaces are Codex's attached integrations. The CLI shares an app-server
// that Cuejack reaches; Codex Desktop runs the same plugin out of Cuejack's
// reach: its hooks hand the notices and give its status. A session's surface
// is where its thread was made, read from its originator; a CLI session
// without the shared app-server gets the out-of-reach states at run time.
// CheckedWith is the version the newest dated record ran: the CLI's mid-turn
// pointer acceptance ran 0.169.1; the Desktop investigation read app-server
// 0.167.0-alpha.4.1 (its newer usage records name no exact version).
func (Plugin) Surfaces() []harness.Surface {
	return []harness.Surface{
		{Name: "cli", Title: "Codex CLI", Command: "codex", CheckedWith: "0.169.1",
			Claims: []harness.Claim{
				{ID: "A5", Level: harness.Supported, Note: "the session takes input with every timing (Inputter, TimedInputter)"},
				{ID: "A6", Level: harness.Supported, Note: "the session stops its running turn (Stopper)"},
				{ID: "A11", Level: harness.Partial, Note: "no marks for Cuejack calls, notices or questions (harness.R26, R28)"},
				{ID: "A13", Level: harness.Partial, Note: limits},
				{ID: "A22", Level: harness.Partial, Note: "the answer of a thread on the shared app-server; one in its own process gives only that a turn ended (codex.R106)"},
			}},
		{Name: "desktop", Title: "Codex Desktop", Desktop: true, CheckedWith: "0.167.0-alpha.4.1",
			Claims: []harness.Claim{
				{ID: "A3", Level: harness.Partial, Note: "one fixed doorbell turn (thread/queue/add); its outcome is unverified (codex.R24)"},
				{ID: "A4", Level: harness.Absent, Note: outOfReach + ": messages are queued"},
				{ID: "A10", Level: harness.Partial, Note: "read from the thread's private records"},
				{ID: "A11", Level: harness.Partial, Note: "as the CLI, with a note that the session is out of reach"},
				{ID: "A12", Level: harness.Absent, Note: "its dialogs are not shown remotely (codex.R55)"},
				{ID: "A13", Level: harness.Partial, Note: limits},
				{ID: "A22", Level: harness.Partial, Note: "only that a turn ended: the Stop hook's input has no answer text (codex.R106)"},
			}},
	}
}

// Display names the harness and its two usage sources (usage.go, oauth.go).
func (Plugin) Display() harness.Display {
	return harness.Display{Name: "Codex", Logo: logo, ShortModel: harness.ModelFamilies("gpt-", "sol", "astra", "luna"),
		UsageFrom: map[string]string{usageSource: "Codex app-server", oauthSource: "ChatGPT"}}
}
