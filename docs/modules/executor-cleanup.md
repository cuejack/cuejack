# Executor: session cleanup and host directories

## Purpose

The driver's part of session cleanup: it tells a closing host whether the
context asked for deletion, deletes the harness session after the close, retires each closed session's host directory, and
runs the owner's purge. Part of the executor module; its other rules and
code map are in executor.md. The host's part is host.R43-R45, the
ledger's task.R99-R100.

## Rules

- executor.R22: The close relay sends `deleteSession` when the ledger
  says the context chose deletion (`Controls.DeleteSession`: its recorded
  `keep_session` is false; a context from before the choice is never
  asked); the host only records the delete pending (host.R43). The host's `session_deleted` and `session_kept` records import as
  the session's cleanup state (executor.R45), with the reason and error as
  its display detail.
  Tests: `TestCloseDeletesTheHarnessSession`,
  `TestKeptWhenTheContextKeepsIt`.
- executor.R23: Each pass of the driver retires the closed sessions not
  yet retired (task.R100): a session whose host still holds its lock, or
  that a purge works on now, waits for a later pass; else the records
  after the ledger's cursor are imported from the journal file
  (`ReadStoppedJournalState`, through `observe` and the cursor fence of a link
  import, 500 per transaction), then the host directory is removed only
  when the ledger records the outcome deleted, or the context chose
  deletion, the outcome is kept and the ledger's imports recorded that no
  harness session was created (`harness_seen` `none`, task.R202: such as
  a task canceled before its first turn; nothing is left to delete, and
  the ledger holds the journal). The file is never read for that
  absence; an unknown keeps the directory. Every other kept session
  keeps it, as the background queue or the owner's purge may still need
  it. Then the session is recorded retired; a
  session without a host directory is retired at once. A retired session
  whose context chose deletion is deleted in the background through the
  purge path (for every provider: no close deletes, host.R43), as an automatic try (`__host --delete --auto`; its records
  carry `auto`), two at a time. Whether it waits is the ledger's cleanup
  state alone (`autoPending`: `pending`, task.R197), the value every view
  reads. A queued try decides
  again at dispatch: with the session's purge claim held, before it
  clears the retirement or starts the delete-only host, it reads the
  ledger anew and drops itself (`ErrNotPending`) when the
  session no longer waits, such as after an owner's purge meanwhile or
  with the retry budget used. The in-memory queue
  only says what runs now: the driver's start queues every retired
  candidate that waits (`requeue`), and the end of each try queues its
  session again while it waits, so a restart loses neither an in-flight
  try nor a retry. A try keeps its queue entry until it ended and the
  durable facts say whether its session waits; the entry is then replaced
  or dropped in one hold of the driver's lock, so no pass sees the queue
  empty while a retry is due, and every queueing wakes the driver's loop
  (`kick`), which otherwise waits only for a ledger change. After
  `task.AutoDeleteTries` (2) ended automatic tries the ledger keeps the
  session (task.R197), left to the owner's purge with its reason; an owner's purge that its caller left
  (`KeptStopped`) is not resumed. A try that journaled nothing (the
  delete-only host refused while an earlier adapter process runs) counts
  in memory only, at most twice per daemon. The purger lists the ledger's
  candidates (task.R100) that the host journal confirms (closed, a
  harness session id; a session without a host directory or spec is
  never one) with the harness size per session, read once per provider
  with the adapter environment (the host environment and the profile's
  adapter env). `Purge` checks the whole candidate predicate again at
  the destructive boundary: a context that keeps its session is refused
  (`ErrKept`), also one that recorded no choice (executor.R42). A journal that already records the delete (a daemon
  stop before its import) is reconciled: imported and the directory
  removed, nothing deleted again. Else it clears the session's retirement
  first (the durable mark: after a daemon stop the next driver's
  retirement imports what the child journaled and removes the directory)
  and runs `Binary __host --dir DIR --delete` with the host environment,
  bounded at 4 minutes; when its caller leaves the child gets SIGTERM and
  20 s to stop and reap what it started before it is killed. Then it
  retires the session as the driver does, whatever the caller's context
  says. Tests: `TestHostDirectoryGoesOnlyAfterImport`,
  `TestPurgeThroughTheDeleteOnlyHost`,
  `TestBackgroundDeleteAfterANoAdapterClose`,
  `TestPurgeRefusesWhatTheListWouldNotOffer`,
  `TestInterruptedPurgeIsReconciled`,
  `TestCanceledPurgeStopsItsAdapter`,
  `TestPendingDeleteIsRequeuedAtStart`, `TestCodexDeleteOutcomes`,
  `TestRestartDuringAnAutomaticDelete`,
  `TestRestartAfterAFailedAutomaticTry`,
  `TestQueuedAutomaticDeleteYieldsToTheOwner`,
  `TestTheEndOfAnAutomaticTryLosesNothing`, `TestCleanupJournalImportCrash`,
  `TestCloseDeletesTheHarnessSession`.
- executor.R45: `observe` maps a cleanup record to the ledger's state by
  its type and typed reason (`host.SessionCleanup.Waits`, `AutoTry`),
  never by text the ledger stores: `session_deleted` is deleted; a kept
  record is pending for the close's deferral (`KeptDeferred`), a daemon
  stop during an automatic try (`KeptInterrupted`) and an automatic try
  that ended without a delete; every other kept record (an owner's try,
  `KeptNotAsked`, `KeptNoSession`) is kept. `AutoTry` marks an automatic
  try that ended (an interrupted one is not one), which the ledger counts.
  The driver's `autoPending` and the views read the one stored value, so
  a retry in progress reads pending everywhere. Tests:
  `TestCleanupRecordMapsToState`, `TestCleanupReadersAgree`,
  `TestRestartAfterAFailedAutomaticTry`.
- executor.R46: The one evidence read for cleanup. `readEvidence` and
  `evidenceOf` compare a stopped host's journal with what the ledger
  already imported: a journal continues the imported history only when
  it is read to its end (not missing, empty or cut) and holds at least
  the records up to the ledger's cursor; else the result is unknown with
  its reason (`Evidence*`: the host directory is gone, the journal is
  unreadable, missing, empty, cut, or holds fewer records than the
  ledger imported). This guards against files that are missing, short,
  cut or stale (crashes, cleanups, restores); a same-user process that
  writes a consistent false journal is outside it. The journal import (`importFile`) is the one path that reads
  cleanup records from a file: after it imports, what the ledger does not
  know (task.R201) is filled from the records up to the cursor, only on
  that evidence. The driver's start (`requeue`) and the owner's listing
  run that import first for each retired session with an unknown
  (`reconcileUnknown`); it deletes nothing and starts no try.
  `autoPending` needs a known count. A purge candidate needs the same
  evidence, a spec, a closed record and a harness session id from the
  records. `Unconfirmed` lists every closed session of a context that
  asked for deletion, not deleted, whose cleanup the ledger does not
  know (also with its host directory gone or its journal short) or that
  is retired and no candidate, each with why; one with a known count
  that the ledger records as having no harness session (its directory
  goes by design) or as never launched (no incarnation: no host ran) is
  left out.
  The owner's listing never drops such a session; a purge refuses one
  that is no candidate, and an automatic try refuses an unknown count.
  Tests: `TestCleanupUpgradePreservesRetry`, `TestCleanupUpgradeKeepsTheBudget`,
  `TestCleanupUpgradeWithoutTheJournal`, `TestCleanupJournalImportCrash`,
  `TestCleanupRetireEvidence`,
  `TestShortValidJournalReplacementKeepsHistory`,
  `TestUnknownTryCountIsVisible`,
  `TestAutoPurgeOfUnknownTryCountRefuses`,
  `TestUnconfirmedPurgeRefuses`, `TestMissingSpecKeepsPositiveHistory`,
  `TestPurgeListShowsUnconfirmed`.
- executor.R42: A context that recorded no choice to keep or delete its
  session (from before the choice) keeps it: its session is never a
  purge candidate, and `Purge` refuses it with `ErrKept`, whatever the
  owner confirms. Tests: `TestPurgeThroughTheDeleteOnlyHost`,
  `TestPurgeRefusesWhatTheListWouldNotOffer`.
- executor.R56: `Candidates` reads harness file sizes once per group of
  candidates whose recorded profiles (the host spec's `Profile`) are the
  same, with that profile's launch and adapter environment
  (`host.SessionBytes`, harness.R103), so a plugin whose files' root
  depends on the launch or environment measures each session where its
  files are. A size it does not find stays unknown (-1). Test:
  `TestPurgeSizesWithEachSessionsProfile`.

## Code map

`internal/executor/cleanup.go` holds `retire` and `retireHost` (called
from `Run`'s loop), the background deletes (`queueDelete`,
`autoPending`, `requeue`, `backgroundDeletes`), `importFile`, and `Purger` (`Candidates`, `Purge`,
`PurgeSession`, the errors, and `running`, the purges in progress). The close relay is in `driver.go`'s
`relay`; the record mapping in `journal.go`'s `observe`.

Nothing reads a closed session's host directory after retirement:
`ActiveSessions` (step, watch, launch and `journalClosed`) lists only open
and closing sessions; a workspace cleanup's `host.Running` treats a
missing directory as a host that never ran; watch, transcript, agent
activity, status and federation read the ledger (task.R50, service.R26);
a closed host never starts again (host.md).
