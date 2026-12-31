# Worktree

## Purpose

Run git for the worktrees of workspaces (task.R49), which one or more
contexts share: resolve the repository and base commit at delegation, create
the worktree before the first executor session starts, and clean it up after
the last context that uses it closes, deleting the workspace's branch when
the base contains it. The ledger (`internal/task`) records the workspace; the
service resolves it and checks one before a context joins it, and the
executor driver creates and cleans it. Git runs as the `git` command with prompts disabled and without the
repository-local variables (`GIT_DIR`, `GIT_WORK_TREE`, …) a daemon might
inherit; nothing here pushes, and only the owner's explicit request forces
a removal (worktree.R10). Directory workspaces (task.R75) use only the
read-only checkout metadata helpers, never creation or cleanup. The
copies of ignored files a new worktree gets (`.worktreeinclude`,
worktree.R15) are in worktree-include.md, its setup script (R17-R20) in
worktree-setup.md, the read-only checkout and commit reads (R5, R7-R9,
R12, R13, R16) in worktree-checkout.md, the deletion of a workspace's
branch at its cleanup (R6, R14, R29, R36) in worktree-branches.md and later
(R30) in worktree-branch-look.md.

## Rules

- worktree.R1: `Resolve` finds the top level of the work tree holding cwd and
  cwd's subdirectory in it. The base is the given branch or commit (the
  service passes the repository's default base when the caller gave none,
  service.R48), or the repository's current branch; a detached HEAD without a given base, a base that
  names no commit, or one starting with `-` is `ErrBase`. Only git's own
  answer is `ErrNotRepo`: exit 128 with stderr that starts "fatal: not a
  git repository" (as R13), never the text elsewhere (a config file's
  path); any other probe failure (a bad config, unsafe ownership, a
  timeout) is `ErrCheck` with git's message. The resolved commit, and the full ref when the base
  names one, are what the workspace records. Tests: `TestResolve`,
  `TestDirectoryHeadFailuresAreUnknown`,
  `TestGitProbeFailureIsNotOutsideGit`.
- worktree.R2: A worktree has an identity, recorded when it is created: its
  admin directory (`<common git dir>/worktrees/<name>`), that directory's
  inode, and the mark, the workspace's id, that `Ensure` writes into the
  directory of the worktree it creates, as the file `cuejack` (git removes
  it with the directory), so a worktree created
  again at the same path is told apart also where a new directory gets the
  removed one's inode (ext4). All three must match (`identityOf`). Only no
  entry of that name is no mark: one that is empty, a link, larger than
  1 KiB or not readable (`readRegular`) is an error, and matches nothing. A worktree recorded before there were
  marks has none, recorded or on disk: path and inode decide, as before. The device number is not part of it: the system assigns it at
  each mount, so a reboot changes it; the recorded path already names the
  volume. The branch checked out is not part of it: an executor may switch
  branches. `Ensure` refuses a planned path with a symbolic link (or a
  non-directory) in any component below the root. An existing worktree at the
  path is reused only when its identity is the recorded one, or, before one
  was recorded, when it has exactly the workspace's mark (a crash between the
  mark and the record). Anything else is an error, stays unchanged and never
  gets a mark, also what a crash or a failed write between git's add and the
  mark leaves: the error, which the failed task's report shows, says that
  the folder is kept and that the owner removes it and tries again. An existing branch of the
  workspace's name is taken only as a failed add of this workspace leaves it
  (R28). A recorded worktree whose directory is gone is `ErrMissing`
  ("worktree directory missing; the registration and branch are kept; owner
  action needed"): nothing recreates it or releases, prunes or re-adds its
  registration. `Check` verifies the same before each new turn and before a
  context joins the workspace (service.R32). Tests: `TestEnsure`,
  `TestIdentityTellsReplacementsApart`, `TestIdentityIsPathInodeAndMark`,
  `TestEnsureTakesOnlyItsMark`, `TestMalformedMarkIsAnError`,
  `TestWorktreeNotMarkedIsNotTaken`, `TestEnsureRefusesWhatIsNotOurs`,
  `TestWorkspaceJoinRefusals`.
- worktree.R3: `Clean` removes nothing that is not the recorded worktree: a
  symbolic link in the path, another identity or no recorded identity keeps
  it, untouched. It keeps the directory and says why when work is at risk:
  uncommitted files (untracked included), or commits reachable from the
  worktree's HEAD that no surviving plain branch holds, such as commits
  made on a detached HEAD. A surviving plain branch is the one notion the
  branch proof uses too (`plainBranch`, worktree.R30): a `refs/heads/…` or
  `refs/remotes/…` ref git lists under exactly that name, not symbolic,
  by its listed value; a remote-tracking default such as `origin/dev`
  counts, the recorded base commit never: it is no ref; that count reads the real commit graph (worktree.R30's
  `realGraph`), so a replace ref or a graft cannot hide a stray commit.
  Commits on a branch are not at risk: removing a worktree
  never removes a branch; only worktree.R6 deletes one. Commits the
  executor itself dropped (rebase, reset, a deleted branch) do not keep the
  worktree. A git operation in progress does (worktree.R33). Otherwise it runs `git worktree remove` without `--force`,
  which refuses by itself if anything changed since the check; a refusal
  keeps the directory with git's reason. A check git cannot run (the
  repository is gone) keeps the directory: the outcome is final, never
  retried in a loop. A directory already gone counts as removed; its
  registration and branch are left as they are. Tests: `TestClean`,
  `TestIdentityTellsReplacementsApart`, `TestWorktreeCleanupKeepsWork`,
  `TestCleanIgnoresReplacedHistoryForStrayCommits`,
  `TestCleanKeepsACommitOnlyTheRecordedBaseNames`,
  `TestCleanCountsEverySurvivingBranch`,
  `TestWorktreeExecutorBranch`.
- worktree.R4: Ignored files are disposable by the repository's own
  declaration, as for `git worktree remove`: they never keep a worktree, so
  build output does not make cleanup useless. Before a removal the top-level
  ignored paths (up to 20) are listed in its detail, which the cleanup event
  and the context view show. Tests: `TestClean`, `TestInclude`.

Creating a worktree runs `git worktree add`, which runs the repository's own
`post-checkout` hook, as any checkout does. This is normal git behaviour
under the same-account trust model (decision, Claude).

- worktree.R10: `Remove` is the owner's forced removal of a kept worktree
  (task.R75): `Clean`'s checks of the path and the recorded identity (a
  symbolic link, another identity or none keeps it, untouched), then `git
  worktree remove --force` whatever work is at risk, which its detail
  lists (`removed by the owner's force, with 1 uncommitted file`). Its
  branch is then deleted only as worktree.R6 says, so commits on it stay;
  commits on no branch go with the worktree (git keeps their objects until
  gc). Tests: `TestRemoveForcesWhatCleanKeeps`,
  `TestOwnerForcesAKeptWorkspace`.

- worktree.R11: `Preview` says what `Clean` would do now and changes
  nothing: the same checks (worktree.R3, R4, R6), but it removes no
  worktree, deletes no branch and runs no ref transaction. A kept outcome
  has `Clean`'s detail. A removal stays conditional on refusals that only
  git's own removal finds (a worktree with submodules): "would be removed
  if git allows it; branch x would be deleted", or the branch's kept
  reason. The branch check skips the workspace's own worktree, which a
  removal would take away first. `AtRisk` marks a worktree kept for its
  work (uncommitted files, commits on no branch), which only `Remove`
  would remove; a check that cannot run keeps it without `AtRisk`. Of a
  directory that is gone it says only that. A removal during it gives a
  torn answer, which its caller drops (service.R41). Work
  done after the preview can change the outcome. A locked worktree (git
  `worktree lock`, a `locked` file in its admin directory) is kept by
  `Clean`, `Remove` and `Preview` alike, without `AtRisk`: git refuses to
  remove it even with one `--force`, and the lock is the owner's to lift.
  Tests: `TestClean` (each case previews, then cleans),
  `TestCancelPreviewLocked`.

- worktree.R23: A failed git command's error, and its description
  (redact.R3), is `git <subcommand> failed (exit <code>)`, `… timed out
  after <d>` (its own bound), `… stopped: its caller ended` (the caller's
  context ended first, its deadline included) or `… did not run:
  <class>`; how it ended is typed in the error, never read back from the
  text. Git's stderr is never in the text, and only a local probe
  (`rev-parse`, `symbolic-ref`) keeps it in the error, to classify
  (`notRepo`) and for R25; no other command's error holds it anywhere: a
  checkout runs hooks and LFS filters, which can print a remote's URL
  with its token or a path, and a local read prints a config file's
  value. So a stored workspace status,
  an include report and a log line keep that form. Tests: `TestResolve`,
  `TestIncludeLookupFailure`, `TestWorktreeAddFailureKeepsNoStderr`,
  `TestGitErrorSaysTheCallerEnded`, `TestFailedAddErrorHoldsNoStderr`.
- worktree.R24: So a failed `git worktree add` reaches the executor's
  log line (`cuejack executor <key>: …`) and the attempt's failure as
  the subcommand and exit code. Test: `TestWorktreeAddFailureKeepsNoStderr`.
- worktree.R25: `GitMessage` gives git's own message of a failed local
  probe (`rev-parse`, `symbolic-ref`; at most 300 bytes), else nothing.
  Only an answer or a view uses it: `ErrCheck`'s refusal, so the caller
  can fix the repository (service.R53), and a branch view's unknown head.
  Test: `TestResolve`.
- worktree.R26: An `Outcome` that keeps the worktree says why as typed
  data, `Kept`: `files` (uncommitted, untracked included) and
  `strayCommits` (on no branch and not in the base) and `operation`
  (worktree.R33) for work at risk, or
  a `refusal`: `path` (not a plain directory below the root),
  `unrecorded`, `identity` (another worktree), `locked`, `unchecked` (git
  could not check), `git` (git refused the removal), `cut` (the
  removal was ended before it finished, R32) or `session` (worktree.R34), which
  can stand beside work at risk. `AtRisk` is work
  with no refusal. `Detail` keeps its text for logs and the ledger; no
  reader parses it. The owner's workspace read carries it from a fresh
  `Preview` (service.R41). Tests: `TestKeptReasonIsTyped`,
  `TestOwnerForcesAKeptWorkspace`.
- worktree.R27: The git commands that change a repository's worktrees
  and branches run one at a time per repository: `Ensure`'s branch check
  and `git worktree add`, and a cleanup's `git worktree remove` and
  branch delete. Git does not support them side by side: an add fails
  when another workspace's removal deletes the then empty
  `<common>/worktrees`, and a delete fails on `packed-refs.lock` while an
  add's checkout holds it (the branch is then kept with a wrong reason).
  The lock's key is git's own answer (`rev-parse --git-common-dir`,
  realpath), so a linked checkout, a symlink and a main checkout made
  with `--separate-git-dir` share it. Every git command of this package
  runs in its own process group (`procrun.RunGroup`): at its timeout or
  its caller's end the group, hooks included, is killed and reading its
  output shares that bound; after the reap what is left of the group is
  killed too, so a hook's background job ends with git. So the lock is
  released only when nothing of the command can still write. Reads
  (`Preview`, `Check`, probes) do not take it, and a waiting caller ends
  with its context. Accepted, not built: the lock is in the daemon's
  process. After a daemon killed with SIGKILL, an orphan git child of
  the old daemon can overlap the new daemon's first worktree write in
  that repository; the user then sees the same failure as before this
  rule ("the worktree cannot be used: git worktree failed (exit N)").
  Tests: `TestWorktreeChangesOfOneRepositoryWait`,
  `TestWorktreeLockIsTheRepositorys`, `TestWorktreeLockEndsWithTheHook`,
  `TestIncludeLookupFailure`, `TestRunGroupKillsItsGroupOnEveryEnd`.

- worktree.R28: A failed `git worktree add -b` can leave the branch it
  created; nothing deletes it. The workspace's plan, recorded in the
  ledger at delegation when no branch of its name existed (service.R32, R47),
  says that it creates that branch at its commit. So, under the
  repository's lock (R27), `Ensure` first reads the branch exactly: a
  symbolic ref (`symbolic-ref -q`, which sees a dangling one), then the
  exact ref (`show-ref --verify`). Absent (git's own exit 1), it adds
  with `-b`. A plain branch at the plan's commit that no worktree has
  checked out (git's listing) is what a failed add leaves: the worktree
  is added on it, and git itself refuses a checkout made since. Anything
  else is a `*BranchError` with a typed `Reason`: `moved`,
  `checkedOut`, `symbolic` or `unchecked` (git could not read it, its
  caller's end included: unknown, never absent), and nothing is changed.
  Accepted: a plain branch of the name made by another program at the
  plan's commit and checked out nowhere is taken too; it holds nothing
  that can be lost. Tests: `TestFailedAddLeavesItsBranchForTheNextTry`,
  `TestEnsureRefusesABranchItDidNotLeave`,
  `TestEnsureCanceledInTheProbeChangesNothing`,
  `TestEnsureRefusesWhatIsNotOurs`.

- worktree.R32: `git worktree remove` has a bound of its own, 5 minutes
  as for an add: it deletes the whole tree, ignored files included
  (`node_modules`, build output), in time that grows with the tree and
  the machine's load (a short bound leaves a half-deleted worktree). Git
  deletes the tree before its registration, so a removal ended by its bound,
  its caller's end or a signal can leave part of the tree: it is kept with the
  refusal `cut`, whose detail says the directory may be partly deleted and
  names the next step, the owner's forced close (`cuejack workspace close
  --force`, task.R75, R10). Nothing forces or retries it on its own: to a
  later `Clean` the deletions are work. A removal git refuses by itself stays
  `git`. Test: `TestCutRemovalIsKept`.

## Code map

- `internal/worktree/worktree.go`: base resolution, idempotent creation, cleanup checks and their preview, branch and repository names, the repository key.
