# Schedules: routines

## Purpose

A Routine is one task that its executor does periodically: a task-target
schedule with routine semantics drives its runs, the task stays a Cuejack task
between them, its findings are its sends (messages.R24) and it ends with
`task_done` (decisions 2026-10-26). No harness timer is involved, and Cuejack
teaches none: the fire texts are the
executor's whole teaching. Part of the schedule module; the ledger and time contract are
in schedule.md, runs, admission and controls in schedule-runs.md, which apply
to a routine as to any task target.

## Rules

- schedule.R20: `schedules` has `routine` (a task
  target only; at most one routine per task that has not ended) and the
  state `final-pending`, which keeps its cutoff reason in `end_reason`,
  and `schedule_events` has `schedule.final-pending`. A routine's
  cadence is `--every` or `--cron`; `--at` is refused. `schedule create
  --task TASK --routine` makes an open task a routine, with no initial
  run: its first fire is run 1, and `--text` is optional. A second
  routine of a task is refused. Tests: `TestRoutineOfAnOpenTask`, `TestRoutineDelegateIsIdempotent`.
- schedule.R21: `task delegate … --every|--cron` (service.R65) writes the
  task, its routine schedule (route and key owner the delegator; named
  by the title, else the task's name, else its id, made free in the
  route as schedule.R14 does) and the admitted occurrence `initial`
  (run 1, counted in the budget) in the delegation's transaction. The
  brief gets the line "This task is a routine: schedule 'NAME' sends you
  a message for each later run. Do the first check now. Send findings
  that need attention to your originator. End your turn without
  task_done unless the routine is over." NextAttempt records the
  occurrence on the first brief attempt while it has not settled (a
  brief the host never took goes again, bound again). The routine is
  part of the delegation's digest as written, so a retry returns the
  task with no second schedule. Tests: `TestRoutineFirstRunWaits`,
  `TestRoutineDelegateIsIdempotent`, `TestRoutineMaxRunsOneMustReport`.
- schedule.R22: The routine wait. On the host-confirmed idle end of
  attempt `a` without a report and without a cancel request (settle),
  before task.R81's wake check, the task stays `working`, its run
  settles and no idle notice is made when all hold: `a` carries an
  admitted run of the routine (the brief's `initial`, or a fire whose
  message `a` carries; an attempt of only ordinary messages never
  does), the run is not the summary, the idle has no harness error and was not
  refused (task.R260), and
  the schedule has a next run: `active` with a next due, or
  `final-pending`. The event is `attempt.waiting` ("routine: …"). It is
  not a session hold (task.R104). A wait the executor's own background
  work held does not end the routine wait when that work ends. Tests:
  `TestRoutineFirstRunWaits`, `TestRoutineRunWaits`,
  `TestBackgroundEndKeepsTheRoutineWait`,
  `TestHarnessErrorRunIsNoReport`,
  `TestOrdinaryMessageWithoutReportIsNoReport`.
- schedule.R23: Invalidation, in the transaction that makes the change:
  `pause` of a routine whose task waits makes it
  `input-required(no-report)` with an idle notice "Routine 'NAME' is
  paused. Resume it, send to the task, or cancel it."; a run that ends
  while it is paused gets the same detail. `resume` restores the wait
  only when the task is still in the state that same pause set (its last
  event is that pause's `routine.paused`, on the same attempt) and the
  routine has a next run; the pause notice is superseded if unread.
  `delete` makes a waiting task no-report: "Routine 'NAME' was deleted.
  Send to the task to continue, or cancel it." A task its session's own
  work holds (task.R84) is left to that rule. Tests:
  `TestPausedRoutineIsNoReport`, `TestResumeRestoresOnlyItsOwnPause`,
  `TestDeletedScheduleEndsTheWait`.
- schedule.R24: A run is framed final when no later run is admissible at
  its admission: the budget is used by it, or the cadence has no due
  before `--until` after it. Its text ends "This is the last run. Do the
  check, then call task_done with a summary of the whole routine.", and
  the schedule ends in the same transaction. With `--max-runs 1` the
  brief is framed final and the schedule ends at creation, with its one
  ended notice (schedule.R10): it never fires. A final-framed run that ends without a report is no-report.
  Tests: `TestFinalFramingAtLastDue`, `TestRoutineMaxRunsOneMustReport`.
- schedule.R25: Soft cutoff. When the cutoff (until, budget, no due) comes
  with no run framed final (the last due skipped, `--until` edited, a
  manual run used the budget), the transaction that sees it makes the
  routine `final-pending` with that reason, its next due now. Each
  evaluation then admits the summary once, by the admission rule (no run
  in flight, no approval, no uncertain work, the task not busy), else
  tries again after `FinalRetry` (1 min) with no skip recorded: a message
  "Routine 'NAME' ended at 2026-10-26 10:30 UTC. Do not start a new
  check. Call task_done with a summary of the whole routine." under the
  key `schedule:<id>:final`, the occurrence `final` (outside the budget)
  and the end of the schedule with its reason, in one transaction. A
  crash before its commit leaves the routine final-pending; after it the
  schedule has ended. It may run after `--until`. A summary turn without
  a report is no-report. A run's wait for the summary wakes the timer.
  Tests: `TestBusyAtUntil`, `TestApprovalAtUntil`,
  `TestCrashBeforeFinalAdmission`, `TestCrashAfterFinalAdmission`,
  `TestFinalRunWithoutReportIsNoReport`.
- schedule.R26: A failed check (an idle end with a harness error or a
  refusal, or an
  ordinary message's turn without a report) makes the task no-report as
  today and leaves the schedule active: the next due runs once the run
  settled. Any accepted terminal report (`task_done` of either outcome)
  and a cancel end the schedule, dropping a pending summary, in the
  transaction that ends the task (schedule.R14); a cancel during a wait
  cancels at once. Tests: `TestHarnessErrorRunIsNoReport`,
  `TestOrdinaryMessageWithoutReportIsNoReport`,
  `TestEarlyTaskDoneEndsRoutine`, `TestFailedTaskDoneEndsRoutine`,
  `TestCancelStopsTheRoutine`, `TestRoutineClaimRacesFire`,
  `TestRoutineQueuedAcrossTwoDuesAndRestart`.
- schedule.R27: The fire texts are the executor's whole teaching of a routine:
  a later run's message reads "Routine 'NAME', run N, due TIME. Run one
  check of this routine. Send findings that need attention to your
  originator. End your turn without task_done unless the routine is
  over.", then the schedule's text if any. Nothing
  in the `task_done` description is about timers. The shared skill ("On a timer")
  tells a session to set a schedule to itself, and names no routine. Tests:
  `TestRoutineRunWaits`, `TestRoutineFirstRunWaits`.
- schedule.R28: A task's view has its newest routine (`Routine`: the
  schedule and its newest occurrence), and a waiting task the line "Next
  run at 15:00 (routine 'NAME')." or "Final summary pending (routine
  'NAME')." on the daemon's clock. Tests: `TestRoutineFirstRunWaits`,
  `TestBusyAtUntil`.
- schedule.R29: A final-pending routine takes no `edit` and no manual
  `run` (ErrSummaryPending); `pause` and `resume` change nothing; `delete`
  ends it and drops the summary. Test: `TestScheduleCreateRoutine`.
- schedule.R32: The timer (schedule.R8) also wakes `PrewakeLead` (10 s)
  before each active routine's next due, whether its executor sleeps or
  not (it may fall asleep meanwhile), and asks then to pre-wake the
  executor of the routine task's context (`routine`, executor.R29),
  which acts only on a sleeping one. It has no loop of its own: the
  next due it already knows sets the time. Test:
  `TestRoutinePrewakeTiming`.

## Code map

`internal/task/routines.go`: RoutineIn, the predicate (`routineWaitSQL`,
`routineCheck`, `routineWaits`), `routineWait` (from `settle`), the
invalidations (`routineWaiting`, `pauseRoutine`, `resumeRoutine`,
`deleteRoutine`), the texts, `createRoutine` (from `delegateTx`),
`bindInitial` (from NextAttempt), `finalPending` and `final` (from the
fire) and `routineOf` (views), `RoutineDues` (schedule.R32, used by the service's
`prewakeRoutines`). `createRoutine` and `admitFinal` write
their occurrence with `writeAdmitted`, `routineWait` settles with
`settleOccurrence` (schedule.R30). `schedule_fires.go` frames runs and
dispatches a final-pending routine; `schedule_controls.go` calls the
invalidations.
