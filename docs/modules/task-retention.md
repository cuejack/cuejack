# Task: activity retention

## Purpose

The ledger's deletion of old activity lines: which lines go (a period
after the close and a budget of kept bytes), in what steps, what it
records for views, how readers reach a scope's lines, and the file
rebuild. Only `activity` rows are deleted; tasks, attempts, results,
reports, messages, notices, usage and events stay. Part of the task
module; the daemon's run is service.R80 and R204, the setting local.R58,
the views service.R81, the start compact local.R79. The page also holds
the budget of the ledger's writes (task.R212) and the bound of its log
file (task.R213).

## Rules

- task.R107: `contexts.closed_at` is set in the close's transaction
  (`closeContext`, `closePeer`). An open context has none; a CHECK ties the
  two (task.R108). The setting `activityRetentionDays` (owner document,
  owner.R10) is absent (7, `DefaultActivityRetentionDays`; 30 until
  2026-11-14, the decision log), 0 for no end by age (the budget still holds,
  task.R219), or 1 to 3650; a value outside is invalid; a stored value keeps
  its meaning. `ActivityCutoff(days,
  now)` is now less the days, "" for 0. `DeleteOldActivity(cutoff, batch)`
  takes the closed context with the oldest `closed_at` before the cutoff
  that still has lines or a latest plan, and deletes up to batch of its
  lines, the oldest first, in one immediate transaction; it reports
  whether it found one. An open context and a context closed after the
  cutoff keep every line: the count is from the close, never from a line's
  own time. `DeleteAllOldActivity` is the daemon's run: one read lists up
  to 200 such contexts (`closedWithActivity`, which writes nothing), then
  each transaction (`cutContexts`) takes the oldest lines of the listed
  contexts, one context after the other, up to `ActivityBatch` (1000)
  lines in all, with an `ActivityBatchPause` (20 ms) after it, so the
  store's one connection serves other work in between; then it lists
  again, until none is left. A closed context gets no new line and does
  not open again, so a list stays true. The deletion is this running rule,
  never a ledger step. A run that stops in the middle (a crash, a daemon
  stop) has committed whole batches; the next run lists the same contexts
  again and goes on. On a synthetic ledger (150,920 lines to delete of
  220,000): 153 transactions, median 13 ms, the longest 70 ms, 5.9 s in all,
  512 MB written; a reader beside it waited at most 70 ms, median 0.7 ms.
  Tests: `TestDeleteOldActivityKeepsOpenAndRecent`,
  `TestDeleteOldActivityInBatches`,
  `TestRetentionBatchesSpanContexts`, `TestActivityRetentionSetting`,
  `TestLedgerWriteBudget`.
- task.R108: A cut is typed and stated. Each deleting transaction sets
  the context's `activity_deleted_at` to its time and
  `activity_deleted_by` to the rule: `period` (task.R107) or `budget`
  (task.R219). `contexts` has `CHECK((activity_deleted_at IS NULL) =
  (activity_deleted_by IS NULL))` and `CHECK((closed=0) = (closed_at IS
  NULL))` (task.R107's marks). `ActivityDeletedAt` reads them for a task's
  or a context's scope, with whether the scope still has lines: a cut that
  stopped in the middle left the newest lines (the oldest go first), and a
  read says that earlier ones were removed and when. No cut: the zero
  value (a context that never had lines shows nothing). Only `activity`
  rows go; the period also clears the latest plan's display data
  (task.R118), the budget does not. Tests:
  `TestDeleteOldActivityKeepsOpenAndRecent`,
  `TestDeleteOldActivityInBatches`, `TestActivityRetentionRunAndViews`,
  `TestActivityBudgetRunAndViews`, `TestSchemaConstraints`.
- task.R109: Deleted rows leave free pages that later writes reuse; the
  file does not shrink. `Compact` runs `VACUUM` and then
  `wal_checkpoint(TRUNCATE)` (the rebuild fills the write-ahead log to
  about the ledger's size) on the store's one connection, which every
  other operation waits for, and returns the size before and after. It
  runs when the owner asks (local.R59) and once at a daemon's start
  when it is due (task.R220). Test: `TestCompactIsOwnerOnly`.
- task.R218: `activity` has one index, `activity_attempt` (attempt_id,
  sequence). Every reader of a scope's lines (one task, or the tasks of a
  context) reaches them through the scope's attempts (`scopeAttempts`:
  `attempts_task`, then `activity_attempt`): the head by one seek for each
  attempt; a tail, the lines after a cursor, their count and their entries
  by the index entries of those attempts, at most the 200 kept lines of
  each (task.R50), sorted before any line's content is read; a
  conversation's attempts by a seek for each attempt's first and last
  line; the status page's newest line of a task the same way, and so the
  time of the newest line of each working task an originator's read shows
  the age of (`ActivityTimes`, service.R227). The retention finds and
  deletes a context's lines through its attempts. No reader reads
  `activity` in full; a budget batch's sum does (task.R219). On 220,000
  lines every reader was faster after than with the index (median: a tail
  of 20 lines of a task 1.8 ms before, 0.6 ms after; of a context of 10
  tasks 5.7 ms and 0.6 ms; the head 0.10 ms and 0.02 ms). Tests:
  `TestActivityReadersUseTheAttemptIndex` (EXPLAIN QUERY PLAN of every
  reader and of the retention; one index on the table),
  `TestWatchSnapshotAndDeltas`, `TestConversationPaging`.
- task.R219: The kept lines of all contexts have a budget,
  `ActivityBudget` (100 MB), counted in bytes of each line's `line` and
  `entry`: what the rule deletes and what is measured, not file pages.
  `TrimActivity(budget)` deletes the lines of the closed contexts that
  closed first, whatever their age, a batch a transaction as task.R107.
  Each batch sums the kept bytes in its own transaction (one statement
  that reads every line) and deletes only while that sum, less what the
  batch deleted, is over the budget: the store has one connection, so no
  import changes a line between the sum and the deletion, and no earlier
  number decides one (a separate measure before the deletion counted a
  line that an import had since made shorter, and cut closed work that
  was within the budget). A context whose cut began is cut whole: the
  kept bytes end at most one context below the budget, and no context
  stays cut in part by a run. It returns what it deleted and the last
  batch's kept lines and bytes, a number to report. A run within the
  budget is one transaction with one sum (72 to 92 ms on 220,000 lines
  of 144 MB; 25 ms on 69,000). A first run that the budget alone does
  (151,470 lines, 152 batches) took 13.4 s, a batch 62 ms at the median
  and 128 ms at most, against 7 ms for a batch of the period.
  An open context is never cut: when no closed context has lines and
  the kept bytes are still over, it stops and reports that. A context
  cut by it says `budget` (task.R108). Tests:
  `TestActivityBudgetCutsTheOldestClosedWorkFirst`,
  `TestRetentionBatchesSpanContexts`,
  `TestBudgetSumAndDeleteAreOneTransaction`, `TestLedgerWriteBudget` (an
  import started at the store's test seam between the sum and the
  deletion waits for the connection),
  `TestActivityReadersUseTheAttemptIndex` (a batch has one sum).
- task.R220: `Space` reads the file's size and its free pages
  (`page_count`, `freelist_count`, `page_size`; it writes nothing). A
  compact at the daemon's start is due (`LedgerSpace.Compactable`) when
  the free pages are at least a quarter of the file and at least 64 MiB
  (`CompactFreeShare`, `CompactFreeBytes`): the form of the retention's
  first run on an older ledger, never of its daily runs, whose freed
  pages the next lines take. The daemon's rule for it is local.R79. On a
  synthetic ledger of 313 MB with 160 MB free the compact took 0.7 s
  and wrote 447 MB (3.0 times the 149 MB file it left). Tests:
  `TestCompactThresholds`, `TestCompactAtStartOnceAndNotAgainAfterAFailure`.
- task.R212: The ledger's writes for a fixed synthetic workload stay
  within a budget of bytes and of syncs. The workload has the shape that
  lines reach the ledger in: a page for each sync tick of a host
  (journal.R9), the pages of the eight sessions of a tick in one
  transaction (task.R221), so pages of 1, 4 and 20 lines, pages
  imported alone, with the other operations
  of a task, eight batches of the retention, and its measure and the
  start compact's look at the free pages, which write nothing. The test counts from SQLite's own files after every
  operation of its one writer: the frames appended to the write-ahead log
  (a page and a 24-byte header each), the commits among them, and the
  distinct pages each checkpoint copies back, read from the log's frame
  headers and the wal-index header. A sync is counted, not observed: one
  per commit and two per checkpoint under `synchronous=FULL`. The budgets
  are the measured values with a margin of a tenth (runs differ by 1 %);
  a change that goes over one fails and the test's table names the
  operation that grew. A change that writes less lowers them. The test
  imports pages that it builds, so it guards what a page costs, not how
  often a host makes one: the host's cadence is guarded by the tests of
  journal.R9. A `-race`
  build skips the test (the same bytes, 40 s). A status read writes nothing,
  measured read by read, so no margin hides one frame. Tests:
  `TestLedgerWriteBudget`, `TestStatusReadWritesNothing`.
- task.R221: `ImportShared` applies the journal pages of several
  sessions in one transaction: one commit and one sync for all, and the
  pages that they share (`sqlite_sequence`, page 1, the newest leaf of
  `activity`, a page of `sessions`) are written once. Each page is
  applied as `Import` applies it (task.R32, the same cursor fence, so a
  page applies once), inside its own savepoint: a page that fails is
  rolled back whole, cursor, lines and wakes, its error is returned at
  its index, and the other pages commit. An error of the transaction
  itself imports nothing. The cursor stays one statement a session: it
  is the fence that says which session failed, and a page of `sessions`
  is written once a transaction however many statements change it.
  `sqlite_sequence` (one page a transaction) would need a rebuild of
  `activity` without AUTOINCREMENT, a ledger step, and page 1 follows
  the file's growth and free list: both stay. Who calls it and when is
  executor.R51. Tests: `TestSharedImportKeepsAFailedPageApart`,
  `TestLedgerWriteBudget`.
- task.R213: Every connection sets `journal_size_limit` to 16 MiB
  (`ledgerdb.WALLimit`, in the DSN beside the settings of task.R23): the
  first write after a checkpoint cuts a write-ahead log that one large
  transaction grew (a compact, a table rebuild in a ledger step) back to
  that size. Without it the file keeps its largest size until the ledger
  is closed. Tests: `TestWALFileIsCutBackToItsLimit`,
  `TestEveryConnectionGetsDurabilitySettings`.

## Code map

`contexts.closed_at` (baseline.go); `closeContext` (lifecycle.go)
and `closePeer` (peer.go) set `closed_at`; `ActivityRetentionDays`,
`ActivityRetention` (settings.go); `ActivityCutoff`, `DeleteOldActivity`,
`DeleteAllOldActivity`, `cutContexts`, `TrimActivity`,
`ActivityDeletedAt`, `Space`, `Compact`
(retention.go); `scopeAttempts` and the readers (activity.go);
`ImportShared` (import_shared.go).
