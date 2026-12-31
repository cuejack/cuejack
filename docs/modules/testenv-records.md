# Test environment: hold and run records

## Purpose

What the slot helper (`scripts/heavyslot`) records about each hold and
each package that a hold ran, so that a later reader can say where the
lanes' time and CPU went and how often the same code ran again. Part of
the testenv module; its purpose, other rules and code map are in
testenv.md; the lanes themselves are in testenv-lanes.md; the reports of
go test are in testenv-tooling.md.

## Rules

- testenv.R36: Each ended hold appends one JSON line to the lane's hold
  log beside its first slot (`heavy-check.lock.holds`,
  `light-check.lock.holds`), under the queue's mutex: target, lane,
  worktree, pid, urgent, the slot held (its index, in a
  list) and how many the lane had, the times it joined the queue, got its
  slots and ended (RFC 3339 UTC, milliseconds), the wait and hold in seconds, and
  the exit status (124 at the bound), and the CPU time and loads of
  testenv.R55. The file that `HEAVYSLOT_HOLDS`
  names gets a copy. The helper says its place at the start
  (`place 1 in the queue …; a slot is free`, or the waiter's report) and
  `<lane> lane: waited X, ran Y` at the end. A run without a slot, a hold
  that still runs and a helper killed with SIGKILL write no line. The
  helper frees its slots before it logs, and opens each log without
  following a symlink and without waiting for a FIFO's reader; it refuses
  what is not the user's regular file. A refused or failed
  write costs the line and one warning, never the status or the hold. Tests:
  `TestHoldLogRecordsEachHold`, `TestHoldLogFIFODoesNotBlock`,
  `TestTwoHoldersSerialize`.
- testenv.R37: The hold log is bounded (2 MiB). An append past the bound
  rewrites it by rename under the mutex with the newest whole lines that
  fit 1.5 MiB, after a first line `{"dropped":N,"droppedTill":END}` that
  counts every line dropped so far and names the newest dropped end, so a
  reader knows from when it is incomplete. Test:
  `TestHoldLogKeepsTheNewest`.
- testenv.R54: A `-json` run that holds a slot (`make test`, `make race`)
  appends, when its hold is logged, one JSON line per package that ended
  to the run log of both lanes (`test-runs`, beside the hold logs) under
  its own mutex (`test-runs.mutex`), so the lines of both lanes have one
  arrival order: its end (RFC 3339 UTC, milliseconds, as the hold's
  `ended`), the helper's pid and lane (as in its hold line), package,
  Go's test ID, cached or ran, elapsed seconds, result (`pass`, `fail`,
  `skip`) and the 1-minute load average at the package's start. The
  helper sets `GODEBUG=gocachetest=1` for the command (added to the
  caller's value) and takes the test ID from the go command's first
  `testcache: PKG: test ID A => ID` line of the package: the ID by which
  Go looks up a cached result, the hash of the test binary and its
  arguments (not the lane). Two lines with the same test ID that both
  ran are a repeat on the same code. A result is cached only when the
  package passed and its last package-level line, which go test writes
  after the test binary, is `ok  \t<package>\t(cached)`; a line that a
  test prints never makes it cached. The go command's
  `testcache:` lines never reach the run's output; its other standard
  error passes through. GODEBUG is in every test's cache key (the go
  command hashes it), so `make test` and `make race` share their cached
  results as before, and not with a `go test` that does not set it.
  Go's limit: a fresh run (`-count`: `GATE_FRESH=1`, `COUNT=N`) is never cached, and Go 1.27 returns before it prints a
  test ID (cmd/go/internal/test/test.go, `tryCacheWithID`), so its lines
  have none; the helper never makes one up. A package without tests
  has none either; an unreadable load is absent, never 0. The log is
  bounded as the hold log (testenv.R37) at 16 MiB, cut to the newest
  12 MiB after the cut line (about a week of runs). A refused or failed
  write costs the run's lines and one warning, never the status; the
  helper waits at most 1 s for the run log's mutex, so another holder
  costs this run's lines and one warning, never the return; a run without a slot, and a helper killed with SIGKILL, write
  none. A package whose build failed has `failedBuild` (go test's
  `FailedBuild`) in its line: it ran no test. The
  command's standard output is read as testenv.R26 says. Its standard
  error goes to a temporary regular file, not a pipe: exec starts no
  copier for it, so a process that left the group with it open holds
  neither the slot nor the return. After the group has
  ended the helper reads the file, keeps the `testcache:` lines for the
  run log and writes the rest to its own standard error unchanged and in
  order. So in a `-json` run the command's standard error reaches the
  caller at its end, not live; a later write of a process outside the
  group is not read. Past 64 MiB the helper forwards only the newest
  whole lines (the line cut in two is dropped), says so, and writes no
  run lines: the first test ID of a package is no longer certain. The helper sets GODEBUG only after the file exists;
  when it cannot create the file it warns once, runs the command with
  the caller's environment and standard error, and writes no run lines. A record never fails or changes a run. Decision: the owner,
  2026-12-12: measure the gain of a record keyed by content before building it.
  Tests:
  `TestRunLogRecordsEachPackage`, `TestTestcacheLinesStayOutOfTheOutput`,
  `TestCachedIsGoSummaryOfAPass`, `TestRunLogKeepsTheNewest`,
  `TestDetachedChildDoesNotHoldTheSlot`, `TestSlowConsumerKeepsTheFailure`,
  `TestStalledRunLogMutexDoesNotHoldTheReturn`,
  `TestRunLineHasTheFailedBuild`, `TestNoCaptureRunsTheCommandUnchanged`,
  `TestStderrPastTheBoundIsCut`.
- testenv.R55: Each hold line has the CPU time of its command
  (`cpuUserSeconds`, `cpuSystemSeconds`): the rusage that wait4 returns
  for the command, which holds the command's own time and that of the
  children it waited for, so a make or go command counts its compiles
  and test binaries. A process of the group that outlived the command or
  that its parent never waited for is not in it (testenv.R9 still holds
  the slot for it). The line also has the 1-minute load average when the
  hold got its slots (`loadStart`) and when its command ended
  (`loadEnd`), read from the kernel without a child process (sysctl
  `vm.loadavg` on macOS, `/proc/loadavg` on Linux; the reports of
  testenv.R26 read it the same way), so a reading cannot delay a launch
  or a release; the hold's end is taken before the last reading. A command that did not start has no CPU fields; an unreadable load is absent.
  Same decision as R54 (§5). Tests: `TestRunLogRecordsEachPackage`, `TestHoldLineCountsWaitedChildren`.

## Code map

- `scripts/heavyslot/holds.go`: the hold log and its bound (testenv.R36, R37, R55).
- `scripts/heavyslot/runs.go`: the run log and the test IDs (testenv.R54).
- `scripts/heavyslot/main.go` (`runCommand`, `stderrFile`, `readLoad`): the command's streams, its CPU time and the loads (testenv.R54, R55).
- `scripts/heavyslot/load_darwin.go`, `load_other.go`: the load average without a child process (testenv.R55).
