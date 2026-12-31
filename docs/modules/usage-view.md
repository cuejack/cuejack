# The shaped usage view

## Purpose

One document that an owner screen draws: the selection in, the figures
out (the decision log, 2026-11-13, "one shaped usage view from the daemon").
The daemon makes it from ONE usage read (usage-reads.md,
usage-machines.md, usage-days.md), so a screen computes nothing and
joins nothing. The menu bar draws it (menubar-usage.md); the phone draws
the same document (rc-usage.md). Part of the usage module (usage.md).

## Rules

- usage.R39: One view, one read. `Read(reader, selection, seq, now)`
  resolves the zone, checks the selection, makes one query, calls the
  owner's usage read once and shapes its answer. The query is the read
  across machines with prices: the period as `since` and `until`, `by`
  the shown grouping, `machine`, the resolved `zone`, and `days` (the
  day series, usage.R38) from 6 days before the chart's first day (the
  average needs them) or 12 days back (the card), whichever is earlier,
  up to today. Every bound is a date of the zone. No second read
  exists, so the main figure, the chart and the card are of one
  snapshot of each machine and of one set of machines: a record that
  arrives later is in all of them or in none, and a machine without an
  answer is out of all of them. No sum of days or groups makes a
  figure; the one sum made here is a figure's tokens (input, output,
  cache write, cache read of one sum; reasoning is part of output). The
  view has `selection` and `seq` as the asker sent them and `zone`, the
  zone it used. An answer without the day series or the zone is no
  view. The same read gives the delegated work (`delegation: true`,
  usage.R49-R52, usage-delegation.md), so its member is of the same
  snapshot and the same machines. Tests: `TestViewOneRead`,
  `TestUsageViewRoute`.
- usage.R40: The selection: `period` (`today`, `7d`, `30d`, `range`),
  `from` and `to` for a range, `by` (`model`, `harness`, `machine`),
  `machine` ("" for all, `this`, or an id) and `zone` (usage.R35; ""
  is the answering daemon's local zone). Periods are days of the
  view's zone: today is the date of now on that zone's clock; 7 days
  and 30 days end with it; a range is two dates, the last included, at
  most 90 days, not after today and at most 180 days back, so that the
  day series of 200 days holds it. `min` and `max` give those limits
  for date fields. Another value is `invalid_argument`, and a zone that
  the daemon does not know is refused, never replaced; no read is made
  then. Test: `TestViewPeriods`.
- usage.R41: The figures. `figure` is the total of the period: compact
  (18.83M) and exact (18,826,843) tokens and the amount ($18.02).
  `kinds` is a list: Input, Output, Cache write, Cache read, each with
  the exact count and the share (usage.R48). `days` is the chart: for each day its date,
  tokens, compact form, amount, label, tip, whether it is in the main
  figure (`counted`; Today shows the 6 days before it as context) and
  `average`, the mean of the 7 days that end with it; `average`,
  `top` and `ticks` name the last average and the axis. `today`,
  `spark` and `sparkTop` are the card: today's figure and the last 7
  days. `groups` are the read's groups in its order (the records without
  a model name last, usage.R70), each with name,
  compact tokens, amount, share of the main figure and its kinds;
  `rest` is "N more" with the read's own sum when the read cut them. A
  model's and a harness's name is its key (a screen may word a
  harness); a machine's is its display name. A day without a record is
  0. A sum whose records have no number, or over the largest number,
  is "—", never 0. Days that are not counted (amended 2026-11-14):
  every date before the one boundary of usage.R46 is not counted, with
  a group or without one; a group marked `lacking` has no number
  either. Such a day keeps its place in the chart and in the card with
  `tokens: null`, "—" for the count and the amount, no bar and no
  zero. A date at or after the boundary with no group is a known 0.
  `average` of a day exists only when all 7 days of its window have
  tokens: at the left edge and beside a day that is not counted the
  line has no point; it is never a mean of fewer days, and no other
  average exists. The main figure and the kinds are the read's total
  of the period, which the boundary does not touch: a period with days
  before it has its whole figure.
  `empty` says no record in the period and in the days read.
  Tests: `TestViewShape`, `TestViewCutAndLackingDays`,
  `TestHiddenDayMustStayUnknown`, `TestSparseMachineCutView`,
  `TestActualBoundSparseMachineCutView`, `TestViewEmptyNoDataOverflow`,
  `TestViewNumberForms`, `TestViewSeventhCountedDay`.
- usage.R42: `machines` has every machine of the read as typed data:
  `{id, name, state, reason}` with the read's state (usage.R27). `away`
  words each machine without an answer in one line by that state ("did
  not answer", "was slow to answer", "does not share its usage", "needs
  a newer Cuejack", "was not asked"). The figures are of the machines
  that answered. No screen reads a state from the line.
  Tests: `TestViewMachines`, `TestUsageViewRoute`.
- usage.R43: The price mark (the decision log, 2026-11-13, "Partial means a
  missing price"). `figure.partial` is true only when the total's typed
  reasons (`amount.unpriced`, usage.R32) say that a price is missing for
  known tokens; `figure.reasons` lists those reasons (`no_price`,
  `no_kind_price`, `pricing_unavailable`).
  `tokens_unknown` and `model_unknown` are in no member, and the
  `partial` boolean of the read alone decides nothing. By model,
  `noteModels` names each model whose group has `no_price` or
  `no_kind_price`, and `note` gives the tokens without an amount when
  that is one model with no amount at all; for the two pricing reasons
  `note` is one sentence. A group has `priceGap`, and `noPrice` when it
  has no amount. The marks of partly counted turns are in no view.
  Test: `TestViewPriceMark`.
- usage.R44: Bounds. The read is bounded by its own rules (usage.R10,
  R38). The view has at most 50 groups and a rest row, 90 chart days, 7
  card days and 17 machines, and the delegated work of usage.R53; with
  every member at its largest it is 141,121 bytes (about 76 KB of it
  before the delegated work). `Read` measures the document with the local API's
  encoder and refuses one over 256 KiB (`unavailable`); a view is never
  cut, since the read's own cuts are what it shows. Tests:
  `TestViewBounds`, `TestUsageViewFitsOneMessage`.

- usage.R45: The first counted day (the decision log, 2026-11-14): the
  earliest day on which a machine of the read counted any usage, a
  date of the view's zone. Its evidence, the earliest of: for each
  machine that answered, the day of `capturedSince` (from it every
  turn of its tasks is counted, usage.R11) and of `itemsSince` (from
  it the usage that sessions report, usage.R23); and the first day of
  the day series with a record. The last is needed because a turn
  from before `capturedSince` is counted when it has a row (usage.R11)
  and no time of the read says since when. So a day on which only
  some machines counted, or only the turns with a row, is shown with
  what is known, a sum of known records, and a machine added later
  blanks no day. The view gives no detail by source. Residual: a
  record older than the days read (usage.R39) does not move the day,
  so two periods can name two dates on a ledger that has records from
  before `capturedSince`. Tests: `TestViewFirstWeek`,
  `TestViewCountedSinceMachines`, `TestUsageViewRoute`.
- usage.R46: One boundary. The first counted day and, when days were
  cut, the first day known whole (`days.groupsCut.from`, usage.R38;
  a cut that names no day: no day) are one boundary, the later of the
  two. A day before it is not counted (usage.R41): it is in no
  average, no axis and no sum as 0. `since {date, label}` is the
  boundary ("12 Nov"), present only when a day of the chart is before
  it and it is a date. The average keeps its one rule: it is absent
  until 7 counted days exist, and the 7th gives the first point.
  Tests: `TestViewFirstWeek`, `TestViewSeventhCountedDay`,
  `TestViewCountedSinceWithDayCut`, `TestHiddenDayMustStayUnknown`,
  `TestUsageViewRoute`.
- usage.R47: No usable time. The strict read takes a machine's answer
  only with `capturedSince` (service.R168), so every answer has one.
  When no machine of the read gives a time that parses (none
  answered, or another row set), the first counted day is the first
  day with a record; with no record either, no day is counted: every
  day is `tokens: null` and `since` is absent. A 0 would say that
  Cuejack counted that day and saw nothing, which the view does not
  know. The figure stays the read's total. A machine without such a
  time has no part in the boundary of the others.
  Test: `TestViewNoCoverageFact`.
- usage.R48: The kinds are a list of four `{key, name, exact, percent,
  share}`, for the period and for each group. Removed on 2026-11-14
  with the second, enlarged bar (the decision log, the same day):
  `kinds.enlarged`, a kind's `small`, and the object around the list.
  Test: `TestViewKindsHaveNoEnlargedBar`.

## The phone's route

`usage.view` on the native channel sends this document to a paired
device, with the phone's zone and its ask's number (rc-usage.md,
rc.R250-R255).

- usage.R59: A record without a harness name is a session of a profile
  without a provider (a generic ACP agent, harness.R63): its harness
  group is named "Generic ACP agents" (`GenericHarnessName`), never
  "Unknown harness"; `Read` gives every other harness group its readable
  name (`Reader.HarnessName`, harness.R114). Every generic agent is in that one group. Its turns
  have no counted tokens while the ACP usage scope is not known
  (harness.R64, usage.R60). Tests: `TestViewShape`,
  `TestViewUnnamedLast`.
- usage.R70: The records without a model name. By model, the read's group with
  the empty key is the sum of every record without a model name: a collection,
  not a model. The view puts it last of `groups`, after the read's ranked
  groups and before `rest`, whatever its tokens, with `unnamed: true`, the
  name "Unknown" and no `mono`; the order is decided here, so no screen sorts.
  When the read cut that group, it is in `rest`. It stays in `groups`, not a
  member of its own, so a reader that does not know the mark (an older phone
  build) still draws every token once: the same row, last, in the old look.
  Only by model: by harness the empty key is the generic ACP agents
  (usage.R59), ranked as any harness; by machine a key is a machine id, which
  is never empty. Tests: `TestViewUnnamedLast`, `TestUsageViewFixture`,
  `LimitsViewTests.members`.

## Code map

- `internal/usageview/view.go`: `Selection`, `View`, `Reader`, `Read`,
  `Query`, the periods.
- `internal/usageview/shape.go`: `Shape`, `countedFrom` and the number
  forms; `delegation.go`: the member `delegation` (usage-delegation-view.md).
- `internal/usageview/viewtest/viewtest.go`: the synthetic record sets (`Polish` is one), the largest
  answer (`Largest`) and a `Reader` over them, for the tests here, the
  menu bar's page tests and shots, and the phone's route and fixture.
- The route is `GET /v1/usage/view` (local.R77).
