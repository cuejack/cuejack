# MCP: originator tool results

## Purpose

The arguments and results of single originator tools: accept and cancel
with close, the tasks views and pages, sends to another machine, table
teammates in agents, send and notices, and delegate's cut references.
Part of the mcp module; its purpose, other rules and code map are in
mcp.md; the server's tools, binders and guards are in mcp-originator.md.

## Rules

- mcp.R33: `accept` takes `taskIds` (required; a `taskId` argument is
  unknown) and an optional `close`, an agent's only way to close a context:
  it also closes the contexts of tasks accepted before (their line says
  `alreadyAccepted`) and of held tasks that ended without a report (their
  line keeps the `conflict`; service.R40). It is one `AcceptTasks` call
  (service.R40) and returns `tasks`, one line per id with `taskId` and
  `outcome` (`accepted`, `alreadyAccepted`) or `error` (`CODE: MESSAGE`),
  and with `close` `contexts`, one line per context: the `close` result
  (mcp.R9) when closed, else `closed: false` with `openTaskIds` and `next`
  ("Tasks in this context are open: not ended, with a report not accepted, or with a request that waits for you. Settle them, then accept or cancel with close."), or `contextId` and `error`.
  Its `close` text says to give the `closeTaskIds` of the `tasks` view
  `branches` to close a workspace (service.R214), and that the cleanup
  removes an unused worktree with its ignored files. A workspace two closed
  lines share is in the last. A closed context's line (here and in
  cancel's, mcp.R34) has `harnessSession` only when its executor's harness
  session stays although the context asked for its delete: `kept: REASON`
  (task.R99, service.R59; also "kept: the host spec was missing at close;
  Cuejack deleted nothing"). Deleted, never made, or a delete that has not
  ended say nothing: `task` with `detail` shows what became of it, and
  close does not wait for it. Tests:
  `TestOriginatorToolsOverStdio`, `TestAcceptSaysWhatKeepsAContext`,
  `TestClosedContextHarnessSession`, `TestDeferredCloseIsPending`,
  `TestNeverStartedCloseIsNotPending`.
- mcp.R34: `cancel` takes an optional `close` and returns the task's line,
  with its `workspace` when closing would not remove all of it (as a closed
  line's, mcp.R9; service.R41), and with `close` its `context`, in the shape of accept's
  context lines (mcp.R33): when it closed, the closed context's line (mcp.R9), which then carries the workspace; else `closed: false` with `openTaskIds` and a
  `next` that, when only the canceled task, still stopping, keeps it,
  says that Cuejack closes the context when the task is canceled, if no
  other task in it is open, and tells the agent only if it could not
  (task.R258); a repeat after that (same caller, task and reason, or no reason)
  returns the recorded close only, as history (`recorded: true`):
  `closed` as that close left it, or `closed: false` with `kept` (the
  reason) and `keptWhy`, its past-tense text (`CloseOutcome.Was`), whatever
  the context is now, and no `next`: a current next step comes only from
  a live close; the task's `workspace` line is read now. Tests:
  `TestMCPShowsKeptOutcomeAfterLaterClose`,
  `TestReplayDoesNotClaimCurrentOwnerOnly`. When the
  cleanup keeps a worktree that only the owner's force would remove
  (`ownerForce`, also for a kept result already recorded), the line's
  `next` says that only the owner can remove it with the work in it and
  names the command (`cuejack workspace
  close NAME --force`); no tool gives an agent a force. Test:
  `TestCancelSaysWhatTheCleanupKeeps`.
- mcp.R36: `tasks` with `view: "branches"` returns the branches view
  (service.R42) as `branches`, `omitted` and `more`, with no other
  argument. `task` returns a report's typed fields (mcp.R35) as
  `verdict`, `head`, `findings`, `run` and `notRun`, an earlier attempt's
  report line its `verdict` and `head`, and a `notices` result or update
  entry `verdict` and `head`. Tests: `TestTasksBranchesView`,
  `TestTypedReportEndToEnd`.
- mcp.R86: The `tasks` argument `all` says that it lists newest first
  (service.R141). A kept workspace's `cleanupNow` in an `accept` or
  `cancel` with `close` result carries service.R140's detail as it is.
  A `tasks` page has at most 20 lines (the query's limit; the CLI and
  other clients keep 100), and its text, as the result's encoder writes
  it, stays under 20,000 bytes (`tasksPageBytes`), below a harness's tool
  output limit (`fitTasks`), where it can: the bound never makes a task
  unreachable. The first page's other-machine lines (at most 20, newest
  first) all stay, since only the first page lists them and no call
  pages them. This machine's rows fill what remains; the page ends at
  the last that fits, with that row's own cursor (service `Task.Cursor`,
  set on each row of a list of this machine) as `nextCursor`, or, when
  none fits, the service's `LocalStart` (a cursor lists this machine's
  rows alone), so every row comes on a later page. `pageNote` states a
  cut ("This page ends at its byte bound; nextCursor lists the rest."),
  and a page larger than the bound says why: it keeps every task of other
  machines, or its one row (a page with no other-machine line always
  shows at least one) does not fit. Tests:
  `TestOriginatorToolsOverStdio`, `TestTasksPageStaysSmall`,
  `TestTasksPageEndsAtItsByteBound`, `TestTasksPageKeepsOtherMachinesTasks`,
  `TestTasksPageOverItsBoundKeepsOtherMachines`,
  `TestTasksToolPages`, `TestListsPageWithCursors`,
  `TestPulledNoticesCarryTheDigestGuidance`.
- mcp.R90: What a send to another machine answers while it
  waits is said by its receipt, not by the tool's
  description: status `queued` or `sending` with a note that ends "Do
  not send it again." (federation.R52; `note` of a send to a session, `deliveryNote`
  of one to a task). The descriptions carried one sentence for it from
  2026-11 until 2026-11-18; it moved to the receipt, the one moment it
  applies, and the lists lost 222 bytes. The receipt notes are tested
  under federation.R52; `TestOriginatorToolsStayShort` holds the budget.
- mcp.R69: `agents` takes scope `table` ("table: other people's agents
  at your tables."): the seated teammates (roster.R38, R39) of the tables
  where the caller's own session is seated, each with handle, name,
  status (its presence), kind `table`, harness, person and table; a
  caller seated nowhere gets an empty list with `notCovered` saying why.
  `agents(agent)` with a qualified handle reads that teammate. No new
  tool; the list budget of the tools grew by the scope (10,936 and
  13,774 bytes). Tests: `TestTablesThroughTheDaemon`,
  `TestOriginatorToolsStayShort`.
- mcp.R70: `send` reaches a table teammate by its qualified handle
  (messages.R31); its description is unchanged. Test:
  `TestTablesThroughTheDaemon`.
- mcp.R71: A `notices` read whose batch holds a message from a table
  teammate carries `tableNote` (messages.R28) next to `note`, which is
  said only for the other agent kinds. Test: `TestNoticesNameTheReplyRoute`.
- mcp.R107: `delegate`'s `referencesCut` has the lines of
  `ReferenceLines` (service.R207), then, after a cut, that the executor can
  be sent more of it; absent when there are none. `referenceTaskIds` says the
  16 KiB bound. Tests: `TestDelegateResultNamesCutReferences`,
  `TestOriginatorToolsOverStdio`.

- mcp.R132: `no_reply_needed`, with one optional `note` (at most
  `MaxNoReplyNote` characters; the user reads it on the phone, rc.R481, so its description asks for one line in their language), ends the turn of a notice that has nothing for the
  user. It changes no task: it accepts and acknowledges nothing, and the
  daemon keeps nothing of it. Every session that delegates has it, here and
  over a relay; an executor does not see it, also not with nested delegation.
  It answers "Not ended. Answer what your user wrote, or else tell them in short what happened." in a turn
  that cannot end quietly, as the session's hooks say (service.R243), as an error result, so that a reader
  tells a refusal from a quiet end without the text; else "Noted.". What ends the turn
  is the harness integration's (Claude Code: claude.R137); elsewhere the
  model ends it. `_meta` asks Claude Code to load it at the start
  (`anthropic/alwaysLoad`), since a deferred tool costs a search in each quiet
  turn. A longer note is `invalid_argument`. Its description says to call it alone
  and last: beside other calls it ends nothing in Claude Code (claude.R137). Tests:
  `TestNoReplyNeeded`, `TestNestedDelegationIsRefused`,
  `TestOriginatorToolsStayShort`.
- mcp.R121: Argument names. One concept has one name in every agent
  tool (originator tools with join and leave, and the executor bridge):
  an id is named as the result field that shows it (`taskId`,
  `approvalId`, `optionId`), singular for one and plural for an array
  (`taskId` in cancel, `taskIds` in accept and claim); a value one tool
  returns is passed to another under its returned name (`send` takes
  `delivery` steer, queue or interrupt, as its receipt
  shows it). A role a call addresses keeps its role name (`to`,
  `replyTo`, `agent`). Names follow ACP and A2A where they name the same
  thing (`optionId`, `taskId`, `contextId`, `referenceTaskIds`). The
  hook tool is outside the rule: it takes the harness hook's own payload
  names. Cuejack keeps no older name. Renamed 2026-11-21: `respond`
  `option` to `optionId`, the former tool `message`'s `whenBusy` (followUp) to `delivery`
  (queue), executor `ask` `question` to `text`. The rename stops at what
  an agent passes and reads (arguments, receipts, views, CLI flags,
  errors): the ledger, the federation control and its stored forwards
  keep `whenBusy` with followUp, so a forward stored before keeps its
  mode and digest. `messageModes` in internal/service is the one mapping,
  both ways. Tests: `TestOutboxKeepsTheStoredMode`,
  `TestMessageModesMapBothWays`. `tasks` keeps no `state`
  (the owner, 2026-10-13): each line shows its state, and `reason` filters
  what waits. Test: `TestOneConceptOneArgumentName` (a table of every
  argument's concept: two names for one concept, a name without a
  concept, or one name with two JSON types fails).
- mcp.R118: A tool refuses an argument it does not take with
  `invalid_argument` that names the right one: the tool's argument with
  the same stem (case, a plural s and an Id suffix ignored), else every
  argument the tool takes. A refusal never accepts the old name as an
  alias. Test: `TestUnknownArgumentNamesTheRightOne`.
- mcp.R119: The executor bridge's tools (`task_done`, `ask`, `send`,
  `task`) decode their arguments as the originator tools do (mcp.R118):
  an unknown argument is refused, never dropped. Before, `task_done`,
  `ask` and `send` dropped one silently. Test:
  `TestUnknownArgumentNamesTheRightOne`, `TestBridgeSendStoresForDelivery`.
- mcp.R120: A tool accepts only the keys its input schema lists, at
  every level (array items and nested objects too) and in their exact
  case, whatever Go type it decodes into: `task_done` decodes into
  host.Report, whose result-side `headUnverified` its schema does not
  list, and the check runs before the report is built. A refused key is
  named as R118 says, with its path (`findings[0].extra`). Test:
  `TestToolsAcceptOnlySchemaKeys` (every tool, with every other tool's
  argument names, `headUnverified` and a case variant of its own).
- mcp.R123: A `tasks` line carries the ages of service.R227:
  `lastActivityAgo` and `askedAgo` as the service gives them, and
  `approvalAgo` and `questionAgo` only beside the `approvalId` and
  `questionId` the line names; a task-changing call's line names no
  request and has neither. The `task` tool shows the task's ages as the
  service gives them. Each is under 30 bytes of a line (`lastActivityAgo`
  of "12m ago" adds 28); a full synthetic page of the longest lines with
  them measured 19,809 bytes (18,869 before), a working page 15,689, and
  a page that would cross mcp.R86's bound ends early with a cursor. The
  tool list does not change (mcp.R5). Tests:
  `TestTaskLineCarriesAges`, `TestTasksPageStaysSmall`.

## Code map

`internal/mcp/originator.go` (the tools), `internal/mcp/service.go` (the
`Service` the tools call).
