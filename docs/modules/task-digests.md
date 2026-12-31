# Task ledger: what a digest holds and shows

## Purpose

How a digest is read again, for a harness's message, a session view or a pull
read, the typed fields a result keeps for it, and the text that carries its
footer. Part of the task module; how a digest is made and delivered is in
task-delivery.md, the module's purpose and code map in task.md.

## Rules

- task.R106: `DigestEntries` gives back a digest that a harness's record says
  Cuejack delivered (harness.R20), so the conversation page shows its notices
  (rc.R71, whose reader checks the originator); it never decides that
  an item is a delivery and never gives authority to acknowledge. It reads
  only a recorded digest: a push digest's
  record, and a pull poll's since the handed step. A pull read from before
  that kept none and is not found; its membership is never guessed from
  acknowledgement times or pending runs (the decision log, 2026-12-12). Test:
  `TestADeliveredDigestIsReadBack`.
- task.R80: A result keeps its report's typed fields (mcp.R35) in
  `outputs`, a JSON object as the host journaled it, `{}` for none. Typed
  fields that fail `Typed.Check` at import (a journal of another version)
  are stored as none, and the report is kept; its `report.recorded` event
  says why. A result or update notice reads its verdict and head from
  there. Tests: `TestResultKeepsTypedOutputs`,
  `TestSecondInvalidTypedReportCompletesTheTask`,
  `TestTypedReportEndToEnd`.
- task.R239: `DigestEntries` reads a digest for a reader that must not
  lose an item to another's failure: in one read-only snapshot, the
  digest's notice ids in its order first, from its own rows, then each
  notice with its peer message alone; a failed read fails only its entry,
  a notice the ledger lacks is an entry without one. A notice carries its
  own task relation, `LocalTaskID` (`notices.task_id`): "" for an
  imported notice, whose `TaskID` is its machine's; it, not the display
  `Machine`, says which ledger has the task. `DigestByID` and its callers
  are unchanged. Tests: `TestDigestReadFailedPayloadKeepsTheOthers`,
  `TestDigestReadTaskProvenance`,
  `TestDigestEntriesKeepIDsWhenThePayloadReadFails`.
- task.R240: A pull read that hands its notices over as a digest (a
  waiter's poll, `HandNotices`; the session's own notices read,
  task.R250; a steer or interrupt alone, `HandControl`) records the handoff in its own transaction under the id
  its text's footer names (`DigestID`). A waiter's poll hands only to a
  waiter that still serves the originator: the same transaction checks
  that the polling waiter is the originator's current, unreleased waiter
  (`ReadOptions.Waiter`, `HandControl`'s waiter), else it hands nothing
  and the poll answers superseded (`conflict`) or not found, as its own
  waiter check does. A handoff (task.R255) or a newer load that replaces
  the waiter between the poll's check and its hand therefore never
  gets a notice to the replaced load; the notice stays pending for the
  waiter that serves now. The handoff is its own fact,
  `handed_at`, apart from any push send of the same id. The read looks
  for the id first: absent, it writes a row of phase `handed` (no push
  send) with the members; a push record gets its `handed_at` if it has
  none; an exact repeat writes nothing, not even the AUTOINCREMENT
  allocator. A `handed` row is no send intent and no delivery: `unsent`,
  `OpenDigests`, `releaseHandle`, the sent, settle and withdraw paths
  read only `sending` or `closed`; `DeliverDigest` refuses it as not
  found, `DeliverIncarnation` ignores it, `releaseDigest` refuses it as a
  conflict. A push begin of the same delivery replaces a `handed` row
  with its send intent, a new incarnation that keeps `handed_at`. Ending
  a push send for good (`endPush`: an owner or proven release, a
  subscription's end) turns a handed row back into phase `handed` with
  its members, and deletes any other row as before, so its notices can go
  out again under the same id. No retention removes digests. Growth: one
  row per poll that hands over a set with a new id, at most 100 members; a
  set gets a new id without a new notice when a claim moves a notice back
  and forth (its routing version) or the preview note changes what fits. A
  sample of 50 to 300 digests of one to three members took about 28 to 291
  kB of pages (review DP, not live traffic). Tests: `TestHandedRecord`,
  `TestHandedAndPushOfOneDelivery`, `TestDigestReadAfterPullPoll`,
  `TestDigestReadAfterPushOfTheSameIDReleased`,
  `TestHandoffFencesAnInFlightOldPoll`, `TestPollFencesAReplacedWaiter`.
- task.R242: Every text Cuejack gives a session with a digest footer id
  has a ledger record that a read by that id finds, as long as the
  ledger keeps it. The record proves that the ledger made this handoff
  with these members; it does not prove that the session received the text. For a push the receipt is
  the phase (`delivered` after a confirmed receipt); for a pull read and
  a hook handoff nothing confirms it: the hook's call is the handoff
  (codex.R22), and a response lost after its commit leaves the record
  without the text. By construction: `delivery.Tools.TextWith` writes the
  id only for a `Recorded` digest, and only the code that writes or reads
  the digest's row marks one (`beginDigest`, `recordHanded`,
  `scanDigestRow`); a digest made anywhere else gets the guidance lines
  without an id. The producers today: a push begin, a single steer, a
  channel subscription and a hook handoff (`beginDigest`); a poll's queue
  digest and its steer or interrupt alone, with the preview note
  (`HandNotices`, `HandControl`). `RecordedForTest` serves only tests of
  a digest's text. A digest without the mark that reaches the text is a
  programming error: the session still gets its notices, without an id,
  and one log line names the digest and the code that asked for the
  text. Each route has one test on the text it really gave: its footer
  id is the delivery's own id and the read finds it. Tests:
  `TestRecordedDigestGate` (the mark is set only there, no production
  file uses the test mark, also unqualified in this package, the footer
  text is written only in delivery's footer), `TestUnrecordedDigestHasNoID`,
  `TestUnrecordedDigestIsLogged`, `TestPushRoutesFooterIsRecorded` (a
  push, a steer alone on push, a channel push resumed),
  `TestServedRoutesFooterIsRecorded` (a hook handoff, a poll's queue
  digest, a steer handed alone by a poll), `TestDigestReadAfterPullPoll`.
- task.R241: Deleting a table adds, on each digest that carried its
  messages, the number of members it takes to `removed`, in the same
  transaction; the table's messages, notices and members stay deleted.
  A read shows the count (service.R217). Tests:
  `TestDigestCountsTableDeletion`,
  `TestDigestReadCountsDeletedTableItems`,
  `TestSessionViewKeepsDeletedEvidence`.

## Code map

`internal/task/digests.go`; its other rules are in task-delivery.md.
