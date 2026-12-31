# Menu bar: Settings and read states

## Purpose

Settings is where the owner sets this Mac up and sees what needs a fix,
with familiar controls: a short first page and a page for each of its rows
(decision 2026-12-25). Also the popover's read states (slow, stopped, part
failed, no view) and a
kept worktree's detail on Home. Part of the menubar module; the pages' other
content keeps its own docs (menubar-sync.md, -connections.md, -forms.md,
-presentation-pairing.md, -themes.md, -motion.md).

## Rules

- menubar.R269: The first page, with no scrolling at 380 x 720 while at most
  two things are to fix: a line for each of them (menubar.R133), This Mac
  (Name, Keep awake), a row for each page with its present state at the right,
  and About. Agents says the names of the harnesses that are ready, or "N to
  fix"; Macs and phones "3 Macs · 1 phone", or "N changed by sync"
  (menubar.R72); Outside agents "N connected", else Open, Closed,
  Opens after restart or Closes after restart (menubar.R62's states); Tasks "Kept
  7 days"; Appearance the dark theme; About the version and Running or
  Stopped. Notifications has no state: macOS does not tell it. "Not read" stands
  in place of a state while a read of that page failed. Two levels, never
  three: more detail opens inside its page. A page has "‹ Settings", its title
  (the row's label) and its groups. A press on a row puts the focus on the
  title; Back and Escape give it back to the row (or the fix line) it came
  from. Escape ends an open edit of a name first, from any control of it, and gives
  the focus back to that name; it is the sheet's while a
  question shows, and the popover's on the first page. The page that is open
  is there again when the popover opens again and after another tab, until
  Back. A render keeps the focus on the same control, known by its action and the id
  of its item (conflict, pairing, grant, folder), never by its words (every control that can take
  the focus has one); when that
  is gone the focus goes to the title, on the first page to the tab, so a key
  press never reaches another item. A press that ends the edit of this Mac's
  name does its own work with the same click. An edit ends when its Mac is gone from the
  model. Tests:
  `settings-render.cjs` (every page in nine states, the keyboard),
  `TestWebMyMacs`, `render.cjs`.
- menubar.R270: Two group labels say which Macs a setting reaches, wherever it
  stands: This Mac and All my Macs (with menubar.R73's caption). They follow
  the owner document's list (task.OwnerSetting), and a new setting without its
  label fails the test. Two places are not that plain: this Mac's own name
  stands with This Mac, though every Mac shows it (the owner, 2026-12-25), and a
  harness's row mixes what this Mac has with its default mode, so its group has
  no label and its (i) says that the mode is the same on all Macs. Test:
  `TestWebMyMacs`.
- menubar.R130: This Mac's name and the daemon. Name shows this Mac's display
  name (local.R42) also without a pairing: the poll reads the machine
  list once for this machine's id when it has none. The name is a button
  with a dashed underline ("Rename NAME"); it edits in place with the
  input focused, the custom name as its value and the default name (the
  host name's first label) as its placeholder. Enter saves
  (`machine-rename` with no id; empty clears), Escape cancels, a key of
  an input method that composes does neither. A name of more than 40
  characters shows "At most 40 characters" and is not sent. While the
  save runs, the name shows the new value with a spinner. Macs and phones renames
  only paired Macs (menubar.R71). About has Daemon: a dot and Running or Stopped,
  Restart (Start in its place for an installed daemon without a running
  job, menubar.R16), its service line in its (i), Install background service
  (menubar.R16) and the version (menubar.R92). Notifications is one
  row, macOS notifications with Enable (menubar.R3); its (i) lists what
  notifies (menubar.R4) and that none come while the popover is open.
  Wording: "Executors can give
  work to more executors.", "Keep finished sessions" ("Off:
  delete when the work closes"), "Paired Oct 20". Tests:
  `TestThisMacNameWithoutPairing`, `TestMachineSections`, `TestWebMyMacs`,
  `render.cjs`.
- menubar.R131: Keep awake is a switch: on is the setting `onPower` (also
  when unset), off is `off` (local.R44). A press sends `keep-awake` with
  the value and the settings revision; the controller patches `keepAwake`
  with no question, and the keeper follows within 2 s (local.R45). The
  sub-line is the keeper's state (status.R20): "On power" (holding),
  "Off", "Turning on" or "Turning off" (setting and state differ; a
  spinner in the knob), "Not holding · retrying" (`failed: …` while on;
  warning color) and "Not supported on this Mac" (switch unavailable).
  The (i) says the display and a closed lid without an external display
  still sleep, and, when it does not hold, why. No row without a keeper.
  Tests: `TestKeepAwakeSwitchPatchesTheSetting`, `TestWebSettingsShowKeepAwake`,
  `render.cjs`.
- menubar.R132: Agents shows the setup read (setup.R1-R7). Routine polls
  read it once, then at most once a minute while the popover is open, for it
  starts each harness's CLI; it is read at the next poll after an
  explicit Retry while it is not read (R134) and while a folder check
  waits. One row for each harness: an integration's, then one that only runs
  executors, ready when its command is found. Under the name, in
  one line, what its default mode means and its adapter's version (`adapter` of
  the set's CLI, adapters.md): "Works without asking" for a mode with
  `highPermission`, else the mode's own name. Its (i) says how notices reach it
  (`push` or `pull` and the detail). A check mark when current, else a badge
  with its state ("not installed" for absent); foreign and
  unreadable add the fix `cuejack integrate HARNESS` with Copy. An outdated one has
  Update, an installed one that is not connected Connect (menubar.R278). Adapters have
  a row only when they are to fix (not when the only commands found are their own
  adapters): the packages and Update, or Install with none.
  While the daemon updates a part by itself (setup.R10) the row says "Updating" in
  place of the button, and nothing is to fix. The reason of one that failed or was left
  stands under its row (a skill's under each connected agent whose copy is ours and not
  current), with Update, whatever the state says, until the part is current; without the
  agent's command, or for a disabled plugin, `cuejack integrate HARNESS` stands there.
  Each used folder that is denied or unreadable is a row ("Used by …",
  Open Settings, and Check, which reads it again), one being checked shows "Checking"; the other used
  folders and the background item fold into "Folders, background item ·
  N allowed". While one of Desktop, Documents and Downloads was never asked for
  and none is to fix, and Full Disk Access is not allowed, a row Folders has Allow; in the same list
  stand the grants for the whole of Cuejack (menubar.R276). While a used folder is not checked, a row "N folders not
  checked" ("macOS may ask you on screen") has Check: it sends
  `setup-check` with no argument, and the controller reads Setup with a
  check of exactly the folders the last read gave as used and not
  checked, refused or unreadable (setup.R4); a check still running is "Checking". Then Connect
  another app (menubar.R19, R90).
  Open Settings sends `open-pane` with the pane's
  `x-apple.systempreferences:` URL; the controller opens only a pane the
  last setup read named. Tests: `TestOpenPaneOnlyFromTheSetupRead`,
  `TestSetupCheckChecksOnlyNotCheckedFolders`, `render.cjs`,
  `TestSetupRetryActuallyReads`.
- menubar.R133: What is to fix is one list (`fixes`): an integration, the
  adapters, a folder (R132), a saved port that another program has (service.R240: what does not serve,
  and the command that sets another port, on Outside agents or Macs and phones) and a keep-awake that does not hold (R131). A setup that is not complete is first (menubar.R275). Each
  has an amber line, cut at its end with the whole name for VoiceOver, at the top of Settings ("Codex is out of date · Fix") that
  opens its place with the focus on its button, its Copy, its Open Settings or its (i).
  A daemon that is stopped or of another build has its own line under the tabs
  on every tab, with the button that acts (R134); Settings does not repeat it.
  The Settings tab's badge counts all of them; none without a read. Tests:
  `render.cjs`, `settings-render.cjs`.
- menubar.R134: After the status read (statusTimeout) every read has its
  own bound (partTimeout; the setup read setupTimeout), so a slow read
  leaves the next ones their time. A failed part (the service manager,
  settings, the machine list while paired, grants, devices, setup) keeps
  its last values and is
  named in `unread`; its page's top line, at the right of Back, and This Mac on
  the first page for the settings say "Not read · Retry" (a spinner
  while reading) and its controls follow menubar.R129; the service
  manager's says so in the daemon's (i) and keeps Install and Start
  unknown (menubar.R16). The task,
  originator, agent and task-detail reads only make the poll incomplete
  (no notifications) or keep the last detail. A failed status read keeps
  the last view; `readFault` is `slow` (a timeout, local.ErrSlow) or
  `failed` while the daemon answers, none when it is stopped; `older
  daemon` or `newer daemon` for a daemon of another build (local.R85),
  whose answer is not read: a warning icon and "Daemon of an older build:
  restart it" with Restart, or "Daemon of a newer build: quit and open
  the menu bar again", never a spinner (test
  `TestDaemonOfAnotherBuild`). No error
  text of a read reaches the model or the page: the red line is only for
  a failed owner action. Under the tabs, slow or failed: a spinner,
  "Daemon slow to answer" (or "Daemon did not answer") and "Updated
  HH:MM" of the last good read, the view at full brightness with its
  actions. Stopped: a warning icon, "Daemon stopped", "Updated HH:MM" and
  Install, Start or Restart (menubar.R6; on a Mac without its setup, the
  line of menubar.R275); Home's and Usage's last view
  dimmed, without glows and inert. One rule decides what works
  offline, on the one path every action takes (the page's `send`):
  every action is a daemon action unless it is local (ready, quit,
  refresh, dismiss, pairing-done, invitation-done, copy, start-look, -run, -leave, -open,
  service-install/-start/-restart, notifications, open-pane; setup-check
  is a daemon read). While the daemon is offline, `send` refuses a
  daemon action (nothing reaches the bridge), and a control tagged with
  its action (`act`, `actOn`) is disabled by the same rule at render. An
  editor open when the daemon stops keeps its draft and cannot submit.
  Settings so keeps About and Copy, the (i) help, Install, Start,
  Restart and Enable. With no view yet, Home
  and Usage show a centered spinner (with the fault's words while the
  daemon answers), also when it is stopped; never an empty list. Tests:
  `TestPerReadBoundsKeepPartsAndTypedFaults`,
  `TestFailedSettingsReadKeepsLastGoodSettings`,
  `TestSlowDaemonIsNotOffline`, `TestSetupRetryActuallyReads`,
  `TestWebOfflineRefusesDaemonActions`,
  `TestWaitingClickSkipsTheRestOfThePoll` (the page has one bridge-write
  site, in `send`; every action it can send, computed ones included, is
  read from the source as a closed set of literals and classified, else
  the test fails; each is refused offline, and no enabled control tries
  one), `TestOfflineSettingsActionsUnavailable`,
  `TestServiceReadKeepsValueWithoutRawError`,
  `TestServiceStatusControlsRefreshAndErrorsStayUnknown`,
  `TestPairedDevicesSettings`, `render.cjs`.
- menubar.R288: A build without the phone app (testenv.R78; `noPhoneApp` in
  every model that the worker publishes) offers no phone. The first start has no iPhone row
  (menubar.R274). The page is "Macs", with "N Macs"; it has no phone code, and
  shows paired devices only when there are some, to revoke them. With no other
  Mac it gives the command that pairs one, `cuejack machine invite`. A need on
  another Mac names that Mac, not a phone. The rest is the same. Tests:
  `TestFirstFailedPollKnowsThePhoneApp`, `settings-render.cjs` (`nophone`, `nophone0`), `first-start-render.cjs`
  (`ready-nophone`), `my-macs.test.cjs`, `review-regressions.cjs`.
- menubar.R135: A kept worktree's Home card shows "kept" in place of its
  liveness, and its name opens its detail (this Mac only). Opening it
  sends `workspace-kept`: one owner read of the workspace (keptTimeout),
  whose `cleanupNow` gives the typed reasons now (worktree.R26,
  service.R41), never parsed from the recorded text. While it runs, a
  spinner; a failed read says "Cuejack could not read why it is kept"
  with Retry and no removal. Work at risk: "Work the base does not
  have" and its lines (N uncommitted files, N commits on no branch and
  not in the base); a refusal: its words (locked, symbolic link, another
  worktree, no record, git could not check, git refused, "A session is open in
  it" with the work at risk beside it and what to do about the session,
  `advice`, worktree.R34). Copy path, and
  Remove worktree… only when the owner's forced close would remove it.
  Remove reads again and replaces the detail with what that read says, a
  failure included; only when it still allows the removal does it ask
  (menubar.R255) with what is lost now and that the branch stays unless the
  base has it, then close the workspace with force (service.R39). The
  cleanup removes it later; git's refusal shows as the card staying
  "kept" with the new reason (decided 2026-11-10: no outcome watch). Leaving the
  detail sends `dismiss`. Tests: `TestKeptDetailAndRemove`,
  `TestFailedRecheckRevokesRemoval`, `render.cjs`.

## Code map

- `internal/menubar/kept.go`: the kept worktree's read and removal.
- `internal/menubar/controller.go`: per-read bounds, `unread`,
  `readFault`, `keep-awake` and `open-pane`.
- `internal/menubar/web/index.html`: `settings` (the pages), `openSettings`,
  `closeSettings`, `fixes`, `harnesses`, `agentRows`, `folderRows`, `nameRow`,
  `daemonRow`, `keepAwakeRow`, `notice`, `tabBadge`, `keptSection`.
- `internal/menubar/web/settings-render.cjs`: every page in its states.
- `internal/menubar/web/render.cjs`: `settingsPass` takes the shots of
  every state in both appearances (`make menubar-shots`).
