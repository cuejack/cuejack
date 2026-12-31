# Task ledger: connections, close and indexed reads

## Purpose

How the store uses its SQLite connections: the settings of every
connection, write and snapshot transactions, how `Close` leaves no open
connection and a checkpointed WAL, and which hot reads must use an index.
Part of the task module; its purpose, other rules and code map are in
task.md.

## Rules

- task.R23: Every connection receives busy timeout, foreign keys, WAL and FULL
  synchronous settings from the DSN; Open fails unless the journal mode is WAL.
  The store and raw fixture connections use the same DSN builder
  (`internal/ledgerdb`). Write transactions begin `IMMEDIATE`: read-then-write
  checks hold the write lock before the first read. The lock test pins two
  connections, refuses the contender at BEGIN with its own zero busy timeout,
  then checks committed state through a later reader/writer. It does not assert
  scheduling fairness or progress within the production 5 s busy timeout;
  the normal DSN settings are asserted separately.
  `ReadTaskSnapshot` instead uses a read-only
  transaction, which the pinned SQLite driver starts deferred. Its first
  query pins one snapshot for scope and task-data reads; WAL writers can
  commit without changing that snapshot. Success, callback failure and
  cancellation all release the connection without events or wake writes.
  The steps after the baseline (task.R163) are numbered; one transaction
  applies all that are missing (task.R264). Tests: `TestEveryConnectionGetsDurabilitySettings`,
  `TestImmediateTransactionsSerializeWriters`, `TestFailedMigrationStepRollsBack`,
  `TestOpenRejectsNewerSchema`, `TestMigrationLeavesItsConnectionReady`,
  `TestTaskReadSnapshotReleasesConnection`, `TestExecutorMixedClaimScope`,
  `TestExecutorTaskDataSnapshot`.
- task.R151: When `Close` returns, no connection to the ledger file is
  open, so nothing writes it after Close (the last connection's close
  checkpoints the WAL). database/sql closes a connection in use only when
  it comes back: a transaction or rows whose context ended (a daemon
  stop) give theirs back in the background, after their caller returned.
  Close waits for that, at most 5 s, since database/sql can leave a
  requested open counted after its Close. Test:
  `TestCloseWaitsForAConnectionInUse`.
- task.R154: `Close` checkpoints the WAL also when the last statement of
  the connection was interrupted by its canceled context (a daemon
  stop). SQLite keeps the interrupt flag until the next statement starts,
  and a close with the flag set leaves the WAL. `Close` takes the
  connection (a new one if none is left), runs one statement on it and
  closes the pool while it holds it, so its release is the last close.
  Test: `TestCloseCheckpointsAfterAnInterruptedStatement`.
- task.R199: The statements of a driver pass (SessionWanted, Session,
  Controls with its steers, followUps and answers, PendingAttempt,
  NextAttempt, SessionOwed, Settings, ExpireWaits, Import) read
  `tasks`, `attempts`, `sessions`, `activity`, `events` and `results`
  only through an index: a full scan grows with the ledger and runs on
  every pass of every open session. A task is reached from its attempt
  by key (`t.id=a.task_id AND t.current_attempt=a.id`), never by
  `current_attempt` alone, which has no index. The session listing of
  `executor.Run` (ActiveSessions, WorkspaceCleanups, Unretired) may
  scan `sessions`, the table it lists, and no other: it runs on a
  `WakeSessions` wake or a cleanup retry, 1.5 ms at 1,000 sessions. The
  test records the statements the connection runs and checks each
  query plan, also of an Import that ends a wait (the host's clear):
  events are read by `task_id` first. Test: `TestPassStatementsUseIndexes`.
- task.R223: The store's reads of a status snapshot (`StatusTasks`,
  `StatusAttention`, `StatusWaitingWork`, steps, contexts, workspaces,
  now lines, chains) read the large tables only through an index: each
  waiting status read builds one at least every 5 s. Tasks are reached
  from the open contexts through `tasks_context` (`CROSS JOIN` keeps
  contexts first: the ledger has no statistics); the dormant sessions'
  open work reads the open tasks once, not once a session. Test:
  `TestStatusReadsUseIndexes`.

## Code map

`internal/task/read.go` supplies the task-view read interface and snapshot
transaction; its query implementations are shared with live reads.

`store.go` (open, close), `status.go` (status reads); `internal/ledgerdb`
(the DSN builder).
