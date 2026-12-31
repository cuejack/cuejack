# Claude Code: the executor bridge

## Purpose

How the hosted Claude plugin gives its session the executor bridge
(`cuejack_executor`) so that the bridge's tools are loaded at the start.
Claude Code defers MCP tools behind its tool search; a deferred `task_done`
cost every task one more ToolSearch call before the report. Part of the claude
module (claude-code.md).

Evidence (read-only, no session run; 2026-11-16):

- Claude Agent SDK 0.3.323 `sdk.d.ts`, `McpStdioServerConfig.alwaysLoad`: with
  true, the server's tools are always in the prompt, never behind tool search,
  and the start waits for the server's connection, 5 s at most.
- Claude Code 2.1.325 (binary strings): the MCP config schema of every
  transport takes `alwaysLoad`; a tool is `alwaysLoad` when its server's
  `config.alwaysLoad === true` (or the tool's own `_meta`
  `anthropic/alwaysLoad` is true), and the deferral check returns "not
  deferred" for an `alwaysLoad` tool, unless the process has already
  recorded a deferral for that tool name (`deferralOf`).
- claude-agent-acp 0.109.0 builds SDK configs from the ACP `mcpServers`
  with name, command, args and env only for stdio (`dist/mcp-servers.js`;
  an `acp` server, MCP-over-ACP, becomes an HTTP config without
  `alwaysLoad`), and spreads them over `_meta.claudeCode.options.mcpServers`
  (`dist/v1/acp-agent.js:7656-7659`): an ACP server cannot ask for
  `alwaysLoad`, and an ACP server of the same name replaces the option.
  The adapter gives the servers to Claude Code on its command line
  (`--mcp-config`) when `CLAUDE_CODE_EXECUTABLE` is set, as Cuejack's
  launch does (`hosted.go`, `LaunchEnv`), else in the SDK's initialize request
  (`dist/claude-cli.js`, `cliDelivery`; since 0.109.0 the same rule
  carries the `settings` option: `--settings` under `CLAUDE_CODE_EXECUTABLE`).

Not chosen: `ENABLE_TOOL_SEARCH=false` in the adapter's environment loads
every MCP tool of the owner's servers too (some have tens of tools) in every
request. A per-tool `_meta` from the bridge would put a Claude Code key in the
harness-neutral MCP server and does not make Claude Code wait for the server
before the first turn.

## Rules

- claude.R112: `BridgeInSession` is false. `SessionMeta` puts the bridge
  in `_meta.claudeCode.options.mcpServers` as `{type: "stdio", command,
  args, env, alwaysLoad: true}`, its env the bridge's own with the
  session's host socket and incarnation (`harness.BridgeEnv.ServerEnv`),
  beside the leave-out settings (claude.R107). Tests:
  `TestSessionMetaLoadsTheBridge`, `TestHostedClaude`.
- claude.R113: The same option goes with session/new, session/resume and
  session/load, and the session reports through it; session/new's ACP
  `mcpServers` is empty. Test: `TestClaudeBridgeIsAnAlwaysLoadOption`
  (the fake adapter merges option servers as claude-agent-acp does).

Seen live (haiku on Claude Code 2.1.325, 2.1.326 and 2.1.327, one run per
case): four hosted turns each,
including a resumed session, called `task_done` without a ToolSearch
call. The adapter's MCP startup failure notice covers
only ACP servers, so a bridge that fails to start is no longer named in an
adapter notice; the task still ends without a report (executor driver).

## Code map

`internal/harness/claude/bridge.go`: `bridgeServers` and `BridgeInSession`;
`SessionMeta` (wakes.go) adds them. `internal/acp/acptest/wakes.go`:
`sessionServers` and servers.log in the fake adapter.
