# Files

## Purpose

Agents attach local files to Cuejack messages, and the recipients of a
file share one read-only file, each with its own grant (decisions "2026-12-16 — Native files in messages" and "2026-12-22 —
Files: one shared read-only file per content, a grant per recipient"). Cuejack
keeps its copy of a file while a grant of it lives (files.R5). Files between
paired Macs are
federation-files.md; the hosts' spools are files-spool.md; what a
recipient is given and the check of its bytes are files-handover.md. This
module owns the files folder (store,
quota, sweep), the ledger's `file_uses` and the caller-side read. The paths of a file through `delegate`,
`send` and `task_done` are in the modules that own those calls; their
rules point here.

- **Object**: bytes named by SHA-256, `<state>/files/objects/<sha>`
  (0400, immutable). It grants nothing.
- **Shared path**: `<state>/files/in/<sha>/<name>`, the path every
  recipient of that content under that name gets: a hard link of the
  object in a 0500 folder, so it takes no room and an ordinary edit fails.
- **Use**: one row of `file_uses` per (owner item, ordinal), the only
  grant of a file, with the shared path and its own end. Owners: a brief
  (task id), a task message, a peer message, an owner input (inputs-files.md), a report (attempt id), a
  reference (the referencing task; `source` is the report's use).
- **Upload**: an in-memory token of the daemon (10 minutes); **spool**: a
  host session's `spool/<id>` file. Neither is part of a request's
  identity.

## Rules

- files.R1: Only a caller-side reader opens an agent's path (I10): the
  `cuejack mcp` relay for an originator's `delegate` and
  `send`, the executor bridge for `task_done` and `send`, the CLI for
  `--file`. It reads with the OS account's rights 1 to 8
  absolute paths of regular files, 8 MiB each and 16 MiB in all, before
  anything is sent; a refusal is `invalid_argument` ending "Nothing was
  sent." The relay sends each file to the agent socket's upload route
  (`POST /v1/files`, its own 8 MiB bound) and puts the token in the
  path's place; the daemon refuses a path or a token it does not hold
  and checks the caps again. The reader opens without blocking and
  refuses what is not a regular file (a FIFO, a device) before it reads.
  The upload client takes one complete bounded reply with a valid token.
  A `files` argument is omitted or holds 1 to 8 items: an explicit null
  or empty list is refused (both tools' schemas declare the bounds).
  Tests: `TestReadLocalCaps`, `TestRelayReadsFiles`,
  `TestDaemonRefusesPathsAndChecksCaps`, `TestUploadReplyIsOneToken`.
- files.R2: An upload is read whole (at most 8 MiB) and hashed first; an
  object that is here whole takes no room. A new one, or one an agent
  changed, is admitted (files.R6), written to `tmp/`, synced and renamed as
  `objects/<sha>`; then its shared path is made (files.R3), and only then
  the upload answers. The media type is sniffed from the bytes. A file name
  is one plain path element of at most 128 bytes of UTF-8 with no slash and
  no control character (`CheckName`). Tests: `TestIngestShares`,
  `TestObjectNameSyncedBeforeUse`, `TestSniffAndNames`.
- files.R3: A use commits only after its object and shared path are synced
  with their folders (I1), while the object is held; the transaction writes
  rows only. Order: hold; bytes in `objects/`; path; transaction; release;
  removal of the spool file. Only the files folder gives a path (`Ingest`,
  `IngestSpool`, `Take`), and `insertUses` refuses a file
  without one. `relink` alone writes a content's folder: it opens it
  (0700), links the name, and also every name there that is not the
  object's inode, and closes it (0500). `share` then syncs `objects/`, the folder and
  `in/` on every call: a visible name is no proof that it is durable. One
  relink runs at a time, so two names at once both succeed; one that stops
  between is finished by the next relink, sweep or start. A temporary link
  has the file's own times, so no sweep judges it: only a start empties
  `tmp/`. `objects`, `in`, `tmp` and `part` must be real folders:
  a start refuses a link in the place of one, by its path, before any repair
  or cleanup. A
  steer into a peer task carries its task message
  (`peer_messages.task_message`): the peer sees that message's uses. Hard
  links are required, with no fallback copy: without them an upload and a
  host's spool write are refused before they are acknowledged
  (`ErrNoLinks`), and a file accepted already (a spool or a paired Mac's
  report where only the files folder has none) is recorded `missing` and
  its report kept. Tests: `TestIngestShares`, `TestShareNamesAtOnce`,
  `TestRelinkStopsWithTheFolderOpen`, `TestSweepLeavesPlacementsAlone`,
  `TestNameAliases`, `TestStartRefusesALinkedBaseFolder`, `TestNoHardLinksRefuses`,
  `TestCrashAtEachImportStep`, `TestObjectNameSyncedBeforeUse`,
  `TestCollectStallDoesNotHoldArrivals`, `TestUsesTakeNoRoom`,
  `TestReferenceAndMemberUses`, `TestSwarmAllAndLateReportFiles`,
  `TestPeerSteerCarriesTheMessageFiles`, `TestFilesEndToEnd`.
- files.R4: Request identity has the files' (name, sha256, size) in
  order, never a path, token or spool id (I5): the delegate digest, a
  message's and a peer message's key match, the keyless window, and an
  executor send's window (`sibling_sends.files`). A repeat with the same
  files returns the original; a changed file under the same key
  conflicts. Tests: `TestFileRequestIdentity`, `TestPeerMessageFileParts`.
- files.R5: One sweep (every minute, `RunFileSweep`) ends each live use
  whose end came: its context closed (executor tasks, peer tasks, swarm
  members, references); 7 days after this Mac stored it (peer
  messages) or gave it (owner inputs, inputs.R20); 7 days after a delivery that carried it became unknown (unknown),
  a typed time on the use (`unknown_at`). A delivery is an attempt, whose
  `attempts.files` are the uses it carries (an executor turn's; a peer
  attempt's brief or message), or a steer (its message). The timer starts
  when the delivery becomes unknown (an uncertain turn; a peer send
  intent or `PeerUnknown`; an unknown steer) and stops when it is
  confirmed or refused (a report of that attempt; a peer receipt or
  refusal); an attempt with a recorded report or a confirmed receipt
  never starts it again; an ended use is never changed. A report's uses follow their
  context only. Other uses of the same
  context keep their rule. Ending a use changes no task, message or forward
  (I8). After the commit it removes each content, its paths and its
  object, that no live use has (by hash, or by the folder of its path), no
  message forward that may still go names, and nothing holds (I2). A hold
  released while it read the ledger makes it read again; a new hold of what
  it removes now waits, then finds it gone and stores it new. So bytes
  whose transaction never committed go with the next sweep, and an arrival
  at the same moment keeps its bytes. A reference needs no hold: its source
  is live in its transaction. The sweep also finishes a relink that stopped. It first releases the uploads and pushed files past their 10
  minutes (one map, `heldFiles`). A use from before 2026-12-22 keeps its
  own copy's path, `in/<use>/<name>`, until it ends. Tests:
  `TestFileUsesEnd`, `TestUnknownExpiryFollowsItsDelivery`,
  `TestCollectKeepsLiveAndHeld`, `TestArrivalRacesTheSweep`,
  `TestBytesStayUntilTheLastUseEnds`, `TestRelinkStopsWithTheFolderOpen`,
  `TestFilesEndToEnd`, `TestSweepReleasesExpiredUploads`.
- files.R6: Quota: 1 GiB per Mac, a soft cap (the orchestrator's
  choice): one admission check under one lock for the daemon and every
  host process (`files.Admit`). A writer of new bytes takes
  `<state>/files/budget.lock` (flock, a bounded wait, else "busy"),
  measures the objects, their paths, uploads being written, parts and every
  host's spool (the literal `hosts` folder, each inode once, so a file
  counts once for all its names and recipients), refuses over the quota or
  when a part cannot be read (never an undercount), and else writes and
  syncs its bytes before it lets the lock go. The removal of an imported
  spool file, whose bytes live on as its object, takes the lock too
  (`RemoveImported`). Only new bytes are admitted: an upload's new object
  (before its token), a host's spool file (before the host answers) and
  each chunk of a part another Mac sends or this one pulls
  (federation.R111).
  The bound: the count passes 1 GiB only by the one write in flight (at
  most 8 MiB). A use takes no room, however many recipients an item has,
  and is never refused for it. While over, no new bytes are admitted.
  Tests: `TestIngestShares`, `TestDaemonRefusesPathsAndChecksCaps`,
  `TestRepeatAtCapacity`, `TestBudgetAcrossProcesses` (its other process is
  `TestHelperAdmit`), `TestBudgetCountsSpoolsOnce`,
  `TestBudgetSoftCapBound`, `TestBudgetScanIsLiteralAndRefusesUnreadable`,
  `TestBudgetWaitIsBounded`, `TestSpoolChecksTheMacQuota`,
  `TestUsesTakeNoRoom`, `TestLargeBriefsLeaveRoom`.
- files.R9: Backups carry no files. A declared restore ends
  every live use `restored` in its transaction, even beside intact
  objects; nothing reattaches by hash. Tests: `TestRestoreEndsFileUses`.
- files.R10: References carry files: a task delegated with
  `referenceTaskIds` gets, with each referenced task's public report, its
  own use of each file of that report, in order, bound to its own
  context: a live one with the source's path, an ended one recorded ended
  with the source's reason and no path (I9). No file is read for
  it (files.R14).
  They are bound when its brief is built, in the transaction of its first
  attempt, from the references that brief shows: a report that committed
  after the delegate (a re-review queued for a fix task that has not
  reported) carries its files; a reference whose holder changed shows
  unavailable and gives none; a task whose first turn started gets
  nothing new. Each swarm member gets its own of the brief and, at its
  first turn, of the parent's references. A reviewer keeps a worker's
  files after the worker's context closes. Tests:
  `TestReferenceAndMemberUses`, `TestReferencesBindAtTheFirstTurn`,
  `TestFilesEndToEnd`, `TestReferenceKeepsEndedSources`,
  `TestHandOverOfAChangedFile`.
- files.R13: Files to another Mac (`delegate` with `machine` or to a
  remote session, `send` to a remote task or a remote
  session) go there before the request that names them, and a remote
  task's report files come back before its notice
  (federation-files.md, federation.R111-R114); a table message takes no
  files ("A table message takes no files yet. Nothing was sent.").
  Tests: `TestFederationDelegateFilesBothWays`,
  `TestFederationSendFilesWhileAway`.

## Code map

- `internal/files/files.go`: the folder (Open, Ingest, Take, Lost,
  share, relink, readStored, Hold, Collect), caps, names, sniffing;
  `budget.go`: the Mac's budget (Admit, WithLock, Usage); `read.go`:
  ReadLocal, the caller-side read.
- `internal/task/files.go`: insertUses, identity (filesSig), EndFileUses, endRestored, LiveFiles, bindReferences,
  frameFiles, TurnFiles, noticeFiles, FileLines.
- `internal/service/files.go`: uploads and pushed files (heldFiles), filesIn,
  noRemoteFiles, the sweep loop, the wire's File and FileList, taskFiles.
- `internal/local/files.go`: the upload client; `relayfiles.go`: the
  relay's read (attachFiles).
