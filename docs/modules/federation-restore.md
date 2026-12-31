# Federation: the start gate and declared restore

## Purpose

How a machine notices an older ledger that was put back, and how the
owner declares a restore: the start count, `admin restore`, its refusals
of a backup and the quarantine that follows. Part of the federation
module; its purpose, other rules and code map are in federation.md.

## Rules

- federation.R3: The start gate. Every start counts in the ledger,
  then writes the count to `<state>/ledger.start` (synced, renamed). A
  ledger that counts fewer starts than the file is an older copy put back:
  the start fails before any socket or loop, and says to put back the
  right ledger or run `cuejack admin restore --declare`. An unreadable
  start file also fails the start. Not detected: a copy of the whole state
  (ledger and start file together), or a ledger put back before the next
  start's file was written. Tests: `TestFederationStartGate`,
  `TestFederationRestoreQuarantineAndLimit`.
- federation.R4: Declared restore, with the daemon stopped (it takes the
  state lock). `cuejack admin restore BACKUP` copies the backup (and a
  `-wal` beside it) and refuses, before the current ledger is touched and
  with nothing created, a copy that is missing, empty, not a Cuejack
  ledger, is below the ledger floor (federation.R62) or fails SQLite's
  integrity check. It migrates the copy and in one transaction sets the
  `restored` marker, mints a new epoch and raises the start count to the
  start file's; then it moves the current ledger to
  `<state>/replaced/<time>/` and puts the copy in its place. `--declare`
  does the same to the current ledger. While the marker is set the links
  are in quarantine: B admits no change (any route but GET or HEAD,
  `pair` included) and says so; `health` and the owner's views work.
  `cuejack machine release` clears the marker; the epoch stays the new
  one, so a change of the old history is refused after it too. In
  quarantine A sends no forward, settles none, imports and acks nothing,
  and B starts no turn of a link task and answers no pull or ack
  (federation.R11, R13, R14, R17, R18, R20).
  Tests: `TestFederationRestoreQuarantineAndLimit`, `TestPairOnBClock`,
  `TestFederationRestoreRefusesInvalidBackup`, `TestOpenExisting`,
  `TestBackInvitation`, `TestFederationEpochRevisionResync`,
  `TestOutboxQuarantineHoldsQueued`, `TestPairBackQuarantine`.
- federation.R62: `admin restore` refuses a backup below the ledger floor
  (task.R164) and an empty SQLite database (task.R166) as it refuses an
  invalid one: on its copy, before the current ledger is touched. The error says an older Cuejack made it; the
  ledger, the backup and the state directory stay as they were. Test:
  `TestFederationRestoreRefusesAnOlderBackup`,
  `TestFederationRestoreRefusesInvalidBackup`. `--declare` refuses such
  a ledger in place with no write to it or its sidecars. The restore copy
  takes the backup's sidecars, so a backup that a crashed writer left is
  judged and installed at its committed state, never torn; the replaced
  ledger moves to `replaced/` with all its sidecars (task.R168), so no
  journal of it is replayed onto the installed backup. Tests:
  `TestDeclareRestoreRefusesAnOlderLedgerWithoutAWrite`,
  `TestRestoreJudgesAHotJournalByItsCommittedState`,
  `TestRestoreOverAHotDestinationKeepsTheBackup`.

## Code map

- `internal/local/federation.go`: start gate, the Mac key, the room's
  keeper and listener, the server and its admission handler, `Restore`
  and `DeclareRestore`.
- `internal/task/federation.go`: identity, start count, restore marker,
  key record. `internal/task/machines.go`: invitations, pairing, machine
  grants, A's pairings. `internal/task/grants.go` (remote.md) holds the
  grant kind.
- `internal/cli/machine.go`: `machine` and `admin restore`.
