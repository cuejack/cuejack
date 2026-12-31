# Ledger wakes

## Purpose

Tell the executor driver which sessions a committed change may concern, so
a session's loop steps when something it reads may have changed instead of
polling (executor.R17), and every other wait on the ledger that something
committed (R265). Part of `internal/task`; the driver decides what a wake makes
it do.

## Rules

- task.R73: Every committed transaction that inserts, updates or deletes a
  row of `sessions`, `contexts`, `tasks`, `attempts`, `approvals`,
  `questions` or `messages` wakes that row's context (`Store.Wake`) after
  the commit. Temporary triggers record the context in the transaction,
  whatever statement wrote the row, so a rolled back write wakes nothing
  and no write path has to remember to wake. A change of an attempt's
  phase, of a task's state, start or cancel request, or of a session's
  own cycle (a swarm member's holds its workspace, swarm.R17) also wakes
  every context of its workspace (task.R70); a settings change wakes every
  context. `WakeSessions` wakes when the sessions to drive or the
  workspaces to clean up may have changed (a session's state, a context
  closing or joining a workspace, a workspace's state or force).
  `WakeDelivery` wakes the push dispatcher after a non-empty address is
  inserted or changed and commits; a status-only update or an ignored
  discovery does not. A subscriber's channel holds one token: pending
  wakes merge, and a wake after the receiver took it leaves another, so
  none is lost. Each connection to a current ledger gets the triggers
  when it opens (`Open` after a migration), so a replaced pool
  connection wakes like the first; one without them fails every write.
  Tests: `TestWakeFollowsCommittedChanges`,
  `TestMigrationLeavesItsConnectionReady`,
  `TestSessionStepsOnlyOnChange`,
  `TestDeliveryWakeFollowsAddressCommit`,
  `TestSharedImportKeepsAFailedPageApart`.

- task.R222: `StatusMark` reads no table of the ledger: each waiting
  status read runs it after each commit, at most every 250 ms. It reads the connection's count of
  status changes (task.R226) with `PRAGMA data_version` and the
  connection's identity (task.R224), one statement on temporary state.
  Before, it summed every task's plan revision (which read every brief's
  overflow pages: a large part of the daemon's CPU), and then counted eleven
  tables. Tests:
  `TestStatusMarkReadsNoLargeTable`, `TestStatusMarkMovesOnHostReason`.
- task.R224: The count of task.R226 is the writer connection's. So that a
  commit by another connection (a second store, a sqlite3 process)
  cannot leave a change out, the mark also carries `PRAGMA data_version`
  of its own connection, which every commit of another connection moves
  and which reads no page, with the connection's identity (a random id
  in a temporary table of the connection), read in the same statement:
  a replaced connection moves the mark too. Another connection's commit
  moves the mark even when the status does not change, but gives no signal
  (R228): the status shows it at its next rebuild (5 s). Tests:
  `TestStatusMarkSeesOtherWriters`, `TestStatusShowsPairedDevices`.
- task.R226: Each change the status shows is counted by a temporary
  trigger of the connection that writes it (`statusMarks`), in the same
  transaction: a rolled back write counts nothing. Counted: a new or deleted row of
  `approvals`, `workspaces`, `contexts`, `agents`, `originators`,
  `provider_limits`, `devices`, `relay_key_requests` and `events` (a
  deleted event only when it was the newest); an approval's state or
  decision, a context closing, the `updated_at` of a workspace, roster
  entry, waiter or provider limit, a roster entry's state, a session
  report (`observed_at` with a generation), a device's revocation or
  relay key, a relay key request's confirmation, a task's semantic plan
  revision and a host condition's new reason. A task's state change and
  a host condition's start and end each record an event. Not counted:
  activity lines and what moves on every poll or read (a waiter's
  `seen_at`, a roster sighting, an observation the daemon records while
  it reads a session, a device's last use). Tests:
  `TestStatusMarkCountsWatchedChanges`,
  `TestJoinedResponseThatEndsALimitMovesTheStatusMark` (the count moves
  wherever the table reads it replaced moved).

- task.R227: A committed change of what a pull poll reads wakes its
  originator's key (`OriginatorWake`), and no other originator's: a
  notice inserted, deleted or with a new ack, supersession, route
  version or originator; a peer message's change (the originators of
  its notices); a digest; an owner input or stop; a roster entry's
  state; its waiter (`waiter`, `released_at`, `incarnation`); the
  settings wake every key. Temporary triggers record it like task.R73.
  What an empty poll writes (a waiter's `seen_at`, a notice's
  `handed_at`, a roster sighting) wakes nobody, so a poll never wakes
  itself. Test: `TestOriginatorWakeFollowsPollChanges`.
- task.R228: The daemon is the one writer of its ledger while it runs: a
  restore holds the state lock, and no command opens it. So nothing looks for
  the commits of others. A test that writes to a daemon's ledger with a store
  of its own makes the daemon commit after it (`daemonCommits`).
- task.R229: What a waiting pull poll reads opens no write
  transaction: `Settings` (a deferred read transaction)
  and `ReadNotices` that acknowledges nothing and finds nothing
  pending (a read transaction checks first, with a joined handle's
  fence as `inTx`; `settleAccepted` and `handed` change only pending
  notices). Before, each opened an immediate transaction,
  which serialized every waiter's empty read with the daemon's writes.
  Tests: `TestReadNoticesWithNothingPendingWritesNothing`,
  `TestWaitingPollTakesNoWriteLock`.
- task.R265: Every write commits in `Store.commit` (a transaction by `inTx`,
  one statement by `exec`), which after a commit that changed a row
  (`total_changes`) publishes its keys with `WakeCommit`. A commit that changed
  nothing gives no signal, so reads in a write transaction never wake each
  other; one that SQLite failed wakes everyone, for it may have committed. The
  signal names no table, so none can be forgotten. Nothing writes beside it: what
  the rest of the package holds (`reader`) has no Exec, so such a write does not
  compile, and each connection is `query_only` but while `writable` lends it to
  `commit` and `Compact` (and in `Copy`, whose source is open read-only), so SQLite refuses a write hidden in a query
  (RETURNING), a read transaction or a prepared statement. A connection that
  cannot be locked again is dropped. What is not in the
  ledger wakes its readers itself: the status's counts of memory
  (`memoryRevision`: MCP uses, machines' views, loads, connection requests,
  prompts) and a pairing's worker that ended signal the same key. Tests:
  `TestNothingWritesBesideCommit`, `TestAConnectionThatCouldStillWriteIsDropped`,
  `TestEveryChangedCommitSignals`,
  `TestCloseSettledDigestWakes`.
- task.R266: `Await` is the one loop of a wait on the ledger; its caller gives
  only the read, which says whether it is done. It subscribes before the first
  read, and always reads once more when its time is up (`Look.Last`), so no
  commit before the end is left out and no caller compares clocks; what must
  hold for the wait (which waiter serves) is read inside. Between two reads the
  gap passes first, then the wake or a time that the read asked for
  (`Look.Again`), so a burst makes one read a gap, as often as the loops that
  this replaced read all the time. An `Urgent` wake skips the gap. No slow look
  stands beside the signal: it would hide a lost one. Only an MCP events stream
  (a heartbeat and pages), the schedule timer (its own clock) and the
  executor's driver (its host's journal and timers) have a loop of their own, on
  `Wake`. Tests: `TestNoWaitMissesACommit`
  (every set of commits over a wait's time, in virtual time; it fails with a lost
  signal, a late subscription, a dropped wake, no gap or no last read),
  `TestAwaitUrgentAgainAndEnd`, `TestStatusWaitSeesItsLastGap`.
- task.R267: An idle daemon leaves its ledger alone: with a paired machine and
  one of each wait it runs at most 48 statements a minute, the status rebuild
  apart (status-reads.md). A loop of
  one read a second fails it. Test: `TestAnIdleDaemonLeavesItsLedgerAlone`.
- task.R268: `Commits` counts this run's commits that changed a row, in `commit` alone;
  the owner's status has it as `commits`. While it stands, a list read after it was
  taken is current but for time. Two streams that commit every few seconds are left out (`stream`), for they change no
  task's state, report or holder: a waiter's poll (its `seen_at`) and an import of
  activity lines alone. Both still signal. Test: `TestCommitsLeavesOutOnlyTheStreams`.

## Code map

- `internal/task/wakes.go`: the triggers, their per-connection installation,
  the drain in `commit`, the subscriptions and `Await`.
