# Task ledger: workspaces

## Purpose

The ledger's workspaces: the record, how contexts join and share one, how
one is created on its own and closed, and its cleanup state. Part of the
task module; its purpose, other rules and code map are in task.md.

## Rules

- task.R49: A workspace is its own record (`workspaces`: id `wsp_…`, kind,
  name, title, repository, subdirectory, base and its commit, branch, root,
  path, state, identity, creator, detail) and a context names it
  (`contexts.workspace_id`). A new context's new workspace is recorded
  with the delegation (service.R20): a worktree `pending` until its
  first session creates it, a directory `ready` at once. Its name (a
  slug, service.R32) names a worktree's directory
  `<root>/<repository>/<name>` and branch `cuejack/<name>` unless the
  creator named one; the cwd is the path plus the subdirectory. A live
  workspace's name (neither `removed` nor `closed`) or a live worktree's
  path is `ErrNameTaken` (a conflict); directory workspaces may share a
  directory. A repeat by key, or keyless in the window (task.R42), names
  the same workspace: the digest holds `name` and `workspace` as given.
  A continued context must match a given `worktree` (true: its workspace
  is a worktree), base or workspace (id, name or title); base needs the
  worktree on, and `workspace` takes neither. Ready records a worktree's
  identity (worktree.R2), which never changes, and what its
  `.worktreeinclude` copied and skipped (`include`, also in the
  `worktree.created` event; worktree.R15) and its setup as it starts
  (task.R97); an unusable worktree's reason is its detail. Tests:
  `TestWorktreeRecordedWithContext`, `TestWorktreeLifecycle`,
  `TestWorktreeInclude`,
  `TestWorktreeIdempotentDelegate`, `TestDirectoryWorkspace`.
- task.R60: Several contexts may work in one workspace. A new context joins
  one (`Join`, resolved by the service) when it is `pending` (its first
  session to start creates it, one session at a time: the others find the
  identity it recorded, executor.R16), `ready`, or a `kept` worktree with an
  identity, which makes it `ready` again with no detail; `cleaning`,
  `removed` and `closed` are conflicts, and its session's cwd is the
  workspace's path plus its subdirectory. An originator may use a workspace
  when it currently holds a context that used it (the context's role
  holder, open or closed; after a claim, the new holder, not the former
  one), or no context has used it yet and it created it or the owner did
  (task.R75); the owner any; for any other it does not exist (`not_found`).
  No membership history is kept: a former holder is refused. A context's
  view lists the other open contexts using its workspace. A workspace is
  cleaned up only when at least one context used it, every context using it
  is closed with its session closed: the driver claims it (`cleaning`, refused while a
  context is open) before anything else, so no context joins it
  afterwards. The claim returns, in its transaction, the sessions of every
  context that ever used it: the complete set. A claim stays until the
  outcome is recorded once (`removed`, `kept` with why, or `closed` for a
  directory, which nothing removes) on the latest task of each context that
  used it; claiming again returns the sessions again. Tests:
  `TestWorkspaceShared`, `TestWorktreeRecordedWithContext`,
  `TestWorkspaceJoinFollowsTheHolder`, `TestOwnerForcesAKeptWorktree`,
  `TestOwnerCreatedWorkspaceIsForAnyAgent`,
  `TestWorkspaceSharedByReviewer`.
- task.R64: `RecordVanished` records as `removed` each `kept` workspace
  that a given check proves removed outside Cuejack (worktree.R9), with
  detail "removed outside Cuejack: its directory and branch no longer
  exist" on the latest task of each context that used it. The move is
  conditional on `kept`, so a workspace joined meanwhile stays `ready`. It
  records what it finds and removes nothing; its name and path are free
  again. Callers: the driver at start and in each pass with a cleanup to
  run (executor.R16), and each status snapshot (status.R9). A cleanup of a
  workspace whose directory is gone records it removed (worktree.R3). Tests:
  `TestKeptWorkspaceRemovedOutsideCuejack`,
  `TestStatusRecordsVanishedWorkspaces`.
- task.R238: `workspaces` keeps the branch a cleanup kept for a later look
  (`KeptBranch`, worktree.R29): `branch_tip`, `branch_repository` (the
  repository key, worktree.Repository, whose default base the look reads)
  and `branch_repository_inode` (its common directory's inode, which the
  look compares, worktree.R30, task.R261), all set or all empty, only on a
  `removed` worktree (CHECK), with a partial index of the rows that wait.
  `WorkspaceCleaned` takes it with a removal in the same transaction as
  the state; a repeat after the cleanup was recorded changes nothing, so
  it never records a branch again. `BranchLooks` reads the rows that wait,
  of one repository or of all, the newest `MaxBranchLooks` (64) first.
  `BranchLooked` ends the wait only while it is still at the tip given: a
  deleted branch appends "; then <note>" to the detail and adds
  `worktree.branch.deleted` to the latest task of each context that used
  the workspace; any other end (gone, moved, symbolic, checked out) only
  ends the wait. Not in any owner or agent view. Tests:
  `TestKeptBranchWaitsForALook`, `TestBranchLooksAreBounded`.
- task.R261: The two recorded identities (worktree.R2) are inodes,
  `admin_inode` and `branch_repository_inode`, 0 for none (CHECKs: a ready
  worktree has one; a kept branch has one). The device number is not
  recorded: it changes when the volume is mounted again. An inode is
  stored as its 64 bits in the signed INTEGER. Test:
  `TestLargeInodesAreKept`. A worktree's mark (worktree.R2) is beside its
  inode, `admin_mark` (ledger step 129), `''` for one recorded before. Test:
  `TestAdminMarkStep`.
- task.R75: A workspace is an object of its own (decision "Workspaces are
  first-class"). `CreateWorkspace` records one before any context works in
  it, from the service's plan, with its creator (an originator; `""` for
  the owner without one) and the request's key and digest (name, branch,
  base, cwd, worktree as given): a repeat by key returns it, other content
  with the key is a conflict, and a keyless repeat within the window is
  deduplicated. The driver never cleans up a workspace no context used.
  `Workspaces` lists, newest first and at most 200, those the caller may
  use (task.R60), live ones or with `all` every one, each with its open
  contexts and how many contexts used it. `FindWorkspace` takes an id, a
  live workspace's name, or the title of exactly one live workspace the
  caller may use (more is `ErrAmbiguous`, invalid). `CloseWorkspace`:
  - removed or closed: returned as it is;
  - an open context uses it: `ErrWorkspaceInUse`;
  - no context used it: `closed` at once, nothing was created; an agent
    closes only one it created (the owner's: `ErrDenied`);
  - contexts used it, all closed: it closes with them as above; a `kept`
    one stays (`ErrWorkspaceKept`) unless the owner forces its removal
    (`force`, which needs a recorded identity, else `ErrNoWorktree`): the
    driver then claims it and removes it with its work (worktree.R10).
    Recording the outcome ends the force; joining a kept one clears it.
    The claim (`WorkspaceCleaning`) returns the workspace as its
    transaction left it, and only that decides the cleanup: a force a late
    join cleared after the listing removes nothing.

  Only the owner forces (`ErrDenied`). Tests:
  `TestWorkspaceCreatedBeforeItsAgents`,
  `TestOwnerCreatedWorkspaceIsForAnyAgent`,
  `TestWorkspaceDisplayNameAmbiguous`, `TestOwnerForcesAKeptWorktree`,
  `TestDirectoryWorkspace`, `TestLateJoinCancelsAForcedRemoval`,
  `TestCreateThenDelegateWorkerAndReviewer`,
  `TestOwnerForcesAKeptWorkspace`, `TestStatusShowsTheMachine`,
  `TestWorkspaceIdleNeedsAWorkspace`,
  `TestWorktreeOptionsFailExplicitly`.
- task.R76: A delegation's `name` is the agent's (task's) name: the task's
  title when no `title` is given. It has the title's rule with 80
  characters (`CheckLabel`, task.R63), one line counted as characters, checked for new work only
  (also beside a title), after the key lookup; before it only a bound of
  320 bytes applies, which every name from before admits. It is the
  executor's task name (roster). It no
  longer ties the request to a worktree: it goes with `workspace`, with
  `worktree` false and on a continuation. Its digest field is unchanged, so
  a retry of a request from before (when `name` named the workspace) with
  the same key returns its task. Tests: `TestDelegateNameIsTheTaskName`,
  `TestAgentNameIsCountedInCharacters`,
  `TestWorktreeOptionsFailExplicitly`.

- task.R88: `repo_bases` keeps a repository's default base (service.R48)
  by repository key (worktree.R5), with the ref, the originator that set
  it (`set_by`) and when. A delegation sets it in its own transaction with
  `DefaultBase` (in the digest) and the key the service resolved
  (`DefaultRepository`, not digested): only with a valid `Base` (at most
  256 bytes, no leading `-`, no control characters) and a new worktree
  plan, never for a peer task, a continued context, a joined workspace or
  `worktree` false (`ErrInvalid`); a repeat finds its task first and sets
  nothing again. It replaces the repository's earlier default.
  `ClearRepoBase` deletes one (`ErrNotFound` when none); `RepoBases` lists
  them by repository. Test: `TestRepoBaseSetWithDelegation`.

- task.R97: A workspace row records its setup (worktree.R17): `setup`
  (`""` when nothing ran: a directory, a worktree from before, one found
  instead of created; `none`, no script; `running`, `ok`, `failed`,
  `timed_out`, `stopped`, `interrupted`), `setup_detail` (the exit code,
  or why it did not run or stopped), `setup_millis`, `setup_log` (its log
  file) and `setup_tail` (the log's last lines when it did not succeed);
  and `setup_source` (`commit`, `main_checkout`, worktree.R21; `""` with
  no script; any other value is `ErrInvalid`): Ready records it, an
  outcome keeps it. Every write cuts the detail to 1024 characters and the
  tail to 4096 (`SetupDetailMax`, `SetupTailMax`) on a rune boundary with
  an ellipsis, so a long diagnostic never fails the write. Ready records
  the setup as it starts, in one transaction with the identity and include
  (`none`, `running`, `failed` with the reason it cannot run, or `""`;
  else `ErrInvalid`); `worktree.created` adds `; setup running` or the
  failure after the include (`none` adds nothing). `WorkspaceSetupDone`
  records the outcome only while `running` (a second one changes nothing),
  with a `worktree.setup` event on the latest task of each context that
  uses the workspace. `Setup.Summary` is its one line in task, context and
  workspace views and the MCP task view (`setup`): `none`, `running`, `ok
  in 12.3s`, `failed: exit 2 after 3.2s; log <path>`, `timed out after
  15m0s; log <path>`, `stopped: <why>; log <path>`, `interrupted: <why>;
  log <path>`, with `; from the commit` or `; from the main checkout`
  before the log. Only a context's first turn (no attempt of its sessions
  yet) has it in its framing (`Framing.Setup`), when a script was found;
  later turns, `""` and `none` have none. Tests:
  `TestWorkspaceSetupRecorded`, `TestWorktreeSetup`,
  `TestWorkspaceSetupDetailIsBounded`,
  `TestWorktreeSetupFromMainCheckout`, `TestWorktreeSetupStartFailure`.
- task.R98: `RunningSetups` lists the workspaces whose setup is `running`,
  whose outcome the driver waits for at its start: their supervisors may
  still run them (executor.R20).
  `SetupWanted` tells whether a task of any context of the workspace has
  not ended and has no cancel request; a setup no task wants is stopped.
  `WorkspaceSetupHeld` sets a running setup's detail to why it cannot be
  settled: its supervisor is gone and the script's group still runs
  (executor.R20), with a `worktree.setup.held` event when it
  changes; `Summary` then reads `running: <why>`. Tests:
  `TestWorkspaceSetupRecorded`, `TestWorktreeSetupCanceled`,
  `TestWorktreeSetupSupervisorKilled`.
- task.R249: `WorktreeRecords` lists the repository, root and path of
  every worktree workspace record, in any state, newest first, at most
  `MaxWorktreeRecords` (5000), with `more` when older ones are left
  out: the leftover scan needs every recorded path (worktree.R31,
  service.R222). Tests: `TestUntrackedEntriesAreShown`,
  `TestUntrackedScansRepositoryDirectories`.

## Code map

`internal/task/workspaces.go` (the record, joins, cleanup states),
`internal/task/workspace_objects.go` (create, list, close),
`internal/task/leftovers.go` (task.R249).
