# Menu bar: token usage

## Purpose

The Tokens card of the Usage tab and the Tokens page behind it. They show the owner's usage
read across machines (usage-reads.md, usage-machines.md, usage-price.md): the
read
that `cuejack usage` uses. The daemon shapes it into one view
(usage-view.md); the controller asks for the view, puts it in
`Model.Tokens`, and the page draws it. Neither adds anything up. The limit cards are menubar-limits.md. Part of the menu bar
module (menubar.md).
How a view is read, refreshed and published (the `tokens` action, the
one call, the dim of a replaced selection) is in menubar-usage-refresh.md.

## Rules

- menubar.R140: The Usage tab has the Tokens card above the Agents and Limits cards:
  the label "Tokens" (the owner, 2026-11-20: no "Today"), today's compact figure, the amount with
  "Estimated API Value", and a preview of the last 7 days (tracks and
  the average line, menubar.R161) with no caption. Today's figure is the view's `today`.
  The card opens the Tokens page; before a good read it has no
  figure and does not open. Tests: `TestTokensView`,
  `TestWebTokens`.
- menubar.R141: The Tokens page: a back row ("Usage") with the machine
  choice at its right; one control row Today, 7 days, 30 days, Range;
  the card with the label, the dates, the main figure and the amount
  below it; the chart; the kinds; the groups. The main figure is compact
  (18.83M) and shows the exact count on a click, and the short form on
  the next. Back and the Usage tab return to the card. Tests:
  `TestTokensView`, `TestWebTokens`.
- menubar.R142: Periods. Today, 7 days, 30 days, and a Range of two
  standard date fields; the other date follows when the two cross. The
  days and the bounds of a Range are the view's (usage.R40): the
  daemon's local days since 2026-11-13 (menubar.R153), UTC days before.
  Test: `TestWebTokens`.
- menubar.R143: The chart is one form for every period: a bar for each
  day and a line, on one linear axis with two grid lines. Bars of the
  days in the main figure are full, the others faded (opacity .3);
  today's bar is `brand` and the other days `brand-soft` (the owner 2026-12-17).
  Faded bars are context (Today
  shows the 6 days before it; menubar.R162). The line is the mean of the 7 days that end with each day;
  the last value is named above the chart ("7-day average"). A day
  without a record is 0 and has a short rule. A day with records and no
  number, or a day that is not counted (usage.R46), has no bar and the
  strip of menubar.R164, and the line has no point where one of its 7
  days has no tokens. On hover or click, a bar's readout (day, tokens
  and amount) takes the key's place on one line above the chart, and the
  key returns when the pointer leaves. A hovered day's bar brightens in
  dark and darkens in light, so a counted bar stays at 3:1 or more on
  the card (`render.cjs` measures a hovered counted
  bar of the 7-day view in both appearances).
  Labels: each day up to 7 days, each second day up to 14, else each
  Monday; the first names its month.
  A day before the view's boundary (usage.R46) keeps its place and has
  no bar. The values are the view's (usage.R41). Amended 2026-12-14.
  Tests: `TestViewShape`, `TestViewCutAndLackingDays`, `TestWebTokens`;
  `make menubar-shots` (`tokens-hover-long`).
- menubar.R144: Removed on 2026-11-13 (menubar.R154). It made a view
  from two usage reads and refused a pair in which another set of
  machines had answered, with a stated residual of two
  snapshots. The daemon now makes the view from one read, so the rule
  and its residual have no case.
- menubar.R145: The kinds are in the order Input, Output, Cache write,
  Cache read, each with its exact count and its share, under one bar
  (menubar.R163). Removed on 2026-11-14 (the decision log, the same day):
  the second, enlarged bar of the three small kinds, its trapezoid and
  its caption ("3.3% enlarged"), in the period card and in an opened
  group row. Tests: `TestViewShape`, `TestWebTokens`.
- menubar.R146: Groups by Model, Harness or Machine: one line a row
  (name, compact tokens, amount) and a share bar of the main figure; a
  row opens to its four kinds. A model shows its key, a harness its
  readable name, a machine its display name. When the read cut its
  groups, `rest` is one last row "N more" with the read's own sum; it
  does not open. Tests: `TestTokensView`, `TestViewCutAndLackingDays`.
- menubar.R179: The records without a model name (`unnamed`,
  usage.R70) are drawn where the view puts them: the last group row,
  before "N more", whatever their tokens; the page sorts nothing. The
  two collection rows ("Unknown", "N more") have a plain, muted
  name and keep their share bar. "Unknown" opens to its four
  kinds as any group (the kinds of those records); "N more" does not
  open. Tests: `TestWebTokens`, `TestTokensFixture` ("R179", also as the
  largest group); `make menubar-shots` (`tokens-unnamed`).
- menubar.R147: States. No record in the period and in the days read:
  "No token records yet" with one line, no figure and no chart. No
  record in the period only: 0 and $0.00 (no record is no token). A sum
  whose records have no number, or that is over the largest number
  (usage.R21), is "—", never 0. Tests: `TestViewEmptyNoDataOverflow`,
  `TestWebTokens`.
- menubar.R148: Machines. The choice is every machine or one (the read
  keeps one machine, usage.R26); it shows only with a paired machine,
  on the card's row and on the page's back row. A machine that gave no
  answer (usage.R27) is one quiet line by its typed state: "did not
  answer", "was slow to answer", "does not share its usage", "needs a
  newer Cuejack", "was not asked"; the read's reason is its tooltip.
  The figures are the read's, of the machines that answered. The card
  and the page draw the one view with the same lines: the card too
  names a machine without an answer. Tests:
  `TestViewMachines`, `TestTokensView`, `TestWebTokens`.
- menubar.R149: The "Partial" badge at the amount shows only when the
  read's typed reasons (`amount.unpriced`, usage.R32) say that a price is
  missing for known tokens: `no_price`, `no_kind_price`,
  `pricing_unavailable`. `tokens_unknown` and
  `model_unknown` alone show nothing, and the `partial` boolean alone
  decides nothing. With the model groups shown, one line names each
  model whose group has `no_price` or `no_kind_price`, and gives the
  tokens without an amount when that is one model with no amount at
  all; with another grouping the badge stands alone. For the two
  pricing reasons the line is "The price is not known for a part of
  these tokens." A group row with such a reason has a warning mark, or
  "No price" in place of an amount it does not have. The marks of
  partly counted turns (`partialRecords`, a kind's `partial`,
  `unknownRecords`) are in no view. The marks are the view's
  (usage.R43). Tests: `TestViewPriceMark`, `TestWebTokens`.
- menubar.R152: Presentation. The figure is the one text over 15 px
  (40 px, 31 px exact, 24 px on the card), in monospace. The kind
  colors are a validated set for each appearance; `--faint`
  is the quiet text of axis, dates and shares and keeps 4.5:1. The
  chart and the icons are SVG elements built by the page; no markup is
  inserted. On the Usage tab, content fades at the edge of `main`. The
  headless shots (`render.cjs`, `tokensPass`) check every state in both
  appearances with the page checks of menubar.R15. Test: `TestWebTokens`
  (the script runs); `make menubar-shots`.

- menubar.R155: Every word and number of a usage page is the view's, also a
  harness group's readable name ("Claude Code", harness.R114). Test:
  `TestTokensView`.
- menubar.R157: The shots have a state with days that are not known at
  the left (`unknown`: a machine that cut its own days): 7 places, 4
  bars, no line, the whole figure; a hover on such a day shows one "—"
  (menubar.R164). `tokens-cut` shows the same for a cut of the read.
  Tests: `TestTokensFixture`; `make menubar-shots`.
- menubar.R161: The card's preview (the decision log 2026-11-14): seven tracks of one height (8 × 36 px), one a day. A
  day's tokens are the fill of its track, on the card's linear scale
  (`sparkTop`), at least 3 px when it has tokens; today's fill is
  `brand`, the other days' `brand-soft` faded to opacity .3 (the card's
  figure counts today only; the owner 2026-12-17). This rule owns the
  preview's fill, also of the Agents card (menubar.R167). A day with 0
  is an empty track. A day that
  is not counted (`tokens: null`) is a dashed empty track. The average
  line is drawn through the points that the view gives, where two or
  more are side by side; the page adds no rule of its own.
  Tests: `TestWebTokens`; `make menubar-shots` (`tokens-week-entry`,
  `tokens-later-entry`, `tokens-fresh-entry`).
- menubar.R162: Context bars: every bar is 66% of its
  place (at most 28 px; 70% over 20 days) with a 4 px corner; a
  context bar is faded, in the fill of menubar.R143.
  Today's bar has no value label: the figure above is its value. The
  scale is linear, so bar heights are in the proportion of the tokens;
  a bar with tokens is at least 3 px. Tests: `TestWebTokens`;
  `make menubar-shots` (`tokens-week-today`).
- menubar.R163: One kinds bar, 8 px high. A kind with
  tokens has a segment and a kind with 0 has none; 2 px are between
  two segments. Each segment but the largest is its share of the
  bar's width without those gaps, and at least 2 px. The largest takes
  what is left: the pixels that a small segment gains come from the
  largest, so the segments and their gaps are the bar's whole width.
  The four rows give the numbers. Tests: `TestWebTokens` (99.9%,
  0.05%, 0); `make menubar-shots` measures the segments
  (`tokens-week-kinds`).
- menubar.R164: Days not counted. A hatched strip, 7 px
  high on the baseline, runs under each run of days with `tokens:
  null`. When the view has `since` (usage.R46), one line under the
  chart says "Counted since 12 Nov" with the hatch as its key; the
  date is the view's, in the view's zone. A period without such a day
  has neither. A hover or click on such a day shows the day and one
  "—". No average is named while the view gives none. Tests:
  `TestWebTokens`; `make menubar-shots` (`tokens-week-today-hover`,
  `tokens-week-7days`, `tokens-week-30days`).
- menubar.R165: The shots have the states of the record set (`viewtest.Polish`: counting began on 12 Nov; two weeks
  later) and a ledger that began today with no record (`fresh`).
  Tests: `TestTokensFixture`; `make menubar-shots`.

## Code map

- `internal/menubar/tokens.go`: `TokensView`,
  `tokensDue`, `readTokens`, `askTokens`. The shaping is
  `internal/usageview` (usage-view.md).
- `internal/menubar/web/index.html`: `askTokens`, `tokenFlight` and `tokenStale`
  (R166), `tokenEntry`, `usageControls` (the controls, shared with the
  Agents page, menubar-delegated.md), `tokensPage`,
  `tokenTracks`, `tokenChart`, `tokenLine`, `tokenHatch`, `tokenKinds`,
  `tokenFilter`.
- `internal/menubar/tokens_fixture_test.go`: `TestTokensFixture`, which
  writes the states for `render.cjs` when `CUEJACK_TOKENS_FIXTURE` names
  a file, from the synthetic record sets (`usageview/viewtest`).
- `internal/menubar/web/tokens.test.cjs`: the page in a synthetic DOM.
