# Token usage reads: days and their zone

## Purpose

How the usage read (usage-reads.md, usage-machines.md) cuts days
(the decision log, 2026-11-13, "Usage days follow the local time zone"). A
day is computed at the read, in a time zone; the stored rows hold
instants and do not change. It also gives the day series that the
shaped view (usage-view.md) needs from the same snapshot as its total.
Part of the usage module (usage.md).

## Rules

- usage.R35: The zone of a read. `zone` in the query is an IANA name as
  the machine's zone data holds it (`Europe/Berlin`, `UTC`) or a fixed
  offset `+HH:MM` / `-HH:MM` of at most 14 hours. Other text, `Local`
  and a name the machine does not know are `invalid_argument`: no other
  zone stands in. Without `zone` the read uses the local zone of the
  daemon that is asked. Go gives that zone no name, so the name is the
  system's (`zone.LocalName`, zone.R1), used only when it gives the
  process's own offset now. A machine whose local zone has no such name
  uses that zone's offset at the time of the read (`+08:00`):
  a fixed offset, which does not follow daylight saving. The answer's
  `zone` is the zone the read used, in the query's form, and is present
  only when the read used it: `by: day` or a date bound (usage.R36). The
  same for the owner, an agent and every harness; a task's read cuts no
  day. Tests: `TestUsageZoneCut`, `TestUsageProcessZone`,
  `TestAgentUsageKeepsItsShape`.
- usage.R36: The cut. A record's day is the civil date of its time in
  the zone, and that local date (`YYYY-MM-DD`) is the group's key. A
  day is the zone's civil day: 23, 24 or 25 hours on a transition day.
  `since` and `until` also take a date: the first instant of that civil
  day in the zone (`until` stays exclusive), found as the earliest
  instant with that local date, so a clock that jumps over midnight
  starts the day after the jump. Date bounds and day keys are one cut:
  the records of a range of dates are those of its day groups. A record
  whose time is no time has the key "".
  Tests: `TestUsageZoneCut`, `TestUsageZoneDaylightSaving`.
- usage.R37: One zone for every machine. The owner's read resolves the
  zone once, on the machine that is asked, and sends it to each paired
  machine that must cut days (federation.R95); each machine cuts its own
  records in it, so day groups merge by equal key (usage.R28), whatever
  each machine's local zone is. A machine that cannot cut in that zone
  gives no number (service.R178, R179). Residual: two machines whose
  zone data differ for one name can cut a day at different instants; no
  check closes it, and an offset has no such case.
  Tests: `TestUsageZoneTwoMachines`, `TestFederationUsageZone`.

- usage.R38: The day series. `days {since, until}` in the query (the
  service and the federation route; not `GET /v1/usage`) asks for the
  days of a range beside the selection: `days {since, until, groups,
  rest?, groupsCut?}`, day groups in the read's zone, in date order.
  The range must hold the selection's, and `by: day` takes none
  (`invalid_argument`). One snapshot: the ledger read gives the
  records of the wider range once (`UsageSelection.Wider`, task.R193);
  each record is folded into its day, and into `total` and the groups
  only when it is in `[since, until)`, by the one fold (usage.R21,
  R31). So `total` is the sum of the selection's days, and the two are
  never two reads. What a machine says of the selection (ranges,
  coverage, `declared`, `notCounted`) stays of the selection. Bounds:
  at most 200 days, the newest (`reason: "limit"`); then, while the
  wire's own encoder measures over 256 KiB, the list whose groups take
  more bytes is halved, the groups of `by` or the days, so a list that
  is not the cause is not cut; days keep the newest, `rest` sums the
  others and `groupsCut` says so (usage.R24). With 50 groups and 200
  days of usual sums the answer is about 180 KiB. Across machines the
  series merge by day through the function that merges the groups
  (`mergeGroups`).
  The first known day. A cut of days in a named zone says `from`
  (`days.groupsCut.from`; for `by: day`, `groupsCut.from`): the first
  day that is known whole. From it on, the days are every day with a
  record, so a date without a group has none. Before it no date is
  known, with a group or without one: a hidden day is in `rest`, and no
  mark on a group can speak for a date that has no group. The read's
  own cut says the oldest day it kept (with no day kept, the day after
  the newest); the fact is in the document that the fit measures, and a
  later cut keeps the later day. Across machines, a machine that cut
  its days has `daysCut` and `daysFrom`, the first day it kept, and its
  rest is in the rest; the answer's one boundary is the latest such
  day over the machines that cut (absent when none cut). A group
  before the boundary is `lacking` (usage.R29); the same rule marks the
  groups of `by: day`. `total` and the groups of `by` are of the
  selection and are not cut by a cut of days: a period whose days are
  partly before the boundary has its whole sums. A cut of days of a
  request without a zone says no `from` (the answer a build before
  zones reads); such days merge by the rule of usage.R29.
  Tests: `TestUsageDaySeries`, `TestUsageDaySeriesBounds`,
  `TestUsageDaySeriesMachines`, `TestUsageDayCutSaysItsFirstDay`,
  `TestSparseMachineCutView`, `TestActualBoundSparseMachineCutView`,
  `TestHiddenDayMustStayUnknown`, `TestTokensFixture`,
  `TestViewCutAndLackingDays`.

## Code map

`internal/service/usage_zone.go`: `parseZone`, `Service.zone`,
`UsageZone`, `processZone`, `usageZone.day`, `usageZone.dayStart`,
`Service.SetLocalZone` (tests give two daemons of one process two local
zones). The fold is `localUsage` in `usage_reads.go`, with `grouping`
and `boundGroups`; the merge is `mergeGroups` in `usage_machines.go`.
