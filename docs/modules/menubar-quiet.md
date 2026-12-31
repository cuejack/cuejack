# Menu bar: sessions that went quiet

## Purpose

Sessions that stopped, or that Cuejack cannot verify, pile up in the lists
(decision "2026-12-23 — Quiet lists, Hide with Undo, and questions inside the
popover"). They share one closed line, a warning sign is only
for a session that something waits for, and the owner hides them without a
question.
Part of the menu bar module (menubar.md); the phone's side is rc.R417.

## Rules

- menubar.R258: A session whose process is gone goes to the `N stopped` part
  (R93) on every owner's screen, and leaves the list once it is `daySilent`; a
  row can stay until the next read. `ownerview` decides it, after the needs:
  unverifiable, `processGone`, no need or prompt, no open, uncertain or
  unknown work and no waiting message (status.R14). `folded` says that a row's
  place is the closed line, a stopped session's too; it is a place only. What a
  row says and offers follows its `status`, which stays `unverifiable`: its
  reason and the composer on the phone (no Hide there). It is a rule of the screen: the status, the agents' list, names and
  delivery do not have it. A paired machine that does not answer never gets it,
  also in the grace of a short gap: not seen now is not gone. Tests:
  `TestPresentationUnheardSessions`, `TestUnreachableMachineHidesNoGoneSession`,
  `workspace-tree.test.cjs`, `Aurora.stoppedIsOneState` (iOS).
- menubar.R262: What a session says that Cuejack cannot verify is `unheard`,
  made once in `ownerview` and read by both screens. Something waits for it when
  it has a need, an open, uncertain or unknown task or a waiting message: then
  it has the warning sign and what waits in words ("2 open tasks", "1 message
  waits"), and always stays in view, a dormant session too (R12). Else it has no sign. Silent for a day
  (`daySilent`), it folds: the list's one closed line says "1 stopped · 4 not
  heard from in a day", and opened it has the two parts apart, "Not heard from"
  first. It is never called ended, and it stays there until it is hidden or
  comes back. A stopped session keeps its place whatever waits for it (R93). A
  folded row is dimmed as a whole, its name the stronger one. Its row says "not heard from for 3h" on the page's clock, from
  `lastSeen`; one whose process is gone says that. A stale paired machine's
  sessions fold the same way: silence is no claim of an end. No row has a
  button of its own but the × of R263. A load before its session has none of
  this (R42); an executor or a joined conversation that Cuejack cannot verify
  keeps its sign (R12). Tests: `TestPresentationUnheardSessions`,
  `TestQuietLobby`, `TestUncertainPeerTaskKeepsTheSessionOut`,
  `quiet-render.cjs`, `Aurora.silentSessions` (iOS).
- menubar.R263: Hide takes sessions of this Mac off the lists and asks nothing.
  It is a mark on the session (roster.R58), and `ownerview` leaves a row out only
  when it is marked and folded, at each read. So one with an open or unknown
  task, a waiting message, a prompt, a need or a live contact shows, whatever
  came first; a paired Mac's and the phone's lists do the same. It is offered
  where a row is folded and nothing waits for it (`hide`): "Hide N" for the
  silent ones of the open line, a × on a row under the pointer or the focus, and
  Hide on the session's own page. A paired Mac's rows have none here. For one with
  work there is `cuejack agent forget`. Tests: `TestPresentationUnheardSessions`,
  `TestHideIsOneCall`, `quiet-render.cjs` (make menubar-shots).
- menubar.R264: The click is the write, one call for all its rows, also when the
  popover closes before the worker takes it. The page never
  takes a row away itself. For 6 s, from when Undo can first be pressed, it says "Tabit hidden" or "4 hidden" with Undo,
  for the rows of that hide that the model does not show, in their list or at the
  projects' end when the list left Home. The Undo takes the focus; ⌘Z does the
  same but in a text field, under a question or while an action runs. A long name
  is cut, never Undo. Undo sends the same handles. The next hide, a failure or the
  popover's close ends the offer and takes its line out at once; the hide stays. An Undo also shows a row that
  another action hid in those seconds. Tests: `quiet-render.cjs`, `TestHideCountsAfterAClose`.

## Code map

- `internal/ownerview/presentation.go`: `Unheard`, `Folded`, `Hide`.
- `internal/menubar/web/index.html`: `stoppedRows`, `hide`, `hidRows`, `undoLine`, `unheardLine`.
