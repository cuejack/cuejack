# Federation: files between paired machines

## Purpose

Files between machines (decision "2026-12-16 — Native files in messages"): a `delegate` (with `machine`, or `to` a remote session), a `send` to
a
remote task and a `send` to a remote session carry their files to the
other machine, and the report files of a task the other machine runs come
back. Here the sending machine is A, the receiving one B. The bytes go
before the request that names them; the request carries descriptors only
(name, sha256, size; never a path). No ledger step: partial bytes live in
part files, received objects are held in memory, and a restart costs a
transfer again, never a wrong answer. The files members change what a
notice's ack means, so they need wire version 9 (federation.R110): a Mac of
the build before is refused before it reads a request or a page, and can
never acknowledge a notice whose files it would ignore (the iPhone needs
a build of version 9 too). The files folder and uses
are files.md; the forwards, receipt gate and outbox are
federation-requests.md and federation-outbox.md; the link stream is
federation-notices.md.

## Rules

- federation.R111: Transfers. B's routes, behind admission
  (federation.R7): `POST files/have` (1 to 8 files by sha256 and size)
  answers, per file, complete when B holds its object, else the length
  of its part `<state>/files/part/<grant>-<sha256>-<size>` (0 for none); `POST
  files/push?sha256=&size=&offset=` takes one raw chunk of at most
  512 KiB (`files.Chunk`) and appends it only at the part's current
  length (another offset writes nothing and answers the length), admitted
  under the Mac's budget (files.R6) and synced before it answers. The
  chunk that completes the part verifies its SHA-256 and, under the
  budget's lock, renames it as the object; bytes that do not match remove
  the part (`invalid_argument`). Each have or push that finds or makes an
  object holds it in memory for 10 minutes for the request that names
  it. A part is never imported: only a complete, verified one becomes an
  object. A cut keeps what arrived: the next have answers that length and
  the next push goes on from it; a part that no chunk extended for 24 h
  goes with the sweep (`files.PartAge`). A part of the file's size (a
  finalize that stopped before its rename, maybe read-only), an empty one
  too, is verified and promoted under the lock without a writable open; a
  part longer than the file starts again. One check (`files.Held`, through
  `Have`) accepts a file as there: its object hashes to its name
  (files.R14) and its length is the size given, at every point that counts
  it complete (have, push's fast
  path, the promote, B's gate, A's pull); another length is
  `ErrSizeDiffers` and nothing of it is accepted. A revoked grant reaches
  none of the routes (401).
  Tests: `TestPartAppendResumes`, `TestPartFinalizeResumes`,
  `TestPartFinalizeResumesEmpty`, `TestPartSizeEvidence`,
  `TestFederationFilesCutAndResume`, `TestFederationFilesRevokedGrant`.
- federation.R112: A sends files first (I6). Request identity has the
  files' (name, sha256, size) in order (files.R4): the forward's digest
  of a delegate (`machine` or `to`), a message and a send. A repeat finds
  its forward first and pushes nothing. A new `delegate(machine)`,
  `delegate(to)` or interrupt (message or send) pushes after its
  preflight and before its forward commits, within the call's bound less
  2 s kept for the request, then sends once. Each have or push answer
  must be for the file asked about, with a length within its size (0 when
  complete), else nothing of it is used (`federation.ErrFilesAnswer`); it
  is one whole document read to a clean end within MaxBody, so a second
  document or a cut after a complete value is an error and the request
  is not sent. A
  push that does not finish sends nothing and states only what B
  confirmed: it reads B's lengths again within the bound left ("Machine
  b holds N of M of the files now. Nothing was sent: call again with the
  same arguments to send the rest."), else says "holds at least N … the
  last part sent may have arrived too". Its log line has the byte counts
  and the typed diagnosis (federation.R61), never B's text. A queued send
  or message pushes before the claim of its
  forward (federation-outbox.md): the call's try within its bound, the
  drain's within 2 minutes; a push that does not finish leaves the
  forward queued, and the next try goes on from what arrived. The claim
  reads the sender's scope again in its transaction, after the transfer:
  a sender whose grant was revoked, or that no longer reaches other
  machines, is refused and told, and the request carries the level read
  there (federation.R53). Until it
  goes, A keeps the bytes: a send's message has A's own use of each file (7
  days, files.R5), a message's forward request names them (files' sweep
  keeps them while it is queued or sending), a delegate's upload holds
  them for its call. A file no longer on A refuses the forward ("A file
  of it is no longer on this machine. Nothing was sent."), as does one an
  agent changed (files.R14). A held send or
  message with files answers "Cuejack sends its files, then it, to
  machine b, until T. Do not send it again." Tests:
  `TestFederationDelegateFilesBothWays`,
  `TestFederationFilesCutAndResume`, `TestFederationSendFilesWhileAway`,
  `TestHeldMessageKeepsItsFiles`, `TestPushChecksEveryAnswer`,
  `TestOutboxSenderScopeAtTheClaim`, `TestFilesAnswerIsOneWholeDocument`,
  `TestOutboxSendsNothingOnACutFilesAnswer`.
- federation.R113: B's gate. After the one receipt gate (federation.R12),
  so an exact repeat answers its recorded receipt whatever B holds now, a
  delegate, peer delegate, message or send with files holds each object
  and checks it is there with its size, else refuses it `conflict` with
  the reason `files_missing` and writes nothing; the transaction then
  commits the effect, its uses (files.R3) and the receipt together. A's client reads every refusal (a status other than 200)
  through one reader (`refusalOf`): the body, read to a clean end within
  MaxBody, must be exactly one document of `error` (`code`, `message`)
  and `reason`, each field once in that spelling; only that is a
  `StatusError`. A read that fails or is cut, a body past MaxBody, extra
  data, or a field twice, unknown or in conflict is an `AnswerError`,
  evidence of nothing. A pull's 200 answer is its whole body, read to a
  clean end. A's
  outbox reads `files_missing` as not written only from one whole
  refusal of status 409 and code `conflict` (`federation.FilesMissing`): the forward is queued again and its files
  go again; any other answer keeps the outbox's rules (a 5xx is unknown
  and settles by its key). A delegate records it as B's refusal. B's answers to A (receipts, tasks, notices) carry each file
  list without B's paths. Tests: `TestFederationFilesMissing`,
  `TestRefusalIsOneWholeDocument`, `TestOneRefusalReader`,
  `TestFederationSendFilesWhileAway`,
  `TestFederationDelegateFilesBothWays`, `TestPullChecksEvidence`.
- federation.R114: Report files back to A. B's result or update notice
  carries its report's files (name, sha256, size, type, or why B's use
  ended) after the report (federation.R17). `GET
  files/pull?task=&sha256=&offset=` answers at most 512 KiB of a file
  only while a report of that task of the link has a live use of it, else
  `not_found` with the reason `files_missing`: a hash grants nothing
  (I7). Before it imports a page, A pulls each new notice's files it
  lacks into its part `<state>/files/part/<B's machine id>-<sha256>-<size>`,
  from what arrived, within 2 minutes, holding each object until the
  import ends. The page's files are checked first, whole (hash, name,
  size, at most 8 and 16 MiB a notice), and the part's length and each
  answer against the file's size before anything is sliced or appended;
  inconsistent evidence, an object A already holds of another size too
  (federation.R111's one check), fails the import with the cursor
  unchanged. A
  file B no longer gives (an ended use, one an agent changed, or one whole refusal of status
  404, code `not_found`, reason `files_missing`) is recorded ended
  `missing`; any other failure fails the import, its cursor stays, and
  the next pass goes on (federation.R18). When this Mac's budget has no
  room for a notice's files, the notices before it are imported, it and
  those after wait with the cursor before it and the bytes that arrived,
  and the pairing has a typed reason (`filesWait`: the bytes still
  needed and "Files from machine b wait for room on this computer: …") in
  `machine list`, its JSON and its text, which only a pull that gets the
  files clears, not a health read; the log line gives the bytes. It
  counts each missing object once, whatever names it has, less its part.
  It is shown for an active pairing only, and goes when the pairing's
  import worker ends (removed or revoked). Held in memory: a start learns
  it again at its first pull. No time ends the
  wait and nothing is dropped.
  The import transaction commits, with the remote report and the cursor,
  A's own use of each file (owner the report's attempt, 7 days,
  files.R5); a later notice of the same attempt adds only the files past
  those recorded. A's notice and task view show A's paths. A delegating
  Mac of the wire version before (8) is refused before it pulls or acks.
  Tests: `TestFederationDelegateFilesBothWays`, `TestPullChecksEvidence`,
  `TestFederationFilesWaitForRoom`, `TestFederationOlderBuildGetsNoFilesNotice`,
  `TestPullHeldObjectSize`, `TestFilesWaitCountsEachObjectOnce`,
  `TestFilesWaitEndsWithItsWorker`, `TestFederationFilesWaitEndsWithPairing`.

## Code map

- `internal/files/part.go`: parts (Have, Append), Held, ReadAt, the
  old parts' removal.
- `internal/federation/wire.go`, `client.go`: `FileRef`, `NoticeFile`,
  the routes and their calls (FilesHave, FilesPush, FilesPull).
- `internal/service/remotefiles.go`: B's routes, the held objects,
  `linkFiles` (the gate's check), A's `pushFiles` and `pullFiles`,
  `withoutPaths`, `localReportFiles`. The callers: `forwards.go`
  (delegate(machine)), `remotetasks.go` (delegate(to)), `controls.go`
  (message), `remotesends.go` (send), `outbox.go` (the drain's push and
  the requeue), `imports.go` (the pull before the import), `exports.go`
  (the notice's files), `receipts.go` (B's gate).
- `internal/task/imports.go` (importReportFiles), `internal/task/files.go`
  (LiveFiles of message forwards, ReportFileLive, notice files of an
  imported notice), `internal/task/remotesends.go` (the message's uses).
- `internal/local/federation.go` routes them and types the refusal.
