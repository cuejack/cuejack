// Package openai is the channel plugin of OpenAI's connected agents
// (ChatGPT Work chats, dots), which subscribe over the remote MCP endpoint
// with MCP Events by webhook (docs/modules/openai.md). The extension is the
// core's (internal/events); this package adds only what ChatGPT needs
// beside it: the draft capability key its documentation names.
package openai

import "github.com/cuejack/cuejack/internal/harness"

// Name is the plugin name.
const Name = "openai"

// Plugin is the OpenAI channel plugin.
type Plugin struct{}

// New is the plugin.
func New() Plugin { return Plugin{} }

func (Plugin) Name() string { return Name }

// MCPCapabilities add the draft's top-level "events" key, kept only because
// ChatGPT documents it as the one it reads
// (https://developers.openai.com/plugins/build/mcp-events).
// Remove it when that page moves to the extension key.
func (Plugin) MCPCapabilities() map[string]any {
	return map[string]any{"events": map[string]any{}}
}

var _ harness.Surfaced = Plugin{}

// Title names the connected agents of this channel for the capability map.
func (Plugin) Title() string { return "ChatGPT" }

// Surfaces is the channel's one integration: a ChatGPT chat with a remote
// grant and MCP events. The acceptances saw a dot wake, never a chat.
func (Plugin) Surfaces() []harness.Surface {
	return []harness.Surface{{Name: "channel", Title: "ChatGPT (remote grant, MCP events)",
		Claims: []harness.Claim{{ID: "A3", Level: harness.Partial,
			Note: "a dot (an always-on agent), woken by a message; no run showed an ordinary chat wake, or a wake by a task's report."}}}}
}
