# Worktree: a later look at a kept branch

## Purpose

How a later look deletes a branch that a cleanup kept for commits that the
base lacked, once they are merged, and what it checks and costs. Part of the
worktree module; what a cleanup does with a branch is in
worktree-branches.md, the module's purpose and code map in worktree.md.

## Rules

- worktree.R30: `LookAgain` looks again at such a branch. Under the
  repository's lock (R27) it first compares the repository at the
  workspace's path with the one recorded: another key or
  inode (a repository linked, cloned or moved to the path since)
  is not the branch's repository, and the look ends for good; an
  identity that cannot be read is unknown, `Again`. Then it runs the
  close's own function (`deleteBranch`), an allow-list: each line is a
  condition for deleting, and anything else keeps the branch.
  - P-A1: a merge is proved only by refs the delete's transaction
    verifies by name and OID. No bare commit counts: not the recorded
    base commit (a base ref gone since proves nothing: `kept: no base
    ref proves the merge`, `Again`), not a default base given as a hex. Test: `TestAllowListProofIsAVerifiedRef`.
  - P-A2: the OID git lists under the branch's exact name
    (`for-each-ref`, the stored spelling, loose or packed), the OID a
    lookup of that name gives, and the recorded tip agree. Ends in the table below. Test: `TestAllowListThreeOIDsAgree`.
  - P-B1: a proof ref is a branch: `refs/heads/…` or `refs/remotes/…`,
    the ref git itself resolves the name to (`rev-parse
    --symbolic-full-name`: a full name must resolve to itself, a short one
    to `refs/heads/<name>` or `refs/remotes/<name>`; a symbolic ref
    resolves to its target, so it never matches), listed under exactly
    that name, not symbolic, with its listed OID the lookup's, and not
    the branch. No copy of git's short-name
    order. A short name that git resolves elsewhere while a plain branch
    of that name is listed is shadowed (a tag beside `origin/dev`). Each clause has its own row, a full `refs/tags/v1`
    for the namespace clause. Test:
    `TestAllowListProofRefIsAPlainBranch`.
  - P-B2: the branch's name is printable ASCII. Test:
    `TestAllowListASCIIName`.
  - P-B3: no other listed ref and no worktree's branch equals the
    branch's name under a simple case fold (`strings.EqualFold`). Test:
    `TestAllowListNoCaseCollision`.
  - P-B4: every worktree that names a branch names one git lists under
    exactly that name, and none names this one. A detached worktree
    names no branch, so it cannot hold this branch checked out; it is
    permitted. Accepted price: a repository with a
    worktree on an unborn branch repeats the look at each start and
    close and deletes nothing until that worktree goes. Test:
    `TestAllowListWorktreesNameListedBranches`.
  - P-B5: the recorded repository holds (above), and every proof read
    runs on the real commit graph: `GIT_NO_REPLACE_OBJECTS=1` and
    `GIT_GRAFT_FILE` at the null device, since replace refs and
    `info/grafts` can add a parent no object records (`--no-replace-objects` alone still reads grafts). A shallow boundary
    only hides parents, so it can keep a branch, never prove a merge.
    Tests: `TestLookAgainIgnoresReplacedHistory`,
    `TestLookAgainActsOnlyInTheRecordedRepository`.

  What protects commits, and what protects names. P-A is what protects
  commits, and it needs no knowledge of the file system's aliases: git
  locks each ref of a transaction by its name, so a verified proof ref
  that is an alias of the branch (one loose file under two names) makes
  git refuse the transaction; deleting a ref removes the loose file its
  name resolves to, whose value P-A2 makes the agreed tip, and the packed
  entry of exactly that name, never a packed entry of another spelling
  (both observed: `TestGitKeepsAliasesApartInATransaction`). P-B3
  protects names and checkouts as far as simple folding goes. For an
  alias that simple folding misses (sharp s and `ss`, ligatures, the
  canonical singletons such as U+037E for `;`; all observed on APFS),
  the residual is that another ref's name or a checkout's name can
  vanish while every commit stays in a verified base. Keeping too much
  is always acceptable; for a branch kept for good, the owner's
  one-time command (worktree-branches.md) is the way.

  Each configured proof candidate (the base ref, the default base) has a
  state, `proofState`: it proves; it cannot now (absent,
  shadowed by another ref of its name, or not listed as that branch); or
  it never can (its name is no branch, or is the branch). Without a
  proving candidate, the wait ends for good only when every candidate is
  never: an absent base beside a tag default waits. Test:
  `TestAllowListEveryCandidateMustBeNever` (the two-step case, its mirror,
  and no candidate at all).

  The ends. The question for each: can this state become plain without
  Cuejack, by ordinary repository activity (a fetch, a merge, a branch
  or tag made or deleted, a worktree added or removed, gc)? Yes is
  `Again` (looked at again); no is for good (the wait ends; the owner's
  one-time command, worktree-branches.md). No is kept for a state written in
  the record itself or that contradicts it.

  | End (detail after `kept:`) | Can it become plain? | Look |
  |---|---|---|
  | its name is not plain ASCII | no: the name is recorded | for good |
  | already gone (git's own exit 1) | no: nothing is left to delete | for good |
  | it is a symbolic ref | no: the name no longer holds the recorded branch | for good |
  | git lists it under another spelling | no: the stored name is not the recorded one | for good |
  | it moved after the cleanup (the listed OID is not the recorded tip) | no: the recorded tip is fixed | for good |
  | git stores and resolves it differently (stored at the tip, a loose alias shadows it) | yes: the alias can be deleted or packed | `Again` |
  | another ref has its name in another case | yes: that ref can be deleted | `Again` |
  | N commits not in base | yes: the merge can come | `Again` |
  | no branch proves the merge now: … (at least one candidate is absent, shadowed or not listed: a fetch or a branch can bring it, the other ref can go) | yes | `Again` |
  | no branch proves the merge: … (every candidate is not a branch or is the branch itself: a tag, root ref, `HEAD`, hex or symbolic ref, as configured) | no | for good |
  | no base is configured to prove the merge (the base was a commit, no default base) | no: nothing in the repository can come to prove it; a default base set later is Cuejack's setting, not repository activity | for good |
  | checked out in another worktree | yes: the checkout can end | `Again` |
  | another worktree names it in another case | yes: that worktree can go | `Again` |
  | another worktree names a branch that git does not list under that name | yes: an unborn branch is born, a worktree goes | `Again` |
  | it or the base changed during cleanup | yes | `Again` |
  | could not check: … | yes: unknown, never rest | `Again` |
  | the repository is no longer the one the cleanup recorded | no: that path leads to another repository | for good |

  What the transaction cannot verify: the worktree listing. git
  locks refs, not worktree HEADs, so no ref transaction can hold a
  checkout still. Accepted (2026-11-21): another program
  that checks the branch out at the same tip, or adds a worktree,
  between git's worktree listing and the delete does not take Cuejack's
  lock, and its checkout's HEAD then names a branch that is gone ("No
  commits yet on cuejack/x"); its commits are all in a verified base,
  and `git switch -c` makes it again. A second listing would only move
  the window. Tests: `TestLookAgainDeletesOnlyAMergedBranch`,
  `TestLookAgainKeepsABranchThatChangesDuringTheDelete`,
  `TestKeptBranchLookedAgain`, and those of each line.

  Accepted residuals of the window between the snapshot (`for-each-ref`
  and the worktree listing) and the ref transaction (the owner, 2026-11-23). Other programs' git ref writers do not take
  Cuejack's lock, so they can act inside it:
  - A commit can become unreachable: on a case-insensitive
    volume, inside the window, the branch is moved to unmerged work B,
    the refs are packed and a loose case alias of its name is made at
    the recorded tip. The delete's old-OID check reads the alias, and git
    removes the alias file and the packed exact entry: B is on no ref.
  - Nothing is lost: a proof ref becomes symbolic to another ref
    at the same commit; `verify` checks the OID, and the tip stays in
    that ref.
  A second read before the transaction only moves the window. Not
  built: a read after `update-ref --stdin`'s `prepare`, while git holds
  the transaction's ref locks and `packed-refs.lock`, closes both for
  writers that use git's locks (measured below).

  Getting B back (measured, git 2.56.1, APFS): B stays as a dangling
  commit; the branch's reflog goes with the ref, and no other reflog
  names B if it was never checked out. `git fsck --lost-found` prints
  `dangling commit <B>` and writes `.git/lost-found/commit/<B>`; `git
  branch <name> <B>` restores it. `git gc` prunes it only after
  `gc.pruneExpire`, default `2.weeks.ago`.

  Facts:
  - Window (measured): a git wrapper on PATH stamped the snapshot and
    the transaction in 30 deleting looks on small temporary repositories
    (load 16 to 38): median 72 ms, p90 155 ms, max 162 ms; from the
    worktree listing, median 18 ms, max 43 ms. Larger repositories make
    the proof, and so the window, longer.
  - main's shipped close (reasoning): it reads, checks, then runs one
    `update-ref` transaction, so the same window exists there; its
    static form already loses the commit without a race (measured).
  - Atomicity (measured): after `prepare`, another git process cannot
    make a case alias of the branch (its lock file is the same file),
    move the branch, or run `pack-refs`; `for-each-ref` still reads. The
    reftable backend keeps two spellings as two refs and refuses the
    delete on the OID mismatch.
  - Detection (reasoning): git sets `core.ignoreCase` at init and clone
    by probing the volume; it is stale after a move to another volume.
    A stat of `REFS` against `refs` probes one directory's case folding
    only; Unicode normalization needs its own probe; Linux casefold is
    per directory.
  Test: `TestCleanBranch`.

## Code map

- `internal/worktree/worktree.go`: `LookAgain`, `deleteBranch` (the
  allow-list), `graph` (`realGraph`), `repositoryID`.
