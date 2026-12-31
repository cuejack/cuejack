package host

import "github.com/cuejack/cuejack/internal/acp"

// noteTool keeps the latest ACP status of the turn's tool calls for
// toolFailure. A call counts only from a valid tool_call of this turn; an
// update for a call this turn did not start changes nothing. A tool frame
// without a readable id (ok false), or more calls than titleMemory, leaves
// the turn's calls unknown.
func (c *compactor) noteTool(kind string, call acp.ToolCallRef, ok bool) {
	if !ok {
		c.callsUnknown = true
		return
	}
	if _, seen := c.calls[call.ToolCallID]; !seen {
		if kind != "tool_call" {
			return
		}
		if len(c.calls) >= titleMemory {
			c.callsUnknown = true
			return
		}
		if c.calls == nil {
			c.calls = map[string]string{}
		}
		c.calls[call.ToolCallID] = ""
	}
	if call.Status != "" {
		c.calls[call.ToolCallID] = call.Status
	}
}

// toolFailure is how many tool calls turn started when every one of them
// ended with ACP status "failed"; 0 with no call, any call not failed, or the
// turn's calls unknown. It carries no tool output: that is free text, which
// may hold what a secret answer gave.
func (c *compactor) toolFailure(turn int) int {
	if c.turn != turn || c.callsUnknown || len(c.calls) == 0 {
		return 0
	}
	for _, status := range c.calls {
		if status != "failed" {
			return 0
		}
	}
	return len(c.calls)
}
