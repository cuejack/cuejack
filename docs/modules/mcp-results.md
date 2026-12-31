# MCP: tool results and errors

## Purpose

The shape of what a tool returns: a tool error as an MCP tool result
with its service code, and results as structured content with their
compact lines, views and guidance. Part of the mcp module; its purpose,
other rules and code map are in mcp.md.

## Rules

- mcp.R7: Every tool error is an MCP tool result with `isError`, text
  `CODE: MESSAGE` and structured `{"error": {"code", "message"}}`, where the code
  is the service code (service.R4). A daemon that cannot be reached is
  `unavailable`. Unknown tool names are JSON-RPC errors. Tests:
  `TestOriginatorToolsOverStdio`, `TestRequestKeyRetry`.
- mcp.R9: Results are structured content, mirrored as compact JSON text,
  and are agent views (service.R13): no originator binding of any
  session. `tasks` and `cancel` return compact lines without the brief or
  key (`taskId`, `contextId`, `profile`, `provider`, one-line `options`,
  `state`, `reason`, `cancelRequested`, `outcome`, one-line `summary`,
  `accepted`, `updatedAt`); a `tasks` line also has `next` for an
  `input-required` task or one with a request that waits for the caller,
  whatever its state (with `approvalId`, `questionId`; service.R34) and,
  in the `assigned` list, for a task not ended, with the `attemptId` to
  answer with; each `next` is the line a notice of that state gives
  (`delivery.Next`). `accept` returns a line per id (mcp.R33). A closed
  context's line (accept and cancel with `close`) carries `contextId` and
  `closed`, and more only when something stays that a close normally
  removes: its `workspace`, `in use` with `usedBy` (the other open
  contexts), kept or not removable now (name, path, branch, `state`,
  `detail` or `cleanupNow`, `next`), or removed with a branch that stays
  (`branch`, why; after the cleanup and in a repeat from its record,
  `KeptBranch`); never the context record. Residual: a branch kept because
  no base can prove its merge has no such record, so only the first answer
  names it.
  Tests: `TestCloseSaysWhoKeepsTheWorkspace`,
  `TestRepeatedAcceptNamesTheKeptBranch`. `tasks` lists open tasks
  unless `all`, and pages with `cursor` and `nextCursor` (service.R16).
  `notices` returns one entry per notice: `id`, `taskId`, `kind`,
  `outcome`, `approvalId`, the `summary` (originator.R57) and `next`, as a pushed
  digest says (an `update` is handled like a `result`; an idle entry
  with the host's detail has none, originator.R13); an imported notice
  adds `machine` (federation.R18). Beside the entries, `note` is the
  digest's note for a message or task from another agent and `next` says
  to ack the handled ids with `ack` on the next call. A `message` entry
  has no task: it carries `messageId`, `from`, `fromName`, `thread`,
  `replyTo`, `hop`, `note` and the full `text`, never cut, and for an
  executor sender `fromTask` and `fromContext`, with the reply route of
  messages.R9 in its `next`; an `undeliverable` entry names the message
  and `to`. `send` returns the receipt (messages.R3).
  `OriginatorToolNames` lists the tools that Claude Code's plugin pre-approves.
  `task` returns the task view (mcp.R44, R45) without the brief unless
  `brief` is set (`briefBytes` gives its length), the task's report
  once, an earlier attempt's own report (service.R14) as its outcome and
  first summary line, and with `detail` the options once;
  `highPermission` only on the task. `effective` is what is in effect
  now: the context's latest observation (a later setup after the
  adapter's recovery, or an adjustment), else the first setup, else
  `resolved` until the session reports, with that observation's
  `unverified` settings; `requested` and `resolved` show only where they
  differ from it. The `adjustment` is left out only when it adds
  nothing: no adjust asked or answered, no error or side effect, and the
  same settings as `effective`; never by the revision alone. On a task
  that waits for the caller, `task` also returns `approvalId` and
  `approval` (the request's `toolCall` with its `detail` (host.R39),
  `options` and state) and `questionId` and `question` (its form field
  by field), the first of each that waits (service.R14), without the
  executor's raw request, so `respond` (mcp.R31) needs no other read.
  `notices` waits at most 50 s (`waitSeconds`),
  below Codex's default 60 s tool timeout. Tests:
  `TestOriginatorToolsOverStdio`, `TestTasksToolPages`,
  `TestNoticesNameTheReplyRoute`, `TestPeerTaskRetryAfterReconnect`,
  `TestTaskViewShowsOptionsOnce`, `TestTaskViewShowsTheSettingsInEffectNow`;
  validation: `scripts/smoke.py`.

## Code map

- `internal/mcp/originator.go`: originator tools over a `Service`, their views and errors.
- `internal/mcp/executor.go`: executor bridge: host reports/sends and local service task reads.
