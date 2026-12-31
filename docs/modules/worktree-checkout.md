# Worktree: checkout reads

## Purpose

Read what a checkout and a repository hold without changing them: the
repository key, names, the checkout that holds a directory, branch and
directory heads, commit checks and proof that a workspace vanished. The
status snapshot, the branches view, report checks and directory
workspaces use them; none creates or cleans a worktree. Part of the
worktree module; its purpose, other rules and code map are in
worktree.md.

## Rules

- worktree.R5: `Repository` is the roster's repository key of a directory
  (roster.R4): the git common dir (`rev-parse --git-common-dir`, absolute and
  resolved), which a main checkout, its linked worktrees and the context
  worktrees share, or the directory's realpath outside git. Test:
  `TestRepositoryKey`.
- worktree.R7: `BranchExists` tells whether a repository has a local branch,
  so a new workspace never takes a name whose branch exists (service.R32).
  `RepoName` is the directory name of a repository's main checkout (the
  parent of a `.git` common dir, or a bare repository's directory without
  `.git`), the same from any linked worktree: workspaces live under
  `<root>/<repository>/<name>`. `CheckBranch` asks git whether a name the
  creator gave is a valid new branch name (`check-ref-format --branch`).
  Tests: `TestWorkspaceNames`, `TestWorktreeLifecycle`,
  `TestRemoveForcesWhatCleanKeeps`.

- worktree.R8: `Checkout` names the checkout that holds a directory, for
  the status snapshot's local workspaces (status.R2), with git's answer,
  so status and delegate (`Resolve`) agree: the
  nearest directory at or above it with a `.git` entry that git takes, and the branch its
  HEAD names (a linked worktree's through its `gitdir` file), or the first
  12 hex of a detached HEAD; outside git the directory itself and no
  branch; `missing` when the directory does not exist. `IsMainCheckout`
  reads the exact directory's `.git` entry and compares its admin
  directory's file identity (`os.SameFile`) with the repository common-dir key. Main checkouts point directly to
  that key; linked worktrees point to a separate admin path. This handles
  separate git directories, submodules and symlinks without running git.
  Missing, unreadable or malformed metadata is not proof of a main checkout.
  `IsGitDir` stats a key for `HEAD`, `objects` and `refs` (status.R15).
  `IsGitCheckout` reads the checkout's admin directory and optional
  `commondir`, then checks that layout for positive current Git evidence;
  it supports ordinary, linked, separate and submodule checkouts without
  a Git process or dependence on the saved roster key.
  Checkout decides alone only in the plain case, since a snapshot calls
  it for every directory it shows (a git read cost 12-14 ms at load 20, and
  status builds a snapshot for every reader on every revision): no
  `GIT_CEILING_DIRECTORIES` in the environment (the daemon normally has
  none) and the nearest `.git` entry plainly ours: it, its checkout and its
  git directory owned by this user, not root, on the directory's file
  system. Otherwise git decides, through one git read bounded by the
  caller's context (a status snapshot's 3 s): a ceiling (git reads its entries, their
  spelling and the physical directory its own way; Checkout does not copy
  it), a candidate owned by another user (git's ownership check, which
  `safe.directory` in git's configuration relaxes; under root git compares
  with `SUDO_UID`), one on another file system. With no `.git` entry at or
  above the directory it is outside git without asking. When that read
  fails, is refused ("dubious ownership"), gives no top or does not end in
  time, the answer is unknown (`ErrCheck`): the top is the directory with
  the `.git` entry with no branch, as for a `.git` entry that cannot be
  read, and status gives it no Git evidence (status.R15) and no
  main-checkout mark. Git walks the resolved path, and so does a
  snapshot: `Checkouts.Observe` resolves a path once and runs Checkout on
  the physical path, one observation per physical path, unknown
  included, with the physical top and the path's place under it;
  `Spelled` names the top as the caller spells it (an ancestor that is
  the top by file identity) and `InMain` gives the place in the main
  checkout. In TestIsMainCheckout git stays available; root (git
  decides) is asserted apart, and the no-git-process check is
  TestCheckoutLeavesOwnershipToGit's, for a non-root owner only.
  Tests: `TestCheckout`, `TestIsMainCheckout`,
  `TestReviewerSeparateGitDirMain`, `TestReviewerDirectoryInGitRepository`,
  `TestStrayRepositoryAboveCeilingOneAnswer`,
  `TestCheckoutLeavesOwnershipToGit`,
  `TestStrayRepositoryStatusAndDelegateAgree`.

- worktree.R9: `Vanished(repo, adminDir, path, branch)` needs positive
  proof: the directory does not exist, and the reference store of the
  repository that owns the branch is found and readable (a `HEAD` file and
  a `refs` directory, no `reftable`) and holds the branch neither as a
  loose ref nor in `packed-refs`. That repository's common dir is the
  parent of the recorded admin directory's `worktrees` directory, so it is
  found after the checkout the work was delegated from is removed; without
  an admin directory it is the common dir of `repo` (`.git`, or a linked
  checkout's `commondir`). A missing repository, common dir or source
  checkout is not proof: a moved repository or a removed linked checkout
  may still hold the branch. It reads files only, never git, so a status
  read can call it. Whenever it cannot tell it is false and the workspace
  stays kept. Tests: `TestVanished`, `TestVanishedMovedRepository`,
  `TestVanishedRemovedSourceCheckout`.

- worktree.R12: `Head` reads the commit a local branch points at
  (`git rev-parse --verify refs/heads/<branch>^{commit}`) with a 5 second
  bound, since a listing reads one per branch. An error is unknown, never
  a head. Test: `TestBranchesViewFollowsTypedReports`.

- worktree.R13: `DirectoryHead` reads a directory workspace's checkout
  now, for the branches view and the delegate result (service.R50): HEAD's
  commit and the branch HEAD names. Only git's own answers classify:
  `ErrNotRepo` (the caller shows nothing) needs an existing directory and
  git saying it is not in a work tree (`--is-inside-work-tree` false, or
  exit 128 with stderr that starts "fatal: not a git repository"); a detached HEAD (`""` branch) needs
  `symbolic-ref -q`'s exit 1. Every other failure (a missing directory,
  another exit, a timeout of `Head`'s 5 seconds) is an error with its
  reason: unknown, never a head. Git errors keep their exit code (-1 when
  git did not exit by itself). Tests: `TestDirectoryHead`,
  `TestDirectoryHeadFailuresAreUnknown`.

- worktree.R16: `IsCommit` (`rev-parse --verify --quiet <sha>^{commit}`,
  yes only when the commit it resolves to is the sha itself: `^{commit}`
  peels an annotated tag) and `InHistory` (`merge-base --is-ancestor`,
  which peels too, so callers ask `IsCommit` first) answer yes (exit 0) or no
  (git's own exit 1) for the report head checks (mcp.R47, service.R52);
  any other failure (outside git, a commit git lacks for `InHistory`, a
  timeout of `Head`'s 5 seconds) is an error: unknown, never an answer.
  Tests: `TestIsCommitAndInHistory`, `TestTagObjectIsNotABranchCommit`.
- worktree.R31: `Leftovers` scans worktree directories
  (`<root>/<repository>`) for entries no workspace record names, and
  states facts only: it removes nothing and offers no command. One filesystem identity (device and inode) decides
  which record names an entry, which spellings are one directory (scanned
  once, with the repositories of every spelling) and which entry git
  lists as a worktree, so a record written through a link or in another
  case still names its entry. A directory is opened without
  following a link at its last component, with `O_DIRECTORY` and
  `O_NONBLOCK` (each keeps a FIFO from blocking), and must be a
  directory; other entries are only `lstat`ed: a link is a `symlink`,
  never followed. Each entry has its kind, its size (a walk of
  directories opened the same way, read in batches of 128, at most 20000
  files and 2 s; a lower bound says why), its newest change and three
  facts, each `yes`, `no` or `unknown` with why: `worktree` (from `git
  worktree list --porcelain -z`, parsed by NUL; a failed, cut or malformed
  listing is unknown, never no), then for a worktree its branch,
  `detached`, `locked`, `merged` (`merge-base --is-ancestor` on the real
  graph against the given base; no base is unknown) and `clean`. `clean`
  is `git status --porcelain -z` with optional locks off
  (`GIT_OPTIONAL_LOCKS=0`: no index refresh write): yes needs exit 0, no
  output and nothing on stderr (git warns there about a directory it
  could not read); listed changes are no; else unknown. Bounds:
  400 names a directory read in batches, 100 entries, 256 KiB of each git
  stream (more is a cut), and one 8 s deadline for the whole scan, git
  included; a bound reached is said in the scan's cut, also with no entry.
  An unreadable directory or entry is shown as unreadable, never as
  absent; a directory that does not exist has none. Tests:
  `TestLeftoversSayWhatIsThere`, `TestLeftoversOneIdentity`,
  `TestLeftoversFollowAndBlockNothing`, `TestLeftoversUnreadableIsShown`,
  `TestLeftoversStatusReadsOnly`, `TestLeftoversMembershipIsTyped`,
  `TestLeftoversSayEveryCut`.

- worktree.R33: A git operation in progress keeps the worktree (worktree.R3),
  as work at risk (`Kept.operation`, such as "a merge"): a merge, rebase, am,
  cherry-pick, revert or bisect, or its autostash. `git status` shows none of
  it, no ref holds it, and it goes with the worktree's admin directory. The
  check looks there for the entries git keeps during an operation
  (`operation`); an entry it cannot read keeps the worktree too. The cleanup
  makes it last, right before the removal, and holds the repository's lock
  (worktree.R27) from its first check, so no wait comes between; its preview and
  the offer (service.R234) share it; the owner's force removes the worktree with
  it. Accepted: a git process that starts by itself during the removal, since
  the lock holds only Cuejack's own. Accepted too: a file marked assume-unchanged or
  skip-worktree reads as unchanged, as git's own `worktree remove` reads it:
  who sets the flag asks for that. Tests: `TestCleanKeepsAnOperationInProgress`,
  `TestCleanChecksAfterItsWaitForTheLock`,
  `TestWorktreeCleanupKeepsWork`.

- worktree.R34: Someone's open terminal does not lose its folder: `Clean` and
  `Remove` ask, under the lock and right before the removal (only worktree.R33's
  quick check comes after it), which sessions are open in the worktree
  (`Plan.Sessions`, service.R239). Any one keeps it as `kept`, "a session is open
  in it: HANDLES" (`Kept.refusal` `session`), the owner's force too, and a question
  that fails keeps it (`unchecked`). So every close is covered in one place: the
  owner's, an agent's and the automatic one. `Preview` asks the same. As for any
  other reason, nothing tries again when the session ends: the owner's forced close
  removes it then. Accepted: a session that starts there during the removal, and one whose directory
  is named through a symbolic link outside the worktree and is itself gone. Tests:
  `TestOpenSessionKeepsTheWorktree`, `TestOpenSessionsKeepAWorktreeFromEveryClose`.
- worktree.R35: `Unsaved` looks through a folder of worktrees on the disk alone and
  names each with files that git does not keep (changed, new and ignored ones,
  submodules shown whatever the repository's settings say) or a HEAD that no branch
  holds, and each entry that git cannot read. It has 2 minutes; a cut look says so. It
  is help for a person (cli.R142), never proof. Test: `TestUnsaved`.

## Code map

- `internal/worktree/worktree.go` (worktree.md): `Repository`,
  `BranchExists`, `RepoName`, `CheckBranch`,
  `IsMainCheckout`, `IsGitDir`, `IsGitCheckout`, `Vanished`, `Head`,
  `DirectoryHead`, `IsCommit`, `InHistory`.
- `internal/worktree/checkout.go`: `Checkout`, git's discovery rules it
  keeps or leaves to git (worktree.R8);
  `Holds`.
- `internal/worktree/leftovers.go`: `Leftovers` (worktree.R31).
- `internal/worktree/unsaved.go`: `Unsaved`.
- `internal/worktree/standing.go`: `ReadStanding`, `OnBranch` (service.R234).
