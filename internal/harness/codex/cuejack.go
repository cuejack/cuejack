package codex

import (
	"regexp"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// Cuejack's own items in a Codex thread. A hosted Codex session's tool lines
// carry no MCP identity (codex-acp sends no tool name and gives an MCP call the
// kind of a shell command, execute), so the plugin does not find bridge calls
// there: they stay ordinary steps.

var cuejackToolWord = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)

// digestID matches a digest id: Send and Steer give it as the client id
// of the user input that delivers the digest, and Codex keeps it on the
// item (clientId). A user's typed input has no such client id.
var digestID = regexp.MustCompile(`^dgt_[0-9a-f]{32}$`)

// ownerInputOf says whether a user message is an owner input, and gives its
// text without the marker line. The record is Codex's own: the client id that
// the submitting client gave, which is an owner input's id only when Cuejack
// gave the message (Input, InputAt, QueueInput). The text must start with the
// marker line, and a line that names an id must name that one. A typed or
// pasted line has another client's id, or none, and stays text.
func ownerInputOf(clientID, text string) (*harness.OwnerInputMark, string) {
	if !harness.IsOwnerInputID(clientID) {
		return nil, text
	}
	mark, rest, ok := harness.OwnerInputIn(text)
	if !ok || (mark.ID != "" && mark.ID != clientID) || !strings.HasPrefix(clientID, "inp_"+mark.Short) {
		return nil, text
	}
	mark.ID = clientID
	return &mark, rest
}

// cuejackCall is an mcpToolCall's Cuejack tool: its server is the
// attached one (ServerName).
func cuejackCall(c codexItem, tool string) string {
	if c.Type == "mcpToolCall" && c.Server == ServerName && cuejackToolWord.MatchString(tool) {
		return tool
	}
	return ""
}

// ToolName is the name Codex shows the model for the tool of the server Cuejack
// configures: mcp__cuejack__<tool>, Codex's mcp__<server>__<tool> form. Codex's
// own collaboration tools (send_message) live in another namespace.
func (Plugin) ToolName(tool string) string { return "mcp__" + ServerName + "__" + tool }
