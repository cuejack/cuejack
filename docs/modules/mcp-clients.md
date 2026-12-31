# MCP: client configurations

## Purpose

The ready-to-paste configurations of the join mode server (`cuejack mcp
--originator`, mcp-originator.md) for stdio MCP clients that `integrate
claude` and `integrate codex` do not cover. Part of the mcp module; its
purpose, other rules and code map are in mcp.md. `integrate mcp --print`
(cli.R48) and the menu bar's Settings (menubar.R19) show the same text.

## Rules

- mcp.R37: `ClientConfigs(command, stateDir)` gives one configuration per
  client, in display order: Claude Code (as an alternative to the plugin),
  Cursor, VS Code, Windsurf, Antigravity CLI and a generic form, each with its `--client`
  name, display name, where it goes and its text. The server is `cuejack`;
  it runs `command` with `--state-dir STATE` only when `stateDir` is not
  empty (the caller leaves it empty for the default `~/.cuejack`), then
  `mcp --originator`. A plugin whose harness adds a server with its own
  command gives that text (`harness.MCPAdder`): Antigravity CLI's, `agy mcp add
  cuejack -- COMMAND ARGS`, quoted for a POSIX shell. Nothing is written. `ClientNote` is the one line
  shown with them: these clients get no push; a result waits in Cuejack
  until the agent looks (`notices`), and after its turn has ended the user
  writes to it; the harnesses with an integration get push through `cuejack
  integrate NAME` (`integration.Named`). Tests: `TestIntegrateMCPPrints`,
  `TestPrintedMCPConfigRunsAJoinModeClient`,
  `TestWebMCPConfigurationMatchesTheCLI`.

## Sources

Checked against each client's documentation on 2026-10-14. Two real clients
did the whole job with the printed text: Claude Code, with the inner object in
`claude mcp add-json`, and agy, with the
generic form's command and arguments in `agy mcp add`. No real Cursor, VS Code
or Windsurf loaded its text.

- Claude Code (https://code.claude.com/docs/en/mcp): the `mcpServers`
  wrapper of a project's `.mcp.json`, a stdio server's `type`, `command`
  and `args`, and `claude mcp add-json` with the inner server object and
  `--scope user`.
- Cursor (https://cursor.com/docs/mcp): `mcpServers`, a stdio server's
  `type`, `command` and `args`, and the two locations `~/.cursor/mcp.json`
  and a project's `.cursor/mcp.json`.
- VS Code
  (https://code.visualstudio.com/docs/agents/reference/mcp-configuration):
  the `servers` key, a stdio server's `type`, `command` and `args`, a
  workspace's `.vscode/mcp.json` and the "MCP: Open User Configuration"
  command.
- Windsurf: https://docs.windsurf.com/windsurf/cascade/mcp redirects to
  Devin Desktop's https://docs.devin.ai/desktop/cascade/mcp, which gives
  the `mcpServers` form with `command` and `args`, the "Open MCP config
  file" command, and the file `~/.config/devin/mcp_config.json` (or
  `$XDG_CONFIG_HOME/devin/mcp_config.json`). The printed text names the
  command, not a path: older Windsurf versions used another file, and no
  versioned source for it was found.
- Antigravity CLI: `agy mcp add --help` of agy 1.6.4: flags first, `--` before
  the server's command.
- Generic: a template in the `mcpServers` form most stdio clients read; it
  is not a verified format of any one client.

## Code map

`internal/mcp/clients.go`: `ClientConfigs`, `ClientNames`, `ClientNote`.
