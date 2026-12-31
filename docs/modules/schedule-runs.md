# Schedules: runs

## Purpose

What a schedule's fire does and how its runs are admitted, counted,
settled and ended; its controls, ownership, notices and the retention of
run contexts. Part of the schedule module; its purpose, ledger and time
contract are in schedule.md.

## Rules

- schedule.R9: An evaluation of a schedule at wall time T is one ledger
  transaction: it settles the runs in flight (R11), decides every due from
  `next_due` up to T, writes an admitted run's task or message under the
  request key `schedule:<id>:<due>`, inserts the occurrence, emits its
  events, moves `cursor` to the latest due decided and `next_due` past it,
  and ends the schedule when no admissible due remains. The latest passed
  due runs once if it is within its grace (schedule.R5) and admitted;
  every older due, and the latest when past its grace, is one folded
  `missed` row with one notice. A crash before the commit leaves nothing;
  after it the cursor finds the due decided, so no second task or
  message is made. The occurrence is durable intent, not exactly-once
  execution. Tests: `TestScheduleFiresNewTask`,
  `TestFireIsIdempotentAfterCrash`, `TestHeartbeatFireCrashAndRestart`,
  `TestMissedDuesRunOnceWithinGrace`.
- schedule.R10: A schedule ends, with its reason and one notice (but not
  for a one-time schedule whose due ran, R16), in the
  transaction that finds no further admissible due: the budget
  (`--max-runs`, counting admitted runs, manual runs included) is used
  (`max-runs`), a one-shot has no due left and its time passed (`once`; its own due, never
  an earlier run, a manual one or one of the cadence before an edit), the next due is at
  or after `--until` (`until`) or there is none (`no-due`), its target
  task ended (`task-ended`, R14) or `delete` (`deleted`). Limits stop
  future admissions only: an admitted task runs on and reports, an
  admitted message stays queued until read. Tests: `TestMaxRunsOne`,
  `TestUntilDuringInFlightRun`, `TestOneShotEnds`, `TestOneShotEndsByItsOwnDue`,
  `TestRoutineMaxRunsOneMustReport`.
- schedule.R11: An admitted run is in flight from its fire until it
  settles: a new task when it ends (an unaccepted report is not in
  flight); a session message when the session's own read returned it
  (`delivered`) or it was acknowledged, or `gone` when it became
  undeliverable; a task message when the attempt that carries it settles,
  or `dropped`. A due is admitted only when no run is in flight, the
  target takes it and the minimum gap holds; else it is skipped with its
  reason and folded into the previous row when that is a skip of the same
  reason: `busy` (the run has not ended; a task target has a turn, a
  queued message, a hold or a cancel request), `pending` (the session has
  not read the last message), `approval`, `uncertain` (the run waits for
  owner resolution: nothing re-runs), `too-soon`, `gone`,
  `full` (the session holds 100 unread messages) or `invalid` (the run
  could not be made; the detail says why). Skips are never queued.
  Tests: `TestSubmittedTaskKeepsOccurrenceInFlight`,
  `TestUncertainRunBlocksLaterFires`,
  `TestQueuedTaskHeartbeatAcrossTwoDuesAndRestart`,
  `TestTaskHeartbeatSkipsWhenOtherMessageQueued`,
  `TestHeartbeatToJoinedClientWaitsForPull`,
  `TestRoutineQueuedAcrossTwoDuesAndRestart`.
- schedule.R12: A new-task run is a normal delegate with a new context:
  the service resolves the template as Delegate resolves a new context
  (profile or provider, options, cwd, a new worktree per run by default),
  titled "NAME · 2026-10-27 09:00" (the due in the schedule's zone), and
  the ledger adds the brief line "This task is run N of schedule 'NAME'.
  Finish with task_done." Its key owner is the delegator; its route the
  schedule's. A template that no longer resolves, or a delegation the
  ledger refuses, is skipped `invalid` with the error. A task-target run
  is a `followUp` message from the task's current holder that reads
  "Schedule 'NAME' sends this message on a timer (run N, due TIME)." then
  the text; it starts a new attempt as an originator's message does, and
  a turn without a report is no-report as today. Tests:
  `TestCreateScheduleChecks`, `TestTaskHeartbeatIsNoReportAsToday`,
  `TestScheduleFiresNewTask`.
- schedule.R13: `pause` stops fires; `resume` runs from the next due after
  now, the dues passed while paused being one `missed` row; `edit`
  (cadence, zone, end, budget, grace, text, session, template, retain,
  name) applies from the next due, recomputed from the later of now and
  the cursor (a one-time schedule whose time stays keeps its due, also one that just passed); `delete` ends it and keeps its rows; `run` makes a manual
  run now (`manual:<n>`) under admission but the minimum gap, counted in
  the budget, refused with its reason when not admitted (nothing is
  recorded). An ended schedule takes no change. Every verb finds a
  schedule by id, or by name among those not ended, else as the newest
  ended one of that name (a name is reserved only while a schedule has
  it and has not ended), so `show NAME` reads an ended one. Tests:
  `TestPauseResumeSkipsTheGap`, `TestManualRunCountsInBudget`,
  `TestWallJumpBackwardKeepsCursor`, `TestEndedNotice`,
  `TestFindEndedScheduleByName`, `TestEditKeepsFutureStart`.
- schedule.R14: A task-target schedule needs an executor task (not a peer
  task) that has not ended; its route is the task's holder and follows
  the task's claim in the claim's transaction, with its pending notices,
  under a name free in the new route (its own, else with " (2)", " (3)"
  and so on, else its id), set with the route; a schedule's name never
  fails the task's claim. The
  transaction that ends the task (a terminal report, a cancel) ends its
  schedules, so no fire follows the task's end. Tests:
  `TestTaskEndEndsSchedule`, `TestTaskClaimMovesSchedule`,
  `TestTaskClaimNameCollision`, `TestRoutineClaimRacesFire`.
- schedule.R15: `schedule claim` moves a schedule's route to the caller
  (by id, which is the capability; the owner also by name), bumps its
  routing version, moves the pending notices its prior route holds at the
  prior routing version and tells the old route, in one transaction; a
  notice addressed to an earlier holder (its claim notice) stays with
  that holder, through later claims and a claim back. Later runs belong to the new route; request
  keys stay in the key owner's namespace, so a fire that races a claim
  is stale, is read again and makes one task. Earlier run tasks stay with
  their holder (task `claim` moves them). Tests:
  `TestScheduleClaimRacesFire`, `TestRepeatedClaimKeepsOldNotice`,
  `TestRoutineClaimRacesFire`.
- schedule.R16: Schedule notices (kind `schedule`, payload `schedule`) go
  to the route at its routing version: the first skip of a streak (what
  was skipped, why, what to do: a new schedule when this one ends with that due), missed dues, a claim (to the old route)
  and the end; the route's own delete gives none, nor does the end of a
  one-time schedule whose due was admitted, whatever the end's reason: its message or task is the
  news, and the views and `schedule.ended` still show the end. A schedule with no
  route has no notice stream (its views show everything). Run tasks give
  their normal notices. The sender of a message a schedule sends is no agent: its
  recorded name is the schedule's, so no surface makes a nickname of its id.
  Tests: `TestEndedNotice`, `TestOneShotEnds`, `TestOneShotMessageIsOneNotice`,
  `TestFinalSkipOffersANewSchedule`,
  `TestScheduleSenderFrame`.
- schedule.R17: A session target is a roster handle, resolved once at
  creation from a handle or a name among the agents not ended
  (messages.R2); a name never identifies. The handle survives a resume
  and a restart; after `/clear` the new handle is not followed: dues skip
  `gone`, counted, with one notice per streak: "Session HANDLE (NAME)
  ended. If it was cleared, point the schedule at the new session:
  cuejack schedule edit NAME --agent HANDLE." The schedule stays active.
  Each run is a peer message with delivery `queue` (messages.R27): a busy
  session gets it at idle, never steered or interrupted. A joined (pull)
  session is allowed; creation warns it is not woken. A session that
  holds 100 of its own unread messages skips the due `full`; table
  messages never count (messages.R30). Tests:
  `TestHeartbeatIgnoresTableMessages`, `TestHeartbeatAfterClearSkipsGone`,
  `TestHeartbeatTargetFoundAfterResumeAndRestart`,
  `TestHeartbeatFullRecipient`, `TestHeartbeatToBusySessionQueues`,
  `TestHeartbeatToIdleClaudeSession`, `TestHeartbeatToCodexThread`.
- schedule.R18: A run's context is kept until its report is accepted and
  the originator closes it (`accept --close`); `schedule show` and `list`
  name every ended run whose context is open, accepted or not, and say
  which are accepted. With `--retain closeOnEnd`
  the settlement that sees the run's task ended closes its context when
  no other task in it is open. Tests: `TestRetainUntilAccepted`,
  `TestCloseOnEnd`.
- schedule.R19: Schedules run on this machine only: `--machine` and a
  session of another machine are refused with "Schedules run on this
  machine only." Test: `TestCreateScheduleChecks`.
- schedule.R30: Every admitted occurrence is written by one helper
  (`writeAdmitted`) in its caller's transaction: a fire's run (task or
  message), a routine's initial run (no effect: the brief carries it,
  schedule.R21) and a routine's summary (a message outside the budget,
  schedule.R25). It writes the row, the budget counts when the run is
  in the budget, and the `schedule.fired` events. The callers keep their
  own admission and effect. A fire's settlement and a routine's wait
  settle a run through one write (`settleOccurrence`). Tests:
  `TestScheduleFiresNewTask`, `TestRoutineFirstRunWaits`,
  `TestCrashAfterFinalAdmission`.
- schedule.R31: The schema of `schedule_occurrences` refuses what admission never writes: a second admitted run
  in flight of one schedule (a partial unique index on admitted,
  unsettled rows), a repeated run number among a schedule's admitted
  runs, and an admitted run that does not name exactly one effect (task,
  task message or session message), except the routine's `initial` run,
  which names none. The Go
  admission checks and the cross-table fences stay; calendar and DST
  rules stay in Go. Test: `TestOccurrenceRulesInSchema`.

## Code map

`internal/task/schedules.go`: the model, CreateSchedule and the reads;
`schedule_fires.go`: FireSchedule (the `fire` evaluation: settle, dues,
decide, admission, admit, effect, skip), the shared writes
`writeAdmitted` and `settleOccurrence`, and SettleSchedules;
`schedule_controls.go`: Pause/Resume/Edit/Delete/ClaimSchedule and the
hooks that `finish` (endTaskSchedules) and `Claim` (followTaskClaim) call.
`internal/service/schedules.go` checks requests and prepares runs.
