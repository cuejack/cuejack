# Executor driver: journal import

## Purpose

How the driver imports a host's journal into the ledger, and why an attempt
runs only from its imported prompt intent. Part of the executor module; its
purpose, other rules and code map are in executor.md.

## Rules

- executor.R2: Every step reads the host journal from the session's ledger cursor to
  its head and imports each page in one ledger transaction (task.R32). The
  journal's JSON records are the host's on-disk contract; timeline lines and
  transcript entries are the host's own (journal.R3); pages are bounded in
  bytes (journal.R1), so a backlog of any size imports page by page, the adapter's initialize
  answer becomes the profile's discovered capabilities, and the session
  configuration it offers is imported for adjust (task.R52). Session titles
  are imported as automatic names, also from older activity raw fields
  (roster.R16). A page's report and send files are taken from the
  session's spool before its transaction and removed after it
  (files.R7, files.R8). Tests: `TestAdapterTitleStaysBelowTaskName`, `TestDelegateReportEndToEnd`, `TestCrashAtEachImportStep`,
  `TestApprovalAndQueuedMessageAcrossTurns`, `TestOfflineBacklogImportsInPages`.
- executor.R14: An attempt becomes `running` only by importing its
  journaled prompt intent, never from the prompt reply: after an accepted
  prompt the driver imports the journal at once. The host starts an
  adapter lazily, inside the prompt, and journals its initialize answer
  (`adapter_ready`) before the intent, so the ledger records a new
  adapter's capabilities, also after a host restart, in or before the
  import that marks the turn running. Rules that depend on them (steer
  support, messages.R17) never see a running attempt with unknown
  capabilities. A failed import leaves the attempt pending for the next
  step. A profile whose sessions never ran stays unknown (providers).
  Tests: `TestCapabilitiesKnownWhenTheFirstTurnRuns`,
  `TestCapabilitiesAfterHostRestart`, `TestSteerWithoutSupportQueues`,
  `TestSteerFallsBackToQueue`.

- executor.R18: A `wakes` record (host.R33) is imported whole, as a
  session-level observation, with its wakes, the count left out, its last
  cycle edge and the host's clear reason; the ledger decides what it means
  (task-background.md). A `report_processes` record (host.R36) is
  imported as a count for its attempt's result notice (task.R85). Tests: `TestWakeKeepsTaskWorking`,
  `TestWakesSurviveDaemonRestart`, `TestReportNoticeNamesProcesses`.

- executor.R33: Import maps typed and legacy raw plan records to a neutral
  bounded plan observation, preserving journal sequence, turn and time.
  Test: `TestPlanJournalObservation`, `TestHostedPlanEndToEnd`. The hosted
  fixture waits for the imported turn end before checking the retained
  activity ring: a report on MCP can precede ACP activity still in flight.
- executor.R34: Plans use a note observation with no activity-after-idle or
  other execution-state effect. Only the ledger projects them for the
  mapped current attempt (task.R114). Tests: `TestPlanJournalObservation`,
  `TestLatestPlanAttemptResetAndRestart`.
- executor.R43: A turn end's token usage is decoded at import, in the one
  function that turns a journal record into an observation, so the link
  import and the file import (retirement, which the background delete and
  the purge end in) decode alike, and the rows are written in the import's
  transaction (task.R171). The state comes from the host's envelope: no
  `usage` part gives no observation (`not_captured` in the ledger); no
  projection id is `not_captured`; `cut` and `none` are `cut` and
  `absent`; kept values go to the decoder that the provider's plugin
  has for the turn's adapter and projection (harness.R48) and are
  `reported` when the record passes `TurnUsage.Check`, else `unreadable`
  with the reason (another adapter, an unknown projection, a provider
  without a decoder, no usable row). No decoded turn stops an import. The decoder is
  the daemon's: a decoder fix needs no host restart. Retirement imports
  before it removes a deleted session's directory, so the usage stays.
  The driver puts the plugin's projection in a new host's spec (host.R79).
  Whatever the state, the observation carries what the provider's plugin
  declares at the import, in its stored form (harness.R57), and the
  ledger stores it with the row (task.R192); a provider without such a
  plugin gives none.
  No branch names a harness. Tests: `TestUsageImportBothPaths`,
  `TestUsageStates`, `TestUsageSurvivesDelete`,
  `TestUsageUnnamedModelImports`, `TestTurnUsageReachesTheTaskView`,
  `TestTurnUsageOfAnotherAdapterIsUnreadable`.

- executor.R51: The timeline pages of all sessions share one ledger
  transaction a tick (the decision log, 2026-11-14). A step imports as before:
  every page from the ledger's cursor to the head, each at once in its own
  transaction (executor.R2). Between steps the session's held read
  (executor.R17) reads whole pages. A page that holds only records of
  `host.TimelineKinds` waits in the daemon's memory for the shared import
  and the read goes on behind it; a page with a state record, a page the
  daemon cannot decode, and more than the shared import holds for one
  session make the session step.
  - Order: every import of a session, shared or not, moves its cursor
    from the stored value (task.R32). A step reads from the ledger's
    cursor, so a state record is imported with the timeline lines before
    it, in the journal's order, and never before them.
  - The tick (`SharedTick`, 1 s) is armed when a page starts to wait and
    is not renewed with nothing waiting: an idle daemon has no timer and
    writes nothing. A timeline line reaches the ledger at most one host
    tick (journal.R9) and one shared tick after it was written; a state
    record as before.
  - One session apart from the others: each page has its own savepoint
    in the transaction (task.R221). A page that fails (a cursor that
    moved, a record the ledger refuses) is rolled back whole and the
    others commit. Its session is told and steps: the step imports the
    same page for itself and reports the error as before. After a failed
    step a session's wait gives nothing to the shared import until a
    step passes, so a session that keeps failing is not in the others'
    transaction. A transaction that fails as a whole tells every session
    of it. Savepoints were measured against a transaction without them:
    the same frames and time (the research note).
  - A step never runs beside a shared import of its session: before a
    wait returns it takes back what waits and waits for a transaction
    that holds a page of the session to end. So no cursor conflict comes
    from the driver itself.
  - Nothing is acknowledged: a journal read changes nothing at the host,
    and the waiting pages are memory only. The ledger's cursor moves in
    the commit, so a daemon that dies before or in it reads the same records again.
  - Bounds: one transaction holds at most 500 records and 4 MiB of
    journal lines (`sharedRecords`, `sharedBytes`: one journal page, the
    worst case of one import before), sessions in the order they started
    to wait; the rest go in the next transaction of the same tick. One
    session waits with at most that much; more is a backlog, which its
    step imports. A writer waits behind one such transaction (the store
    has one connection): 5 ms for 8 sessions of 4 to 20 lines.
  - Residual, accepted: a session that steps for another reason (its
    ledger wake, a timer) imports its waiting lines for itself, one more
    commit. The shared commit wakes each session of it (task.R73), as
    each import did before.
  Tests: `TestStreamingSessionsShareOneImport`, `TestLedgerWriteBudget`
  (six streaming sessions: at most half the commits of one a session and
  second; every line, in the journal's order),
  `TestStateRecordDoesNotWaitForTheTick` (a tick of an hour: the turn's
  end lands with every line before it),
  `TestSharedImportBoundsAndFailures`.

- executor.R57: The tier reaches the daemon only live, from a host's
  `hello` (host.R102), never from a journal record: an import in
  catch-up, a replay or a late import of an older session's journal
  never changes it. The driver keeps, per session, the host process
  (incarnation and generation) and the count of its notices it last saw;
  a count that grew gives the tier (`executor.Options.Tier`, the daemon's
  `Service.ExecutorTier`, usage.R78) in the order seen, "" too, as it
  clears; no clock decides. A host process this daemon launched counts
  from 0, so its first notice is given. One it did not launch (it ran
  before a daemon restart) is first only looked at: its notices so far
  are history this daemon cannot order, so the tier waits for its next
  notice (empty after a restart until then). A repeat gives nothing. It
  is no rate limit: no usage push comes of it. Tests:
  `TestTierFromLiveNotices`, `TestOldTierCannotUndoClear`,
  `TestTierFromTheHostsHello`.

## Code map

`internal/executor/journal.go`: host journal records to ledger observations, timeline lines and transcript entries.
`internal/executor/usage.go`: a turn end's usage part to the ledger's observation.
`internal/executor/shared.go`: the shared import of timeline pages and its tick; `readPage`.
