package claude

import "github.com/cuejack/cuejack/internal/harness"

// The executor bridge in a hosted Claude session
// (docs/modules/claude-code-bridge.md). Claude Code defers MCP tools behind
// its tool search, so a session had to search for `task_done` before it
// could report. A server config with `alwaysLoad: true` keeps all its tools
// in the prompt and connects the server before the first turn (Claude
// Agent SDK 0.3.323 sdk.d.ts, McpStdioServerConfig.alwaysLoad; Claude Code
// 2.1.325 reads `config.alwaysLoad === true` as serverAlwaysLoad).
// claude-agent-acp 0.109.0 builds the SDK configs of the ACP mcpServers
// from name, command, args and env only (dist/mcp-servers.js), and spreads
// them over `_meta.claudeCode.options.mcpServers`
// (dist/v1/acp-agent.js:7656-7659), so the bridge goes only in options.

// bridgeServers is the `mcpServers` option for bridge be, nil for none.
func bridgeServers(be *harness.BridgeEnv) map[string]any {
	if be == nil {
		return nil
	}
	args := be.Bridge.Args
	if args == nil {
		args = []string{}
	}
	return map[string]any{harness.BridgeServer: map[string]any{
		"type":       "stdio",
		"command":    be.Bridge.Command,
		"args":       args,
		"env":        be.ServerEnv(),
		"alwaysLoad": true,
	}}
}

// BridgeInSession is false: the bridge goes in SessionMeta (bridge.go),
// where its tools can be loaded at the start.
func (Plugin) BridgeInSession() bool { return false }
