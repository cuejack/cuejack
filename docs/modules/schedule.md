# Schedules: time contract

## Purpose

A Schedule is Cuejack's own timer: on its cadence the daemon starts a new task
from a delegate template, sends a peer message to a roster session (a
heartbeat), or sends a followUp message to an executor task
(decisions 2026-10-26). This page owns the ledger tables, the time contract
(cadence, zone, grace, the minimum gap,
start) and the timer's clocks. Routines are in schedule-routines.md. What a
fire does, admission, the lifetime, controls, ownership, notices and retention
are in schedule-runs.md. No MCP tool, and no schedule of another machine.

## Rules

Rules for runs (R9-R19, R30, R31) are in schedule-runs.md.

- schedule.R1: The ledger keeps `schedules` (id, name unique per route
  among those not ended, `route` with `route_version`, `key_owner` fixed
  at creation, `set_by`, target `delegate|agent|task` with its template,
  text, handle or task, cadence JSON, IANA zone, start, until, max runs,
  grace, retain, state `active|paused|ended` (a routine's also
  `final-pending`, schedule.R20) with its end reason,
  `next_due`, `cursor`, `last_admitted`, run, skip and manual counts, a
  revision), `schedule_occurrences` (one row per decided due, unique per
  schedule and due; a manual run's due is `manual:<n>`), `schedule_events`
  and a `schedule_id` on notices (kind `schedule`) and on peer messages.
  Every time is UTC in TimeLayout. Test: `TestScheduleFiresNewTask`.
- schedule.R2: A cadence is exactly one of `--every D` (anchored: dues are
  start + k·D, k >= 1, so they never drift; at least 5m; D is a duration
  or whole days, `1d` is 24 h of elapsed time), `--cron EXPR` (five
  fields: minute, hour, day of month, month, day of week 0-7 with 7
  Sunday; `*`, values, ranges, steps, lists; no names, `L`, `W` or `?`;
  when both day fields are set, not `*`, a day matches either) or `--at
  TIME` (once). Anything else is refused at creation. Tests:
  `TestCronSubset`, `TestEveryIsAnchored`.
- schedule.R3: `--tz` is an IANA name, default the daemon's zone, stored by
  its IANA name at creation (`Local` only when the system names none).
  Cron times are wall times in that zone: one that does not exist that
  day (spring DST) is skipped that day; one that occurs twice (autumn)
  fires once, at its first instant. Test: `TestDSTGapAndRepeat`.
- schedule.R4: The minimum gap of 5 min is enforced at admission: a due
  less than 5 min after the schedule's last admitted run (a run's due, or
  a manual run's time) is skipped `too-soon` and counted. No finite scan
  can prove the gap for every pair (`0,3 9 29 2 *` has no due for 16
  months, then 09:00 and 09:03 on 2028-02-29), so creation only warns of
  cron minutes closer than 5 min; `--every` under 5 min is refused. `--at`
  and manual runs are exempt. Tests: `TestMinimumGapAtAdmission`,
  `TestLeapDayDues`, `TestCronSubset`.
- schedule.R5: The grace of a due (how late it may still run) is `--grace
  D` when set, else half the gap to the schedule's next due, at most 12 h;
  12 h for `--at` and for the last due before `--until`. The tolerance of
  2 min (two re-evaluation intervals) is added to every grace, so `--grace
  0` still runs a due missed by a stop shorter than 2 min. Tests:
  `TestGraceDefaults`, `TestGraceZeroKeepsTolerance`,
  `TestMissedDuesRunOnceWithinGrace`, `TestSuspendThenResume`.
- schedule.R6: `--start` defaults to the creation time. The first due is
  the first cadence instant after the start: start + period for
  `--every`, the first matching minute after it for `--cron`, the time
  itself for `--at`, which must be in the future. No due comes at or
  before the start, whatever instant the next due is computed from (an
  edit before a future start keeps the first due after it); one rule
  (`Next` from the start) gives the first due of every cadence. A cadence
  with no due after the start and before `--until` is refused at creation,
  and a cadence edit with no due after the start is refused (an `--at` at
  or before `--start`). Tests: `TestFirstDueAfterStart`,
  `TestEveryIsAnchored`, `TestEditKeepsFutureStart`, `TestOneShotAfterStart`.
- schedule.R7: `--at`, `--start` and `--until` take a time with an offset
  (RFC 3339) as given, and a local time without one (`2026-10-27T09:00`,
  seconds optional) in `--tz`. A local time that does not exist or occurs
  twice in that zone is refused: "02:30 does not exist on 2026-03-29 in
  Europe/Berlin. Give the time with an offset." Nothing is guessed. Test:
  `TestOffsetFreeTimeInZone`.
- schedule.R8: The timer (local.R38) sleeps until the earliest `next_due`
  or 60 s, whichever is sooner (at least 1 s), and wakes on any committed
  change of a schedule (`WakeSchedules`). Each evaluation reads the wall
  clock without its monotonic reading and compares it with the persisted
  absolute `next_due`, so lateness is wall time minus the due: a suspend
  counts as downtime, and a forward jump of the wall clock, which wakes
  no Go timer, is seen within 60 s. `cursor` and `next_due` only move
  forward: a backward jump decides nothing again. Tests:
  `TestWallJumpForwardFiresWithinInterval`, `TestSuspendThenResume`,
  `TestWallJumpBackwardKeepsCursor`.
- schedule.R33: `Describe` is the one text of a cadence for every view
  and for the `schedule.created` event. A cron cadence keeps its
  expression and zone and adds short words: `cron 0 10 * * 5
  (Asia/Shanghai): Fridays at 10:00`. Up to four times a day are listed
  (`daily at 09:00, 13:00 and 18:00`); more read as a pattern (`every 30
  min`, `hourly at :15`, `every 2 h at :00`) with an hour window
  (`09:00-18:59`). Days read as `daily`, weekdays (`Fridays`, `Mon-Fri`,
  `Mon, Wed and Fri`, from Monday), `monthly on days 1 and 15`, `on day 1
  or Mondays` (both day fields set) or `yearly on Dec 25`. Test:
  `TestCronWords`.
- schedule.R34: When the words would be long or unclear, the expression
  stands alone, never a wrong or long sentence: a month field that is not
  `*` (except one day of one month), more than one value or range on a
  side of the day OR, a minute or hour step that does not start at 0 or
  does not divide the hour or day, irregular minutes, an hour window with
  a gap or a step, and any phrase over 48 characters. Test:
  `TestCronWordsCut`.

## Code map

`internal/schedule` is pure (standard library only, no clock): `schedule.go`
(Spec: New, First, Next, Passed, Grace, Late, ParseTime, ParseDuration,
Describe), `cron.go` (the subset and its words). The local zone's IANA name is
`zone.LocalName` (zone.R1).
`internal/task/schedules.go`, `schedule_fires.go` and
`schedule_controls.go` hold the tables' reads and every schedule
transition (schedule-runs.md); `internal/service/schedules.go` the timer
loop (`RunSchedules`, `EvaluateSchedules`, `Clock`).
