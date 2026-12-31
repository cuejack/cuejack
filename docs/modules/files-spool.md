# Files: the hosts' spools

## Purpose

How an executor's files reach the files folder: the bridge stores them in
its host's spool before the call that names them, and the driver takes them
when it imports the call's journal record. So a report with files is
accepted while the daemon is down. The files folder, uses, quota and sweep
are files.md; rule IDs are shared with it.

## Rules

- files.R7: The bridge stores each file of a call in the session's spool
  (`_cuejack/spool`, synced with its folder) before the call that names it;
  the journal record carries descriptors only (journal.R1), so a journal
  receipt means stored (I3). A call that names a file this host does not
  hold is refused `CodeSpoolLost`, and the bridge stores its files again
  once. A call that records nothing (refused, a duplicate, a held followUp
  shown, host.R51) leaves its spool files to no one, and the host removes
  them; a started host removes every spool file no record names, and a spool
  call those older than 10 minutes. Only the driver removes a file a record
  names, after the import commit (I4); a crash between the two leaves it,
  and the host's next hello names it with its record's seq for the driver to
  remove (a failed removal is logged and tried at the next hello). A stopped
  host sends no hello: the pass over its journal that finds the cursor at
  the end clears its spool under the host's lock (`ClearStoppedSpool`: the
  imported records' files, files no record names, write temporaries) only on
  full evidence, a journal that reads complete with exactly the records
  imported; a missing, empty, cut, shorter or longer journal keeps every
  file (`ErrSpoolKept`; the cleanup evidence says the journal is cut or
  short), and retirement then leaves the session's directory in place. A
  host's start and its sweep every 5 minutes remove write temporaries and
  spool files no record names. A new files or spool folder is synced in its
  parent before a file in it counts as stored; a failed sync refuses. A host does not start with a link
  in the place of its spool folder. Tests: `TestHostRefusesALinkedSpool`,
  `TestCrashAtEachSpoolStep`, `TestFirstUseSyncsParents`,
  `TestUnheldSpoolFileIsRefused`, `TestHeldFollowUpWithFiles`,
  `TestCrashAtEachImportStep`, `TestStoppedJournalClearsTheSpool`,
  `TestSpoolSweepRemovesTempsAndReaps`,
  `TestClearStoppedSpoolNeedsFullEvidence`, `TestRetirementKeepsAKeptSpool`.
- files.R8: Before a page's import the driver hashes each spool file its
  reports and sends name and links it as its object (one inode, no new
  bytes; an object that exists is kept), syncs the objects folder, and makes
  its path and holds it until the import ends; after the commit it removes
  the spool files under the budget's lock (`RemoveImported`). A file that is
  gone or not the bytes its record names, or that has no hard link to the
  files folder (files.R3), is a use ended `missing`; the page imports. Any
  other failure, a write that fails (a full disk, an I/O error) or a ledger
  with no files folder, says nothing about the bytes: the import fails, its
  spool files and cursor stay, the driver logs why, and a later pass tries
  again. Tests: `TestSpoolWriteAndIngest`, `TestMissingFileImportsEnded`,
  `TestCrashAtEachImportStep`.

## Code map

- `internal/files/spool.go`: spool files (WriteSpool, IngestSpool,
  RemoveSpool, RemoveImported).
- `internal/host/spool.go`: `_cuejack/spool`, the spool checks and cleanup,
  ClearStoppedSpool; also imageBlocks (files.R11).
- `internal/executor/files.go`: takeSpool, importPage, dropImported.
