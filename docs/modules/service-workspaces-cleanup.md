# Service: what a close does to the workspace

## Purpose

What `cancel`, `close` and `accept` with `close` tell about the
workspace of the context they close: whether its worktree is removed or
kept and why, which other contexts keep it and the next step to close
them. Part of the service module; its purpose, other rules and code map
are in service-workspaces.md and service.md.

## Rules

- service.R41: `cancel` and `close` say what closing the context does to its
  workspace now (`workspace.cleanupNow`): `removed` or kept, with the
  cleanup's detail (worktree.R11); kept while other open contexts use it
  (named, with their tasks: service.R140); nothing removed from a directory workspace; nothing to remove
  before the worktree is created. For a worktree the ledger records `kept`
  (a repeated close, cancel with close after the cleanup) and its detail
  says why; `ownerForce` is set only when work in a kept worktree keeps it
  and the directory is still the recorded worktree, not locked, and git can
  check it, so the owner's forced close (worktree.R10) would remove it.
  For a kept worktree it comes from a fresh `Preview` and carries
  `kept`, the typed reason now (worktree.R26; none when nothing keeps it
  now); a check that fails is `kept.refusal` `unchecked`. The
  owner's `workspace show` of a kept worktree carries it too, the menu
  bar's kept detail (menubar.R135); an agent's does not. It
  is absent while the cleanup runs, once the workspace is removed or closed,
  and when the context cannot be read. It is read after the ledger write,
  outside its transaction, and decides nothing (executor.R8 does). The
  cleanup can start during the checks, and git then sees the removal. The
  driver records `cleaning` before it touches anything (task.R60), so the
  checks' result stands only when a read of the workspace after them finds
  the same state, `updated_at` (compared for equality only: a kept
  workspace that a context joins is ready again) and users; else the new
  state answers, once. For a workspace that is `cleaning` then, the call
  first waits for the recorded outcome (a poll, no transaction or lock
  held; at most 2 s for the whole call, also for an `accept` that closes
  several; the request's end ends it): a kept worktree gives its typed
  reason and the recorded detail, a removed one nothing. Accepted
  residual: when the cleanup still runs at the bound, the answer gives no
  prediction (absent); the recorded outcome says it. `close`
  and `accept` with `close` (service.R40) carry it per closed context.
  `cancel` takes `close`: after the cancel it closes the context as accept's
  close does (task.R77) and returns that close in `closing`; a canceled turn
  still stopping keeps the task, and so the context, open, and the close
  is recorded with the cancel and runs when the task is canceled
  (task.R258). Tests:
  `TestCancelSaysWhatCloseDoesToTheWorktree`,
  `TestWorktreeCleanupKeepsWork`, `TestCancelRecordedKeptCommand`,
  `TestOwnerForcesAKeptWorkspace`,
  `TestClosedSessionNeverRetakesCondition`,
  `TestCleanupWaitIsSharedAndBounded`,
  `TestCloseWhileTheCleanupRuns`, `TestCloseWhileAnotherContextJoins`,
  `TestOwnerReadsAKeptWorkspaceDuringItsRemoval`.
- service.R51: `cleanupNow` (service.R41) and the driver's cleanup
  (executor.R8) both read the repository's default base (task.R88, by the
  repository key of the workspace's repository, worktree.R5) when they
  check, and pass it to the worktree checks (worktree.R14), so the close's
  preview and the cleanup count the same refs, as the merge check does
  (service.R214). Without a recorded one it is the repository's default
  branch (worktree.R36). None is no default base; a
  ledger read that fails makes `cleanupNow` unknown ("could not check")
  and the cleanup try again on a later pass. A default base changed or
  cleared between the two can change the outcome, as later work can. Test:
  `TestWorktreeBranchMergedIntoDefaultBase`,
  `TestWorktreeBranchMergedIntoDefaultBranch`.
- service.R140: When other open contexts keep the workspace, the
  `cleanupNow` detail names, per context (at most 5, then how many more),
  the newest 3 tasks of a context the caller holds, each by its typed
  state (`ContextTask.State`): `open` (not ended, or a question,
  approval or owner wait that an accept cannot settle), `report not
  accepted` (ended; an accept settles it) or `done`, and how many more;
  the closing sentence follows from the same states; a context another
  session holds says so, with no task ids; the holder is the context's
  route after a claim (service.R18), as for its close. For the contexts
  the caller holds whose tasks all ended with nothing waiting (no task
  not ended, no question or approval that waits, no owner wait) it gives
  the next step in one list: "To close it: accept with close taskIds
  [...]" after "All tasks of CONTEXT ended", each context named by all
  its reports not accepted, else by
  its newest task, for every such context (also those past the five
  named; at most 100 ids). That one call closes them (task.R77,
  `ContextTasks.Closable`, the rule of service.R214's `closeTaskIds`). Accept
  with close accepts and closes only what the call names, also when the
  workspace looks merged and on a repeat after another context's task
  ended. The read is one ledger query (`ContextTasks`); if it fails, the
  detail names the contexts only. An accept that closes several contexts
  of one workspace gives the workspace once, in the line of its last
  close: the closes run in order, so that line is the state after the
  call and names no context the call closed; each earlier line has no
  workspace and `workspaceWith` names that context. Tests:
  `TestKeptWorkspaceNamesTheTasksOfItsContexts`,
  `TestAcceptCloseGivesASharedWorkspaceOnce`,
  `TestKeptWorkspaceFollowsAClaim`, `TestWorkspaceSharedByReviewer`,
  `TestKeptWorkspaceNamesEveryReportToAccept`,
  `TestAcceptCloseClosesOnlyNamedContexts`,
  `TestAcceptCloseRepeatTouchesNoOtherContext`,
  `TestAcceptSaysWhatKeepsAContext`.
- service.R189: Removed (2026-11-14): `accept` with
  `close` closed the other contexts of a merged workspace and accepted
  their reports; it accepted reports the caller did not name, and making
  it safe needed proof of the current head's merge, one transaction over
  several contexts and a stored operation for repeats. One call that
  names a task in each context closes the workspace (service.R140).
## Code map

`internal/service/workspaces.go`; cancel and close in `tasks.go` and
`profiles.go`.
