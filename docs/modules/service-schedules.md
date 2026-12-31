# Service: schedules

## Purpose

The client operations of Schedules (schedule.md): their role checks, the
checks of a request before anything is stored, the views, and the
preparation of a new-task run. One set of operations serves the owner
socket and the agent socket (with an originator); no MCP tool (decisions
2026-10-26). Part of the service module; its purpose, other rules and code map are in service.md.

## Rules

- service.R62: `CreateSchedule` takes a name, exactly one target
  (`delegate` template, `agent` handle or name, `task` id) and exactly
  one of `every`, `cron` and `at`, with `text` for an agent or task
  target. On the agent socket the schedule is the caller's: its route
  and key owner are the originator, and `setBy` its roster handle (else
  the originator id); `route` is refused there. On the owner socket it is
  set by the owner; `route` names the originator that gets its runs and
  notices, needed with `delegate` (a run needs an originator), optional
  otherwise. Before anything is stored a template is resolved as a
  delegation's (an unknown profile, a missing cwd and so on are refused),
  a session resolves as `send` resolves `to` (an executor, an ended
  session or one of another machine is refused), times and zones parse
  (schedule.R7), `at` is such a time or `+` and a duration from now
  (`ParseDuration`: 30m, 2h, 1d), and `at` and `until` are in the future. The answer has
  `warnings`: a joined (pull-only) session is not woken by a run, and
  cron minutes closer than 5 min are skipped at admission. Every refusal
  says what to do. Tests: `TestCreateScheduleChecks`, `TestScheduleAtFromNow`.
- service.R63: `Schedules` lists the caller's schedules (the owner's call:
  every route's), not ended unless `all`, and `ScheduleShow` one by id or
  name with its 20 newest occurrences and events. A view has the name,
  state and end reason, route, who set it, the target and its delivery
  (a new task per run; push at idle; pull, not woken; a followUp to the
  task; or that the session ended), the cadence in words with its zone,
  start, until, budget, grace and retain, the next due, the last
  occurrence and the run in flight (read on its own, however long the
  history: the 20-row cap is for display), the counts, and the ended runs
  whose context is still open (`openRuns`, each with `accepted`). Both
  settle the runs in flight first. Tests: `TestCreateScheduleChecks`,
  `TestHeartbeatToIdleClaudeSession`, `TestInFlightOutsideRecentHistory`.
- service.R64: `PauseSchedule`, `ResumeSchedule`, `DeleteSchedule`,
  `EditSchedule` and `RunSchedule` act on the caller's schedule by id or
  name (the owner's: any; a name two routes share is refused with how to
  give the id); edit checks what it changes as create does and may
  `unset` until, maxRuns or grace. `ClaimSchedule` moves a schedule to
  the originator given, by id (the owner: also by name); a task-target
  schedule is refused there, since it follows its task's claim. A
  manual run that is not admitted answers conflict with why ("The run
  was not started: the session has not read the last message."). Tests:
  `TestCreateScheduleChecks`, `TestScheduleCommandsThroughTheDaemon`.

- service.R65: `Delegate` with `routine` (`every` or `cron`, `tz`,
  `until`, `maxRuns`, `grace`, `text`) makes the task a Routine
  (schedule.R21): checked before anything is stored (exactly one of
  every and cron, `until` in the future, a due before it), refused with
  `to` or `machine`, resolved at now (start now), named by the title or
  name, and digested as written. The lookup of a retry uses only the
  routine as written, before anything is resolved: an identical retry
  returns its task after the clock moved past a due or `until`. `CreateSchedule` with `routine` takes a
  task target and every or cron; its `text` is optional. No MCP tool
  sets either (decisions 2026-10-26). Tests:
  `TestDelegateRoutine`, `TestScheduleCreateRoutine`,
  `TestRoutineRetryAfterTheClockMoved`.
- service.R66: A task's view has `routine` (schedule id, name, state and
  end reason, cadence, zone, next run, until, budget, runs, skips and
  the newest run or skip); its sends stay the findings list
  (service.R60). A schedule view says `routine` and its delivery ("a
  routine run of the task"); a final-pending one shows no next due, and
  its edit or manual run is refused with "Its final summary turn is
  pending; only delete changes it". A second routine of a task is a
  conflict. Tests: `TestDelegateRoutine`, `TestScheduleCreateRoutine`.

- service.R212: A schedule whose stored route is a roster handle, not
  that entry's originator (made before service.R211), is kept as it is
  and the timer keeps running it, but its view (create, edit, list, show,
  claim) has a warning: the route reaches no session, the handle's
  recorded originator if it has one, and the claim command
  (`cuejack schedule claim ID --owner --originator ...`). `schedule list`
  prints each warning under its table. Test:
  `TestLegacyHandleScheduleWarnsUntilClaim` (also: such a route, a known
  originator, passes service.R211's handle check).
## Code map

`internal/service/routines.go`: RoutineRequest, RoutineView, routineIn
and wireRoutine.
`internal/service/schedules.go`: the requests and views, CreateSchedule,
Schedules, ScheduleShow, the controls, prepareRun (Delegate's
`resolveDelegate` stage for a run), and the timer (RunSchedules,
EvaluateSchedules, Clock, SystemClock).
