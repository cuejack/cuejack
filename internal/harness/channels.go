package harness

// The channel capability (remote-channels.md): a connected agent's
// platform whose agents are woken by MCP Events. The extension itself is
// the core's (internal/events: its methods, webhook delivery, retries and
// bounds); a channel plugin adds only what its platform needs beside it.

// Channel is a channel plugin.
type Channel interface {
	Plugin
	// MCPCapabilities are added to the remote endpoint's server
	// capabilities, beside the core's; they never replace a key the core
	// sets.
	MCPCapabilities() map[string]any
}
