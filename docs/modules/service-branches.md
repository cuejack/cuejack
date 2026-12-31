# Service: the branches view and tool feedback

## Purpose

The orchestrator's one status read, also its resume digest after a
compaction: `tasks` with view `branches`. It shows each open branch from typed
reports (mcp.R35) and ledger state only, so the orchestrator does not open each
report to learn where a branch stands. It is a mode of `tasks`, not a new
tool: same caller scope and authority, nothing new to pre-approve, and a
smaller tool list. The owner's read of the executors' tool feedback
(mcp.R38) is here too: another read of typed reports. Part of the service module; its purpose, other rules
and code map are in service.md.

## Rules

- service.R42: `Tasks` with `View: "branches"` (`ViewBranches`) takes no
  state, reason, all, cursor or assigned (`invalid_argument`; another view
  too). It reads the caller's open tasks (the tasks list's scope and
  `Open`, up to 5 pages; `more` when the read stopped). One entry per
  workspace with an open task, or per context without one, then the
  entries of service.R214: `workspaceId`,
  `name`, `path`, `branch`; `head`, the branch's commit now
  (service.R50), or `headUnknown`
  with git's error, never a guess. The review state comes from the typed
  reports of the caller's tasks in that workspace, accepted ones too,
  never from paging tasks; only a task's report counts (task.R33), never
  a result its task did not take (after a cancel, a decline or a newer
  attempt): `rounds`
  counts every report with a verdict; per context, only its latest verdict
  counts, and a closed context none. `openFindings` is the union of the
  finding ids of the counted contexts at NOGO (at most 20,
  `moreFindings`); `approvedHead` is set only when every counted context
  is at GO and they name one head that is a commit of the branch now
  (service.R52). The read takes the 20 contexts with
  typed reports reported most recently; with more, `historyTruncated` is
  set, the findings may be incomplete, and no head is approved. `head` and
  `approvedHead` are two facts; the view does not say approved. A report
  without typed fields counts for none of them: unknown is never GO. Each
  open task (the newest 20, the oldest left out in `moreTasks`) has `taskId`, `contextId`, `title`
  (else the brief's first line), `state`, `reason`, `waiting`, its
  report's `verdict`, `head` (with `headUnverified`, mcp.R47), `role` and `waitsFor`; never the
  lists of its report (`task` has them).
  `role` is `reviewer` when its context reported a verdict, `worker` when
  it reported typed fields without one, else absent. `waitsFor`: a
  submitted or working task waits for its role, or `executor` when the
  role is unknown; no-report, an approval or question the caller can
  decide (`approvalId`, `questionId`) and an ended task with a report not
  accepted wait for `orchestrator`; owner resolution and an escalated
  approval or question for `owner`. A failed read fails the view. An
  entry's `waitsFor` lists its tasks' values, owner first, then
  orchestrator; entries that wait for the owner or the orchestrator come
  first, then ledger order. The entries stay within 32 KiB as JSON
  encodes them, escapes and array brackets included (`BranchesBytes`): an
  entry too large alone drops its oldest tasks into `moreTasks`, and `omitted` counts the
  entries left out.
  Tests: `TestBranchesViewFollowsTypedReports`,
  `TestBranchesViewSeveralReviewers`,
  `TestBranchesViewTruncatedHistory`,
  `TestBranchesViewApprovalWaits`,
  `TestBranchesViewIsBounded`, `TestBranchesViewBoundKeepsTheNewestTasks`,
  `TestCanceledReviewLateGOIsNoRound`.
- service.R52: A head the counted reviewers agree on at GO is
  `approvedHead` only when it is the entry's `head` now or in its history
  (`worktree.IsCommit`, then `worktree.InHistory`, worktree.R16, in the
  worktree's repository or the directory workspace). Otherwise it is
  `goHead` with `goNotCounted`: "not a commit in the repository" (an
  annotated tag's sha too), "not in
  the history of the branch head", "git could not check it: …", "the
  branch head is unknown" (`headUnknown`), or "no branch to check it
  against" (no workspace, or a directory outside git). The view checks
  only this one candidate per entry, so a head a report gave unverified
  (mcp.R47) approves once git finds it on the branch. A reviewer may
  review a detached commit its brief named: an earlier commit of the
  branch approves, and the orchestrator compares it with `head`; a commit
  off the branch is shown, never counted. Tests:
  `TestBranchesViewApprovesOnlyBranchCommits`, `TestTagObjectIsNotABranchCommit`,
  `TestNotOnBranchWorkspaceKinds`.
- service.R214: Each entry of a workspace says how to close it, by the
  rule the close uses (`task.ContextTasks.Closable`, task.R77), decided
  per open context of the workspace (the newest 100, `moreContexts`
  counts the others) over the whole ledger, not the page of open tasks:
  `closeTaskIds` name, for each context the caller holds with every task
  in it and no task that waits (taskWaits: not ended, a question or
  approval that waits, an owner wait), its whole set: its reports not
  accepted, else its newest task; one `accept` with `close` of them
  closes those contexts. A context is offered only whole and only when
  every report in its set is a row of the entry, after the entry's cuts
  (the newest 20 rows, the byte bound), that shows the task ended: the
  rows are read before the contexts, so a report that lands between the
  reads, or a row left out, keeps the context out. The
  offered sets together fit one accept (100 ids); never a part of a set. Each other open context is in `keptContexts` with `reason`:
  `openTask`; `otherHolder` (another session holds the context or a
  task in it); `reportsNotShown`, with `taskIds` (the oldest 5 reports
  not shown, `moreTaskIds` the others) and `next` ("Read these tasks with
  task and accept them without close. Then read branches again.");
  `overAcceptBound`, its set does not fit with the sets before it, with
  `next` ("Accept closeTaskIds with close first. Then read branches
  again."). After the entries with
  open tasks, one entry per workspace where the caller holds an open
  context and no open context has an open task of the caller, decided by
  one ledger query (`task.Store.IdleWorkspaces`, the newest 100, `more`
  when older ones are left out): `tasks` empty. Nothing closes on its
  own; `accept` names what it accepts and closes (service.R40). The
  entry marks its worktree branch `merged` when it has commits of its
  own (its head is not the commit the worktree was created at) and its
  base branch (the recorded base ref), or else the default base of
  service.R51, has every one of them now (`worktree.Merged`, bounded), so
  work in the default branch is merged when its own base was another
  branch, is gone or was a commit. Git's error on a base while nothing else
  proves the merge, or an unknown head, is `mergedUnknown` with the reason,
  never merged. A directory workspace and a branch with no
  commit of its own get neither; a squash or rebase merge reads as not
  merged. An entry without an open task also has `closeCheck`
  (service.R234). The owner's status reads no git heads and has no merged mark.
  Tests: `TestBranchesViewMarksMergedBranches`,
  `TestBranchesViewFollowsTypedReports`,
  `TestCloseOfferAcceptsOnlyReportsItShowed`,
  `TestCloseOfferKeepsAnOwnerQuestion`, `TestCloseOfferKeepsAPartialClaim`,
  `TestCloseOfferPastTheOpenTaskCut`, `TestCloseOfferNeedsEveryReportShown`,
  `TestCloseOfferLateReportBetweenReads`, `TestCloseOfferWholeSetOrNone`.
- service.R43: `ToolFeedback` (owner only; `GET /v1/feedback`, `cuejack
  feedback list [--since DATE] [--json]`), the owner's collected view of
  tool feedback (an originator sees its own tasks' in `task`), lists the reports with
  `toolFeedback`, newest first, each with its `taskId`, the context's
  `profile` and `provider`, the `model`, `effort` and `speed` in effect
  for the attempt's turn (attempts.settings, task.R71; absent when it
  recorded none), `adapterVersion` and `harnessVersion` as the turn
  recorded them when it started (task.R71; absent, and `unknown` in the
  command, for a turn from before), `recordedAt` and its items. The
  executor reports none of these; at most 100
  reports, `more` when older ones are left out. `since` is a UTC date
  (YYYY-MM-DD; else `invalid_argument`) and keeps the reports recorded on
  or after it. One SQL read of the results' `outputs` and their attempts' settings
  (`task.Store.ToolFeedback`);
  no new ledger column. The command prints executor text on one line
  without terminal controls. No new agent tool. Tests:
  `TestToolFeedbackList`, `TestAgentSocketRejectsOwnerOnlyOperations`.

## Code map

`internal/service/branches.go` (`headNow` also gives a task read that
asks for it, `TaskQuery.Head`, its workspace head, mcp.R44); the typed reports read is
`task.Store.BranchReports` (`internal/task/branches.go`); tool feedback in
`internal/service/feedback.go`, `internal/task/feedback.go` and
`internal/cli/feedback.go`; wire fields in `wire.go` (`TasksQuery.View`,
`TaskPage.Branches`). The `closable` summary and the entries' `closeCheck`
are in service-closable.md.
