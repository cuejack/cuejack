# MCP: the turn hook tool

## Purpose

The tool that a harness's own turn hooks call, and how the originator server
offers a tool that the model never sees. Part of the mcp module; its purpose,
other rules and code map are in mcp.md. The Codex hooks that call it are
codex-hooks.md.

## Rules

- mcp.R51: The `hook` tool serves one call from a session's own turn hook.
  It takes `event` (UserPromptSubmit or Stop for a handoff; the state-only
  events of mcp.R61; PostToolUse, mcp.R111), `turn_id` and the fields of mcp.R61. One 5 s bound
  starts at the call's entry and covers binding, decoding and the service's
  handoff; once it passes, nothing is handed (the ledger's
  transaction ends with it, task.R46). It names the caller as every call (mcp.R6), but
  without the binder's side effects where the binder offers that
  (`Identify`; the Codex binder): a hook call neither joins the roster nor
  registers an address; only a binder's load binds (mcp.R61). Then it asks
  the service (`Hook`, agent role). At Stop or UserPromptSubmit the service
  hands one digest of the originator's pending notices and records it
  delivered (`HandDigest`, task.R46). The tool's text is the hook output
  Codex reads: `{"decision":"block","reason":<digest>}` at Stop, and
  `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":<digest>}}`
  at a turn start; with nothing pending it is empty, so the turn ends as it
  would. A second call gets nothing for notices already handed. The service
  records `hookAt` on an originator that has a record, and after a handoff
  starts the plugin's withdrawal of its queued wake in the background
  (harness.R15); the answer does not wait for it. A session without a load
  that only runs hooks and never called Cuejack gets nothing and leaves no
  record, and so does a helper session (codex.R36). A refused call (an
  unknown event, a failed binding, the bound passed) is a tool error, shown
  as a failed hook, and delivers nothing. In a Cuejack executor session
  (`Nested`, `CUEJACK_ROLE=executor`) the tool answers an empty text and
  calls nothing, also when nested delegation is on. Tests:
  `TestHookToolHandsTheDigestOnce`, `TestHookToolInAnExecutorGivesNothing`,
  `TestHookDeadlineCoversBinding`, `TestHookOfAHelperSessionLeavesNoRecord`,
  `TestHookHandsTheDigestOnce`.
- mcp.R61: The `hook` tool also takes SessionStart, Interrupt and
  PermissionRequest, with `session_id`, `cwd`, `transcript_path` (a string
  or null), `source` and `tool_name`, each passed only by the entries whose
  input has it (codex.R21). These three report state only: the tool
  answers an empty text at once, hands no digest and gives no
  PermissionRequest decision, so Codex shows its own approval. A binder
  that observes hooks (harness.R17, the Codex binder with a load) sees each
  call after its handoff: UserPromptSubmit before it, Stop after it with
  whether a digest was handed, also when the handoff failed (the turn then
  ends). A hook call that Codex makes while the MCP child still starts
  fails in Codex and never reaches Cuejack (probe, `appserver_desktop`). It
  loses no notice: `HandDigest` runs only for a call that arrives, so the
  notices wait for the thread's next hook or the doorbell (codex.R22,
  R24). Tests: `TestHookToolHandsTheDigestOnce`,
  `TestTheCodexRelayIsTheThreadsLoad`,
  `TestOnlyASessionsChildHoldsALoad`, `TestRelaySaysWhatItsProcessIs`.
- mcp.R111: The `hook` tool also takes PostToolUse, with `turn_id`,
  `session_id` and `tool_name` (codex.R104): a binder that observes hooks
  sees it before the service call, and the tool hands no digest; its only
  answer is the pointer of mcp.R115. Tests:
  `TestHookToolHandsTheDigestOnce`, `TestHookToolPointsAfterAToolCall`.
- mcp.R115: At PostToolUse the service answers a payload-free pointer on every
  call while the originator has notices not yet delivered (`PendingFor`,
  task.R233, a read-only snapshot): one line with their count and the
  spelled notices tool (`delivery.Tools.Pointer`), "Read 2 pending Cuejack
  notices now with the mcp__cuejack__notices tool: they can change your
  current work.", as the hook's `additionalContext` (`hookEventName`
  PostToolUse). No notice id and no content: the content comes only
  through the `notices` pull, which delivers it (task.R234), so the
  pointer stops; an ignored pointer repeats on the next tool call (about
  25 tokens). The service keeps no record. A pointer Codex drops, a failed
  read, or a model that ignores it loses nothing: the notices stay for the
  pull, the Stop and UserPromptSubmit hooks and the doorbell. A failed
  read answers an empty text, not a hook error. Steer and interrupt
  messages are not counted. Measured with real Codex CLI 0.169.1. Tests:
  `TestPostToolUsePointsUntilPulled`, `TestHookToolPointsAfterAToolCall`,
  `TestPendingForCountsAndWritesNothing`.
- mcp.R112: Removed before merge (2026-11-18): a hook
  result named a held hand that the relay confirmed after writing it.
- mcp.R113: Removed before merge (2026-11-18): nested
  bounds of a hook call.
- mcp.R52: A server's `Unlisted` tools answer `tools/call` but are never in
  `tools/list`, so the model's tool set stays that of mcp.R5 (decision
  "Native Claude Code features first; the tool set stays") and the catalog
  revision does not change. The originator server offers `hook` this way, on
  stdio and behind a relay. The loopback remote endpoint does not offer it.
  Test: `TestHookToolHandsTheDigestOnce`.

## Code map

- `internal/mcp/hook.go`: the tool and its hook output.
- `internal/mcp/server.go`: `Server.Unlisted`.
- `internal/service/hooks.go`: `Service.Hook` and its pointer.
- `internal/delivery/digest.go`: `Tools.Pointer`, the pointer's text.
