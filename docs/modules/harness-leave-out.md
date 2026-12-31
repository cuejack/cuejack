# Harness: the owner's leave-out list

## Purpose

The owner's global list of plugins and MCP servers that hosted executor
sessions do not load (owner setting `hostedLeaveOut`), as one neutral
capability of the hosted plugins. Decision "2026-11-14 — Hosted sessions:
owner plugins stay ...": by default a hosted executor loads everything the
owner has; Cuejack never silently takes a capability from an executor; the
list is global for the owner and a profile does not change it. Part of the
harness module (harness.md). The ledger keeps the list (service-settings.md),
the driver
sends it (executor-sleep.md), each plugin applies it
(claude-code-leave-out.md, codex-leave-out.md), the CLI edits it
(cli-leave-out.md).

## Rules

- harness.R79: `harness.LeaveOut` is one harness's list: plugin ids and MCP
  server names as the harness names them, at most 64 entries of 1 to 200
  bytes without spaces or control characters, no repeats (`Check`). A
  hosted plugin that can apply it implements `harness.LeavesOut`; its
  `CheckLeaveOut` refuses the executor bridge's server, never a name the
  owner's configuration lacks: the list is global for the owner, and each
  start decides per entry (harness.R82). A provider without the
  capability takes no list: the setting for it is refused (service.R194),
  the host neither applies nor journals one, and a generic ACP profile
  (no provider) is never affected. Tests: `TestLeaveOutCheckAndLine`,
  `TestLeaveOutIgnoredWithoutTheCapability`.
- harness.R80: The host gives the newest list the daemon sent (prompt and
  pre-wake params `leaveOut`) to the plugin at each adapter start, never to
  a running adapter, and passes what the plugin applies through
  `Launch.LeaveOut` into its `LaunchEnv` and `SessionMeta`, at session/new,
  session/resume and session/load alike. A params without a list keeps the
  one before; a host that starts an adapter with none sent (a new host
  process) uses the one journaled last. The host does not interpret the
  list. Tests: `TestLeaveOutAtEachAdapterStart`,
  `TestLeaveOutFromTheJournal`, `TestCodexLeaveOutReachesTheWrapper`.
- harness.R81: The first prompt each adapter gets carries one line before
  the attempt line when it applied entries: "Not loaded in this session:
  plugin ID, MCP server NAME (owner setting)." (plugins first, each kind
  sorted); an entry not applied is not in it. Later prompts to the same
  adapter do not repeat it; a woken adapter tells its own. Tests:
  `TestLeaveOutAtEachAdapterStart`, `TestOwnerLeaveOutReachesTheSession`,
  `TestCodexLeaveOutReachesTheWrapper`.
- harness.R82: At each start the plugin splits the list
  (`ResolveLeaveOut`) into the entries it applies and those it does not,
  each `harness.NotApplied` with a typed reason: `cannotLeaveOut` (the
  harness cannot leave out one entry of this kind safely; the owner turns
  it off in the harness's own config) or `notAddressable` (the harness's
  override form cannot name it). It decides from the names alone and
  reads no file of the harness, whose process reads its config after the
  start began; it never fails the start and never turns off more than an
  entry names. The session record journals the list (`leaveOut`) and the
  result (`leftOut`, a `harness.LeftOut`); the driver keeps the result as
  the session's typed state, which the views show (service.R196, R206).
  Tests: `TestCodexResolveLeaveOut`, `TestCodexLeaveOutReachesTheWrapper`,
  `TestCodexEntriesNotAppliedAreStated`, `TestClaudeResolveAppliesAll`.

## Conformance

| Provider | Capability | How the list applies | Entries not applied | Proven |
|---|---|---|---|---|
| claude | `LeavesOut` | `_meta.claudeCode.options.settings`: `enabledPlugins` {id: false}, `deniedMcpServers` [{serverName}] (claude.R107) | none: Claude Code takes an unknown name, and the adapter does not tell which exist | probe with Claude Code 2.1.325, claude-agent-acp 0.107.0 (new, resume); fake agent tests (new, resume, load) |
| codex | `LeavesOut` | plugins only, wrapper flags `-c plugins.ID.enabled=false` (codex.R98) | every MCP server (`cannotLeaveOut`: a flag for a server the config lacks fails the start); a plugin id that is not one `-c` path segment (codex.R101) | Codex's parser, config types and plugin loader read from source; stubbed codex only: **not run against a real Codex** until the orchestrator's acceptance |
| generic ACP profile | none | no effect | - | `TestLeaveOutIgnoredWithoutTheCapability` |

## Code map

- `internal/harness/leaveout.go`: `LeaveOut`, `LeavesOut`,
  `Registry.LeavesOutFor`; `Launch.LeaveOut` (hosted.go) and
  `Waker.SessionMeta(Launch)` (wakes.go) carry it.
- `internal/host/leaveout.go`: the list for the next adapter start, its
  journal record and the prompt line; `adapterEnv` (launch.go) resolves
  it, `startAdapter` and `setupSession` (host.go) use the result;
  `internal/executor/journal.go` keeps the result in the session's config
  (`leftOut`).
