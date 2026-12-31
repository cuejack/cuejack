# Task ledger: the executor's own background work

## Purpose

An executor waiting on its own background work is still working (decision
of 2026-10-14). The host journals what the harness reports as whole `wakes`
records
(host-wakes.md); this page is what the ledger makes of them for the task
whose turn ended last in the session. Only the harness's record that the
session will be woken keeps a task working, never silence or a process
alone. Part of `internal/task`; ledger wakes (task.R73) are another thing. The
ledger does not know where a wake comes from: a Waker's reader, or the
tool calls a turn left open on a harness declared to come back
(host.R105), which hold with their age, as a wake without a declared
end.

## Rules

- task.R81: A wait. Each imported `wakes` record (executor.R18) replaces the
  session's set (`sessions.wakes`; an empty one clears it): wakes belong
  to the adapter process, not a turn (host.R34), so a message's new
  attempt finds them. A turn that ends idle without a report while the
  session holds a wake, or runs a cycle it started (task.R82), leaves its
  task `working`, with the event `attempt.waiting` and no idle notice;
  with neither it is `input-required(no-report)` (task.R58). A task held
  by its session's work (task.R84) has `Background` in its view (each
  wake's kind, label, `since`, `due`, `ended`, the count the host left
  out, since when a cycle runs, and `since`, the oldest) and `waiting`,
  one line in the daemon's local time: "Running on its own since 12:41."
  while a cycle runs, then "Waiting for its own background work: monitor
  'CI checks' since 12:01, ends by 12:31; wakeup 'poll' due 12:40." (at
  most 5 named, then "N more"; wakes the record left out, `omitted`, add
  "N not listed, their end unknown", and keep the wait: never "work
  ended"). An ended wake (its notification is owed) holds
  until a record without it; a wake without a declared end holds with its
  age (rule 6). Wakes the host clears itself (`reason`, host.R34) end the
  wait: "The turn ended without a report. Its background work cannot wake
  it: the adapter exited." A record that empties the set outside a cycle
  ends it with "... Its background work ended." Each idle notice of a wait
  that ended adds what a message does (task.R247) and is one per fact.
  Tests: `TestWaitHoldsTheTask`, `TestOwedNotificationHolds`,
  `TestClearedWakesEndTheWait`, `TestWakeKeepsTaskWorking`,
  `TestProcessWithoutWakeIsNoReport`, `TestWakesSurviveDaemonRestart`,
  `TestOmittedWakesKeepTheWait`, `TestOpenCallHoldsUntilTheReport`,
  `TestStaleOpenCallEndsAtAdapterExit`.
- task.R82: Cycles, told apart in the harness's own edge order. A cycle is
  the session's, as its wakes are: the session records its last edge
  (`sessions.edge`) and since when a cycle it started runs
  (`sessions.cycle_since`). A prompt's intent clears the last edge when no
  cycle runs, so later edges are that prompt's. A `running` edge after the
  last prompt's own `idle` edge, or after its idle record, is a cycle the
  session started by itself, also when it is journaled before that record.
  Other edges inside the prompt are the prompt's; only its idle record
  ends it. A prompt admitted while a cycle runs brings no second running
  edge: the cycle runs on through it, and the prompt's end does not end
  the cycle; only the cycle's `idle` edge or the host's clear does, or at
  most a prompt's trailing idle edge (the harness reports the session
  idle). After the idle record, while the attempt still governs its task:
  the cycle's start (event `attempt.cycle.running`) makes a no-report task
  `working` again, its unread idle notice superseded (rule 7); wake
  changes inside the cycle change nothing; a report completes the task as
  usual (task.R33; it is journaled late, so no model response is counted,
  limits.R1). At the cycle's `idle` (or the host's clear) without a
  report, wakes left keep the task waiting; none make it no-report with
  "The turn it started on its own ended without a report.", and so does
  every later end of the wait (the host's clear, or the end after a
  question). An approval or a question of the cycle makes the task
  input-required (task.R66); edges are recorded meanwhile, and when it
  works again with no cycle and no wake left it is no-report. Codex gives
  edges only (host.R35): a Codex turn end never waits, a Codex cycle
  follows this rule. Tests: `TestSelfStartedCycle`,
  `TestReportInSelfStartedCycle`, `TestNoReportResumesOnRunning`,
  `TestPromptEdgesAreNotCycles`, `TestQuestionInACycle`,
  `TestEarlyCycleHoldsTheSession`, `TestPromptDuringACycleHoldsOn`,
  `TestSelfStartedCycleReports`, `TestSelfStartedCycleEndsWithoutReport`.
- task.R83: Deadline. `ExpireWaits` ends a wait when every wake has a
  declared end (none left out), no cycle runs, and the latest `due`, or
  the last edge when later, plus the grace (`DefaultWaitGrace`, 2 min:
  the runtime's minute steps and its expiry notification) has passed: the
  task is no-report with "The declared wait ended (wakeup 'poll' due
  12:40) and no turn started." It returns when it acts next, for the
  driver's timer. It reads declared times, never silence; a wake without a
  `due` or a time that does not parse keeps the wait; the write
  transaction checks again what its read saw. Tests:
  `TestDeclaredWaitPassed`, `TestCycleAfterTheDueMovesTheDeadline`.
- task.R84: The hold. One definition, `heldSQL`, says a task is held by its
  session's own work: its current attempt ended idle, it is `working` or
  input-required for an approval or a question, and a cycle the session
  started runs, an input of it waits (`liveSQL`: the hold runs), or the
  session holds a wake. `NextAttempt` (beside a turn that has not settled,
  the session's other hold), the workspace start of task.R70 ("Task X waits
  for its own background work."), `sessionBusy` (task.R30), the executor's
  status (`working`, "It waits for its own background work.") and the
  views and the snapshot (status.R7) all use it. While the hold runs
  nothing is sent: a message to any task of the context queues, and a
  `reject` one is busy. While only wakes hold, the held task's own message
  starts its next turn and the others wait. A cancel reads the task after
  its questions are answered (task.R67): a held task whose hold runs keeps
  `cancelRequested` and its last attempt is relayed as a cancel
  (Controls), which the host applies to the cycle and its inputs
  (host.R37); the cycle's end, the host's clear, or its inputs ending with
  no cycle left, cancels it once, with a `canceled` notice. Any other held
  task is canceled at once, as a no-report one; nothing stops its
  background work then. Tests: `TestWaitHoldsTheSession`,
  `TestCycleInputHoldsTheSession`, `TestBackgroundHoldsTheWorkspace`,
  `TestCycleInputCanCancel`, `TestWaitingTaskTakesMessages`,
  `TestCancelStopsTheCycle`, `TestInputHoldInTheSnapshot`,
  `TestCancelOfAWaitingWatcherLeavesItsWakeup`,
  `TestStaleOpenCallTakesMessageAndCancel`.
- task.R85: The processes a report's turn started that ran after it
  (`report_processes`, host.R36) give its result notice, or its update,
  the detail "N background process(es) still run(s); they stop when the
  context closes." while no one can have seen the notice: not acknowledged,
  handed to a reader, superseded, in a digest or exported to a machine
  link. Later, or without
  that record, the notice has no such line: the count is unknown, never
  none. Tests: `TestReportNamesProcesses`,
  `TestReportNoticeNamesProcesses`, `TestReadNoticeKeepsItsDetail`,
  `TestResultEntryCarriesTheProcesses`.

- task.R104: A routine's wait between runs (schedule.R22) is checked in
  `settle` before rule 1's wake check, and is not a hold: `heldSQL`
  ignores it, so `NextAttempt`, `sessionBusy`, the workspace start and
  the executor's status see an idle session, and any message of the
  task starts its next turn. Wakes the session holds meanwhile still
  give the view its `Background`; when they end (`waitEnded`: cleared,
  ended, past their deadline) a task whose routine wait still holds
  stays working. Tests: `TestRoutineFirstRunWaits`,
  `TestOrdinaryMessageWithoutReportIsNoReport`,
  `TestBackgroundEndKeepsTheRoutineWait`.
- task.R105: A routine run that does not wait because its routine is
  paused, or was deleted, is no-report with an idle notice whose detail
  names the routine (schedule.R23), not the plain one of rule 1; a
  harness error keeps the plain detail with the error. Tests:
  `TestPausedRoutineIsNoReport`, `TestHarnessErrorRunIsNoReport`.
- task.R260: An imported `idle` keeps `refused` (host.R108) on the attempt,
  the provider's message, when the host had one, as its `harness_error`.
  The task stays `input-required(no-report)`; the refusal is a typed fact
  beside it. The facts of the prompt's end start "The provider refused the
  turn, and the turn ended without a report.", then "Provider message:
  <line>." in place of "Harness error", then as task.R58 (`idleLead`,
  `IdleDetail`). The refusal is the prompt turn's, never the wait's: the
  end of a wait it left (task.R81, cleared wakes or ended work, also after
  a question, `rewait`) starts with the outcome of the session's last
  ended turn (`waitLead`, one path): the refused prompt's, the same as
  above, until a cycle the session started on its own has ended (event
  `attempt.cycle.idle`); from then the cycle's own text (task.R82). So the
  idle notice, its digest entry and `reasonDetail` keep it. The task read,
  `agent show`, a list line, a branch row (`view=branches`) and a paired
  machine's task snapshot add `refused: true`. A refused routine run does
  not wait (schedule.R22). Follow-up: the owner's menu bar and phone still
  show no-report (the iOS reason value is unchanged) until the owner has seen
  a design for it. Tests: `TestIdleNoticeSaysTheProviderRefused`,
  `TestRefusedWaitEndKeepsTheRefusal`, `TestRefusedWaitEndIsTheLastTurns`,

  `TestIdleDetailStatesFacts`.

## Code map

`internal/task/background.go`: the record, the import (`importWakes`),
the turn-end check (`waits`, from `settle`), `ExpireWaits`, the hold
(`heldSQL`, `liveSQL`, `holderIn`), its end after an input (`rewait`), the
views (`backgrounds`, `waitingText`). Callers:
`sessions.go` (import, `settle`, `NextAttempt`, `report`), `lifecycle.go`
(cancel), `messages.go` (busy), `store.go` and `status.go` (views),
`agents.go` (executor status).
