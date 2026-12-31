# Worktree: .worktreeinclude

## Purpose

Give a new context worktree copies of the gitignored files a repository
needs (team instructions such as `CLAUDE.local.md`, `.env`), which a clean
checkout lacks. Part of the worktree module; the other rules and code map
are in worktree.md. Decision: "TestFlight first; `.worktreeinclude` for
gitignored files" (2026-10-16), the convention of Orca and Claude Code.
Where the volume can clone (R22; the owner 2026-10-22), a listed
`node_modules` comes along at almost no cost; elsewhere what a build
makes comes from the setup script (worktree-setup.md).

## Rules

- worktree.R15: When `Ensure` creates a worktree (`git worktree add`),
  it reads `.worktreeinclude` at the root of the repository's main
  checkout: the parent of a `.git` common dir that is that checkout's own
  `.git` (worktree.R8's `IsMainCheckout`), whichever checkout the
  delegation came from. A bare repository or a main checkout with a
  separate git dir has none, and nothing is copied; so is a repository
  without the file. A git error while it looks for the main checkout is
  a reason in the report, not "none". The file is a regular file of at most 64 KiB (opened through an `os.Root` of the main checkout, the same file its `Lstat` saw, the read bounded; worktree.R21); its
  first 1000 entries are read. Each line is a literal repository-relative
  path of a file or directory; blank lines and `#` comments are allowed,
  a `./` prefix and a trailing `/` are dropped. Patterns (`*`, `?`, `[`,
  `\`, a leading `!`), absolute paths, paths that are not clean and local
  (`..`) and paths through `.git` (the repository's own git metadata) are
  skipped with a reason. The content of a listed ignored directory is
  copied as it is, a nested repository's `.git` included: the entry names
  it, and the copy is ignored and disposable like the rest. A path is
  copied only when it exists in the main checkout and `git check-ignore`
  (without `--no-index`, so a tracked path is never ignored; a directory
  asked with a trailing `/`) says that the main checkout and the new
  worktree both ignore it. Missing, tracked and not ignored paths are
  skipped without a word; a path the main checkout ignores and the
  worktree does not (an uncommitted `.gitignore` change) is skipped with a
  reason, since its copy would show as untracked work there. So every copy
  is ignored in the worktree, and worktree.R4 applies to it: it never
  keeps the worktree, and a removal lists it with the other ignored
  files; a copy of a secret goes with the worktree.
  No directory on a path, in the main checkout or the worktree, may be a
  symbolic link (nothing is read or written through one); a path already
  in the worktree (made by a `post-checkout` hook) is skipped with a
  reason, never overwritten. A copy is a copy, never a link: a file keeps
  its permission bits, a directory too (set after its contents), a
  symbolic link is copied as the link itself and never followed, and
  sockets and devices are left out. Where an entry is not cloned (R22),
  all entries together copy at most
  10000 files or directories and 256 MiB: an entry is measured before it
  is copied, and one over what is left is skipped whole ("over the copy
  limit"), so a mistaken `node_modules` copies nothing; the copy takes
  from what is left as it reads, so an entry that grew after it was
  measured (a log being written) stops at the limit and is removed ("it
  grew during the copy"). The missing directories above a listed path that
  a copy creates are not counted (path depth and the entry count bound
  them) and stay when the entry fails: they are ignored, empty, and
  worktree.R4 removes them with the worktree.
  A failure is a reason, never an error of `Ensure`: the entry it hit is
  removed from the worktree (it was not there before) and the others are
  copied. If that removal fails, the reason has its error (`its partial
  copy was not removed: …`) and copying stops (`copying stopped, 2 more
  entries not copied`): what stays is not counted in the limit. Failing the creation would not undo `git worktree add`, and the
  retry reuses that worktree (worktree.R2) without copying, so an error
  would end as a silent worktree without its copies; the copies are
  conveniences of ignored files, and the reason says what is missing.
  `Ensure` returns the report, what was skipped first, each list with
  its count: `skipped 1: big: over the copy limit (…); cloned 1:
  node_modules; copied 2: .env, conf`. It is at most 2000 bytes; what does not fit is counted (`and 3
  more`, or `skipped 40 (not shown)`), so no skip is lost behind the names
  copied. It never copies into a worktree it reuses. The driver records it
  with the identity (`include`), in the `worktree.created` event after the
  path, and the task and workspace reads show it (task.R49, mcp.R44).
  Tests: `TestInclude`, `TestIncludeNothing`,
  `TestIncludeCopyStopsAtTheLimit`, `TestIncludeReportKeepsSkips`,
  `TestIncludeLookupFailure`, `TestIncludeStopsWhenARemovalFails`,
  `TestWorktreeInclude`, `TestTaskToolIsCompact`.
- worktree.R22: Where it can, include clones an entry copy-on-write:
  on macOS on one APFS volume with `/bin/cp -c -p -R -P -x -n`, on Linux
  on one btrfs or XFS volume with `cp --reflink=always -R -P
  --preserve=mode,timestamps --one-file-system -n`. R15's limit does not
  apply to a clone; its other rules do (checks, no overwrite, modes,
  links as links). cp recreates a named pipe and leaves out a socket and
  a volume mounted inside. Linux fails closed where it cannot clone;
  macOS `cp -c` copies bytes, and the checks (one `st_dev`, APFS) are
  preconditions, not proof: an APFS volume group shares one `st_dev`, and
  a change of the main checkout during the clone can make cp copy past R15's
  limits until the time box ends (not defended: a process of the same user).
  When the check or cp fails, what cp made is removed (as in R15) and
  the bounded copy follows; an entry over the limit says why it was not
  cloned. All clones of a worktree have 5 minutes; cp is killed then or
  when `Ensure`'s context ends. The report lists `cloned` apart. Tests:
  `TestIncludeClone` (on macOS, shared device blocks against an ordinary
  copy; skipped with why where the volume cannot clone),
  `TestIncludeCloneFailure`, `TestIncludeReportKeepsSkips`,
  `TestWorktreeInclude`.

## Code map

- `internal/worktree/include.go`: reading `.worktreeinclude`, the ignore checks, the clone, the bounded copy and the report.
- `internal/worktree/clone_darwin.go`, `clone_linux.go`, `clone_other.go`: when and with which cp a volume can clone (R22).

Why cp and not clonefile(2): the standard library has no wrapper, a raw
darwin syscall number is not a supported interface, and new dependencies
need a decision. Measured on APFS (102,000 files, 1.2 GB): a clone took
10 s and 81 MB, a byte copy 31 s and 1.4 GB.
