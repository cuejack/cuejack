# Menu bar: list sections and progress

## Purpose

The lists' sections. These rules replace
category placement and diagnostics in menubar.R30, R31, R40 and R41.

## Rules

- menubar.R96: Uppercase sections are Workspaces, Lobby (only with a
  session, menubar.R201), Connected agents, Tables, in that order. Workspaces keep repository grouping; Lobby is flat,
  newest observed activity first. Machine filtering affects both. A remote
  row has a small machine tag and remains read-only. Test: `TestListSections`.
- menubar.R97: Folded rows are last under one line in each workspace
  group and in Lobby (menubar.R93, R262). Unverifiable status does not move workspace placement.
  Existing Aurora glows and stopped interaction rules stay intact.
  Tests: `TestListSections`, `quiet-render.cjs`.
- menubar.R98: Replaced by menubar.R111 (2026-11-03): rows carry no plan;
  the task page shows it (menubar.R116).
- menubar.R99: Replaced by menubar.R111 and R114: a row's line is its
  owner request, wait or current activity; no plan hint.
- menubar.R100: One warning/count/chevron footnote below Tables opens all
  not-checked reasons and commands unchanged. It keeps its disclosure across
  updates. No diagnostic prose is a session row. Test: `TestListSections`.
- menubar.R101: A read that shows its reading form (R121) retains the last
  list, shows a header spinner, unknown count `—` and Retry. A failed read
  keeps that list and adds the line of menubar.R134 under the tabs; it
  never substitutes an empty state. Tests: `TestListReadKeepsSnapshot`, `TestListReadingPublishesBeforeIO`,
  `render.cjs`.
- menubar.R121: A routine poll over a good snapshot is a heartbeat that
  the owner cannot notice. It shows no reading form (the page keeps its
  dot, counts and no Retry), and when its model differs from the shown one
  only in the read time, the page keeps every node: pixels, focus, hover,
  text selection and scroll stay. The reading form shows only
  without a good read (first read, loading), over a stale snapshot or after
  a failed read, and after an explicit Retry. The reading form moves
  nothing: the header, the machines bar and `main` keep their boxes (Retry
  overflows the dot's row; a filter spinner takes the dot's room).
  Tests: `TestRoutinePollShowsNoReading`, `TestListReadingPublishesBeforeIO`,
  `workspace-tree.test.cjs`, `render.cjs`.
- menubar.R122: A paired machine's short gap shows nothing. When reads of
  a machine that answered before fail (`unreachableSince`), for the first
  2 s it stays as it was: reachable, its view bright, glows moving, no
  spinner. As the phone (rc.R192). The status gives `unreachableSince`
  to the nanosecond, so a failure at a fractional second keeps the whole
  2 s and 30 s. Tests: `TestMachineGapGrace`,
  `TestMachineGapGraceSubsecond`, `TestUnreachableSinceKeepsSubseconds`.
- menubar.R123: From 2 s of the gap the machine's dot and its rows' tags
  show the spinner (the existing reading form of a machine, menubar.R43)
  over the bright view; only from 30 s is the machine unreachable, with
  its last view muted (menubar.R43, R102). The status poll (every 5 s,
  menubar.R49) shows each phase at its next read, so the spinner shows
  2 to 7 s into a gap and the mute 30 to 35 s; a machine back before
  then is read again within 2 s (federation.R42, R43). Tests:
  `TestMachineGapGrace`, `TestMachineGapGraceSubsecond`.
- menubar.R102: Remote unreachable rows have a no-connection machine tag,
  neutral glows and the last good read time in the filter; a machine is
  unreachable here only from 30 s of a gap (menubar.R123). Fresh machines
  need no Connected word. Tests: `TestMachineSections`, `render.cjs`.
- menubar.R103: A native busy action uses one accessible shared spinner
  while the bridge is serial. Real empty lists use a small symbol and title.
  Test: `render.cjs`.
- menubar.R104: Connected agents use a known task title and age, else last
  use time without Idle. Manage carries the hidden count and opens a
  disclosure explaining reappearance; Undo remains.
  Tests: `TestPresentationConnectedSection`.

## Code map

- `internal/ownerview/presentation.go`: shared rows.
- `internal/menubar/model.go`: read state.
- `internal/menubar/controller.go`, `worker.go`: retained reads and progress.
- `internal/menubar/web/index.html`: sections, forms and plan shapes.
