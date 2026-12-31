# Worktree: the workspace's branch

## Purpose

What becomes of a workspace's branch once its worktree is removed: the
cleanup deletes it when the base holds every commit of it (R6, R14), and
records it when it is kept for commits the base lacks, so that a later
look deletes it once they are merged (R29; the look, R30, is in
worktree-branch-look.md). Part of the worktree
module; its purpose, other rules and code map are in worktree.md.

## Rules

- worktree.R6: After a removal, `Clean` deletes the workspace's branch
  (`cuejack/<name>`, or the one its creator named) only when every line
  of R30's allow-list holds, so a branch with no commits of its own is
  deleted when a base branch holds its tip. It never uses `git branch -d`
  (which compares with the main checkout's HEAD). One `git update-ref
  --stdin` transaction verifies each proof ref by name and OID and
  deletes the branch at the agreed tip with `option no-deref`; if one of these
  refs changed, git refuses and the branch is kept. What another program does
  at that moment and git does not see is worktree.R30's residual. The module
  needs git 2.31. A later branch given the same name is deleted only when its
  commits are in a verified base. The removal's detail says what happened: `removed; branch cuejack/x
  deleted`, `... kept: 3 commits not in main`, `... kept: it or the base
  changed during cleanup`, `... kept: it is a symbolic ref`, `... kept:
  could not check: git rev-list failed (exit 128)`, or `... already
  gone` (git's own answer that the exact ref is absent), and the
  allow-list's reasons (R30). A kept worktree keeps its branch. Decision:
  "Closing a context deletes its merged branch". Tests: `TestClean`,
  `TestCleanBranch`, `TestWorktreeLifecycle`, `TestWorktreeExecutorBranch`.

- worktree.R14: `Plan.DefaultBase` is the repository's default base
  (task.R88) as its setter named it; the caller reads the ledger
  (service.R51, executor.R8), never this package. When the base ref
  leaves commits of the branch out, `deleteBranch` also counts the
  default base, as R30's P-B1 accepts it: a branch git itself resolves
  the name to (a short `dev` or `origin/dev` counts as `refs/heads/dev`
  or `refs/remotes/origin/dev` only when git's own resolution gives that
  ref). A commit hex, a tag, a root ref (`ORIG_HEAD`), `HEAD`, a symbolic
  ref, an expression (`HEAD~2`) or the branch itself counts nothing. The
  detail names the ref that proved the merge (`deleted: merged into
  origin/dev`, a preview's `would be deleted: merged into origin/dev`); a
  kept branch names the counted ones (`kept: 21 commits not in feature or
  origin/dev`); the base keeps its old name (`refs/remotes/origin/x`
  stays full). Nothing fetches: a remote-tracking default base counts at
  its local tip, so a stale one keeps the branch (but R36's limit).
  The base ref's upstream does not count. Tests: `TestCleanDefaultBase`,
  `TestWorktreeBranchMergedIntoDefaultBase`.

- worktree.R36: `DefaultBranch` is the default base of a repository without a
  recorded one (service.R51): the branch that `refs/remotes/origin/HEAD` names,
  else the branch checked out at the workspace's repository path. Of the local
  branch and origin's it is the one that has the other's commits; when they went
  apart, the local one. Git's failure gives none: it proves nothing, so
  the branch is kept. Accepted limit: a remote default branch that was rewound by force counts at its
  old local tip until the next fetch, so it can prove a merge that the remote no longer has. Test: `TestDefaultBranch`.

- worktree.R29: After a removal (`Clean`, `Remove`) `Outcome.Branch`
  (`KeptBranch`) is the branch's tip, with the repository Clean acted in
  as it saw it under the repository's lock (its key, the realpath of the
  common directory, and that directory's inode, R2), when R6 kept it
  in a state that can become plain by itself (an `Again` end of R30's
  table, or a check git could not run once the tip was read): a later
  look decides it (R30; the ledger records it, task.R238). It is zero
  when the repository's identity cannot be read (no look then), when the
  branch was deleted, in a for-good end of the table, and in a
  `Preview`.
  The close's proof and the later look's are one function
  (`deleteBranch`), so they count the same refs. Test:
  `TestCleanRecordsTheKeptBranchTip`.

## Branches left before R29

A branch that an older Cuejack kept can have no recorded tip,
and no look deletes it. The owner deletes the merged ones once, in the
repository's main checkout:

    git for-each-ref --merged HEAD --format='%(refname:short)' 'refs/heads/cuejack/' | xargs -n1 git branch -d

- Run it on the branch that holds the work (`main`, or `dev` where work
  lands there): `--merged HEAD` and `git branch -d` both compare with it.
- Run it while no workspace of that repository is pending (delegated,
  its worktree not created yet): such a branch is at its base commit, so
  it counts as merged and would be deleted. `git branch -d` refuses a
  branch checked out in any worktree, so open workspaces keep theirs.
- Branches with commits the base lacks (studies, abandoned work, squash
  merges) are left; delete them by hand when they are no longer needed.
- The same command is the way for a branch R30 keeps for good (a
  collision, a non-ASCII name, a base that is no branch).

## Code map

- `internal/worktree/worktree.go`: `deleteBranch` (the allow-list), `refList`, `lookup`, `proofRef`, `plainName`, `LookAgain`, `graph` (`realGraph`), `repositoryID`.
