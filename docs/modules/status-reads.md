# Status API: change signal and read cost

## Purpose

How a status read waits for a change and what it costs: the
`revision`, the long poll with `since` and `wait`, the ledger mark, the
one time budget of a read and the fixed number of queries of a snapshot.
Part of the status module; its purpose, other rules and code map are in
status.md.

## Rules

- status.R6: Change signal. `revision` is an opaque hash of the snapshot
  without the tasks' `activity` and `now` lines, the agents' `step`
  (roster.R20), `Reply` (R50) and `lastSeen` (a connected agent's counts, R14), the swarm
  members' `step`, `endedApprovals`, `run` (the daemon's start, setup.R1), `commits`, and the ages, errors and views of
  `machines`; semantic plan revisions count (R25). Equal revisions
  are equal snapshots but for those. `counted` alone says what is left out,
  on a copy: the snapshot is never changed. Every other field counts, a new
  one too; a new field inside a left-out value must be listed in the test.
  A revision of an earlier daemon run only makes a reader read a whole
  snapshot again. A latest
  line is a hint that refreshes with the next snapshot; a viewer follows a
  task live with `watch`. Streaming text and tool hints never wake a status
  read; a semantic plan change does (R25).
  With `since` (a revision) and `wait` (at most 30 s) the read returns as
  soon as the revision differs, or at the end of `wait` with the same
  revision. While it waits it re-reads a cheap ledger mark after a commit or
  a change of the daemon's counts, at most every 250 ms (task.R266)
  (`StatusMark`: the latest event and approval, pending approvals,
  workspaces, closed contexts, host conditions (by their events), plan
  changes (counted, task.R222), roster entries, session
  reports and waiters, recorded task and adapter names, roster.R16, and the
  daemon's counts of MCP era changes and of paired machines' view changes,
  federation.R22; not activity lines) and rebuilds when it moves, and
  rebuilds at least every 5 s for what the ledger does not record (a waiter
  that fell silent, a Codex thread's status and a session's name, which are
  live reads; so a live name change is first seen at a rebuild). What moves
  on every poll or read (a waiter's `seen_at`, an observation recorded while
  a session is read) is not in the mark, so a build does not wake itself.
  Cancellation is `unavailable`. Tests: `TestStatusWakesOnChange`,
  `TestStatusIgnoresActivityLines`, `TestStatusRebuildSeesSilenceAndNames`,
  `TestStatusReadsStayBounded`, `TestStatusRoute`,
  `TestRevisionCountsAllButTheListedFields`,
  `TestRevisionLeavesTheSnapshotAlone`.
- status.R8: One budget per read. The wait counts from the request's
  start, and every live plugin read of every snapshot the read builds
  (enumeration, placing sessions, observation, names) ends by `StatusBuild`
  (3 s) after the wait, within its own 3 s bound too. So a read ends within
  `wait` + 3 s plus its ledger reads, inside the route's write deadline
  (`wait` + 5 s, local.R24; the server's 10 s without a wait) and the
  client's timeout. A read that runs out of time leaves its session
  `unverifiable` ("Cuejack could not read the session.") or names the
  listing it could not make in `notCovered`; the connection is never
  dropped. The git reads that placing local rows may need
  (`worktree.Checkout`, worktree.R8) share one live deadline for the whole
  snapshot, from the same budget. A snapshot observes each physical path
  once (`worktree.Checkouts`: the path resolved once, the observation
  kept, unknown included): the local row, the directory row an agent at
  its path joins and every main-checkout mark read that one observation,
  so an unknown one is unknown for all of them (no branch, no Git
  evidence, no `inMain`) and a git that does not answer leaves its rows
  so within the budget. Tests:
  `TestStatusStaysWithinItsDeadline` (a real HTTP server
  with a plugin whose reads take 2.8 s), `TestStatusRecentAreTheOthers`,
  `TestStatusStalledGitStaysWithinBudget`,
  `TestStatusDirectoryWorkspaceObservedOnce`,
  `TestStatusSymlinkIntoMainCheckout`.
- status.R7: Cost. A snapshot is a fixed number of queries whatever the
  number of tasks: the roster read and its observations (roster.R7, live
  reads bounded to 3 s), the executors' contexts in one query, the
  workspaces with their open contexts in one, the tasks with their latest
  activity line in one (a window over the tasks of the shown contexts, the
  latest line by the `activity_attempt` index), the attention counts in one,
  the pending approvals in one. Dormant and unverifiable sessions add one batch query
  for open-task flags, independent of the task window; working executors
  one for their steps (roster.R20). No read is per task.
  Measured without `-race`: 302 tasks in one context, `StatusTasks` 1.6 ms;
  610 tasks in 10 contexts with 15 agents, a snapshot 7 ms; 3,010 tasks, 20
  ms; the mark 0.12 to 0.16 ms (under -race the test builds 60 tasks, not
  300). Reads that wait share their builds (R51). Closed contexts cost no read of
  their tasks. Tests: `TestStatusReadsStayBounded`,
  `TestStatusReadsSkipClosedContexts`.
- status.R51: One build for all who wait in one scope: the owner's reads (menu bar, push, phone)
  or the paired machines'. A build of one is never given to the other, so nothing that a reader
  writes into its answer reaches another machine (but an open prompt's options and
  questions, which every build takes from the daemon's one book). A read that waits takes the newest build,
  finished or not, when that is of the mark it just read and younger than 5 s;
  else it starts one that the others take. A read's first look always starts its
  own, so no first answer is older than its read. A change that moves no mark (a
  live name or state, a delivery setting) is seen within the same 5 s as before
  the sharing: no build that a read takes is older, and a wait that ends in between is
  followed by a read whose first look is new. A build has only what every reader may see
  (`buildStatus`); each caller adds its own to a copy: the owner's part
  (`ownerStatus`: devices, relay keys, connections, machines, tables, the
  build's `commits` (task.R268) and the daemon's state), its usage and its revision. So a paired machine's view cannot
  hold the owner's part. It runs on no caller's context, with
  live reads of its own 3 s: a caller that leaves ends it only as the last one,
  and a failed build, a panic too (one log line with its type and stack, never its value), is its waiting callers'
  error and no later one's. A caller whose own time (R8) ends first answers with
  the last snapshot that it has, and the build goes on for the others. Nothing is
  built when nobody asks. A read with `closed` shares nothing. With a push worker, two
  paired machines and a menu bar an idle minute makes about 37 builds, not 51
  (`TestMeasureStatusWaiters`). Tests: `TestStatusReadersShareABuild`,
  `TestStatusBuildOutlivesItsFirstCaller`,
  `TestStatusFirstLookIsNeverOlderThanTheRead`,
  `TestStatusBuildErrorEndsWithTheBuild`, `TestStatusReadEndsInItsOwnTime`,
  `TestStatusBuildPanicIsAnError`, `TestStatusRefreshKeepsUsage`,
  `TestStatusBuildKeepsItsCount`.
- status.R50: The last reply. An agent has `Reply`: `ID`, what its
  conversation calls it (a session's turn, `Turn.ID`; an executor's item, "" when
  not known), `At`, which is only its age, and `Line`, the first line of the answer that says something, without
  Markdown marks, at most 120 characters (`display.PlainLine`); no line where
  the harness gives no text. A session's is the answer that its own observation
  already carries (`harness.Observation.Reply`, capability A22); an executor's is
  the newest message of its last attempt, from one query for all of them
  (`StatusReplies`). Both are read while it is idle. While it works or waits for its
  user, or when an idle read has no answer (an interrupted turn), it has the last
  known one: `lastReplies`, in the daemon's memory, one line for each of at most
  500 conversations, the newest kept. The key is the conversation's own: the
  session that serves the row now (`Agent.Session`), or an executor's context. So a
  row that passes to another session (a handoff, `/clear`, a fork) never shows
  the words of the one before. A status read fills it, and a `harness.TurnGate`'s
  report when it comes (claude.R131), so a turn that starts at once loses nothing;
  a report older than the one that gave the line (registration, then seq) changes nothing. After an idle
  read with no answer it has no `ID`: it is not new. After a
  restart of the daemon during a turn there is none until the turn ends. Any
  other state has none. No transcript is read for it. It is in the process only
  (`json:"-"`): the phone's view takes it (rc.R442). A changed reply moves the
  delivery cursor, not the `revision`. Tests: `TestStatusReply`,
  `TestAReplyStaysWithItsConversation`, `TestAReportsReplyIsKept`, `TestLastRepliesAreBounded`,
  `TestTheViewHasTheLastReplies`, `TestPlainLine`.

## Code map

- `internal/task/status.go`: the bounded reads (contexts, workspaces,
  tasks, attention) and the change mark.
- `internal/service/status.go`: the operation, its role check, the tree
  and the long poll; `promptfit.go`: the fit of bounded readers.
