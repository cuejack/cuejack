# Owner sync: the owner document

## Purpose

The owner's settings (the decision log, 2026-10-30, "Owner settings: every
pairing syncs, the newest edit wins"), shared by every Mac paired with this
one. Pairing is the consent; there is no owner scope and no
confirmation. Each Mac keeps its own owner document in its ledger and
pulls each paired Mac's document over federation; a merge by version
makes them equal, and a value this Mac had set that a merge replaces is
shown, not asked. The Settings inventory's Owner fields live in the document;
the shared grants list and the profiles split are not built. The ledger itself is never synced. The Owner fields, their shape checks and
labels (owner.R10 to owner.R13) are in
owner-sync-settings.md.
Pairing and admission are in federation.md, the view worker that pulls
in federation-controls.md (federation.R22, R35).

## Rules

- owner.R1: The owner document holds one entry per Owner key: a map is
  one key per map key (`machineNames/<machine id>`). Each entry has a
  version, a hybrid logical clock `(wall, count, machine id)`: wall-clock
  milliseconds, then the logical count, then the id of the machine that
  wrote it decide, in that order. An entry without a value is a
  tombstone: the key is unset (its default); it is a version too, so a
  stale copy cannot bring an old value back. The document's revision
  rises with every change of an entry. Settings answer Owner fields from the
  document (owner.R10). An entry at wall 0 (made before the clock: its old
  counter is the count) keeps the old order among such entries (two copies
  of one writer's key stay ordered), any later edit wins over it, and two
  of them equal in count at first contact are decided by the machine id.
  Tests: `TestOwnerClock`, `TestOwnerWallZeroKeepsTheOldOrder`,
  `TestOwnerFirstContact`.
- owner.R2: A local write (settings PATCH; `machine display-name`, local.R42; Use mine,
  owner.R9) writes its entries in one transaction at
  max(now, the highest version it has seen: the document and the
  observed floor, owner.R22): the wall clock when it
  is ahead, else that version's wall with its count + 1, and this Mac's
  id. So once a Mac has seen a version, its own later edits order after
  it, whatever the clocks say. Clearing a name writes a tombstone. A
  local write of a key ends its conflict record (owner.R8). A machine-name
  command carries no caller revision: it reads the current key and writes
  its new version in that transaction. A sync merge cannot give it a
  stale-revision conflict or make it a stale no-op. A settings PATCH
  with a caller revision still checks that revision (local.R7). The 64-name
  bound counts names, not tombstones, and holds only for local writes. A
  restored Mac's own writes go on, also in quarantine: its old entries
  are old by time and lose, its new edits are new. Accepted residual: a
  restored Mac whose clock went back can issue a version it already
  issued before the restore, with another value. The order is total so
  that this still converges: equal versions with different values are
  decided by the stored value's bytes, a tombstone lowest. Which value
  wins such a tie is arbitrary but the same on every Mac, and the
  conflict record (owner.R8) shows a value of this Mac that lost. Tests:
  `TestOwnerClock`, `TestOwnerMergeChecks`, `TestOwnerEqualVersions`,
  `TestOwnerRestoredClockConverges`, `TestSetMachineNameDuringOwnerMerge`.
- owner.R3: Merge. One transaction reads the quarantine marker
  (`ErrQuarantine`) and the pairing (active, with that machine; else
  `ErrNotPairing`), then takes every entry that wins over the local one
  (a higher version, or an equal version and a higher value, owner.R2)
  and raises the document and settings revisions when it took
  one, so a settings change made at the earlier revision gets the
  existing 409 (local.R7). The same document again takes nothing and
  raises nothing. Disjoint keys both stay; concurrent edits of one key
  end with the higher version on every Mac, whatever the order of the
  merges. Only the shape of an entry is checked (owner.R18). A pairing ended or a quarantine started while a pull
  was out applies nothing. Tests: `TestOwnerMerge`,
  `TestOwnerMergeConverges`, `TestOwnerMergeChecks`.
- owner.R5: Transport (federation.R35): health carries, outside
  quarantine, the document revision to every caller. `GET
  owner?since=REV` serves every active pairing (admission, federation.R2,
  is the only check), is refused in quarantine, answers the whole
  document with each entry's `wall`, `count` and `machine`, or
  `unchanged` at REV, and never a body of more than 256 KiB
  (`unavailable` with reason `tooLarge`, owner.R20, counting the bytes it
  sends). A reads the body up to
  256 KiB (more is "too large") and takes exactly one JSON value: a
  document with a positive revision, or `unchanged` at the nonzero REV
  it asked for; anything else is no document ("cannot apply") and
  applies nothing. The document is served only there and on the owner
  socket, never on the agent socket. The view worker of every active
  pairing pulls after a gap, a new runtime id or a moved revision,
  before its status wait: a rename shows on the other Mac within the
  view wait (20 s) or the health poll (10 s). A 404 from the route is
  a failed call. Tests: `TestLinkOwner`, `TestOwnerSyncAcrossMachines`,
  `TestOwnerSyncTooLarge`,
  `TestOwnerSyncRefusesAnswersThatAreNoDocument`,
  `TestOwnerSkipsAValueUntilUpgrade`, `TestViewWorkerBackoff` (service
  worker and wire decoder, with virtual timers),
  `TestOwnerSyncQuarantine`.
- owner.R7: Status. `machine list` (owner socket `GET /v1/machines`)
  gives each active pairing `ownerSync`: `synced`, the other's
  `revision` last applied and `syncedAt`, a stable `reason`
  (`quarantine`, `notRead`, `unreachable`,
  `peerQuarantine`, `tooLarge`, `cannotApply`) and `text`: "synced AGE
  ago" or "not synced: ..." with the last
  sync's age when there is one ("NAME is offline; last synced 3m ago").
  Skipped entries are in the status too (owner.R19).
  The worker's part lives in memory; a restart reads again. Tests:
  `TestOwnerSyncText`, `TestOwnerSyncAcrossMachines`,
  `TestOwnerSyncQuarantine`.
- owner.R8: The conflict record. When a merge replaces the value of an
  entry this Mac wrote (its machine id, also from before the upgrade at
  wall 0) with a different value (a tombstone is "not set"), the same
  transaction records the key, this Mac's value and the time; the new
  value and the winning Mac are read from the key's current entry
  (owner.R21). Only the newest per key stays. A value that
  came from another Mac, or the same value again, is not recorded.
  `machine list` gives `ownerConflicts`, newest first, each with a
  `setting` label ("Name of NAME") and `from`, the winning Mac's display
  name; the CLI prints them with their keys. Tests: `TestOwnerConflicts`,
  `TestOwnerFirstContact`, `TestOwnerSyncAcrossMachines`.
- owner.R9: `cuejack machine use-mine KEY` and `cuejack machine dismiss
  KEY` (owner socket `POST /v1/machines/owner-conflict`, `{key,
  useMine}`; agents get `permission_denied`; a key without a record is
  `not_found`) end one record and answer the machine list. Use mine is
  an ordinary local write (owner.R2) of the recorded value, so it is the
  newest edit and wins on every Mac; a Mac whose own value it replaces
  records that in turn. Dismiss only removes the record; the value
  stays. Tests: `TestOwnerConflicts`, `TestOwnerSyncAcrossMachines`.

- owner.R18: An incoming entry is checked in two parts (decision
  2026-11-03, "Owner sync skips one invalid entry"). A malformed
  envelope refuses the whole document and applies nothing: a wall or
  count outside 0 to 2^53, a malformed machine id, a key over 256 bytes
  or a value that is not JSON. Else an entry of a key this version does
  not know is left out (owner.R12), and an entry of a known key whose
  value or key shape this version cannot accept (owner.R11; a value
  from a newer build, or corrupt) is skipped the same way: the local
  value stays, the rest of the document applies, and the merge returns
  the skipped keys. A skipped entry is not stored, so after this Mac
  upgrades, its first pull (a restart pulls the whole document, owner.R5)
  takes it by the usual merge, with no revision change on the peer.
  A skipped version still raises this Mac's clock (owner.R22). Tests: `TestOwnerMergeChecks`,
  `TestOwnerSettingsShapeAndLocalFields`, `TestOwnerSkipsAValueUntilUpgrade`.
- owner.R19: The status names each skipped entry of the last applied
  document: `ownerSync.skipped`, each with `key`, `setting` (the
  owner.R13 label) and the stable `reason` `valueNotAccepted`; `text`
  adds "this machine cannot accept NAME's value of SETTING, so it keeps
  its own". The document still counts as synced. An unchanged answer
  keeps the list; the next applied document replaces it. Tests:
  `TestOwnerSyncRefusesAnswersThatAreNoDocument`.
- owner.R20: A refusal that a retry of the same revision cannot change
  (too large, or no document this Mac can apply) stores that runtime id
  and revision as the worker's position: health polls do not pull it
  again until the peer's revision or runtime id moves, or a gap resets
  the position. B sends a too-large refusal with the stable `reason`
  `tooLarge` beside the message; A reads only the reason, never the
  message (a peer older than this rule sends no reason, so A sees a
  plain failure and backs off). Tests:
  `TestOwnerSyncRefusesAnswersThatAreNoDocument`,
  `TestOwnerSyncTooLargeByReason`, `TestOwnerRouteTooLargeReason`,
  `TestOwnerSyncTooLarge`.
- owner.R21: The conflict record keeps one copy only of what can go
  stale: this Mac's value. `theirs` and the winning machine (`from`) come
  from the key's current entry when the record is read, so a later edit
  by a third Mac shows. The record holds only the key, this Mac's value and
  the time (ledger step 121 drops the two columns that no reader used).
  Tests: `TestOwnerConflictShowsTheCurrentValue`, `TestOwnerConflicts`,
  `TestConflictCopiesStep`.

- owner.R22: The receive rule of the hybrid clock. The ledger keeps the
  observed floor (`federation.owner_seen_wall`, `owner_seen_count`, 0 at
  first). A merge, in its transaction and only after the envelope,
  quarantine and pairing checks pass, raises the floor to the highest
  version of every envelope-valid entry in the document: applied,
  losing, skipped or of an unknown key. It never lowers it and does not
  move the document revision. Every local write (owner.R2) orders after
  the floor and the stored entries, also after a restart. So an explicit
  edit made after a skipped value orders after it on every Mac, and an
  upgrade's full pull does not bring the earlier value back. Tests:
  `TestSkippedClockLosesCausallyLaterEdit`,
  `TestOwnerWriteOrdersAfterFloorAndStoredEntries`,
  `TestOwnerSeenClockOnlyAfterChecks`.

- owner.R26: Health has no `ownerClock`; the strict `Decode` refuses a
  health that carries it, while `Client.Health` reads answers leniently
  and ignores it. No build since rc1-2295 sends it. Test: `TestWireBridges`.

## Code map

- `internal/task/owner.go`: versions, entries, local writes, merge and
  the conflict record; `internal/task/settings.go` reads and writes
  all Owner fields through it; `owner_settings.go`'s table
  `ownerFields` holds each field's label, entry names and shape.
- `internal/service/owner.go`: the owner route and health, the worker's
  pull (`ownerOnce`, called by `viewOnce` in views.go), the status and
  the conflicts; `internal/service/machines.go` adds them to the list.
- `internal/federation/wire.go`, `client.go`: the route, `MaxOwner` and
  the wire types; `internal/local/federation.go` routes it;
  `internal/local/api.go` and `calls.go` the owner socket;
  `internal/cli/machine.go` the commands and the list lines.
