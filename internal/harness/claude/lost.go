package claude

import "encoding/json"

// AgentLost reads claude-agent-acp 0.119.2's internal error for a session
// whose Claude Code process or stream ended (acp-agent.js): exactly one of two
// messages, without data. A turn's own failure can give the same error; that
// costs one restart of the adapter.
func (Plugin) AgentLost(code int, message string, data json.RawMessage) bool {
	return code == -32603 && len(data) == 0 &&
		(message == "Internal error: The Claude Agent process exited unexpectedly. Please start a new session." ||
			message == "Internal error: The Claude Agent session has ended. Please start a new session.")
}
