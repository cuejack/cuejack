# Service: which workspaces can close

## Purpose

Orchestrators leave finished workspaces open. One function decides which can
close as a whole; the branches view offers them with one close list, and the
answer to a `delegate` that makes one more says how many are idle, and the
owner closes them from the menu bar (menubar-finished.md). Nothing
closes on its own. The offer is a proposal and may be old when it is used: only
the cleanup protects work (worktree.R3, worktree.R33). Part of the
service module; the branches view is in service-branches.md, what a close does
in service-workspaces-cleanup.md.

## Rules

- service.R234: `closeCheck` is the one decision whether a workspace can
  close as a whole, for the session that would close it: a `case`, or a
  `reason` with a `detail`. The cases:
  - `merged`: a worktree whose branch has commits of its own, all in its base
    branch or the repository's default one now (service.R214).
  - `noChanges`: a worktree with no commit of its own. A detached HEAD on a
    commit that a branch holds, as a reviewer leaves it, is not its own.
  - `folder`: a directory workspace, in a repository or not, at rest for a day:
    no turn in it is open, and the newest recorded time of its contexts, tasks,
    turns and accepted reports (`task.Store.WorkspaceRest`) is a day old. A
    close removes nothing from it.

  A worktree is in a case only when `git status` shows nothing and no git
  operation is in progress. The reasons:
  `otherHolder` (another session holds a context or a task in it), `openTask` (a
  task is open or waits, or a report is not accepted), `moreContexts` (more than
  the 100 open contexts one read takes), `commitsNotMerged` (also on another branch checked out in the
  worktree, and on a detached HEAD that no branch holds), `uncommittedFiles` (untracked ones count, ignored ones do
  not), `gitOperation` (worktree.R33), `headUnknown`, `gitError` (also a
  worktree directory that is missing or is not the recorded one) and
  `folderNotAtRest`. An entry of the branches view without an open task that is
  not offered has the reason in `closeCheck`, so the agent can decide. The
  worktree is read by one `git status` that writes nothing
  (`worktree.ReadStanding`), which also gives the branch's head when that branch
  is checked out. Tests: `TestBranchesViewClosableSummary`.
- service.R229: The branches view starts with `closable` (`TaskPage.Closable`,
  before `tasks` and `branches`; absent when there is none): the entries one
  accept with close closes whole, so idle entries, which sort last, are not
  missed. In the entries' order, each with a `case` (service.R234) goes in
  whole when its ids fit one accept (100 ids) with those before it:
  `workspaces` names it (`workspaceId`, `name`, `branch`, `case`) with its
  `closeTaskIds`, and the top-level `closeTaskIds` are all of them, for one
  `accept` with `close`. Each other one is in `kept` with `reason`
  `overAcceptBound` and its `next`, as a kept context of service.R214. It is
  judged over every entry, also those the 32 KiB bound leaves out (`omitted`);
  the idle read's bound (100) bounds it, outside `BranchesBytes`. An entry's own
  `closeTaskIds` are for a deliberate close of that workspace, offered or not.
  Read-only: nothing closes on its own, no notice, no ledger step. Tests:
  `TestBranchesViewClosableSummary`, `TestClosableWithinOneAccept`.
- service.R230: In the MCP text of the branches view (mcp.R9: the same
  compact JSON), `closable` comes first and starts with `note`: how many
  finished workspaces can close, "Accept only closable.closeTaskIds with close:
  true, unless you keep a context for a follow-up." and "Closing can delete
  agent conversations. Removing a worktree deletes its ignored files."; with
  `kept`, how many more do not fit one accept. Tests:
  `TestBranchesTextStartsWithClosable`.
- service.R235: The answer to a `delegate` that makes a workspace, a swarm's
  too, has `idleWorkspaces` when the caller has an open context and no open task
  in at least 5 workspaces. The count is exact
  and from the ledger alone (`task.Store.CountIdleWorkspaces`), by the predicate
  of the branches view's idle read, which finds the tasks by context, never by
  the holder's history, and tests each workspace once per holder, however many
  contexts it has. It has 200 ms: a late or failed read says nothing. It
  counts more than what can close: work between two rounds or not merged yet is
  idle too, and a few of those are normal, so it starts at 5, not 3. A repeat,
  a delegate into an existing workspace or context, one to an agent session and
  one to another machine have none. Tests: `TestDelegateCountsIdleWorkspaces`,
  `TestIdleWorkspacesReadTasksByContext`.
- service.R236: All git reads of one branches view share one bound of 5 s, well
  under the socket's 10 s write bound, and at most 8 idle entries are read at
  once, so one slow repository does not use up the time of the others. What git
  did not answer by then is unknown (`headUnknown`, `mergedUnknown`,
  `gitError`), never a guess, and its entry stays. Tests:
  `TestBranchesViewHasOneGitBound`.
- service.R237: `Finished` (`POST /v1/finished`, owner only) gives for each
  named workspace the `case` or the reason (`kept`) of `closeCheck`, for the
  holder of its newest open context, and `since`, its last recorded time;
  `closed` when no open context uses it. Its git reads have the bounds of
  service.R236. `CloseFinished` (`POST /v1/finished/ID/close`, owner only)
  closes one workspace: the same check, then in one ledger transaction all the
  contexts that the check saw, only while they are exactly the workspace's open
  contexts and all settled (`task.Store.CloseIfUnchanged`). Else it closes
  nothing, checks again and says why (`changed` when the check still has a
  case). A commit or a file that comes in the milliseconds between git's answer
  and the ledger is accepted: the branch keeps the commit, and the cleanup
  protects a file (worktree.R3). Tests: `TestFinishedWorkspaces`,
  `TestCloseFinishedWithoutAHolder`, `TestCloseIfUnchanged`, `TestAgentSocketRejectsOwnerOnlyOperations`.

- service.R239: `OpenSessions` names the sessions that are open in a directory,
  for the cleanup that is about to remove it (worktree.R34): every attached
  session and joined client whose directory is that one or lies below it (by file
  identity, `worktree.Holds`), and an open load there without a session yet
  (harness loads); the loads are read first, so one that binds meanwhile is in
  the loads or in the ledger. One that the owner hid on Home counts as any other.
  It counts until it ended or its process is gone, on evidence:
  an idle one, one that ran no turn and one of unknown status count. The owner
  ends the entry of a session that never says so with `cuejack agent forget
  HANDLE --reason TEXT`; a joined client leaves, and a load ends with its process.
  Executors do not count: their contexts keep their workspace. It reads the whole
  ledger, with no cut (`task.Store.OpenSessions`), and observes only the sessions
  in that directory; the cleanup's call first brings the roster up to date.
  `Finished` (service.R237) gives the reason `sessionOpen` for such a worktree,
  with the handles, so its line does not offer it; `CloseFinished` does not ask,
  since the cleanup does. The preview of a close (service.R41) says it too, with
  the sessions as typed data (`cleanupNow.sessions`).
  Whether a card is at rest is another question (status.R40): an idle session
  does not keep the card. Not seen: a session whose directory is not known, or one
  that its harness could not list. Tests: `TestOpenSessionKeepsTheWorktree`,
  `TestOpenLoadBindsDuringTheCheck`, `TestOpenSessionsKeepAWorktreeFromEveryClose`.

## Code map

`internal/service/closable.go` (`closeCheck`, `closableOf`, `Finished`,
`CloseFinished`), called by
`branches.go`, whose `branch` reads what it needs; `worktree.ReadStanding` and
`worktree.OnBranch` (`internal/worktree/standing.go`); `internal/service/opensessions.go`; the note in
`internal/mcp/originator.go` (`closableNote`).
