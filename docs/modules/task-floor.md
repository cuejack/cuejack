# Task: opening a ledger and the ledger floor

## Purpose

What a file must be before Cuejack opens it as its ledger, and the floor:
Cuejack opens only a ledger at step 120 or later (decision 2026-12-22),
whose steps 1 to 120 are one baseline. Part of the task module; the
store's connection policy and the numbered steps are task.R23.

## Rules

- task.R26: A ledger carries `application_id` ("CjB3"). A file with
  schema but without it fails with `ErrNotLedger` ("is not a Cuejack
  ledger"), naming the file; a ledger below the floor is refused the same
  way (task.R164). The header is read before any write-capable open. A
  header with a supported version (the floor up to this Cuejack's),
  already in WAL mode (header bytes 18 and 19 are 2; opening sets WAL,
  which rewrites a rollback-mode header) and no sidecar beside it opens
  with no copy. Any other SQLite file goes through one preflight: the
  database and its sidecars (task.R168) are copied to a private directory
  and the copy is opened as the store opens a ledger, so SQLite recovers
  the committed state there (a lagging WAL, a hot journal of a crashed
  writer); the application id and the version (a newer one is "unsupported
  database version", nothing changed) are checked on it. Only then is the
  original opened. Cost: one copy of the ledger at the start from a
  rollback-mode file, and at a start after a crash that left sidecars (under 1
  s for some hundred MB). A refused file and its sidecars stay byte for byte;
  a non-SQLite file is refused. Tests: `TestOpenRefusesWhatItDoesNotOpen`,
  `TestCrashLeftoverBaselineLedgerOpens`,
  `TestHotJournalIsJudgedByItsCommittedState`,
  `TestFutureVersionIsRefusedWithoutAWrite`,
  `TestCleanLedgerOpensWithoutACopy`,
  `TestRestoreJudgesAHotJournalByItsCommittedState`.
- task.R163: The ledger floor (decision 2026-12-22). A new ledger gets the
  baseline (`baseline.go`), the schema that ledger steps 1 to 120 made, in
  one transaction that sets `application_id`, `user_version` 120, the
  settings row, this machine's identity (`mch_`, `hep_`) and the start of
  usage capture (task.R177); then the steps after it run as for any
  ledger. So a new ledger and an upgraded one come to the same schema by
  the same steps. The baseline was compared once with a ledger made by the
  old baseline and its steps: every object's SQL, the columns and their
  order, the index and foreign-key lists, the triggers and the rows equal
  (CHANGELOG 2026-12-22). A ledger in use went through older rebuilds, so
  the order of a table's columns can differ there: no statement depends on
  it (an INSERT names its columns, no `SELECT *` of a table). When every
  ledger in use is at the newest step, the floor may move up again
  (decision 2026-12-22). Tests: `TestNewLedgerStartsAtTheBaseline`,
  `TestConflictCopiesStep`, `TestStepRebuildsWithItsCheckAndNote`.
- task.R164: Cuejack opens only a ledger at the floor or above. A Cuejack
  ledger below it is refused before anything changes, with
  `ErrNotLedger`: the file, its step, that an older Cuejack made it and
  that a release that upgrades it to step 120 must open it first. A
  restore's backup is refused the same way (federation.R62). Tests:
  `TestOpenRefusesWhatItDoesNotOpen`,
  `TestFederationRestoreRefusesAnOlderBackup`, `TestOpenExisting`.
- task.R170: `owner_inputs.item_at` is when a read of the session's
  conversation first saw the item that carries the input (NULL until then,
  inputs.R16). Test: `TestOwnerInputItemMatch`.
- task.R172: `machines.typed_addresses` holds the direct addresses that
  the owner typed for the paired machine (federation.R70), a JSON array in
  the owner's order (`[]` at first); a CHECK keeps it an array of at most
  8 entries and 4096 bytes. `TypeAddress` changes it in one transaction:
  each remove (at most two texts, service.R149) leaves the list, an add
  that is not in it joins the end, a ninth is `ErrTypedFull` and nothing
  changes, and a call that changes nothing returns the pairing as it is
  (`updated_at` too). The store compares texts with the stored entries;
  the form of an add is the service's check (`federation.ParseAddress`).
  Tests: `TestTypeAddress`, `TestSchemaConstraints`.
- task.R189: Each typed address is an object, `{"url": TEXT}` with
  `"dial": IP` when the owner gave an IP to dial (federation.R77): one
  stored form, one reader (`TypedAddress`). An old entry, also one the
  parser now refuses, keeps its text as `url`, so service.R149's remove by
  stored text holds. `TypeAddress` takes a `TypedAddress`: removes match
  an entry's `url`; an add whose `url` is listed sets that entry's `dial`
  in place (a different pin replaces, none removes), else it joins the
  end; a pin change is no ninth entry. The store keeps texts; their form
  is the service's check (`federation.ParseTyped`). Test:
  `TestTypedAddressPin`.
- task.R158: A forward (`forwards`; rowid is the order of a pairing's
  line, federation.R53) can be `queued` (a send or message only). It has
  `request` (a message's request while it is queued or sending; a CHECK
  makes every other state clear it, so a text stays no longer than needed)
  and `origin_grant`, `origin_context` (the submitting call's scope origin
  by reference, federation.R53); `peer_messages.queued_at` is
  federation.R56's. A start turns `sending` into `unknown` and keeps
  `queued`: nothing of a queued forward was written. Tests:
  `TestSchemaConstraints`, `TestStartKeepsQueued`.
- task.R159: A repeat finds a queued copy or message forward as it finds a
  sending one: by key, or keyless at any age (messages.R4,
  federation.R14). It answers it as it is now, sends nothing and wakes the
  pairing's drain. Tests: `TestRepeatFindsQueued`,
  `TestOutboxHoldsWhileAway`.
- task.R166: Creating a ledger and admitting an existing one stay apart.
  `Open` makes a missing or empty database a new ledger; `OpenExisting`
  (a restore) admits only a file with the Cuejack application id at the
  floor or above, also when it is checked on a private copy of a WAL
  file, and refuses an empty SQLite database before anything changes.
  Tests: `TestOpenExistingRefusesAnEmptyDatabase`,
  `TestFederationRestoreRefusesInvalidBackup`.
- task.R168: A ledger image is its file and its sidecars, `Sidecars`
  (`-wal`, `-journal`, `-shm`): one list for every place that copies,
  moves, retires or checks a ledger (the preflight, the fast path's
  check, the restore's copy, cleanup, leftover check and the move of the
  replaced ledger), so SQLite never recovers one image from another's
  sidecar. Tests: `TestFutureVersionIsRefusedWithoutAWrite`,
  `TestHotJournalIsJudgedByItsCommittedState`,
  `TestRestoreOverAHotDestinationKeepsTheBackup`.
- task.R264: An upgrade is one transaction: every missing step and the new
  `user_version`, with foreign keys off (no cascade runs in a step) and all references
  checked before the commit. One that fails or is cut off leaves the ledger as the build
  before left it. `OpenKeeping`, the daemon's open, first keeps that ledger in
  `<state>/backups/step-N.db` (N is its step), written by SQLite (`VACUUM INTO`), synced
  and mode 0600; when that fails nothing migrates. After the upgrade it is the only file
  with exactly such a name; every other file there stays. An open that migrates nothing
  writes nothing. `cuejack admin restore` puts it back. `Copy` writes the committed state
  of a ledger that is in use into a new file, through a read-only connection. Tests:
  `TestOpenKeepingKeepsTheLedgerFromBefore`, `TestCutUpgradeKeepsTheFirstLedger`,
  `TestFailedMigrationStepRollsBack`, `TestStepRebuildsWithItsCheckAndNote`.

## Code map

`internal/task/schema.go`: `Open`, `OpenExisting`, the header check, the
preflight (`preflight`, `Sidecars`), `checkVersion`, the migration loop
and the steps after the floor (step 121, `conflictCopiesStep`,
owner.R21; step 123, `registrationStep`, roster.R57;
step 124, `relayRouteStep`, local.R54).
`internal/task/baseline.go`: the baseline's SQL.
