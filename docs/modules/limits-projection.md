# The limit cards' document: the projection

## Purpose

How the limit cards' document projects when a window will be full: the
pace, the published times and words, and when nothing is projected. Part of the usage module; the document's purpose, other rules
and code map are in limits-view.md.

## Rules

- usage.R65: The projection, one rule (the owner, 2026-11-27), computed here and nowhere else. One
  computed
  value (`pace`): for a window of a reading that is not stale, that has
  not reset, is under 100 %, and has a length and a reset time, the pace
  is the window's average, the line from the window's start (`resetsAt`
  minus its length) at 0 % to the reading. Nothing is projected until
  3 % of the window's length has passed (9 minutes of 5 hours, 5 hours of
  a week: the one early gate), or when the reading is outside the window.
  `to` is where the line is at the reset, capped at 100: the green
  segment. The full instant is where the line reaches 100 from
  `usedPercent` minus 0.5. Every published form comes from that instant
  (`publish`) against the document's clock, `asOf` (whole seconds), and
  is rounded toward later, never earlier, to a step: 5 minutes (under an
  hour), 10 minutes (under a day) or an hour (a day or more). `full`
  (amber) when the published time is before the reset at every clock:
  the instant is before the reset by its step at least; the step only
  gets smaller as the instant comes near, so a window does not change
  between full and not full from one document to the next while its
  reading stays. `fullAt` is `asOf` plus the distance rounded up to the
  step; the document carries this instant and no words of a time left
  (usage.R98). The Home line (`soon`) is a window whose `fullAt` is
  within 2 hours (`Remind`) of `asOf`: the one time gate; it takes the
  same instant as its `at`, for the Home line and the phone's Settings
  row. An instant at or before `asOf` has elapsed: `full` stays, with no
  `fullAt`, and a later document never moves it into the future. The
  fill and the line are of one moment, `observedAt`; no clock is compared
  with the reading's (a reading whose machine's clock is ahead has its
  projection from its own time). Agents do not get it. Tests:
  `TestProjectionStates`, `TestLimitCards`, `LimitsViewTests.members`,
  `TestPublishedNeverEarlierOrMoreCertain`, `TestNeverEarlierThanPace`,
  `TestDurationWords`, `TestPastProjectionDoesNotMoveIntoFuture`,
  `TestFutureClockReadingHasItsProjection`.
- usage.R66: The projection never claims more than the data: no
  `project` and no Home line for a window of a stale reading
  (usage.R84), reset, with no length or no reset time, at 100 % or
  above, read before its own start or after its end, or under 3 % of its
  length. The list is checked both ways on the encoded document (a
  projection exactly when no item holds) over a grid of percent, window
  position, reading ages, pushed and pulled readings and clocks at the
  hour and the day; when the words of a full time show is usage.R98's. Removed
  2026-11-27: the 10 points, the tenth of the window, the tenth before
  the reset, and `Ahead` with the card's `ahead` field. Tests:
  `TestProjectionNeverClaimsMoreThanTheData`,
  `TestPublishedNeverEarlierOrMoreCertain`, `TestProjectionStates`.
- usage.R72: Removed (usage.R65, the owner 2026-11-27): words are not held
  to half of the window; when a full time has words is usage.R98's.
- usage.R98: The words of a forecast are made where they are shown,
  from the document's `fullAt` and the screen's own clock, by one rule
  (`limitsview.FullIn`): the time left, rounded toward later by the step
  of its size as usage.R65 rounds ("full in 45 min", "full in 1 h 10
  min", "full in 2 d 5 h"; the row's line adds "at this pace"); nothing
  when the instant is at or before the clock. The words say a full time
  only strictly before the window's reset as the screen words the reset
  at the same clock (whole minutes rounded up: "resets in 9 min"); else
  they say nothing and the amber segment stays (else "full in 10 min · resets
  in 9 min" near a reset). The Home line and the Settings row word their
  window by the same rule, with its reset. At the document's own clock the
  words name `fullAt` minus `asOf` exactly. So a kept document counts down: a
  card of 15:30 whose window is full at 15:40 says 10 minutes at 15:30 and 5
  minutes at 15:35 with no new read. The menu bar calls the function; the
  iPhone has one port (`LimitsWords.fullIn`); Go writes one table of cases
  (`Fixtures/limits-words.json`, with rows that pair the full and the reset
  words) that both are checked on. Tests: `TestFullInTable`,
  `TestPublishedNeverEarlierOrMoreCertain`,
  `TestKeptLimitsDocumentCountsDown`, `TestFullWordsBeforeTheReset`,
  `LimitsModelTests.fullInTable`, `LimitsModelTests.keptDocumentCountsDown`,
  `LimitsModelTests.fullWordsBeforeTheReset`.

## Code map

- `internal/limitsview/project.go`: the one rule (`pace`, `publish`).
- `internal/limitsview/view.go`: `View`, `Read`, `Shape`, `bound`, the
  Home line (`soonOf`).
