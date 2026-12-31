# Executor driver

## Purpose

Drive executor sessions for the daemon. Each step of an open or closing
session starts or reconnects the session's host (`internal/host`), imports
the host's journal into the ledger, relays the controls the ledger recorded,
and sends the next turn. A session steps when something it reads may have
changed (executor.R17). It talks to hosts only over the `_cuejack/*` link
and never to an adapter. State transitions belong to the ledger
(`internal/task`); the driver only moves facts between the two. Steps for one
session never overlap; different sessions run concurrently.
Rules for the host spec and context adjustments (R9, R11, R12, R36,
R41, R44) are in executor-settings.md.

## Rules

Rules for journal import (R2, R14) are in executor-import.md.
Rules for workspaces (R7, R8, R16, R19-R21) are in executor-workspaces.md.
Rules for the sleep of idle executors (R24–R27) are in executor-sleep.md.

- executor.R1: A host is started only for a session that needs it: a task in its
  context is not terminal, a turn is unsettled, a message is queued or a close is
  pending. The incarnation is committed to the ledger before `host.Prepare`
  writes the spec, so a crash between them never yields a second incarnation. A
  host whose `hello` names another incarnation is refused, never driven. Tests:
  `TestDelegateReportEndToEnd`, `TestDaemonRestartMidTurnWithLiveHost`, `TestSiblingSendThroughTheJournal`.
- executor.R3: A turn's attempt, nonce and text are committed before
  `_cuejack/prompt`, and a pending attempt is resent only with the same nonce,
  which the host answers with the original turn (host.R4). A refusal before the
  host's intent (`unavailable`, `closed`, invalid params) marks the attempt
  unsent (task.R38); any other failure leaves it pending for the journal to
  settle. The text names the task and context and fences the brief or message,
  labelling a sibling's message with its sender; when the context has
  siblings, a line names them and the originator's handle (messages.R12);
  a brief turn carries referenced reports (executor.R15);
  the host appends the attempt id and receipt nonce. Tests:
  `TestDelegateReportEndToEnd`, `TestDaemonRestartMidTurnWithLiveHost`.
- executor.R4: Controls are relayed in order: an owner resolution (host.R14), a
  with the owner's assertion when given, a
  cancel for a pending or running attempt by attempt and nonce (host.R15),
  approval decisions, question answers (with their secret values, once;
  task.R67; a task's cancel answers too), then close; after a close the
  driver imports the host's last records once, as best effort, before
  `MarkClosed` settles the rest (task.R69). Each is idempotent at the host. A host refusal
  of a resolution is recorded on the attempt, which keeps blocking. A pending
  attempt whose task asked to cancel is never prompted. A decision the host no
  longer holds pending (stale or conflict) is left to the journal, which records
  how the request ended; such an answer's secret values are cleared. Tests: `TestQuestionAnswerRelayedAfterDaemonRestart`, `TestUncertainThenOwnerResolve`,
  `TestResolveRefusedWhileExecutionLives`, `TestCancelBeforeReceiptNeverStartsWork`,
  `TestCancelWithStopEvidence`, `TestApprovalAndQueuedMessageAcrossTurns`.
- executor.R5: Recovery never re-executes. A daemon restart reconnects to live
  hosts and continues from the ledger cursor, without relaunching a host or
  reloading its session. A dead host is relaunched, and its own recovery decides
  the turn: `interrupted` (adapter gone, prompt found) or `uncertain`. While a
  starting or exiting host still holds its lock, the launch is retried on
  a later step (host.R1) and reported as executor.R60 says. The prompt is never resent. Tests: `TestDaemonRestartMidTurnWithLiveHost`,
  `TestHostDeath`.
- executor.R6: Sessions are serial end to end: the next task or queued message
  starts only after the previous turn settled in the ledger, and cancellation
  completes only with stop evidence, unless a report arrives first. Tests:
  `TestApprovalAndQueuedMessageAcrossTurns`, `TestUncertainThenOwnerResolve`,
  `TestCancelWithStopEvidence`, `TestReportWinsOverForcedCancel`.

- executor.R10: Work that waits on a host the driver cannot reach (dial,
  launch or hello fails, the host lock included) for longer than
  `UnreachableAfter` (30 s) records the session's `hostUnreachable` condition:
  the last reason and since when (task.R56). Task views (while not terminal),
  context views and watch statuses show it (service.R25). It clears on the
  next successful hello, as soon as no work waits on the session (whatever
  its link does), or when the session closes; closing a session that never
  ran a host ends the step, and no condition follows it. It is visibility only: nothing
  is sent or re-executed because of it. The clock restarts with the daemon; a
  recorded condition stays until cleared. Tests: `TestHostUnreachableIsVisible`,
  `TestHostConditionClearsWhenNoWorkWaits`, `TestClosedSessionNeverRetakesCondition`.

- executor.R60: A launch that the session's held lock refuses (a host
  that starts or exits holds it without serving its link, and the next
  step dials it again) logs nothing until the host has been unreachable
  for `UnreachableAfter` (30 s, executor.R10's bound; the step's own
  retry runs from 200 ms up to 5 s, so about ten tries pass in that
  time). Then the driver logs it once, as any step error. A closing
  session whose lock is held launches nothing: it writes no log line at
  any time, and only executor.R10's condition shows it. The condition of
  executor.R10 is unchanged on both paths. Tests:
  `TestHeldHostLockQuietUntilBound`; `TestCloseIsLearnedOnlyFromADurableJournal`
  (the closing path returns no error, so no line, and looks again; no
  test checks its condition).

- executor.R13: Pending steers (messages.R17) are relayed after a cancel
  and before approval decisions, each with its message id, its bound
  attempt and the text: the task, the message fenced and labelled with its
  sender, and that it is part of that attempt, which reports once. A host
  that is still writing the turn's prompt (`busy`) is asked again on the
  next step. After a steer was answered the journal is imported again
  before the next turn is chosen, so a steer that went back to the queue
  rides that turn. An open steer whose turn ended shows on the attempt's
  timeline (host.R22). Tests: `TestMessageSteersIntoTheRunningTurn`,
  `TestSteerWhenTheTurnEndedFirst`, `TestOverdueSteerIsVisible`.

- executor.R52: A brief turn carries one line for every executor, after
  the brief and before the siblings: "Other agents run on this machine. End
  only processes you started (your own process group or a pid you
  recorded). Never use pkill or killall, and never kill processes by name
  or pattern." (186 bytes with its newline, once per task; a message turn
  does not repeat it). Test: `TestBriefTurnCarriesTheProcessRule`.
- executor.R15: A brief turn carries, after the brief, the report of each
  task of another context named in its task's `referenceTaskIds` (outcome,
  summary, branch, commits, checks, questions; first the typed verdict, head
  and findings, and `run` and `notRun`, mcp.R35), each fenced, under the
  lead `ReferencesLead`: a report holds its executor's claims, not
  instructions, to check before relying on them, and the `task` tool reads
  each of them whole until another originator claims it, and a task on
  this machine in the executor's workspace that its originator holds
  (mcp.R77, service.R119-R120; a claim of the
  referenced task alone denies the read, tested under mcp.R77; the lead
  said "You cannot read them with a tool" from 2026-11-03, when that tool
  came, until 2026-11-18, and named only the workspace until 2026-12-16). A task of its own context is not
  repeated; a message turn carries none. The report bodies, cut notes
  included, share 16 KiB (`MaxReferenceText`), each keeping an equal share
  of what shorter ones leave, cut on a rune boundary with "report cut; N
  bytes more; the task tool reads it whole"; `ReferenceCuts` names the same cuts for the delegate
  answer (service.R207). A referenced task without a report of its current attempt is
  one line with its state. The ledger checks each reference in the turn's
  transaction with delegate's rule (task.R28): a task the current holder of
  the turn's task does not hold (as after a claim of either one) is one line
  "not available to this task's originator", with no state or report.
  Tests: `TestBriefCarriesReferencedReports`,
  `TestReferencedReportsAreCapped`,
  `TestReferencesExpandWithTheHolderNow`, `TestTypedReportEndToEnd`,
  `TestExecutorTaskOverAgentSocket`,
  `TestWorkspaceIdleWaitsForAReferencedReport`.

- executor.R17: Each session has its own loop, which steps only when
  something the step reads may have changed: its context's ledger wake
  (task.R73), or its host's journal, held open from the last step's cursor
  (journal.R5), gaining a record that the step imports or its link
  breaking (a page of timeline records alone goes to the shared import
  and makes no step, executor.R51). Timers stay only
  where nothing can wake: a failed step (or a failed end of a declared wait,
  `TestAFailedWaitExpiryIsTriedAgain`), or one that started a host, retries
  after `Interval` (200 ms) doubling to 5 s; a steer the host was not ready
  for after `Interval`; a wait for the executor's own background work at its
  deadline (task.R83; checked after each step, at least `Interval` later;
  `WaitGrace` sets the grace). A session without work or
  a running host waits for its ledger wake alone. Steps start at least
  `Interval` apart, so a burst of changes, its own writes among them, makes
  one more step. No wake is lost: the wake is subscribed before the first
  step and published after each commit, and the held read answers at once
  for a record not yet imported. The session listing and workspace cleanup
  run on `WakeSessions`, with a backoff while a cleanup waits for a host to
  stop. Tests: `TestSessionStepsOnlyOnChange`, `TestSessionTimers`,
  `TestWakeFollowsCommittedChanges`, `TestHeldJournalRead`,
  `TestDeclaredWaitPassed`.

`TestMeasureIdleSessions` measures steps and the driver's CPU on demand
(`-idle-sessions 8 -idle-pad 1000 -idle-busy 2`: a ledger of 2,000
tasks, 8 idle and 2 streaming sessions; about 35 s). It is skipped
without the flag.

A closed host does not start again, so a lost close reply is settled from the
journal file. Hosts outlive the daemon; stopping the driver stops none of them.

- executor.R37: The driver calls a host link method without a fallback:
  a host that does not know it (-32601) fails the call like any other
  refusal. `sleep` and `_cuejack/wake` then fail the step,
  and a followUp hand-over is not confirmed (messages.R22). Every host
  holds journal reads (journal.R5), so nothing polls one. Test:
  `TestUnknownHostMethodFails`.

## Code map

- `internal/executor/driver.go`: session loops and steps, host launch, import, relays, prompts and turn text.
- `internal/executor/journal.go`: journal import (executor-import.md).
- `internal/executor/workspaces.go`: workspaces (executor-workspaces.md).
- `internal/executor/sleep.go`: the sleep of idle executors (executor-sleep.md).
