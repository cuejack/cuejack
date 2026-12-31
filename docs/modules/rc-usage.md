# Remote Control: token usage on the phone

## Purpose

The phone's Usage row and page and the route that
feeds them. The Mac shapes one usage view (usage-view.md); the route
sends that document as it is, and the phone draws it. The phone computes
no figure: every number, word and state is the view's, and the chart's
geometry is the only thing it derives. The menu bar's end is
menubar-usage.md. The Agents row and page are
rc-usage-delegated.md (rc.R288-R294); the limit cards' call is
rc-limits.md (rc.R311-R314). The route, `usage.view` (rc.R250 to
rc.R255, rc.R286), is in rc-usage-route.md. Part of the rc module.

## Rules: the screens

- rc.R256: Settings has the row "Tokens" (amended 2026-11-14: it was
  "Usage"; the row "Agents" is rc.R288) with today's compact figure
  ("18.83M today", the view's `today`), a spinner while a first read
  runs, and nothing before a good view. It reads when Settings shows and
  has no view of the last minute. It opens the Tokens page. Test:
  `UsageModelTests.entryReadsAtMostOnceAMinute`.
- rc.R257: The Tokens page (titled "Tokens" since 2026-11-14, rc.R288), top to bottom: the navigation bar with the
  machine choice; one segmented control Today, 7 days, 30 days, Range;
  the quiet lines (rc.R262); the card with "TOKENS · PERIOD", the dates,
  the main figure and the amount with "Estimated API Value"; the chart
  (rc.R264); the kinds (rc.R265); "BY" with the segmented control Model,
  Harness, Machine; the groups (rc.R266). The main figure is compact and
  shows the exact count on a tap, and the short form on the next.
- rc.R258: Range has two standard date pickers in the view's zone,
  bounded by the view's `min` and `max`. The first range is the 14 days
  that end with the view's last day; later the last range comes back.
  The other date follows when the two cross. The Mac checks the range
  (usage.R40). Test: `UsageModelTests.rangeDates`.
- rc.R259: Machines. The navigation bar menu chooses every machine or
  one of the view's machines; it keeps the machines of the last view of
  every machine, since a view of one machine names only that one. The
  view is read from one paired Mac: the one in use while it stays
  paired, else the first paired Mac that is reachable, else the first.
  With more than one paired Mac the menu also has "Read from NAME";
  another Mac drops the view and the choice's machine, and the end of
  an ask in flight to the first Mac changes nothing. The menu shows only
  with more than one machine or paired Mac. Test:
  `UsageModelTests.anotherSource`.
- rc.R260: Reads. The page reads when it opens, on a pull and on Retry;
  a choice reads at once. There is no timer: the app has no loop for a
  visible page that this page could join (the status and conversation
  streams are pushed). One ask is in flight; a choice made meanwhile
  waits for its end, only the latest waits, and the controls show the
  asked choice until its own end. Test:
  `UsageModelTests.oneAskInFlightAndTheLatestWaits`.
- rc.R261: Each ask has the next number (`seq`, from the launch's time
  in milliseconds) and the device's current zone identifier
  (`TimeZone.autoupdatingCurrent`) at that moment. A view ends an ask
  only when it carries that ask's number (as menubar.R150); a view with
  another number is not shown and the ask ends as failed. Tests:
  `UsageModelTests.oneAskInFlightAndTheLatestWaits`,
  `aViewOfAnotherNumberIsNotShown`.
- rc.R268: Ending a read and publishing its result are two things. An answer is published only while its choice is still
  the owner's: the selection that the ask carried equals the latest
  asked selection, and the view has the ask's number (rc.R261). The
  answer of a choice that was replaced meanwhile frees the read and
  starts the latest waiting choice; it changes neither the view, nor the
  failure state, nor the machines of the menu, also when it failed or
  was refused. While the newer choice is read the page shows the last
  published view (none before a first one), dimmed (rc.R287),
  with the newer choice in the controls. The same choice asked again is
  still the owner's, so its answer is drawn. This holds for every start
  of a read: the Settings row, a choice, a pull (no second read while
  one runs), Retry, and "Read from" (rc.R259: an answer from the Mac no
  longer chosen is dropped by its number). Tests:
  `UsageModelTests.lateOldSelectionDoesNotReplaceLastGoodView`,
  `replacedReadsChangeNothing`, `anotherSource`,
  `UsageModelTests.oneAskInFlightAndTheLatestWaits`.
- rc.R287: A view that is shown stays (amended 2026-11-14, the owner; it
  was "quiet within a minute"). `UsageModel.wait` is the typed state of
  a pending ask. `first` (no view): "Reading usage", the rows' spinner.
  `same` (the shown choice again: the page's open, a pull, the rows'
  read, whatever the view's age): nothing shows, and the answer replaces
  the view (rc.R268). `retry` (the same after a failed read): the failed
  mark stays, with a small spinner in place of Retry. `changed` (another
  period, machine or range): no "Reading"; the old figures dim to
  opacity 0.45 until the new view. `grouping` (only the Tokens grouping
  differs): only the groups card dims. "Read from" another Mac drops the
  view (rc.R259), so it is `first`. The dim takes 0.35 s; figures and
  bars appear at their values, with no roll and no growth (rc.R390,
  removals R5 and R6). The age of a figure without
  "Reading": the view's dates stay at the card head, and the failed
  mark gives the time of the figures; nothing else is added. The rows
  still read only without a view of the last minute (rc.R256). Tests:
  `UsageModelTests.quietRefreshOfAFreshView`, `changedSelectionDims`.
- rc.R262: States, by typed data only. Reading: "Reading usage" before
  a first view only (rc.R287). A failed read keeps the last
  good view and its choice with "Not read · figures of HH:MM" and Retry,
  which asks the failed choice again. A refused choice (400) shows the
  Mac's sentence and is not read again. 404: "NAME needs a newer
  Cuejack" (rc.R254), with one line of help before a first view. A
  machine without an answer: one line a machine, the view's `away`. No
  record: "No token records yet", no figure, no chart (the view's
  `empty`). Cut groups: the view's `rest` row, which does not open. No
  paired Mac: "No machine is paired." and nothing is sent. Tests:
  `UsageModelTests.failuresKeepTheLastGoodView`, `noViewAndNoSource`.
- rc.R263: Words that are not the view's. A harness group's name is
  the view's (harness.R114). VoiceOver:
  the figure is "EXACT tokens, PERIOD, DATES. Estimated API Value
  AMOUNT", with ", partial: a price is missing" under the mark; a day is
  its day, compact tokens and amount ("Fri 13 Nov, 18.83M tokens,
  $18.02"), ", not in the figure" for a context day of Today, and "DAY,
  not counted" for a day without a value, never zero; a kind is "Cache
  read, 18,205,369 tokens, 97%"; a group row says its name, tokens and
  amount and "Expanded" or "Collapsed". Test: `UsageModelTests.words`.
- rc.R264: The chart is the view's days on the view's
  axis (`top`, `ticks`): a bar a day, 66% of its place and at most 28
  points (70% over 20 days), 4 point corners; today's bar (the view's
  `max` day) in `brand`, another day of the figure `brandSoft` (the owner 2026-12-17), a context day `brandSoft` at opacity 0.35; at
  least 3 points for a day with tokens, a 2 point rule for 0
  (`brandSoft` at 0.55 unless today), and no bar for a day without a value. A
  hatched strip, 7 points high on the baseline, runs under each run of
  such days, and "Counted since DATE" with the hatch as its key shows
  when the view has `since`. The average line has a point only where the
  view gives one; "7-day average N" shows while the view names one.
  Labels are the view's. A tap on a day shows its day, tokens and amount
  ("—" for a day without a value). Test: `UsageModelTests.chartGeometry`.
- rc.R265: One kinds bar, 8 points high, as menubar.R163: a
  kind with a share has a segment, 2 points are between two segments,
  each but the largest is its share of the width without the gaps and at
  least 2 points, and the largest takes what is left. The four rows give
  name, share and exact count in the view's order. Tests:
  `UsageModelTests.kindsBar`, `UsageModelTests.outcomesBar` (99%, a kind
  with 0, no tokens).
- rc.R266: Groups: one line a row (name, compact tokens, amount) and a
  share bar of the main figure; a row opens to its four kinds, one at a
  time. The price mark is the view's (usage.R43): "Partial" at the
  amount when `figure.partial`, the line "No price for MODELS. NOTE", a
  warning mark on a row with `priceGap`, "No price" in place of an amount
  with `noPrice`. `tokens_unknown` shows nothing, since the view names no
  such reason. Shots: `partial`, `groups-open`, `cut`.
- rc.R315: The records without a model name (`unnamed`, usage.R70)
  are the row where the Mac's view puts them: the last group row,
  before "N more"; the app sorts nothing. The two collection rows
  ("Unknown", "N more") have a muted name; "Unknown" opens
  to its kinds as any group, "N more" does not open. The build before
  this rule (3331) draws the same row in the same place with the name
  in the text color. Test: `UsageViewTests.members`; shots `unnamed`.
- rc.R267: Text size and appearance. The figure scales with Dynamic
  Type and shrinks to its line, never wraps; a kind's count and a
  group's name go to their own line where one line is too narrow; the
  chart's axis labels keep one size (the axis is geometry; VoiceOver
  reads each day in full). The app has one appearance (Ink, dark): the
  page is the same with the system in light. Shots: `today-xxxl`, `today-ax`, `kinds-ax`, `*-light`.

## Code map

- `internal/rc/usage.go`: `usageOp`, `Usage`, `UsageViewWait`.
- the phone app's Usage.swift: `UsageView`,
  `UsageSelection`, `OwnerClient.usageView`.
- the phone app's Usage.swift: `UsageModel` (the reads),
  `UsageWords`, `UsageGeometry`; no view, so AppModelTests covers it.
- the phone app's UsagePage.swift: the page and `UsagePreview`;
  `SettingsView.swift`: the row and the Mac to read from.
