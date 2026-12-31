# Menu bar: an orchestrator's finished workspaces

## Purpose

Finished workspaces pile up on Home while nobody works in them (decision "2026-12-23 — Quiet lists, Hide with Undo, and questions inside the popover"). They are one line under their orchestrator; the owner opens it, sees
why each one can close
or stays, and closes the ones that can together. What can close is the
service's one check (service.R234, R237); the menu bar has no rule of its own.
A paired Mac's fold too, read only; the phone's too (rc.R445).

## Rules

- menubar.R259: In a project, the cards that one session has
  finished (`BranchCard.finished`: a card at rest, menubar.R195, whose workspace
  has the status's `finished`, status.R49) are one line, "N finished", under
  that session's row; at the head of the project's cards, with the session's
  name, when its row is not in sight there. The finished cards of all holders
  without a row (`unlisted`, status.R49) are one such line, "2 finished by others". A
  task at work, a question, an approval, a report not accepted, an agent of
  unknown status or a kept worktree keeps the card. The project's count has the
  folded ones too. The card under the pointer stays a card, over later updates too,
  until it is left. When a control of the line, or a card that folds, had the
  focus and its node goes, the line has the focus. Tests: `TestHomeCardAtRest`,
  `TestFinishedLineWithoutAHolder`, `finished-render.cjs`.
- menubar.R260: The line reads nothing until the owner opens it (`finished`:
  the session, the project, open or closed). Go takes the workspaces from its
  own last status, never from the page, and asks the service (service.R237) in
  one read of at most 15 s. While it reads, the line has the names and a
  spinner; a failed read says so with Retry. Then "Can close" and "Stay open"
  each list name, reason in words and time since the last work; git's own words
  are the reason's tooltip. One line is open at a time. It follows Home: when a
  poll folds other workspaces than the line has, it takes those and reads again,
  once per change and never by time, after the list is out and only while the
  popover is open. Its number is its rows'. Without a workspace it goes, unless
  it has a result. Tests: `TestFinishedLine`, `TestFinishedLineFollows`,
  `TestFinishedLineReadsAgain`, `finished-render.cjs`.
- menubar.R261: "Close N…" asks by the sheet (menubar.R255) with each name and
  reason, how many stay open, and what a close can delete in the service's
  words; the ignored files only when a worktree is among them. Yes closes
  exactly the workspaces that the line showed as able to close, one call after
  another, each at most 15 s: "Closing 2 of 4", and each answer changes the
  rows as it comes. The service checks each at its turn. The first call that
  fails ends the run. The line then says "6 closed, 1 kept: NAME (reason)", and
  after a failure "Stopped: no answer for NAME, 2 not tried"; what came of NAME
  is not known, and the next list says it. The result stays over polls and over
  a closed popover until the owner closes the line; when its project is not on
  Home any more, the line stands after the projects with the project's name.
  Tests: `TestFinishedLine`, `TestFinishedSheetForFolders`,
  `TestFinishedLineFollows`, `TestEveryQuestion`, `finished-render.cjs`.

- menubar.R265: A paired Mac's line opens on the page alone, with no read: the
  names, the time since each last task, and "Close them on NAME". It has no
  reason and no Close, which need that Mac. With only a paired Mac in the filter, this
  Mac's line is not there, not even open (R259). Test: `finished-render.cjs`.

## Code map

- `internal/menubar/finished.go`: the line's states, words, close and question.
- `internal/menubar/web/index.html`: `finishedLines`, `finishedLine`, `looked`,
  `keepLine`.
- `internal/menubar/bridge.go`: the two actions' checks.
