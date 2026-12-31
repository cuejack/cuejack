# Service: workspaces

## Purpose

Client operations on workspaces: resolving a new one (for `delegate` and
`workspace create` alike), joining one, and creating, listing, reading and
closing one on its own, with their role checks and errors. It runs only
short git probes; the executor driver creates and removes worktrees. Part
of the service module; its purpose, other rules and code map are in
service.md.

What closing a context does to its workspace (service.R41, R51, R140,
R189) is service-workspaces-cleanup.md.

## Rules

- service.R20: A new context gets a new workspace unless it joins one
  (`workspace`, service.R32), through `workspace create`'s code path
  (service.R38): a git worktree by default (repository and base resolved at
  cwd, service.R48), or with `worktree` false a directory workspace, cwd
  itself; it is named (service.R32) and planned in the ledger (task.R49).
  The root is the profile's `worktreeRoot` or `<state>/worktrees`. Outside a
  repository see service.R53. An unknown base, a detached HEAD without a
  base, or a base with `worktree` false is `invalid_argument`, never a run
  without a worktree. A continued context resolves nothing. Task and context
  views carry the `workspace` (id, kind, name, title, path, branch, base,
  base commit, state, cleanup detail); a context's also lists the other open
  contexts that use it (`usedBy`). Tests:
  `TestWorktreeOptionsFailExplicitly`, `TestWorktreeLifecycle`,
  `TestWorkspaceSharedByReviewer`,
  `TestDirectoryWorkspaceClosesAndRemovesNothing`.
- service.R32: A workspace's title (display name) is one line of at most
  160 characters, a task title's rule (task.R63); a delegation that creates one gives it the task's `title`,
  else its `name` (task.R76). Its name (ASCII slug) is `name` normalized
  (lowercase ASCII letters and digits, other runs one hyphen, none at either
  end, at most 48 characters cut at a hyphen), else the title's, else the
  brief's first words (at most five, 32 characters), and `ws-` and the first
  8 hex of its id when none has an ASCII letter or digit. The first of name,
  name-2, …, name-100, then `ws-<id>`, that no live workspace has and, for a
  worktree, whose branch and directory do not exist is taken, so nothing
  existing is taken over; a creation race tries the next. `workspace` (an
  id, a name, or the title of exactly one, else `invalid_argument` asking
  for the id) joins a workspace instead; with `base` or `worktree` false it
  is `invalid_argument`. The caller must be able to use it (task.R60; else
  `not_found`; the owner: any), and it must be pending, ready or kept (else
  `conflict`, also for a kept one never created); a worktree's directory
  must still be its worktree (worktree.R2; `conflict` naming why), a
  directory workspace's must exist, and it must be in cwd's repository (the
  same repository key, worktree.R5; `invalid_argument`). Tests:
  `TestWorkspaceNames`, `TestFreeNameRetriesFromTheStem`,
  `TestWorkspaceJoinRefusals`, `TestWorkspaceSharedByReviewer`,
  `TestAgentWorkspaceOperations`.
- service.R38: `workspace create` (agent and owner; the creator is the
  caller's originator, or the owner's own without one) takes `name` (the
  title, required), `cwd` (an existing absolute directory), `branch` (a new
  git branch: ASCII letters, digits and `/._-`, accepted by `git
  check-ref-format --branch`; one that exists is `conflict`; default
  `cuejack/<name>`), `base` and `worktree`, and resolves the workspace as
  `delegate` does (service.R20, R32). It returns the workspace (a worktree
  `pending` until its first session starts), the key and `deduplicated`; a
  key matches before any git probe (service.R15). `workspace list` lists
  what the caller may use (task.R75; `all` adds removed and closed ones),
  `workspace show` one by reference, each with `usedBy` and `contexts`.
  Only the owner sees `createdBy` (service.R13). Tests:
  `TestAgentWorkspaceOperations`, `TestCreateThenDelegateWorkerAndReviewer`,
  `TestNounVerbCommands`.
- service.R39: `workspace close` closes a workspace (task.R75). Its
  refusals say the next step: an open context (`conflict`: close its
  contexts first; it then closes by itself), a kept worktree (`conflict`
  with the detail: close again with `force`; or that force does not remove it,
  when a refusal of worktree.R26 keeps it now), one in which a session is open now,
  with `force` too (`conflict`: the session and what to do,
  `worktree.SessionAdvice`; the cleanup still decides, worktree.R34), a kept one with no recorded worktree (`conflict`:
  remove it by hand), an agent closing the owner's empty workspace
  (`permission_denied`). `force` is the owner's: an agent giving it is
  `permission_denied` before any write. Tests:
  `TestOwnerForcesAKeptWorkspace`, `TestAgentWorkspaceOperations`,
  `TestOpenSessionsKeepAWorktreeFromEveryClose`.

- service.R47: `delegate` takes `branch`, the new worktree's branch, on
  `workspace create`'s code path (service.R38): a new git branch name
  (`check-ref-format --branch`, no leading `-`); one that exists is
  `conflict` naming it ("give another branch, or omit branch"). With
  `contextId`, `workspace`, `to`, `machine` or `worktree` false it is
  `invalid_argument` before any other check: the workspace has its branch,
  or there is none. The branch is in the request's digest. Closing keeps
  worktree.R6: the branch is deleted only when the base contains it.
  Test: `TestDelegateBranch`.
- service.R48: A new worktree's base (delegate and `workspace create`) is
  the given `base`, else the repository's default base (task.R88, by the
  repository key of cwd, worktree.R5, so a main checkout and its
  worktrees share it), else the current branch (worktree.R1). Agents set
  the default: `delegate` with `base` and `defaultBase: true` (a new
  context with a new worktree only; `invalid_argument` without `base` or
  with `contextId`, `workspace`, `to`, `machine` or `worktree` false)
  checks the base as any base (it must name a commit now) and records it
  with the task. A plain `base` never changes it. Cuejack does not fetch:
  a remote-tracking ref is used at its local tip. A default that no longer
  names a commit is `invalid_argument` saying it is the repository
  default and how to replace it. Agents do not clear one; the owner lists
  them (`RepoBases`, owner socket only, with who set each and when) and
  clears one by a path in the repository or its key (`ClearRepoBase`;
  `not_found` when none). Test: `TestRepositoryDefaultBase`.
- service.R49: The result of the call that created a worktree (delegate,
  `workspace create`; not a repeat) carries `baseSource`: `given`,
  `repository default`, `repository default, set by this call` or
  `current branch`, beside `base` and `baseCommit`. It is not recorded.
  Test: `TestRepositoryDefaultBase`.
- service.R50: A directory workspace records no branch. In a git work
  tree, the delegate result's `branch` is the branch checked out in it at
  creation, and the branches view (service.R42) reads its `branch` and
  `head` from the directory at read time (worktree.R13) with `headFrom:
  directory`; a detached HEAD has the head and no branch, any read that
  git does not answer (a deleted directory, a timeout, another git
  failure) is `headUnknown` with its reason, and only a directory git
  says is outside a work tree shows none of them. Tests:
  `TestDirectoryWorkspaceBranch`, `TestRemoteTaskReadAsksForTheHead`.

- service.R53: Cuejack stays general (decision "Cuejack stays general;
  outside git a delegate works in cwd"): a new workspace (delegate and
  `workspace create`) whose cwd is not in a git repository, when the call
  gives none of `worktree`, `base`, `branch` and `defaultBase`, is a
  directory workspace, cwd itself, as with `worktree` false. The creating
  call's result says so:
  `directoryWhy` "cwd is not inside a git repository" beside `kind`
  `directory` (not recorded, as service.R49); later reads show the kind.
  `worktree` true there is `invalid_argument` ("…; omit worktree, or give
  worktree false, to work in cwd itself"); `base`, `branch` or `defaultBase`
  is `invalid_argument` ("…: base, branch and defaultBase need one"). Only
  git's own answer that cwd is in no repository counts (`ErrNotRepo`,
  worktree.R1); another probe failure (a bad config, unsafe ownership, a
  timeout) is `invalid_argument` with git's message, never a directory
  workspace. A daemon without a worktree root still serves it. Tests:
  `TestWorktreeOptionsFailExplicitly`, `TestOutsideGitNeedsNoWorktreeRoot`,
  `TestGitProbeFailureIsNotOutsideGit`, `TestNounVerbCommands`; validation:
  `scripts/smoke.py`.
- service.R222: The owner's `Workspaces` also returns `untracked`: the
  entries no record names under `<root>/<repository>`: the parent of
  each recorded path laid out as `<root>/<repository>/<name>` (task.R249,
  worktree.R31). A record from before that layout (`<root>/<context
  id>`, its root the parent) names its path but gives no directory to
  scan: the root holds repository directories, not workspaces. Each entry
  comes with its repositories and their bases, and `untrackedCut`, why
  entries may be missing. More records than one read takes shows no entry
  and says so: an unread record could name one. A branch's base is the
  one of service.R51, else unknown. An agent's list has none, and no agent view shows
  them (service.R223, retired). Cuejack never removes an untracked entry:
  it can be work made outside Cuejack. Tests:
  `TestUntrackedEntriesAreShown`,
  `TestUntrackedScansRepositoryDirectories`.

## Code map

`internal/service/workspaces.go`, `internal/service/leftovers.go`
(service.R222); cancel and close in `tasks.go` and
`profiles.go`.
