# Test environment: the build cache bound

## Purpose

How a heavy hold keeps the Go build cache below a bound: when it trims,
what it may remove, and the premise that makes the trim safe. Part of the
testenv module; its purpose, other rules and code map are in testenv.md;
the other development checks are in testenv-tooling.md.

## Rules

- testenv.R32: The Go build cache has a bound. Go removes a cache entry
  only after about 5 days without use, and every new source state (an
  edit, a branch, a merge candidate) adds entries: without a bound it fills
  the disk. A heavy hold (`make test`, `race`, `smoke` and the other heavy
  targets; `-gocache-max-mib`, `GOCACHE_MAX_MIB`, default 40960, 0 = off)
  first sums the size of `go env GOCACHE`, stopping at the bound and at 1
  minute. Below the bound it says nothing. Above it, it does what Go's own
  trim does (cmd/go/internal/cache, `Trim`, `trimSubdir`) with a shorter age:
  it removes the entries whose mtime is 12 hours old or more, only in Go's
  layout (in each subdirectory `00` to `ff`, a name of 64 hex digits with that
  prefix and `-a` or `-d`), bounded at 5 minutes, once per hold. No lane is
  taken.
  - Premise (accepted by the orchestrator and told to the owner): no go
    command of this machine's users holds a chosen cache entry for 11 hours
    without another lookup of it, and the clock does not step forward by
    hours. Go refreshes an entry's mtime at a use when it is an hour old, so
    under the premise an entry that any running go command chose (in a lane or
    not, of any repository) is never 12 hours old. Go's own trim makes the
    same kind of premise with 5 days. If it does not hold, one go command
    fails with a missing file in the cache (`could not import …` or `cannot
    open file …/go-build/…`); the cache is not damaged (review probes), and
    the owner runs the command again.
  - Fence: the directory must have Go's marks, the README that Go writes
    and the subdirectories `00` to `ff`; a symlinked cache directory is
    followed, as Go follows it. It is then opened once as an `os.Root`,
    and every measure and removal goes through it: a subdirectory or an
    executable entry is entered only when Lstat sees a real directory
    and the opened one is that directory, so a symlink, also one made
    after the check, is never followed and nothing outside the root is
    measured or removed.
  - Bound: the deadline is checked before each removal, also inside an
    executable entry (a directory that holds one executable). Such an
    entry loses its files first and its directory last. A stop between
    leaves a directory without its executable; Go reads it as a miss
    (`OutputFile` names no file, `GetFile`'s Stat fails) and builds into
    it again (`copyFile` reuses the directory). The removals made the
    directory's mtime new, so what is left goes at a trim 12 hours later.
  - Output: one line, what was removed and, when every other entry was
    used in the last 12 hours, that the cache is still above the bound
    with its size; or a refused directory; or a walk that stopped at its
    bound. There is no second, harder step: the bound and the age
    together are the limit (about half of what a busy day adds).
  Tests: `TestOldCacheEntriesAreTrimmed`,
  `TestDirectoryWithoutGoMarksIsRefused`,
  `TestPausedGoCommandsSurviveTheTrim` (build, vet, go list -export),
  `TestSwappedSubdirectoryIsNotEntered`,
  `TestTrimStopsInsideALargeExecutableEntry`,
  `TestPartlyRemovedExecutableEntryIsRebuilt`.

## Code map

- `scripts/heavyslot/cache.go`: the Go build cache's bound (testenv.R32).
