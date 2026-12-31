# Popover workspace tree: paired machines

## Purpose

How the popover shows paired machines: the machine filter, each
machine's projects and Other rows, the read-only remote rows, the needs
of other machines and the full view. Part of the menu bar module; its
purpose, other rules and code map are in menubar-tree.md.

## Rules

- menubar.R43: Paired machines. While the status has `machines`
  (federation.R22), the Workspaces page has a machine filter button under
  the tabs. It shows one status dot per selected machine (green:
  reachable, for this machine the daemon; gray: unreachable or
  connecting; a gap's grace is menubar.R122-R123), then the full display name of the one selected machine,
  "N machines" for several, or "All machines", then ▾; a long name ends
  in "…" and never wraps. Names are display names (local.R42): this
  machine's id is read once from `machine list`; an unread id shows the
  host name. The button opens the page's own menu: one row per machine,
  this machine first (its name, then the computer icon; its label `This
  Mac: <name>`, its title with `This Mac (<host name>)`), then each in
  status order, each with a checkbox, a dot, the name, a second line ("N
  agents"; for a paired machine "N agents · updated N s ago", "last seen
  T" (its last answer, local clock time, with the date when not today),
  "connecting" or "no view") and a badge with its owner-need count
  (menubar.R2) when not 0; then All and Only this Mac. At least one
  machine stays selected. All are selected by default; the choice is in
  page memory only, while the menu bar runs. Every status that was read
  (`statusRead`) reconciles it, one with no machines too: a machine that
  leaves drops out (none left: this machine), and a new or returning one
  joins only if all known machines were selected. A failed read keeps
  the selection.
  The page shows each selected machine's projects apart, this machine
  first, the machine named once on each project header (menubar.R111;
  this replaces the folder-name merge).
  A view is shaped by the same code as the local status (`shapeAt`, so
  `present` and `other`); every selected machine's Other rows join the
  one Other section in R40's category order, each machine's rows in their
  order inside a category (R40, R42). Main checkouts come from each
  machine's own daemon (R50). A paired machine's row carries a source tag in its right column:
  a server icon and the full display name, cut with "…" (title: the
  name). Its rows are read-only: no hover, detail, Hide, message,
  decide, answer or resolve; they open nothing (federation.R20: act on
  that machine). An unreachable machine's last view shows muted, without
  glows. This machine's needs and notices (approvals,
  questions, resolutions, relay keys, paired devices) and a task's detail
  show with their actions whatever the filter selects, so an open popover
  that marks them seen (menubar.R4) has shown them; only this machine's
  rows, its workspace detail and New workspace follow the filter. Each selected
  paired machine's needs follow as one line each with its source tag, in
  a card of their own, each with a phone icon: act in the iOS app, or
  for work that is not known, and without that app, on that Mac (menubar.R210, R288). The header counts the agents of the selected
  machines and, in its badge, the needs shown: the page sums the
  selected sources' `needCount` (this Mac's always: its needs and its
  waiting connections, R56; a paired Mac's: its need lines). The icon's
  needs-you state sums the same fields over all sources in Go
  (menubar.R7, decision 2026-12-18); notifications (menubar.R4) stay
  local. Tests: `TestMachineSections`,
  `TestMachineDisplayNames`, `TestWebMachineSections`,
  `TestIconCountsTheHeaderNeeds`,
  `TestWebMergedMachines`, `TestPopoverPresentationFixture`.
- menubar.R44: A full view (768 KiB, federation.R22) shows whole: no
  cut and no error. The bridge bound (menubar.R3) is for page messages,
  which remote rows never send; the model sent to the page has no size
  bound. The model's status keeps each machine's line facts but not its
  raw view, so a view is sent once, as its presentation. Test:
  `TestMachineFullView`.

## Code map

- `internal/menubar/model.go`: `shapeMachines` (R43, R44).
- `internal/menubar/web/index.html`: `sources` (the selected machines'
  trees), `home` (menubar-home.md), `otherSection`, `machinesBar` (the
  filter), `remoteNeeds`; the phone app's SessionsView.swift
  shows the same rows.
