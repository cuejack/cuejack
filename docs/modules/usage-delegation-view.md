# Usage: the delegated work in the view

## Purpose

The member `delegation` of the shaped usage view: its figure, card,
chart, outcomes, hours and groups, the hours' sentences, and the view
when no machine answered. Part of the usage module; the delegated work's
purpose, read, merge and code map are in usage-delegation.md.

## Rules

- usage.R52: The view's member `delegation`. `figure` `{tasks, exact}`
  (`tasks` null and `exact` "—" by usage.R54); the card, "Today" whatever
  the page's selection: `today`, `todayExact` (today's tasks as a screen
  writes them; both absent or null when today is not counted, or no
  selected machine answered) and `spark` (the last 7 days),
  `sparkTop`; the chart: `days`, the same days as the tokens' chart, each
  `{date, label, tip, tasks, counted}`, with `top` and `ticks`;
  `outcomes`, four `{key, name, tasks, exact, percent, share}` in the
  order succeeded, failed, canceled, open; `hours {unit, rows, top,
  leftOut, now, notes}` (usage.R56, R57), a row `{date, label, tip, seconds[24]}` for each day of the
  period, where a screen divides a value by 3600 for the sessions at
  work,
  and `top` is a whole number of agents in seconds (the scale, not a
  figure); `profiles` and `profilesRest` ("N more"), `machines`, each
  `{key, name, session?, tasks, exact, share}`. A profile's name is its
  key, "Connected sessions" for `session`, "No profile" for the key "".
  The first counted day is the earliest `tasksSince` of the machines
  that answered; before it a day has `tasks: null` and an hour row only
  nulls, and `since {date, label}` says it when the chart has such a
  day; with no task on any machine no day is counted. An hour after now
  on the view's clock is null whatever a machine sent. `notes` are
  sentences about the counts: the tasks of machines without an
  answer; the profile groups that can be low. `empty`: no task in the
  period and the days read. The view refuses an answer without
  `delegation` (`unavailable`). Tests: `TestUsageViewRoute`,
  `TestUsageViewFixture`, `TestViewDelegationToday`.
- usage.R56: The sentences about the hours are `hours.notes`, not
  `notes`, so a screen puts them at the picture without reading a
  sentence: when the period holds a task given to a connected session,
  that such tasks are counted and have no hours; the attempts left out
  of the hours. Test: `TestViewConnectedNote`.
- usage.R57: `hours.now` is the time of the read on the view's clock,
  in hours (14.5 is 14:30), only when the period ends today: the place
  of the "now" mark of a day's 24 columns. A period that ends before
  today has none. A ledger with no task has no `since` (it was the
  date 9999-12-31 before). Test: `TestViewDelegationToday`.
- usage.R54: No answer, no figure (2026-11-14). The typed
  states of the merged answer's machines (usage.R27), which are the
  selected machines only, say how many answered. When none did (a
  selection of one paired machine that did not answer, or that needs a
  newer Cuejack), the view has no figure: the tokens, the amount, the
  kinds' counts and today's card are "—", the delegated work's `figure`
  has `tasks: null` and "—", `today` is null, there
  are no outcomes and no groups, every hour is null, a note says that no
  figure is known, and neither `empty` is true. The days have no number
  already (no machine gave a time, usage.R47, R52). A machine that
  answered with no record is a known zero and `empty`; a partial answer
  keeps the sum of the machines that answered, with the away line. The
  token figures had the same hole before the delegated work: on main
  `TestUsageViewRoute` asserted "0" and `empty` for such a view.
  Tests: `TestViewNoMachineAnswered`, `TestUsageViewRoute`,
  `TestUsageViewFixture`, `TestViewDelegationToday`,
  `TestViewNoCoverageFact` (state `noanswer`).

## Code map

- `internal/usageview/delegation.go`: the view's member.
- `internal/usageview/viewtest`: `Tasks`, the synthetic delegated work.
