# Usage spool

## Purpose

Where a reported item waits when its maker does not outlive it: a harness's
hook command publishes one report a file in the spool, and the daemon's timer,
the only sender,
drains the files into the ledger. The hook needs no socket, and no post
races a drain. The package knows files only; the service gives a body its
meaning (service.R154). Also the authority of every usage report.

## Rules

- usage.R12: Authority. Token items reach the ledger only
  as spool report files (the agent socket has no entry for them). A file
  may report items for a session of a `UsageReporter` plugin, under the
  role that session's binding serves; with a waiter harness only under a
  load that registered for that session (task.R179, R180); without one,
  only for a session the ledger has a record of and that is not retired.
  What stops one session from writing another's items is only that it
  must name the other's session key and, for a waiter harness, one of
  its loads: a fence against accidents (a load reporting after a
  continuation, a pruned load), not isolation from another process of
  the same user. Loss flags are another thing: a flag is a
  session-keyed claim of loss, taken for any session of a reporting
  plugin that the ledger has a record of, with no load and no retirement
  check (a loss can follow both); it sets a state and adds no token. The
  flag `lost-any` is the same claim with no series (usage.R18).
  Anyone who can write `<state>/agent/` can write a report file or a
  flag; a session key or a file name is not proof of its producer. No
  report gives authority to any other call, and none touches executor
  usage (task.R171). Tests: `TestUsageSeriesIdentity`,
  `TestTokensReportChecks`, `TestSpoolFlagHasNoLoadCheck`.
- usage.R13: `Publish` (for a hook command, cli.R96) writes one report
  body, 1 to 2 KiB, verbatim: the producer builds it from an allowlist of
  fields, never from a raw hook envelope. Every entry it makes,
  a report or a loss flag, takes one publication: written to
  `tmp-<nonce>` in `<state>/agent/usage-spool/` (mode 0600, no link
  followed) and synced, renamed to its final name (`<nonce>.json`,
  `lost-<hash>`, `lost-any`), then the directory synced; a final name is
  visible only with its whole content. The whole directory, temporary
  files and flags included, holds at most 512 entries and 1 MiB (a directory counts as an entry, not with its size, which
  is the file system's). A
  publisher that finds it full writes no item: when the flag `lost-<hash>`
  of the session (one per series, holding the session key) is absent it
  publishes it, or, with no room for it, the one flag `lost-any`, and
  returns `ErrFull`. Concurrent publishers can pass the bounds by their
  number. A crash before the directory's sync can leave nothing (an item
  lost, not counted). The hook's own timeout bounds the call.
  Tests: `TestSpoolPublishAndDrain`, `TestSpoolFull`,
  `TestSpoolFlagIsWholeWhenVisible`, `TestHookHandlerFull`.
- usage.R14: A `Drainer` passes over the spool again and again: `Run`
  holds one, at the start and every 15 s (the interval is the next drain
  opportunity, not an end-to-end bound). A pass makes the directory
  (0700) when absent and refuses one that is a link or not private. It
  reads at most 4096 names and selects the 256 smallest after the name
  its previous pass reached last, a cursor kept in memory; when no name
  follows, it starts at the first. So entries that stay on disk do not
  hold back the entries behind them; a new `Drainer` (a daemon restart)
  begins at the first name. Its time is cooperative: from the pass's
  start it starts no entry after 2 s; the entry in progress finishes, and
  its ledger transaction may wait for the ledger's lock up to the
  ledger's own busy timeout (5 s, `internal/ledgerdb`). An entry must be
  a regular file at its `Lstat` with a valid name (`<32 hex>.json`,
  `tmp-<32 hex>`, `lost-<32 hex>`, `lost-any`); it is opened under the
  directory without following a link or blocking, and its size is checked
  on the open descriptor (2 KiB a report, 256 bytes a flag). Every entry
  has one typed outcome, decided by the stage, never by an error's text:
  applied, or refused with its reason (`hostile` for anything else, a
  temporary file older than 60 s `stale_temp`, a flag whose content does
  not hash to its name `invalid_flag`), each committed through the
  `Applier` and counted once per settled name (the entry's name, or a
  digest of a bad one; task.R184), then removed; or kept for a later
  pass: a temporary file still young, an entry with a file error before
  any result (it cannot be opened or read now), an entry whose removal
  failed after its committed result (a later pass finds it settled).
  Once entries are selected, only a ledger error stops the pass, and it
  leaves its entry; the directory's own error (it cannot be prepared,
  opened or listed) ends a pass before any entry. A crash after a commit replays as a repeat. An entry that is gone
  is benign. Residual, stated: entries that stay still count in the
  directory's bounds (usage.R13); when they fill it, `Publish` returns
  `ErrFull` and sets the loss flag, a typed loss, not a silent one.
  Tests: `TestSpoolPublishAndDrain`, `TestSpoolCrashTemp`,
  `TestSpoolHostileFile`, `TestSpoolPassBound`, `TestSpoolTimerOnly`,
  `TestSpoolRefusalCommitsBeforeRemoval`, `TestSpoolPassTime`,
  `TestSpoolRetainedEntriesDoNotStarve`,
  `TestSpoolUnreadableEntryIsKept`, `TestSpoolRestartInTheMiddle`,
  `TestSpoolTwoDrains`.
- usage.R15: A loss flag sets a sticky state (task.R183): "observations
  of this series were lost while the daemon was away"; `lost-any` the
  same for the ledger. Removing a flag acknowledges that the state is
  set; a loss after the removal makes a new flag, which sets the same
  state. So a loss before the pass reads the flag, between the read and
  the commit, or between the commit and the removal is covered. The read never
  clears or filters the state by a later item or a time range. Tests:
  `TestSpoolLossSticky`, `TestSpoolFlagOutcomes`.

- usage.R18: `PublishLostAny` makes sure the flag `lost-any` exists: a
  publisher's claim that it lost an observation whose session it cannot
  name (cli.R97). The flag is one fixed name with no content, published
  as every entry is (whole or absent), also into a full spool: it takes
  one entry at most, whatever the spool holds. A flag that is there
  already is the same claim; the state it sets is sticky (usage.R15).
  Test: `TestSpoolPublishLostAny`.
- usage.R19: A report waits for its registration. A report file that
  would be refused only because its session is not known to the ledger
  yet (`not_registered`) or its load has not registered for the session
  yet (`stale_load`) stays in the spool while it is younger than
  `ReportWait`, 60 s by its modification time: a first turn can end
  before its session's registration lands, and a daemon that starts
  drains before its sessions register again (an integration's retry
  wait is at most 30 s). The pass asks the `Applier` with "young"; the
  ledger then writes nothing and the entry is kept (as a young temporary
  file is), and the pass goes on. Past the wait, or with a time in the
  future (not young, so a file's own time cannot keep it for ever), the
  refusal is recorded and counted as before and the file is removed. An
  exact repeat is answered before the wait: a file the ledger settled,
  or items it holds, keep their recorded result whatever the file's age.
  Every other refusal (an invalid body, no reporting plugin, a retired
  session, a hostile or stale entry) is final at once. Cost: a kept
  report counts in the directory's bounds (512 entries, 1 MiB) for at
  most 60 s and the passes until the next one (15 s apart); each pass
  spends one read and one ledger transaction without a write on it, at
  most 5 times a file; the cursor (usage.R14) keeps kept files from
  holding back the entries behind them. A writer that sets a file's
  time again and again can keep it (as it could write new files): the
  bounds hold it, and that writer is outside the fence (usage.R12).
  Neutral: no harness name. Tests: `TestSpoolReportWait`,
  `TestSpoolWaitsForRegistration`, `TestUsageHold`,
  `TestTokensReportRecorded`.
- usage.R17: The Codex hook's path end to end: each run of the hook
  command publishes one file; a drain records its item through the codex
  plugin in the root thread's series (`codex:<session_id>`), a spawned
  agent's request as its `subagent` item, from the spool origin. The key
  is the run's nonce, so two runs of one event are two items ("as
  observed", codex.R91); a file drained again is a repeat (usage.R14).
  Test: `TestCodexHookDrains`.

## Code map

`internal/usagespool/spool.go`: `Publish`, `PublishLostAny`, `FlagName`, `Drainer`,
`Run`, `Prepare` and the `Applier`
interface. The service implements the
`Applier` (service-usage-tokens.md); the daemon runs `Run` (local.R68).
