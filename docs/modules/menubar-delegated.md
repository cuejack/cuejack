# Menu bar: the Agents card and page

## Purpose

The second card of the Usage tab and the page behind it. They draw the member `delegation`
of the one usage view that the Tokens card and page draw
(usage-delegation-view.md, usage.R52-R57; menubar-usage.md), so the two pages
have one selection, one read and one state. The page adds nothing up:
every count, label, top and exact string is the view's; the hours are
session-seconds, and a value divided by 3600 is the agents at work in
that hour. The phone's end is rc-usage.md. Part of the menu bar module
(menubar.md). The visible name is Agents (the decision log, 2026-11-15,
"The Delegated usage page is called Agents"); names in code stay.

## Rules

- menubar.R167: The card. Under the Tokens card and above the quota
  cards: the label "Agents" (the owner, 2026-11-20: no "Today"), today's tasks (`todayExact`, today's
  own count whatever the page's selection, usage.R52) and seven tracks of the last 7 days (the Tokens
  card's tracks and their fill, menubar.R161, with no average line). No count of
  the tasks that reached the owner (the owner, 2026-11-15, usage.R71). With no task in
  the ledger (`empty`) the figure is 0 and the line is "No tasks yet".
  When today is not known (no selected machine answered, usage.R54) the
  figure is "—" and there is no line. Before a good read the card has
  no figure and does not open, as the Tokens card. The quiet lines
  (menubar.R148, R150) are under the two cards. The card opens the
  Agents page. Tests: `TestWebTokens`; `make menubar-shots`
  (`delegated-entry`).
- menubar.R168: The page. The Tokens page's controls (one function,
  `usageControls`): the back row ("Usage") with the machine choice, the
  periods Today, 7 days, 30 days, Range with its dates, and the quiet
  lines. They act on the one shared selection, by the rules of the
  Tokens page (menubar.R150, R151, R166): a choice is one
  `tokens` ask, and a view is published only when it answers the latest
  ask. Opening the page asks nothing. Then the card: "Agents ·
  PERIOD", the dates, the figure (`figure.exact`, 40 px) with the unit
  "tasks" ("task" for 1), the line "Agents at work, by hour", and the
  picture (menubar.R169-R171). Back and the Usage tab return to the two
  cards. Test: `TestWebTokens`.
- menubar.R169: One day (Today, or a Range of one day) is 24 columns on
  a baseline, 72 px high: a column's height is its seconds of the
  view's `top`, at least 3 px for a value over 0; 0 and null draw
  nothing. Labels 00:00, 06:00, 12:00, 18:00. The dashed "now" mark is
  at `hours.now` of 24 (usage.R57), only when the view gives it. A
  hover or click on an hour shows "DAY · HH:00" and its agents:
  seconds / 3600 cut to one decimal ("2.3 agents"), "<0.1 agents" under
  360 seconds, "No agent" for 0, "—" for null: never high, and null is
  not zero. Tests: `TestWebTokens`; shots `delegated-today`,
  `delegated-today-hover`.
- menubar.R170: 2 to 7 days are a grid, a row a day (12 px, 3 px
  apart) with the row's label at the left, 24 cells a row. A cell's
  color is green mixed into the ground color by seconds / `top` (at
  least 8% for a value over 0); 0 is the ground color; null has no
  cell. The key "Fewer ▢▢▢▢ More" (8, 35, 65, 100%) is at the right of
  the line above; one day has no key. The hover words are
  menubar.R169's. Tests: `TestWebTokens`; shots `delegated-7days`,
  `delegated-7days-hover`.
- menubar.R171: More than 7 days are the denser grid (rows of 5 px,
  1.5 px apart). A row's label is the label of the view's day of the
  same date (`delegation.days`: each Monday, the first with its month),
  so the page makes no label. Tests: `TestWebTokens`; shots
  `delegated-30days`, `delegated-range`.
- menubar.R172: How the tasks ended, when the figure is over 0: one
  bar, 8 px, of the outcomes with tasks (Succeeded green, Failed the warn color (menubar.R199),
  Canceled gray, Open the ground color with an outline) by the rule of
  the kinds bar (menubar.R163: 2 px apart, each part but the largest
  its share and at least 2 px, the largest takes the rest), and the
  four names under it with no digit. A click on a part or its name
  chooses it: its exact count shows at its name and the other parts
  dim; the same click again clears it, and a change of period clears
  it. Tests: `TestWebTokens`; shots `delegated-second`,
  `delegated-part`.
- menubar.R173: Groups "By" Executor or Machine: the row of the Tokens
  groups (name, the exact count, the share bar of the figure). The
  choice is the page's own and asks nothing: both lists are in the one
  view. A row does not open and has no chevron. A profile key is in
  monospace; "Connected sessions", "No profile", "N more"
  (`profilesRest`) and machine names are not. Tests: `TestWebTokens`;
  shot `delegated-machine`.
- menubar.R174: Days before the first task. A row of the grid whose
  date is before `since.date` is one hatched strip (the Tokens chart's
  hatch, menubar.R164), with no cell; the line "Counted since DATE"
  with the hatch as its key shows only when the picture has such a
  row. On the card such a day is a dashed empty track. Tests:
  `TestWebTokens`; shots `delegated-week-entry`, `delegated-week-7days`,
  `delegated-week-today`.
- menubar.R175: States. No task today: 0 (not a dash), the picture, no
  second level. No task in the ledger (`empty`): the head and "No tasks
  yet. A task shows here when an agent delegates it.", nothing else.
  No selected machine answered (usage.R54): the head and "—" with no
  unit, no picture and no second level (every hour is null, and an
  empty frame reads as a fault); the quiet line names the machine. A machine without an answer: the Tokens
  page's quiet line, and the figures are of the machines that answered.
  Each sentence of `hours.notes` and of `notes` is a quiet line at the
  card's foot, in every state (usage.R58: every sentence, where the
  sender put it). Tests:
  `TestWebTokens`; shots `delegated-zero`, `delegated-none`,
  `delegated-noanswer`, `delegated-away`.
- menubar.R176: The shots (`render.cjs`, `delegatedPass`) have the states of the synthetic delegated work (`viewtest.Tasks`,
  `viewtest.Work`: `week`, `zero`, `none`) and the page checks of
  menubar.R15 in both appearances. The picture's left gutter is 50 px,
  so "Wed 11" is inside the card. Tests: `TestTokensFixture`;
  `make menubar-shots`.

- menubar.R178: A figure has the width of its own text: what follows the
  figure (the unit, "Estimated API Value") starts after it, for every length.
  Figures and bars appear at their value, with no motion (the owner, 2026-12-16; menubar.R212). Tests: `make menubar-shots` (`delegatedPass`,
  "menubar.R178": 1 to 5 digits and a compact form, short to long and back,
  both cards and both pages; 26 today then 943 for 7 days; shots
  `delegated-figure-26`, `-943`, `-52310`, `-943-moved`).

## Code map

- `internal/menubar/web/index.html`: `delegEntry`, `delegatedPage`,
  `delegHours`, `delegAgents`, `delegShade`, `delegOutcomes`; the
  motion: `moved`, `figure`, `grow`, `forget`;
  `usageControls` is shared with `tokensPage`.
- `internal/menubar/tokens.go` (menubar-usage.md) reads the one view;
  no Go code is the Agents page's own.
- `internal/menubar/web/tokens.test.cjs`: the last block.
- `internal/menubar/web/render.cjs`: `delegatedPass`.
