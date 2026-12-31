# Remote Control: the delegated work on the phone

## Purpose

The phone's "Agents" row and page. The page draws the member `delegation` of the Mac's
one usage view
(usage-delegation-view.md, usage.R52-R57; the route is rc.R250, rc.R286). It
shares the Tokens page's model, choice and controls (rc-usage.md). The
phone computes no count: every number, word and state is the view's, and
the picture's geometry is the only thing it derives. The menu bar's end
is menubar-usage.md. Part of the rc module. The visible name is Agents
(the decision log, 2026-11-15, "The Delegated usage page is called
Agents"); names in code stay.

## Rules

- rc.R288: Two rows, two pages, one read. Settings has the section
  "USAGE" with the rows "Tokens" (rc.R256) and "Agents". The
  Agents row shows the view's own string of today's tasks ("32
  today", `delegation.todayExact`), "0 today" for a ledger with no task
  (`empty`), and no figure when today has no count (no machine
  answered, usage.R54). Both rows
  are of the one view of the one `UsageModel`: one read fills both, and
  the spinner shows only before a first view. The pages are titled
  "Tokens" and "Agents". They are one `UsagePage` with two contents,
  so the machine menu, the period control with the Range dates, the
  quiet lines, the reads and the publish rule (rc.R257-R262, R268,
  R287) are the same code and the same choice: a period chosen on one
  page is the other's. Tests: `UsageModelTests.delegatedEntry`,
  `UsageViewTests.viewOfALaterBuild`.
- rc.R289: The Agents page, under the shared controls: the card with
  "AGENTS · PERIOD" and the dates; the figure, the view's exact
  count of the period's tasks, with the unit "tasks" ("task" for 1, no
  unit for "—"); the line "Agents at work, by hour"; the picture
  (rc.R290, R291); then the second level (rc.R292, R293). The figure
  does not change on a tap: it is exact already. No owner count (the owner,
  2026-11-15, usage.R71). Tests: `UsageModelTests.delegatedWords`,
  `UsageModelTests.delegatedNotes`.
- rc.R290: The picture is the view's `hours`: session-seconds against
  the view's `top`, in the view's rows. One row (Today, a Range of one
  day): 24 columns, 88 points for `top`; an hour with time is at least
  3 points, an hour with 0 has no column, an hour without a value
  (null) has nothing; a baseline, the labels 00:00, 06:00, 12:00 and
  18:00, and a dashed "now" mark at `hours.now` / 24 of the width when
  the view gives it. 2 to 7 rows: a grid, a row a day (14 points, 3
  between) with the row's label at the left. Over 7 rows: the denser
  grid (5 points, 1.5 between), where a row's label is the label that
  the view's `days` gives that date (the Mondays). A cell's color is
  `live` mixed into the empty cell's `chip` by seconds / `top`; 0 is
  the empty color; null draws no cell. The grids have the key "Fewer",
  four swatches (8, 35, 65, 100%), "More". The axis labels keep one
  size (as rc.R267). Test: `UsageModelTests.hoursGeometry`.
- rc.R291: Around the picture. A row before the view's first counted
  day (`since.date`) is one hatched strip, the Tokens chart's hatch,
  and "Counted since DATE" with the hatch as its key shows only when
  such a row is drawn. A tap on a column or a cell shows its hour
  ("Fri 13 Nov · 14:00") and its value in agents: seconds / 3600,
  rounded down to a tenth, so it is never high ("3.2 agents"); "No
  agent" for 0; "<0.1 agents" under a tenth; "—" for no value, never
  zero. A second tap clears it. The view's sentences are at the
  card's foot (rc.R294). Tests:
  `UsageModelTests.hoursGeometry`, `delegatedWords`.
- rc.R292: How the tasks ended, only with a known figure over 0: one
  bar, 8 points high, by the kinds bar's rule (rc.R265) over the
  view's four outcomes: succeeded `live`, failed `fail` with a cross (rc.R369), canceled gray,
  open the empty color with an outline. Under it the four names with
  their swatches and no digit. A tap on a part or a name chooses it:
  its exact count shows beside its name; the next tap clears it. Test:
  `UsageModelTests.outcomesBar`.
- rc.R293: Groups. "BY" with the segmented control Executor, Machine.
  The choice is the page's own, not the selection's: the view holds
  both lists, so it asks nothing. A row is the Tokens groups' line
  (name, the view's exact count, the share bar of the figure); it does
  not open and has no chevron. A profile's key is monospaced;
  "Connected sessions", "No profile", a machine's name and the rest row
  ("N more", `profilesRest`, under Executor) are not. Shots:
  `delegated-7days`, `delegated-machine`.
- rc.R294: States, by typed data only. No task in the ledger (`empty`):
  the card has its head and "No tasks yet. A task shows here when an
  agent delegates it.", and nothing below. No task in the period: 0,
  the empty picture, no second level. No selected machine answered
  (`figure.tasks` null): the card has its head and "—" only (no unit,
  no line, no picture, no second level: an empty frame reads as a
  fault); the away lines name the machine. Every
  sentence that the Mac sends is a quiet line at the card's foot, in
  each state: `hours.notes` and `notes` (usage.R58,
  `UsageWords.delegatedNotes`; the page classifies no sentence). The phone shows no owner count. A
  view without the member (a Mac of a build before it): "NAME needs a
  newer Cuejack" in place of the content. A new choice starts with
  nothing picked. While a read runs the page follows rc.R287: the
  figures of another choice dim; the figure and the columns appear at a
  new view's values (rc.R390). VoiceOver: the figure is "379 tasks, 7 days, 7 – 13
  Nov"; the picture is one element, "Agents at work for each hour,
  DATES"; an outcome is "Failed, 35 tasks, 9.0%"; a group is
  "claude-impl, 187 tasks". Tests: `UsageModelTests.delegatedWords`,
  `delegatedNotes`, `UsageViewTests.delegatedMembers`,
  `viewOfALaterBuild`.
- rc.R295: A figure for an assistive reader. A figure is
  one SwiftUI `Text` of the new value (no roll since rc.R390):
  its accessibility value is that string, and the main figures have a
  label made from the new view (`UsageWords.figure`, `delegatedFigure`),
  so no reader gets a number that neither view holds. Not checked with
  VoiceOver on a device. The shots script's bounds:
  the bound of the whole run is the slot's hold (testenv.R28): the
  script names `slot_max_hold` 20m, twice its longest run (about 10
  minutes for 62 shots and 3 videos), and has no bound or watchdog of
  its own; a call that hangs holds the lane until the hold ends the
  group. A failed runtime query ends the run before its answer is read
  (the phone app's sim-runtime.py parses it, shared with the other
  shots scripts). One helper owns the recorder and ends it with SIGINT
  after `VIDEO_WAIT`; a recorder that failed, did not end or wrote no
  file fails the run. Test: the phone app's usage-shots-test.sh (in
  `make check`): a failed runtime query makes no simulator; a recorder
  that writes its file on SIGINT is saved, one that fails or writes
  none fails the run; and, through the real helper in a private lane,
  a hung call whose child keeps the pipe open is ended with its whole
  group by the hold's bound (exit 124, by the hold plus the helper's
  10 s grace and 10 s of slack, counted from the stub's ready signal)
  and the lane is free. The shots
  `delegated-changed` and `changed` (`-cuejack-usage-mode changed`)
  show the dim figures of rc.R287.

## Code map

- the phone app's DelegatedPage.swift: `DelegatedContent`, the
  picture, the outcomes and the group row.
- the phone app's UsagePage.swift: the shared page (`UsagePage`
  with `screen`), `UsageShareLine`, `UsagePreview`.
- the phone app's Usage.swift: `UsageScreen`, the words
  (`UsageWords.delegatedEntry`, `unit`, `agents`, `hour`) and the
  geometry (`UsageGeometry.hourForm`, `columns`, `level`, `notCounted`,
  `rowLabel`, `cell`, `segments`); no view, so AppModelTests covers it.
- the phone app's Usage.swift:
  `UsageDelegation`, `UsageHours`.
