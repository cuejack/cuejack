# Codex: the leave-out list

## Purpose

How the hosted Codex plugin applies the owner's leave-out list
(harness-leave-out.md). codex-acp 2.6.0 takes no per-session options in
`_meta` and reads Codex's config once per adapter, and one adapter serves
one session (host.R1), so the list goes in the CODEX_PATH wrapper
(host.R12). Codex leaves out plugins only: **a Codex MCP server is never
left out.** The keys and their effect come from reading Codex's source at
61635845. Not run against a real Codex: the orchestrator's acceptance proves
it. Part of the codex module (codex.md).

Why no MCP server: `mcp_servers.NAME.enabled=false` makes the server's
table when no config layer defines it, and a server table without a
transport fails the whole start (`config/src/mcp_types.rs`, "invalid
transport"). Only the Codex process knows its layers, and it reads them after
Cuejack wrote the wrapper. A read of the config by Cuejack before the start
cannot be bound to that start: the files can change between them, a relative
path resolves elsewhere, and a file can block the read. So the owner turns such a server off in the Codex config.

## Rules

- codex.R98: The wrapper passes the applied plugins after the profile's
  config and the bridge as `-c plugins.ID.enabled=false`, sorted. Codex's
  `-c` parser keeps the text before the first `=` and splits it at every
  `.`, with no quoting (`utils/cli/src/config_override.rs`,
  `config/src/overrides.rs`), so the id is one plain segment; a quoted key
  would name a different key. Tests:
  `TestCodexPluginFlagAddressesTheID`,
  `TestCodexLeaveOutReachesTheWrapper` (stubbed codex: the arguments reach
  the adapter).
- codex.R99: Setting the list refuses only the executor bridge's server;
  every other name is kept for each start to decide (codex.R101). Test:
  `TestCodexCheckLeaveOut`.
- codex.R100: The wrapper's name carries its content hash, so an adapter
  started with another list gets another file, and a running adapter's
  file is never rewritten. Test: `TestCodexLeaveOutReachesTheWrapper`.
- codex.R101: Each start decides from the names alone and reads no file.
  Every MCP server entry is `cannotLeaveOut` and never in the wrapper. A
  plugin id is applied when it is one `-c` path segment (no `.`, `=`,
  quote, backslash or space) and not the plugins' `_default` member,
  else `notAddressable`. A plugin Codex does not have is applied: every
  `PluginConfig` member is optional (`config/src/types.rs`), and
  `load_plugin` (`core-plugins/src/loader.rs`) returns a plugin whose
  `enabled` is false before it looks for its installation, so no error
  comes of it. Tests: `TestCodexResolveLeaveOut`,
  `TestCodexPluginFlagAddressesTheID`, `TestCodexLeaveOutReachesTheWrapper`
  (a config replaced after the start and a FIFO config change nothing),
  `TestCodexEntriesNotAppliedAreStated`.

## Code map

`internal/harness/codex/leaveout.go`: `CheckLeaveOut`, `ResolveLeaveOut`
and the flags; `wrapper` (hosted.go) appends them.
