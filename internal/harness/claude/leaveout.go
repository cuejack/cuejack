package claude

import (
	"fmt"
	"regexp"

	"github.com/cuejack/cuejack/internal/harness"
)

// The owner's leave-out list in a hosted Claude session
// (docs/modules/claude-code-leave-out.md). claude-agent-acp spreads
// `_meta.claudeCode.options` into the Claude Agent SDK's options and gives
// `settings` to Claude Code as its flag tier, which wins over the owner's user
// settings and changes no file. `enabledPlugins: {ID: false}` stops a plugin,
// its MCP servers and its skills; `deniedMcpServers` stops an MCP server by
// name. Nothing else is sent: never `strictMcpConfig` or another option that
// drops what the owner did not name, so the owner's CLAUDE.md, skills, hooks,
// other plugins and servers stay.

// pluginID is a Claude Code plugin id, name@marketplace.
var pluginID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*@[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckLeaveOut takes plugin ids of the form name@marketplace and any MCP
// server name but the executor bridge's.
func (Plugin) CheckLeaveOut(l harness.LeaveOut) error {
	for _, p := range l.Plugins {
		if !pluginID.MatchString(p) {
			return fmt.Errorf("claude plugin id %q must be name@marketplace", p)
		}
	}
	for _, s := range l.MCPServers {
		if s == harness.BridgeServer {
			return fmt.Errorf("MCP server %s is the executor bridge; a hosted session needs it", s)
		}
	}
	return nil
}

// leaveOutSettings is the Claude Code settings for a list, empty for an
// empty one.
func leaveOutSettings(l harness.LeaveOut) map[string]any {
	settings := map[string]any{}
	if len(l.Plugins) > 0 {
		off := map[string]bool{}
		for _, p := range l.Plugins {
			off[p] = false
		}
		settings["enabledPlugins"] = off
	}
	if len(l.MCPServers) > 0 {
		denied := make([]map[string]string, len(l.MCPServers))
		for i, s := range l.MCPServers {
			denied[i] = map[string]string{"serverName": s}
		}
		settings["deniedMcpServers"] = denied
	}
	return settings
}

// ResolveLeaveOut applies every entry: a plugin or server the owner's
// configuration lacks is no error for Claude Code, and the adapter does
// not tell which exist.
func (Plugin) ResolveLeaveOut(l harness.Launch) harness.LeftOut {
	return harness.AllApplied(l.LeaveOut)
}
