package claude

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// Cuejack's own items in a Claude Code conversation.

// pluginName is the Claude Code plugin's name, as a transcript names the
// plugin that submitted a prompt (origin.name).
const pluginName = "cuejack"

// originatorServers are the MCP server names Claude Code knows Cuejack's
// originator server by: the plugin's, and one added by hand.
var originatorServers = []string{"plugin_" + pluginName + "_cuejack", "cuejack"}

var cuejackToolWord = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)

// mcpTool returns the tool of an MCP tool name mcp__<server>__<tool> for
// one of servers.
func mcpTool(name string, servers ...string) (string, bool) {
	for _, server := range servers {
		if t, ok := strings.CutPrefix(name, "mcp__"+server+"__"); ok && cuejackToolWord.MatchString(t) {
			return t, true
		}
	}
	return "", false
}

// cuejackCall is a transcript call's Cuejack tool, by its tool name only,
// and its input for the core.
func cuejackCall(x block) (string, string) {
	t, ok := mcpTool(x.name, originatorServers...)
	if !ok {
		return "", ""
	}
	return t, compact(x.input)
}

// CuejackCall finds a bridge call in a hosted session's tool line by the
// tool name claude-agent-acp sends with every tool call (name); a title,
// which for a shell call is its command, is never read.
func (Plugin) CuejackCall(name string) (string, bool) { return mcpTool(name, harness.BridgeServer) }

// origin is who submitted a user row: Claude Code records a plugin's
// $.prompt.submit as kind plugin with the plugin's name, and asUser when
// the plugin gave the user's words (an owner input).
type origin struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	AsUser bool   `json:"asUser"`
}

// digestOf is the digest Cuejack's Mod submitted as a row: only a row the
// transcript records as Cuejack's plugin prompt, not the user's words,
// whose text ends with a digest's footer. A copy the user typed or pasted
// has no such origin.
func digestOf(raw json.RawMessage, text string) string {
	var o origin
	if json.Unmarshal(raw, &o) != nil || o.Kind != "plugin" || o.Name != pluginName || o.AsUser {
		return ""
	}
	return delivery.DigestIn(text)
}

// ownerInputOf says whether a user row is an owner input that Cuejack's Mod
// gave, and gives its text without the marker line. A copy the user typed or
// pasted has no such origin.
func ownerInputOf(raw json.RawMessage, text string) (*harness.OwnerInputMark, string) {
	var o origin
	if json.Unmarshal(raw, &o) != nil || o.Kind != "plugin" || o.Name != pluginName {
		return nil, text
	}
	mark, rest, ok := harness.OwnerInputIn(text)
	if !ok {
		return nil, text
	}
	return &mark, rest
}

// appendedInput reports whether an isMeta row is an owner input the Mod
// appended into a turn (a Now input): Claude Code marks every appended row
// isMeta, and the row's first text is the input's.
func appendedInput(origin, content json.RawMessage) bool {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var blocks []contentBlock
		if json.Unmarshal(content, &blocks) != nil || len(blocks) == 0 || blocks[0].Type != "text" {
			return false
		}
		text = blocks[0].Text
	}
	mark, _ := ownerInputOf(origin, text)
	return mark != nil
}

// noteBlocks is the user block of a plugin_note row, the record of a message
// that a plugin appended into a turn: the row names the plugin, as a user row's
// origin does. Only an owner input or a digest of Cuejack's gives one; a preview
// gives none, for its notices come again after the turn. rowUuid is the id of the
// appended row, so a row of another id is a copy, not the message's place.
func noteBlocks(r transcriptRow, cuts []jsonl.Cut) []block {
	a := r.Attachment
	if a.Type != "plugin_note" || a.Plugin != pluginName || a.RowUUID != r.UUID {
		return nil
	}
	text := strings.Join(a.Content, "\n")
	b := block{kind: "user", text: shownText(text, cuts), at: r.Timestamp}
	b.userMarks(json.RawMessage(`{"kind":"plugin","name":"`+pluginName+`"}`), text)
	if b.owner == nil && b.digest == "" {
		return nil
	}
	return []block{b}
}

// ToolName is the name Claude Code shows the model for the plugin server's
// tool: mcp__plugin_cuejack_cuejack__<tool>. An originator is bound through the
// plugin, so the plugin's server is the one its session has.
func (Plugin) ToolName(tool string) string { return "mcp__" + originatorServers[0] + "__" + tool }
