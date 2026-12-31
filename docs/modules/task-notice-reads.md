# Task ledger: the session view's reads of notices and tasks

## Purpose

The bounded ledger reads behind a session's view: its notices, its open tasks
with their settings, and the indexes that keep their cost at what is shown.
Part of the task module (task.md); the notices themselves are in
task-notices.md.

## Rules

- task.R243: Four indexes make the session view's reads cost what one
  session has, not what the ledger kept (digests are never pruned, ended
  tasks stay, the roster keeps every identity): `digests_handoff` on the
  digests with handoff evidence (task.R244), by originator and handoff order;
  `tasks_open_holder` on `tasks(COALESCE(route,originator), sequence)`
  where the task is open; `agents_session_native` on `agents(native_key)`
  for session entries; `session_roles_native` on the native id in a
  binding row's key. Every statement of the view (`SessionViewQueries`)
  seeks its index and scans no table; a change that loses one fails
  `TestSessionViewReadsUseIndexes`. On a synthetic ledger of 100,000
  handed digests, 100,000 unrelated ended tasks and 200 sessions, a read
  of one session took 8 to 10 ms, of three 25 ms, and of 5,000 of each 7
  and 20 ms. Test: `TestSessionViewReadsUseIndexes`.
- task.R251: The session view's task reads take only what it shows. A
  task snapshot's `NoticeTask` reads a task's row (with `endUnknown`) and its context's facts
  (`contextFactsSelect`: provider, option facts, executor handle), two
  statements, and `AttemptResult` one attempt's result by its key (nil
  for none); `OpenTasksOf` adds to each open task its context's facts,
  what it waits for and its oldest ask (`withOptions`, `withWaiting`).
  The whole read (`load`, `complete`) adds references, workspace,
  routine, harness session, host condition, idle, turn and report, about
  fifteen statements, and every attempt's result; the view shows none of
  them. `complete` uses the same two parts, so a fact the view shows has
  one read path. Tests: `TestSessionViewReadsOnlyWhatItShows` (service),
  `TestNoticeTaskReadsUseIndexes`.
- task.R252: The index `agents_executor_native` is on `agents(native_key)`
  for executor entries. Every task read finds the task's executor handle
  by its context id (`contextFactsSelect`), and every notice read its
  task's (`noticeSelect`); without it each such statement scans the
  roster, which keeps every executor that ever ran. The sibling count and
  list of a next attempt (`siblingsCount`, `siblingsList`) read agents
  `NOT INDEXED` and keep main's roster scan: with the index the planner
  walked every executor through it in random order inside `NextAttempt`'s
  write transaction (3.5 times main's time with 50,000
  closed executor contexts), and an index on a holder's open contexts that
  fixed it moved unrelated plans (`IdleWorkspaces` 6 to 10
  times slower), so there is one index. Every statement whose agents row
  is restricted by `kind='executor'` is planned in
  `TestExecutorNativeIsOnlySearched`: it may use the index only as a keyed
  SEARCH (the sibling reads not at all), and a SQL text of the package
  with that restriction that the test does not plan fails it. Tests:
  `TestNoticeTaskReadsUseIndexes` (a roster of 3,000 executors; dropping
  the index fails it), `TestExecutorNativeIsOnlySearched`.
- task.R250: A notices read by the session itself (`ReadOptions.Delivered`:
  the notices tool, `task notices`, also with a wait) hands what it
  returns to the session's role: in the read's transaction it records
  that set as a handed digest, as a pull read does (`recordHanded`,
  task.R240), so the session view shows it (task.R244). Before, such a
  read only marked `read_route` (task.R234), so no later push or poll
  took the notices and no digest showed them (a Codex session read its results
  in a turn, before its turn-end hook). The answer is unchanged: it has no
  footer id (task.R242). An exact repeat (the same notices at the same routing
  versions) writes nothing; a read that fails, or returns nothing, records
  nothing; at most one page of members. Test:
  `TestSessionViewAfterNoticesRead`.
- task.R246: `OpenTasksOf` also reads, in its snapshot, each task's
  current attempt's recorded settings (`attemptSettingsSelect`, one key
  lookup per task), and a task snapshot reads one attempt's settings
  (`TaskReader.AttemptSettings`); nil for an attempt that reported none.
  A failed read or decode of one attempt's settings is that task's
  `SettingsErr`, never the read's. The task projection (`complete`)
  carries a latest-turn settings value it cannot decode as
  `OptionFacts.RanErr` (the task view's `options.ranUnreadable`) and
  keeps every other fact of the task.
  Tests: `TestSessionViewTaskSettings`,
  `TestSessionViewNoticeSettingsAreItsAttempts`,
  `TestSessionViewBadSettingsLoseNothingElse`,
  `TestSessionViewReadsUseIndexes` (its plan).

## Code map

- `internal/task/role_digests.go`
