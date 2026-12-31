# Menu bar: owner sync

## Purpose

The menu bar's side of owner sync (owner-sync.md owner.R7 to R9): Settings
shows each paired Mac's sync state in plain words and the settings that sync
changed, through the
owner socket's machine list and conflict route; it adds no route. Every
pairing syncs (the decision log, 2026-10-30), so the Macs have no sync
action. The conflict rows follow the existing Settings styles. Part of the menubar module.

## Rules

- menubar.R68: Settings › Macs and phones has the Macs under All my Macs
  while this Mac has an active pairing: "NAME · this Mac", then each active pairing by display name,
  each with one line from the machine list (`ownerSync`; the poll reads
  the list while the status has machines) and no action. Colors follow
  the design: normal states are not warnings. "Synced · AGE" (teal);
  "Not synced · this Mac was restored" and "· that Mac was restored"
  (amber); "Offline · last synced AGE" and "Checking" (muted); a document too large or that
  cannot be applied (warning color, the only failures). This Mac's line
  is "Synced" when a pairing is synced. Tests: `TestMyMacsLines`,
  `TestWebMyMacs`; `render.cjs` takes the shots.
- menubar.R71: A paired Mac's name in Macs and phones is where the menu bar
  names it (this Mac's own name is on the first page, menubar.R130): a
  button labeled "Rename NAME", reached by the keyboard,
  underlined on hover and focus. Activating it edits the name in place
  with the input focused (Save, Cancel, Enter, Escape; the edit survives
  polls). A key that an input method uses while it composes (isComposing
  or keyCode 229) neither saves nor cancels. Save sends `machine-rename`
  with the pairing id and the trimmed name; empty
  clears it. The owner socket's name route checks it as for `cuejack
  machine display-name` (local.R42); a refusal shows as the error.
  Tests: `TestRenameFromMyMacs`, `TestWebMyMacs`; `render.cjs` checks
  hover, keyboard activation and focus.
- menubar.R72: Under the Macs, while the machine list has
  `ownerConflicts` (owner.R8), a row "N settings changed by sync"
  (amber) with a disclosure, closed at first; it stays
  open or closed through polls. Sync policy lives in help (R88). Open,
  each setting is a row: line 1 its
  label with two text links at its right, "Use mine" (green) · "Dismiss"
  (muted), the row text's size, no fill, underlined on hover and focus,
  reached by the keyboard, labeled "Use mine for SETTING" and "Dismiss
  SETTING"; line 2 "VALUE → NEW VALUE from MAC, WHEN" (muted; a value
  not set reads "not set"; long values wrap). The links send
  `sync-dismiss` and `sync-use-mine` with the key; the controller calls
  the owner socket's conflict route (owner.R9) and a refusal shows as
  the error. The next poll shows the list without the row. Tests:
  `TestSyncConflicts`, `TestWebMyMacs`; `render.cjs` checks the links
  (no fill, size, color, place, hover, focus) and that they stay inside
  the popover with long values and takes the shots
  with 0, 1 and 4 settings, closed and open, dark and light.

- menubar.R73: The All my Macs label (menubar.R270) stands over the Tasks
  settings (nested delegation, keeping finished sessions, activity retention)
  and over the Macs. Its caption sits
  right-aligned on the label's row, never on a row of its own: a teal dot and
  "synced AGE" (the oldest sync) when
  every pairing synced, else an amber dot and "N Mac(s) not synced";
  the reasons are on Macs and phones. With no pairing, or while this Mac's
  daemon does not answer (its banner speaks; the poll knows no peers),
  it shows nothing. Tests:
  `TestWebMyMacs`; `render.cjs` checks text, overflow and contrast and the
  caption's place, and takes the shots all synced and one not synced.

- menubar.R81: Removed (menubar.R124): every message is delivered now
  (task.R152), so Settings has no Notifications popup.
- menubar.R119: Removed (menubar.R124): there are no Quiet and All modes
  to show.
- menubar.R82: Removed (menubar.R124): there is no `notification-mode`
  action. The OS notification-permission action stays.
- menubar.R83: Removed (menubar.R124): there is no Notifications Owner
  field to sync.
- menubar.R124: Settings has no Notifications popup, also when a
  snapshot still carries a stored old `notificationMode` (task.R152).
  Tests: `TestWebMyMacs`; `render.cjs` checks that the popup is gone.

## Code map

- `internal/menubar/ownersync.go`: the lines, the conflicts, their
  actions and rename.
- `internal/menubar/web/index.html`: `myMacs`, `syncConflicts`.
- `internal/menubar/controller.go`, `bridge.go`: the poll's machine list
  and the `sync-*` actions.
