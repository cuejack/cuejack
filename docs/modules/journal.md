# Journal

## Purpose

Own a host's durable record of its session: the append-only journal file, its
pages on the link, the bounded activity records adapter updates become, and
what each record shows a human (timeline line, transcript entry). Part of
`internal/host`; the host decides what to record, this module how it is kept
and read. The daemon imports pages into the ledger (executor.R2).

## Rules

- journal.R1: The journal (`journal.jsonl`) is append-only. A state
  record is fsynced at its write, before anything is acknowledged or sent
  for it; a timeline record waits for a sync (journal.R9). Readers see
  only synced records. A torn final line is dropped; earlier corruption is
  an error.
  - Records are JSON without HTML escaping (acp.R9), so a line's size is its
    wire size. A record over 8 MiB (`MaxRecord`) is refused and the host
    stops: no record is written that no page could carry.
  - `_cuejack/journal` pages hold at most 500 records and, past the first, 4
    MiB of lines (`JournalPageBytes`), so every page fits one 16 MiB link
    frame and an import cursor always advances, however large the backlog.
  - The sources stay below the record limit (journal.R2, host.R8, host.R10).
    Residuals: a setup record carries the adapter's offered configuration
    whole, and one over the limit stops the host, which is relaunched
    against the same adapter (a loud relaunch loop, not a stuck import);
    `hello` carries pending approvals as metadata only (host.R8), but the
    adapter's capabilities and offered configuration whole.
  - Journals are never pruned; a session's journal grows with its use.
  - A report or send names its files by spool descriptor (id, name,
    sha256, size, type), never their bytes: the bytes are in the
    session's spool (files.R7).
  Tests: `TestJournalTornTailAndCorruption`,
  `TestCrashAtEachJournalStep`, `TestJournalPagesFitFrames`,
  `TestOfflineBacklogImportsInPages`, `TestFramesAreNotHTMLEscaped`.
- journal.R2: Adapter updates become bounded activity records:
  - only the turn's adapter's updates are attributed to it; setup and recovery
    loads are session-level;
  - message text is coalesced per message, flushed within one sync tick
    (journal.R9; later parts marked continuations) and capped at 64 KiB per turn;
  - tool calls keep id, title, kind and status, and input (4 KiB) and output
    (8 KiB) as display text with the bytes cut counted; an untitled update
    takes its call's earlier title. A call's output is journaled once: an
    update repeating it carries none, one extending it only the new part
    (`outputCont`);
  - session titles keep a separate safe `title` field, at most 512 bytes,
    so large metadata does not drop a name; no timeline line (roster.R16);
  - plans keep typed bounded snapshots (R6, host.R61-R64);
  - other kinds keep raw copies up to 2 KiB (unknown kinds up to 8 KiB, verbatim).

  A slow journal slows the adapter stream; it never disconnects or drops updates.
  Tests: `TestActivityIsBounded`, `TestUnknownKindsJournaledVerbatim`,
  `TestSlowJournalAppliesBackpressure`, `TestActivityKeepsMessagePartsAndToolText`,
  `TestSessionTitleIsBoundedBeforeRawCompaction`.
- journal.R3: `TimelineLine` gives a record's timeline entry (tool calls,
  message and thought text, permission requests by title, never input, and
  answers, questions by their message and how they ended, never an answer's
  content, turn start and end, cancel, stop evidence, idle, reports, recovery,
  resolution, settings): one line, at most 160 bytes, control and escape
  characters made spaces. The prompt echo (with its nonce), command lists,
  usage and session-title updates and setup records have none.
  `TranscriptEntry` gives the same records their full entry (service.R26):
  bounded text, tool and permission input and output, the prompt without its
  footer or nonce, no binding, at most 64 KiB encoded. Tests:
  `TestTimelineLines`, `TestTranscriptEntries`.
- journal.R4: `Preview` is streamed text as a line shows it, display state
  carried explicitly: the text is normalized as `OneLine` does, keeping one
  space at an edge that had white space, then bounded (320 bytes); `cut`
  says text was left out (also an entry's `textCut`). Parts join at their
  boundary space; nothing joins after a cut. `Line` draws `LABEL: TEXT`
  within 160 bytes and ends it with an ellipsis exactly when it is cut,
  whatever the text's own punctuation. Tests: `TestPreview`,
  `TestConversationPaging`.
- journal.R5: A `_cuejack/journal` read with `waitMillis` that finds no
  synced record after its cursor is held, without the host's lock, until
  one is synced, the host stops, the wait passes (at most 5 minutes) or its
  caller closes the link, which ends the request without an answer; it
  otherwise answers as any read, empty only when nothing followed. The
  driver holds one on every host it reaches (executor.R17) and never polls.
  Tests: `TestHeldJournalRead`,
  `TestCancelledHeldReadsAreReleased`.

- journal.R6: A plan RecActivity has a bounded typed `plan` field, with
  explicit counts, omitted rows and textCut bytes (host.R61-R64); it is
  recorded before generic raw compaction. It retains the journal's turn,
  source sequence and observation time. Test: `TestPlanBoundsBeforeRaw`.
- journal.R7: Typed plans and older raw plan records remain readable.
  Invalid or previously truncated plans are unavailable, not empty. Their
  transcript uses bounded entries or an unavailable note. Tests:
  `TestPlanEmptyAndUnavailable`, `TestPlanJournalObservation`.
- journal.R8: A turn end's usage values are the only part of an adapter's
  prompt result that the journal holds. The writer keeps a JSON number
  (at most 32 bytes of digits) at a `number` slot of the spec's projection
  and a string of at most 128 bytes at a `string` slot; every other key
  and value is dropped and counted. Over 256 values, or over 8 KiB of them
  measured with the journal's own encoder (so an escaped character counts
  as the journal writes it), nothing is kept and the part says `cut`. The
  values are ordered by index and path. Residual, accepted: a `string`
  slot can hold up to 128 bytes of any adapter text; it is untrusted
  display data. Tests: `TestUsageProjection`,
  `TestUsageProjectionBounds`, `TestTurnEndKeepsUsage`.
- journal.R9: Record kinds are of two classes, by typed kind.
  `TimelineKinds` is the closed list of timeline kinds: `activity` (what
  the adapter streams: text, tool calls, plans, titles, raw updates) and
  `adapter_output` (an adapter line that is no frame). Every other kind is
  a state record. `appendLocked` syncs a state record at its write, with
  every record before it; a timeline record is synced by the next of:
  a state record's write, the sync tick (`TimelineSync`, 1 s, which first
  moves buffered message text into the journal; it is armed when a
  timeline record or buffered text starts to wait, and a sync that
  leaves nothing waiting stops it, so a host with nothing unsynced has
  no timer and no periodic wake; a tick that fired while that sync ran
  still runs once and finds nothing), or the answer of a link
  call that wrote a state record (so the lines such a call writes after
  its record are readable with its answer). A link call that wrote no
  state record, a journal read and `hello` among them, syncs nothing. So
  the daemon reads a session's timeline lines once for each tick, in one
  page, imports the pages of all sessions in one transaction a tick
  (executor.R51), and the host syncs once for each tick (the decision log,
  2026-11-14).
  - What can be lost: a host that dies loses at most the message text of
    the last tick that was still in its buffer; the records it wrote stay
    in the file. A power cut or a crash of the OS loses at most the
    timeline records after the last sync, at most one tick. Neither loses
    a state record that was answered or acted on, and no reader that
    imports saw a record that is lost: a link read sees synced records
    only, and a file import syncs first (journal.R10).
  - `hello` shows the state the host holds, which includes timeline
    records not yet synced (the turn's last lines); its phases, approvals
    and questions come from state records only.
  Tests: `TestTimelineRecordsWaitForASync`, `TestTickSyncsWhatWaits`,
  `TestPowerCutAtEachJournalStep`, `TestLedgerWriteBudget`,
  `TestStreamingSessionsShareOneImport` (a cut between the write and the
  sync of each crash point's record: the journal loses that record and
  timeline records only, no prompt is sent twice, a lost intent's prompt
  is admitted afresh and sent once, no decision or steer takes effect
  without its record, a turn without a durable end has not ended),
  `TestPowerCutTakesOnlyUnsyncedTimelineRecords`,
  `TestPowerCutMidStreamImportsNoLostRecord` (the ledger's cursor stays
  inside the cut journal, the import goes on, one attempt, one prompt,
  no result).
- journal.R10: A stopped host's journal is imported from its file only
  through `ReadStoppedJournalState` (the driver's retirement, executor.R23)
  and `ReadStoppedJournal`, which wraps it.
  A dead host's complete lines are not all synced (journal.R9), so the
  read syncs the file first and reads that length only: what it returns,
  a power cut cannot take, and the ledger's cursor never passes the
  durable journal. It holds the session's ownership lock (`host.lock`)
  for the sync and the read. Only a host process writes the journal (the
  session host, or the delete-only host), and each holds that lock from
  its start to its exit; so with the lock held no process writes the
  file and none starts. A directory that a host owns gives
  `ErrHostRunning` and nothing is read: the retirement waits. A failed
  sync gives `ErrJournalNotDurable`: nothing is imported, the session is
  not retired, and the driver reports the error.
  - The driver learns the close of a closing session whose host does not
    serve its link the same way (`journalClosed`): a host that wrote
    `closed` and died before its sync leaves a complete line that is not
    durable, so the close is recorded in the ledger only after the fenced
    read synced the file. Its outcomes stay apart: a durable close
    (`MarkClosed`); no close, also when no host made the directory or
    none can be made (a host is started, as before); `ErrHostRunning` (not gone: no close,
    no start over it, the step is tried again as for a host that is
    starting); a failed sync or read (the step fails, the driver reports
    it and tries again with its backoff; no close, no start).
  - `ScanJournal`'s only callers outside tests are looks that change no
    ledger state (`host.Inspect` and `readEvidence`: a purge's listing
    and identity).
  - The sync is synchronous and has no deadline. For its time the read
    holds the session's ownership lock and the process's fork lock, so a
    host of that session cannot start and the daemon starts no child
    process; the driver's step or retirement of that session waits on it.
  Tests: `TestStoppedJournalIsMadeDurableBeforeItsImport`,
  `TestRetirementImportsOnlyADurableJournal`,
  `TestCloseIsLearnedOnlyFromADurableJournal`,
  `TestClosedJournalEndsAClosingSession`,
  `TestHostDirectoryGoesOnlyAfterImport`.

## Code map

- `internal/host/journal.go`: the JSONL journal, the timeline kinds and the sync tick, byte-bounded pages, the growth a held read waits for.
- `internal/host/activity.go`: bounded activity compaction.
- `internal/host/timeline.go`: timeline lines, terminal-safe one-line text and previews.
- `internal/host/transcript.go`: transcript entries; `toolDetail`, an approval's detail (host.R39).
- `internal/host/usage.go` (host-usage.md): the bounds of a turn end's usage values.
