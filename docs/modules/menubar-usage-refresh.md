# Menu bar: token usage refresh

## Purpose

How the Tokens card and page get their view: the one daemon call,
the `tokens` action, when a read runs, which answer is published, and
what the page shows while a read runs or after it fails. Part of the menu
bar module; its purpose, other rules and code map are in
menubar-usage.md.

## Rules

- menubar.R150: Refresh. Nothing is read before the page asks: the page
  sends `tokens` when the popover opens, on any tab (menubar.R217), when the
  Usage tab opens and when a choice changes. The action only records the
  selection; the poll after it publishes the list first, then reads the tokens (one
  call, within 12 s) and publishes again. While the
  popover is open the poll reads them again at most once a minute;
  Retry reads at once. There is no other loop. A failed read keeps the
  last good figures and their selection and adds one quiet line ("Not
  read · figures of HH:MM", Retry); before a first good read the card
  has no figure. The page sends one action at a time: a choice made
  while another action runs waits for its end. Each ask has a number
  (`seq`), and the view of an attempt carries the number of the ask it
  read for (`Model.Tokens.seq`; a refused ask ends as a failed view with
  its number). An answer is published only when the selection its ask
  carried is still the latest asked selection. The page compares both:
  the view's `seq` with the latest sent number, and its `asked` (the
  selection the attempt's ask carried, as the page sent it; a failed
  view keeps the last good `selection`) with the latest asked choice,
  member by member: period, from, to, by, machine (the page sends no
  zone; the zone the daemon chose is the view's `zone`, not `asked`).
  So a number that repeats across page instances (a reload) can
  publish only a view of the very selection asked. A replaced choice's
  answer, good or failed, changes neither the view nor its state; while
  the newer choice is read the page shows the last published view under
  no "Reading" line, dim (menubar.R166), with the newer
  choice (period, dates, grouping,
  machine; Retry is an ask too) in the controls and in the next ask.
  The controller reads and asks on one goroutine, so its views always
  answer the latest ask it has; the page applies the rule, because only
  it knows of an ask sent while a read runs. Tests: `TestTokensRefresh`,
  `TestTokensReadAfterTheList`, `TestTokensLatestAsk`, `TestWebTokens`.
- menubar.R151: The `tokens` action has `seq` (the ask's number, 0 to
  2^53; a newer ask has a larger one, and only the latest ask's answer
  is published, menubar.R150; the page starts it at the clock's
  milliseconds and adds one an ask, so it reaches 2^53 only after some
  hundred thousand years and has no bound check), `period` (today, 7d, 30d, range), `by` (model, harness, machine), `machine` (none, `this` or an
  id) and, for a range only, `from` and `to` as dates; anything else is
  refused (menubar.R3). The daemon checks a range against today
  (usage.R40, menubar.R156). It is a daemon action (menubar.R134). Tests:
  `TestTokensAction`, `TestWebOfflineRefusesDaemonActions`.
- menubar.R153: Days are the daemon's local days. The menu bar names no
  zone in its ask, so the view uses the local zone of the daemon on this
  computer (usage.R35), and "Today" is the local day. The page converts
  no zone: it shows the view's dates as they are.
  Test: `TestTokensView`.
- menubar.R154: One path. A view is one call of `Client.UsageView`
  (`GET /v1/usage/view`, local.R77) with the asked selection and the
  ask's number. The menu bar makes no usage read, no query and no
  figure: `Model.Tokens` is the daemon's view (usage.R39-R43) with the
  state of the read around it (`asked`, `read`, `failed`, `at`). So the main
  figure, today's bar and the card are of one snapshot. Tests: `TestTokensView`, `TestTokensRefresh`.
- menubar.R156: A selection that the daemon refuses (`invalid_argument`:
  a range outside its bounds) ends as a failed view with the ask's
  number and selection (`asked`); the last good figures and their
  selection stay, and nothing is read again until the page asks: a read
  of the old selection would answer a replaced ask (menubar.R150). Test: `TestTokensRefresh`.
- menubar.R166: No "Reading" over a view (amended 2026-11-14, the owner;
  it was: quiet only for a view under a minute old). A refresh of the
  shown selection shows nothing, whatever the view's age: the figures
  stay, and the answer replaces the view by menubar.R150, at its value
  (menubar.R212). An ask of another selection (period, dates,
  machine) shows no text: the cards and the page's figures dim to
  opacity 0.45 until its answer, because they are of another
  selection; when only the grouping differs, only the groups dim
  (`main[data-stale]`: `all`, `groups`). Before a first view each card
  shows only a spinner, no words (2026-12-16); the spinner shows
  200 ms after the read starts, so a fast read never flashes it, and once
  shown it stays at least 300 ms. That time and its one pending render
  belong to the shown view: leaving Usage or closing the popover ends
  them, and a later read starts its own 200 ms. A failed read
  keeps its mark ("Not read · figures of HH:MM", Retry); while the
  next read runs the mark stays and a spinner replaces Retry. No
  selected machine that answered is the dash (usage.R54). The age of a
  figure: the page's card head has the view's dates (`when`); the
  cards are "Today"; a read runs when the popover opens, when the tab
  opens and each minute while it is open (menubar.R150), so a figure
  on an open popover is of the last minute, or the failed mark says of
  what time it is. Nothing else says the age. Tests: `TestWebTokens`
  ("R166"; the spinner on a controlled clock, a return to Usage); `make menubar-shots` (`delegated-stale`).

## Code map

- `internal/menubar/tokens.go`: `TokensView`,
  `tokensDue`, `readTokens`, `askTokens`. The shaping is
  `internal/usageview` (usage-view.md).
- `internal/menubar/web/index.html`: `askTokens`, `tokenFlight` and `tokenStale`
  (R166), `tokenEntry`, `usageControls` (the controls, shared with the
  Agents page, menubar-delegated.md), `tokensPage`,
  `tokenTracks`, `tokenChart`, `tokenLine`, `tokenHatch`, `tokenKinds`,
  `tokenFilter`, `spinGate` and `readingSpin` (the spinner's timing).
