# MCP: originator server

## Purpose

The originator server's tools, binders, key handling and guards. Part of the mcp module; its purpose, other rules and code map are in mcp.md.

The arguments and results of single tools (mcp.R33, R34, R36, R69-R71,
R86, R90, R107) are in mcp-originator-tools.md.

## Rules

- mcp.R5: The originator server offers exactly `delegate`,
  `tasks`, `task`, `notices`, `accept`, `cancel`, `claim`, `respond`
  (mcp.R31), `providers`, `usage` (mcp.R95), `agents` (roster.R9), `send`
  (mcp.R133), `report` (peer.R6) and `no_reply_needed` (mcp.R132; not for an
  executor), always the whole list, since Codex does not act on
  `notifications/tools/list_changed`. There is no `ack` tool: `notices`
  takes `ack`, and a pushed digest needs none; the `ack` argument says
  both. No tool only closes: `accept` and `cancel` take `close` (mcp.R33,
  R34). A removed tool's name is an unknown tool. Input schemas are
  closed objects with a description per argument; arguments decode
  strictly, and an unknown or mistyped argument is `invalid_argument`
  naming the argument, never a Go type. A description says in one or two
  short STE sentences what the tool does and when to use it. The list
  (Go's JSON encoding) stays within 12,600 bytes without the join mode
  and 15,700 with it (`TestOriginatorToolsStayShort`;
  mcp.R63, R90, R108). Each cap is the size of 2026-11-18 (11,401 and
  14,350) plus about 5%, rounded up to 100:
  a cap fitted to today's bytes fails on every edit, not on growth; the
  margin lets a sentence in, and a new tool or schema field still needs
  a raised cap with its reason. 2026-12-15: 12,000 became 12,300 for
  delegate's `members` and `finalizer` (swarm.R22). 2026-12-29: 13,000 and 16,100
  for `no_reply_needed`, then 12,600 and 15,700 without `message`.
  `initialize` and `server/discover` carry short usage instructions. In
  join mode only, `join` and `leave` (roster.R11, R13) lead the list,
  every other tool requires `handle`, and the instructions start with
  "call join once"; `OriginatorToolNames` and the other modes never list
  them.
  Tests: `TestOriginatorToolsOverStdio`, `TestClaimToolMovesTheRole`,
  `TestAutomaticClientsNeverSeeJoin`.
- mcp.R6: One `Binder` names the originator of each `tools/call`, per
  call, before the arguments are decoded, and removes the fields it
  consumed; a failure is a tool error and nothing reaches the daemon. The
  plugin of `--client NAME` builds it (harness.R3); its refusals
  (`*harness.BindError`) are `permission_denied`, or `invalid_argument`
  for malformed arguments. `--client codex` binds to `_meta.threadId` as
  `codex:<threadId>` and never reads `_meta.sessionId` (the root thread
  for a subagent); without `threadId`, `permission_denied`.
  `--originator ID` binds every call to `ID`. A bare `--originator` (last,
  or followed by another flag) binds each call to the joined handle in
  its `handle` argument, which it removes, after the daemon checks the
  handle for this connection (roster.R12); without one,
  `permission_denied` "call join first". `--client claude` binds to the
  session the Cuejack Mod named for the call's
  `_meta["claudecode/toolUseId"]` (claude.R3, service.R238), else to the
  `session_id` argument that a Mod loaded before that rule writes, which it
  removes; two that differ are refused. It serves only a live session (service.R23). A missing id or a session whose waiter never registered
  is `permission_denied` with what the human should check (the Claude Code
  version, `claude plugin list`, the modes that turn Mods off, `cuejack
  integrate status`, `claude --debug`). A session whose waiter registered
  but is not live (late past `task.WaiterTimeout`, 90 s, or released; the
  typed `Registered`) is a short `permission_denied`: the reason with its
  time, that Cuejack knows the session, and to retry. Any other mode rejects
  `session_id` as an unknown argument. The originator is routing metadata
  under same-account trust, never authority: without a loaded Mod a model
  could present another live session's id.
  Tests: `TestCodexBindsThreadID`, `TestExplicitOriginator`,
  `TestClaudeBindsLiveSessions`, `TestJoinedConversationsStaySeparate`,
  `TestBindingUsesLiveness`, `TestLivenessTellsLateFromNeverRegistered`.
- mcp.R10: `delegate` and `send` pass the model's `key`, or none: the server
  never mints one, so a call repeated after a lost reply reaches the service's
  keyless window (service.R15) and returns the original with
  `deduplicated: true`. Results carry the request's key. The `key` argument
  states the contract: "Optional. A repeat with the same key and the same
  arguments returns the original. A new key starts new work." How to
  retry is the error's to say: an error carries the caller's key
  (`error.key`) when one was given, and when the outcome is unknown
  (`unavailable`, `internal`) its text says to call again with that key,
  or without one to repeat the identical call within 10 minutes; for
  `report` (recorded once, peer.R6), to call again with the
  same values.
  Tests: `TestFailureSaysHowToRetry`, `TestRequestKeyRetry`,
  `TestSendRetryAfterReconnect`, `TestOriginatorToolsStayShort`.
- mcp.R12: In Codex mode, a thread's first call registers its delivery address
  `{"codexHome": H}` (service.R19). H is `--codex-home`, which `integrate codex`
  pins, or else `$CODEX_HOME`, and is checked as a clean absolute path at
  startup. Without one, nothing is registered and nothing is guessed. A failed
  registration is logged (behind a relay, to the daemon's log) and retried on the next call. The call
  itself goes on, and push delivery waits with a visible status. Test:
  `TestCodexRegistersDeliveryAddress`. Each thread also joins the agent
  roster at its first call (`register agent`, with the address when H is
  known; roster.R2), once per server, retried after a failure; inside an
  executor (host.R16) it never joins. Test: `TestCodexThreadJoinsTheRoster`.
- mcp.R13: When the server runs with `CUEJACK_ROLE=executor` (host.R16; behind a
  relay, the executor marker of the relay's descriptor, mcp.R23), every
  tool call is refused with `permission_denied` "nested delegation is
  disabled", which says to report with `task_done` and to name a needed
  delegation in the report, and names no command that changes the
  setting (the reader is the executor). The refusal comes before any binding, registration or daemon
  operation. The only exception is the owner's `nestedDelegation` setting,
  read per call from the daemon's service; an unreadable setting refuses.
  Even then, a server that does not name its executor session
  (`CUEJACK_SESSION_INCARNATION`, which the host sets in the adapter's
  environment, host.R16; the relay's descriptor `incarnation`) is refused,
  and every call it binds carries that session, so its work keeps the
  session's context origin (service.R71). `initialize` and `tools/list` still answer (an empty list while nested delegation is off, mcp.R20). In a Claude executor the Mod
  refuses the call before it can ask for permission (claude.R12). Tests:
  `TestNestedDelegationIsRefused`, `TestRelayNestedGuards`; validation: `scripts/smoke.py`,
  `originator-push`. Join mode never applies there: `join` and `leave` are not
  listed (a call to them is an unknown tool) and
  every other call is `permission_denied`, also when nested delegation is
  allowed, since a joined handle would make the executor a peer that takes
  messages. Test: `TestExecutorNeverJoins`.

- mcp.R20: In an executor (`CUEJACK_ROLE=executor`, host.R16) whose
  owner has nested delegation off, the server lists no tools and gives no
  instructions, in both eras (`tools/list`, `initialize`,
  `server/discover`), and writes one stderr line saying why; a call is an
  unknown tool. It is decided by the role and the setting, not by the
  client. The setting is read once at startup (behind a relay, when the
  relay connects), bounded to 3 s: the list is fixed for the connection,
  so a change applies to sessions that start after it; turning it off still refuses
  every call of a running server at once (mcp.R13). An unreadable setting
  (daemon unreachable) hides the tools, as it refuses calls: the daemon
  starts executor sessions, so it is normally reachable then, and tools
  that every call refuses would cost every executor turn their schema
  (Codex sends it with each request). Tests:
  `TestNestedDelegationIsRefused`, `TestExecutorNeverJoins`; validation:
  `scripts/smoke.py`.

- mcp.R15: A binder whose sessions take pushed notices (`Pusher`; the Codex
  binder) checks the caller's session after a successful `delegate` and
  `notices`. When pushes cannot reach it, the result carries `pushDelivery`:
  the direct-control failure, with fallback routes unverified by this probe
  (codex.R26), bounded to 3 s. Without a known CODEX_HOME it says the
  routes are unverified. The string field and successful-probe omission stay.
  The nested guard forwards it when nested delegation is allowed.
  Other binders add nothing. Test: `TestCodexRegistersDeliveryAddress`.

- mcp.R17: A message to a busy agent is steered into its running turn by
  default. `send`'s description says that a task gets it in its running turn, or in a new
  turn when none runs (steer, queue and interrupt queue then; the tool
  offers no reject, which it refuses as `invalid_argument`, task.R30); its `delivery` argument says
  that steer is the default, that it can stop current output, and that queue
  waits for the end of the turn. A send to a task returns `delivery` and `deliveryNote` (what
  was used and why) and `steer`, a steer's outcome: steered, queued,
  new_turn, unknown, or pending, whose `deliveryNote` says it is not
  confirmed and to read the task later; the CLI receipt shows the same.
  Test: `TestMessageReceiptCarriesTheSteer`. The bridge's `send` says a
  sibling gets the message steered into its running turn when its adapter
  can steer, else queued: before its task_done is recorded (messages.R22)
  or in its next turn, unless its task ends first. Tests: `TestOriginatorToolsOverStdio`.

- mcp.R22: Results and errors name the next step, so the tool text need
  not. A pulled notice carries `next` and the result `note` and `next`
  (mcp.R9, originator.R13); a `tasks` line carries `next` for an
  `input-required` or assigned task (mcp.R9); a refused send to a task names its
  cause and the follow-up delegate, and a task the caller does not hold
  says to claim it (service.R33); an unverifiable agent may still run
  (roster.R5); a failed adjustment's report says new turns wait for new settings on a delegate in the context (executor.R9). Tests: `TestPulledNoticesCarryTheDigestGuidance`,
  `TestFailureSaysHowToRetry`, `TestOriginatorToolsOverStdio`.

- mcp.R133: One `send` writes to another agent, an executor on its task or
  a session, with the same arguments: `to`, `text`, `delivery`, `files`,
  `key` and `replyTo`. The form of `to` alone
  decides (`task.IsTaskID`: `task_` and 32 hex digits): a whole task id is a
  task, also when a session has that text as its name (its handle, or NAME@MACHINE, still
  reaches it); all else is an agent. The two paths behind it are unchanged: a task's
  is the originator's input (`Service.Message`: service.R33, messages.R11,
  R16), a session's a peer message (`Service.Send`: messages.R2). `replyTo` with a
  task has no effect (messages.R46). A key is compared among the messages to
  tasks and among those to sessions, each by itself: the same key for a
  receiver of the other kind is new work. A call without
  `to` or `text` is refused before any effect.
  It carries no settings: a setting is nothing that one agent says to
  another. The part of a task id is an unknown agent, and the refusal asks for the
  whole id. An executor's handle or name is refused, and the refusal says to use the task id
  (messages.R5). Until 2026-12-29 the tool `message` wrote to a task.
  Tests: `TestSendGoesToATaskOrAnAgent`, `TestOriginatorToolsOverStdio`,
  `TestSendRefusalsSayWhatToDo`.

## Code map

`internal/mcp/originator.go`, `internal/mcp/binder.go` (explicit, joined and nested binders), `internal/mcp/joined.go`,
`internal/mcp/service.go` (the `Service` the tools call: `AgentService`, the daemon's service with the agent role). The era reports (mcp.R21) are in mcp-era.md.
The Codex and Claude binders are in `internal/harness/codex/bind.go` and
`internal/harness/claude/bind.go` (codex.md, claude-code.md).
