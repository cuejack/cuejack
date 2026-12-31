# Files: the hand-over

## Purpose

What a recipient gets of an attached file, and the one check of its bytes
just before it gets them: the texts that list files by path, the native
images, the views, and what is told when a file is gone. The folder, uses
and sweep are files.md; rule IDs are shared with it.

## Rules

- files.R11: A turn's prompt names every file of its brief, its
  references and its messages by path; `attempts.files` keeps the uses in
  the order the text names them, recorded by the one traversal that
  writes the text (`FrameFiles.Show`). A turn's message batch
  (`MaxTurnText`) counts each message's file lines with its text. Where the adapter's initialize declared
  `promptCapabilities.image`, the host also gives each png, jpeg, gif or
  webp of at most 3 MiB as an ACP image block after the text, in order,
  until 8 MiB raw; it reads only files under
  `<state>/files/in` and checks the hash and the sniffed type. The driver
  hands over only the files that `HandOver` found. A steer and a held
  followUp name the files by path only; the store loads a message's
  files with the message for every hand-over (the service's at
  admission, the driver's each step). Tests: `TestImageBlocksCaps`,
  `TestFilesEndToEnd`, `TestSiblingSendHeldWithFiles`,
  `TestTurnFilesFollowTheText`, `TestTurnBudgetCountsFileLines`.
- files.R12: Every view shows an item's files after its body, alike: the
  prompt, a digest entry, the notices tool, the task view, the CLI, and
  the A2A peer view as one `kind:"file"` part per file after the text
  part (its path as a `file://` URI). A recipient sees
  "Files (read-only, kept until this task's context closes | kept until
  DATE):", then a line `- PATH (SIZE)` for each file: the path ends with the
  name that the sender gave, and DATE is a local date. A removed file's line
  is its name and why it was removed (I9). A sender's own view shows
  name, type and size only. In the task view the reader that received an
  item sees its paths: the task's own executor (or a peer task's
  assignee) the brief and messages, the originator or the owner the
  reports. A swarm's public result shows the files of the attempt its
  publication names, though that attempt's id stays hidden. Tests:
  `TestFilesEndToEnd`, `TestFileUsesEnd`, `TestFileLines`, `TestPeerMessageFileParts`,
  `TestRelayReadsFiles`, `TestSwarmResultShowsTheFinalizerFiles`.
- files.R14: A grant is only a row and says nothing about the bytes; they
  are checked at the hand-over. Whoever gives a recipient the paths calls
  `task.HandOver` first, before it makes the text and with no transaction
  open: the driver for a prompt, a steer and a followUp its host does not
  hold yet, the store for each digest and each `notices` read. Each send is a
  hand-over: whoever kept a text over a wait checks again (a webhook retry
  and each event of a stream render the digest then). A followUp is handed
  over when its host takes it: the time until the host shows it is part of
  the accepted price, as the time until any recipient opens a path.
  The task view does not check. The path is shared, so an agent that first changes the
  mode can change what every recipient reads (the accepted price, decision
  of 2026-12-22). A file changed or removed then ends that use once,
  `missing`, "the file was lost or changed", its text says so, and the work
  goes on. A prompt's text is fixed in its attempt, so the note beside it
  names the files that are gone, by the path the text lists
  (`PromptParams.FilesNote`): the host puts it
  after the text and in the journaled `sent`, outside the repeat comparison.
  The use has ended, so a resend says the same or more. What the path has is one fact, a
  repair another: a changed or absent path is `missing` unless its relink
  succeeded. Only a path that could not be read at first says nothing: the
  use stays live and its path is told, logged once (an owner input waits instead,
  inputs.R21). Bytes that leave the store
  are checked in the same read (`readStored`: a stream through the hash that
  keeps only the part asked for): a chunk to a paired Mac, an image block, and
  "is this object here" (upload, import, have, gate, pull). One function
  opens a stored name (`openStored`): no link followed, no wait, regular
  files only, by the open descriptor; anything else counts as changed. A
  changed object counts as not here, and the same bytes coming again replace
  it. The new object and the relink of its names are one step (`publish`),
  finished by the next sweep or start if it stopped, by inode (`repair`). A
  fault in one name is that name's: logged once, passed over by the start,
  the sweep and other arrivals, and tried again at the next sweep, whose
  faults replace the ones known before. A
  path opened from then on gives the right bytes; a descriptor opened before
  keeps the changed ones. A send or message to another Mac whose file changed
  is refused; a changed report file is `missing` on the Mac that pulls it.
  Tests: `TestHandOverOfAChangedFile`, `TestAttemptsReadNoFiles`,
  `TestPromptSaysAFileIsGone`, `TestSessionIsToldOfAChangedFile`,
  `TestFollowUpFilesAreCheckedOnce`,
  `TestNoteTellsTwoFilesOfOneNameApart`, `TestPushRetryChecksTheFiles`,
  `TestStreamChecksFilesAtEachSend`, `TestUnreadableIsNotLost`,
  `TestFailedRepairLeavesTheFileLost`, `TestOneBadNameStopsNothing`,
  `TestFaultsAreTheLastSweeps`,
  `TestStartGoesOnPastABadName`,
  `TestStoredNamesOpenOnlyRegularFiles`, `TestReadsKeepOnlyWhatIsAsked`,
  `TestChangedFileIsFoundAndReplaced`, `TestReplacementIsFinished`,
  `TestChangedFileIsNotSent`, `TestImageBlocksCaps`.

## Code map

- `internal/task/handover.go`: HandOver, its use for notices and digests,
  GoneNote.
- `internal/task/files.go` (files.md): FrameFiles.Show, FileLines,
  noticeFiles.
- `internal/files/files.go` (files.md): Lost, readStored, openStored,
  publish, repair.
- `internal/host/spool.go` (files-spool.md): imageBlocks.
- Callers: `internal/executor/driver.go`, `internal/executor/followup.go`,
  `internal/delivery/channels.go`, `internal/service/events.go`.
