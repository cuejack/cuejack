# Claude Code: the leave-out list and Remote Control off

## Purpose

How the hosted Claude plugin applies the owner's leave-out list
(harness-leave-out.md) to a session, and keeps Remote Control off and auto
mode's refusal of unchecked calls in it (R122). Evidence: a probe (Claude Code
2.1.325, claude-agent-acp 0.107.0, synthetic plugin and servers in a temporary
home). claude-agent-acp spreads `_meta.claudeCode.options` into the Claude
Agent SDK's options and gives
`settings` to Claude Code as the flag tier, which wins over the owner's
user settings and changes no file. Part of the claude module
(claude-code.md).

## Rules

- claude.R107: A listed plugin goes as `settings.enabledPlugins` {id:
  false} and a listed MCP server as `settings.deniedMcpServers`
  [{serverName}], under `_meta.claudeCode.options`, beside
  `emitRawSDKMessages`. An empty list adds no setting. Test:
  `TestSessionMetaCarriesTheLeaveOut`.
- claude.R108: The same `_meta` goes with session/new, session/resume and
  session/load (a wake after a sleep). Tests:
  `TestLeaveOutAtEachAdapterStart`, `TestOwnerLeaveOutReachesTheSession`.
- claude.R109: Nothing else is sent but Remote Control off (R119) and
  auto mode's refusal (R122): never
  `strictMcpConfig` or another option that drops what the owner did not
  name, so CLAUDE.md, skills,
  hooks, other plugins and servers stay. Test:
  `TestSessionMetaCarriesTheLeaveOut`.
- claude.R110: A plugin id has the form name@marketplace; the executor
  bridge's server cannot be listed; any other server name is accepted,
  installed or not. Each start applies every entry (`ResolveLeaveOut`):
  Claude Code takes a name it lacks, and the adapter does not tell which
  exist. Tests: `TestClaudeCheckLeaveOut`, `TestClaudeResolveAppliesAll`.

- claude.R119: Every hosted session asks for Remote Control off at its
  start: `settings.remoteControlAtStartup: false` in the same
  `_meta.claudeCode.options`, at session/new, session/resume and
  session/load, with or without a list. Reason: from claude-agent-acp
  0.113.0 (#1523) the adapter connects a session to claude.ai Remote
  Control when Claude Code's `initializationResult` says
  `remote_control_auto_enable`; it then holds the first prompt until that
  network call answers, writes a "Remote Control connected" line with the
  session URL into the transcript (Cuejack declares no
  `session.notices`), and a person can type into the executor from another
  client (the owner 2026-11-27: off when a switch exists). Tests:
  `TestSessionMetaTurnsRemoteControlOff`,
  `TestLeaveOutAtEachAdapterStart`, `TestSessionMetaCarriesTheLeaveOut`.

- claude.R122: Every hosted session sends `askWhenAutoModeCannotCheck:
  false` in the same `_meta.claudeCode.options`, at session/new,
  session/resume and session/load, so in mode `auto` a tool call whose
  safety check cannot run (for example behind a gateway) is refused, as
  before claude-agent-acp 0.117.0. Reason: 0.117.0 (#1814) turns the
  option on by default and then asks the client about such a call, on
  the assumption that a person answers (dist/permissions/modes.js); the
  host answers a request by profile policy too (host.R8, `autoAllow` by
  tool name), so the call could be allowed with no person. The adapter takes the client's
  `false` over its default (dist/v1/acp-agent.js, `AUTO_MODE_ASKS` before
  `userProvidedOptions`). Tests:
  `TestSessionMetaRefusesUncheckedAutoModeCalls`,
  `TestSessionMetaCarriesTheLeaveOut`, `TestLeaveOutAtEachAdapterStart`.

### Remote Control: the evidence and its boundary

Claude Code 2.1.332 (binary strings) resolves `remote_control_auto_enable`
as: off in a remote environment (`CLAUDE_CODE_REMOTE`); else a project or
local `false`; else the first source that sets `remoteControlAtStartup`
in the order policySettings, flagSettings, userSettings (then the legacy
`~/.claude.json` copy); else the organization policy default or
Anthropic's rollout. Flag and policy sources are always enabled. The
adapter has no switch of its own. Up to claude-agent-acp 0.113.0 it gave
the session's `settings` to the CLI as `--settings` when
`CLAUDE_CODE_EXECUTABLE` is set, which Cuejack does (hosted.go); from
0.114.0 (#1741) it sends them, and the MCP servers, over stdin in the
SDK's initialize request (an older CLI than the adapter's minimum fails
the session at start, harness.R144). Claude Code takes both as the flag tier.
Probe 2026-11-27 (the real CLI 2.1.332, initialize only, no prompt,
temporary home whose user settings say `remoteControlAtStartup: true`):
without the flag setting `remote_control_auto_enable` was true, with it
false. Probe 2026-12-02 (Claude Code 2.1.334, Agent SDK 0.3.333, same
home): no setting true; the setting over stdin false, `get_settings`
names it `flagSettings`; the setting as `--settings` false. Probe 2026-12-05
(claude-agent-acp 0.115.0, whose CLI delivery and Remote Control code are
unchanged; same CLI, SDK and home): the same three results. Probe 2026-12-08
(Claude Code 2.1.337, Agent SDK 0.3.337, claude-agent-acp 0.115.1, whose
CLI delivery is unchanged and whose Remote Control file only moves a
command helper out; same home): the same three results. Probe 2026-12-09 (the
same CLI, Agent SDK and adapter; only the top-level ACP SDK copy moved to
2.13.2): the same three results. Probe 2026-12-11 (the same CLI; Agent SDK
0.3.341 and claude-agent-acp 0.117.0, whose CLI
delivery and Remote Control files are unchanged): the same three results.
Newest probe 2026-12-22 (Claude Code 2.1.355, Agent SDK 0.3.355,
claude-agent-acp 0.119.1): the
same three results.

Boundary: a managed policy (`policySettings`) that sets
`remoteControlAtStartup: true` wins over Cuejack; such a session connects.
Notice it by a transcript line "Remote Control connected" ("Continue this
session from claude.ai/code ..."), or "Could not start Remote Control" when
the call failed. A person can still type `/remote-control` into a session;
nothing stops that.

Not proven yet: that a flag-tier
`enabledPlugins` merges with the owner's map rather than replacing it, with
two user plugins and one listed (the probe had one plugin).

## Code map

`internal/harness/claude/leaveout.go`: `CheckLeaveOut` and the list's
settings; `SessionMeta` (wakes.go) adds them and Remote Control off.
