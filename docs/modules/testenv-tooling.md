# Test environment: development checks

## Purpose

What the development checks run and what their results mean: trimmed
builds that share cache entries, the build cache's bound, the reports of
go test, the logs of the iOS targets. Part of the testenv module; its
purpose, other rules and code map are in testenv.md; the lanes are in
testenv-lanes.md; the test cache, the affected checks, the merge gate and
the full run are in testenv-gate.md. The build cache's bound
(testenv.R32) is in testenv-cache.md.

## Rules

- testenv.R13: Development Go builds, vet and test compilation (including
  race, smoke's fake agent and the app binary) go through
  `scripts/go-check.sh`, which appends `-trimpath` to the Go tool's effective
  `GOFLAGS`, preserving caller and configured flags. Identical source in
  different worktrees can share build-cache entries. Tests read source
  fixtures from their package working directory, not `runtime.Caller` or
  stack paths: trimmed paths name modules, not files on disk. Version stamping
  still uses `-ldflags -X main.version=...`; signing is unchanged. Validation:
  `make check`, `make test`, both provider seed checks,
  and a temporary version-stamped CLI/app build.


- testenv.R21: A test whose child reads repository files (a page script
  under Node, wrangler) reads them first with `ChildInputs` (files, or
  directories walked to their files), so Go's test cache sees a change.
  A test's child gets only the environment it declares
  (`ChildEnv(names...)`, read through `os.LookupEnv`, so the cache sees
  each value): the menu bar's page scripts run under Node with none, so
  `NODE_OPTIONS` and the files it can load are no input. Other children still
  inherit the test's environment (git in `local`, `host`, `executor`, `cli`),
  and no child's tool version or files outside the module are seen:
  testenv.R25 says what follows. Tests: `TestChildInputsReadsEveryFile`,
  `TestChildEnvGivesOnlyNamedVariables`.
- testenv.R24: `make test` and `make race` take `PKGS` (a package list,
  default `./...`) and `RUN` (a `-run` pattern). A package's
  limit only ends a hang, so it stays far above the wall time under load:
  go's 10 minutes for `make test`, `RACE_TIMEOUT` 1200 s for `make race`,
  also a targeted one (internal/local can pass 10 minutes under -race and
  load); `HOLD` (testenv.R28) is above both. `make test` with `RUN` runs in
  the light lane, without it in the heavy lane; `make race` is in the heavy
  lane; `LANE` overrides both. Check: `make -n test race PKGS=… RUN=…`.
- testenv.R26: `make test` and `make race` run `go test -json` through
  the helper (`-json`), which shows it as go test's text: build output at
  once, a passing package's own lines (its `ok` line), a failing
  package's lines with the output of its failed and unfinished tests
  (by run: with `-count` above 1 a failed run's lines show even when
  another run of that test passed; each package's held output is bounded, the newest kept and the cut
  said) and, from Go's timeout panic on, every line: test2json gives the
  panic and the goroutine dump to the test that printed last, often one
  that passed. It reads the 1-minute load average when a package starts and
  when it fails, and prints each failed package with its wall time and
  both loads. It marks a failure `failed under load (load N): rerun alone
  before it counts`, with the command that reruns that package in the
  heavy lane, only when Go itself reported that the package timed out
  (the test binary's `panic: test timed out after`) and the load was
  above the bound (twice the CPUs). Every other failure is a failure, at
  any load: a package's wall time near its timeout is no evidence (an
  assertion can fail at once after a slow pass). It never reruns: the first
  result and the exit status stay. An unreadable load is said, never taken as
  under load. Tests: `TestFailuresAreMarkedWithTheirLoad`,
  `TestTimeoutDumpIsKept`, `TestFailedRunShowsBesideAPassedRun`,
  `TestBuildFailureAndUnknownLoad`, `TestJSONRunThroughTheHelper` (a real run:
  a timeout is marked, a fast assertion after a slow pass is not).
- testenv.R31: Timing tests. A test's time limit is either a guard of the
  test, which is `Scale`d, or a product bound under test, which stays
  strict: "ends in time after a deadline or cancel" is a rule about time,
  and only a time bound holds it (a cause check without one
  passed a cancel honored 4 s late). Such a test can fail under a high
  machine load without a product defect. The orchestrator reruns a failure
  of a listed test alone, fresh (`make test PKGS=... RUN=... GATE_FRESH=1`),
  before it counts; there is no tool support, no skip and no retry inside
  the test. The list, each with the product bound it measures:
  - `TestVersionCheckCannotHang` (host): binaryVersion ends within 1.5 s
    of its caller's cancel, and within 1.5 s of the command's last step
    (at the reap), not when a helper that holds stdout ends. The cancel
    comes once the script recorded its state, and an answering case runs
    under a deadline of a minute, so a slow script start is no failure.
  - `TestClaudeChildLeavesNothingBehind` (harness/claude): a claude call
    ends within 2 s of its caller's cancel, and within 2 s of the
    command's last step (at the reap); the cancel comes once the helper's
    pid is recorded.
  - `TestClaudeChildIsBounded` (harness/claude): a claude call ends within
    2 s of its caller's cancel, its group killed.
  - `TestResolveShellEnvFailures` (supervisor, mode hang): a hung login
    shell is killed within 3 s of a 500 ms deadline.
  - `TestAccountLookupSharesTheDeadline` and
    `TestAccountLookupReadsItsWholeOutput` (supervisor): the account lookup
    ends within 3 s and 1.5 s of its 300 ms and 500 ms deadlines.
  - `TestDeadlineWithoutIdentityKillsByPID` (supervisor): a 1 s deadline
    without the identity read kills by pid within 2.5 s.
  - `TestGoListIsBoundedWhenItsChildHoldsTheOutput` (scripts/archmap):
    a go list whose child holds its output for 30 s ends within 10 s of
    its 1 s bound.
  Not timing tests: `TestResolveShellEnvReadsTheDumpOnly` shows that the
  resolution does not wait for a process holding stdout by its result (the
  holder holds until the test releases it, past the resolution's own
  deadline); its old 1.5 s limit only told the 2 s holder apart and was a
  guard, not a product bound. Tests:
  `ReconnectTests.hostAwayKeepsTheShortSteps`,
  `ReconnectTests.hostAwayRetriesAtTheShortInterval`,
  `SendResilienceTests.writeWaitsForAChannel`.
- testenv.R27: Scripts, test helpers and checks end only their own
  process group or a process they recorded (testenv.R2), never processes
  found by name or command line: a process name also matches other executors'
  runs. `scripts/check-signals.py` (in `make check`) refuses any tracked file
  outside docs that names `pkill` or `killall` or kills what `pgrep` found; it
  allows only itself, its test and `internal/executor/processrule.go`, the
  agent-facing text that forbids them (executor.R52). Test:
  `scripts/check-signals-test.py` (in check).
- testenv.R30: A test environment's wait for a Run, a Serve, a server or
  a call it ended is bounded under the package timeout, so a hang fails a
  named test with where it is instead of ending the package
  (`testenv.Await`: what it waited for and the stacks of the named
  packages' goroutines, `testenv.Stacks`). The executor environment's
  `shutdown` waits for `executor.Run` at most `Scale(90 s)`; past it the
  test fails with each goroutine the driver still waits for, by kind and
  id (`session`, `setup`, `workspace cleanup`, `background delete`,
  `shared import`: every
  one starts through the driver's `spawn`, which a test names with
  `SetRunning`), and the driver's stacks; the ledger then stays open.
  The environments that waited without a bound (2026-11-15): executor
  shutdown and its direct stop in the failed-or-overwritten source test,
  mcp's never-started close test (executor.Run) and tasksText
  (the originator server), local sendAndStop and delegateAndStop
  (the canceled call), connector ingressRig.start (RunIngress), and
  delivery outboxOf (the dispatcher). Tests: `TestShutdownNamesWhatDidNotEnd`.
- testenv.R49: `scripts/check-docs.py` fails a living doc that names a
  repo path that does not exist: a single-backtick span without
  whitespace that starts with `cmd/`, `internal/`, `integrations/`,
  `scripts/`, `docs/`, `apps/` or `relay/` and ends in an extension,
  read from the root, inside fenced examples too. A run of two or more
  backticks (a fence line) opens no span. Living docs are AGENTS.md, README.md,
  relay/README.md and docs/**/*.md except the records: `RECORDS`, and
  `RECORD_DIRS` but a README and `LIVING_RECORDS`. Not checked: Markdown links and reference links, plain-text paths, paths with
  `YYYY`, the paths
  `PATHS_KEPT` lists by doc and the records. Test: `check-docs-test.py`
  (in check).

## Code map

- `scripts/heavyslot/cache.go`: the Go build cache's bound (testenv.R32).
- `scripts/heavyslot/report.go`: go test -json shown as text, Go's timeouts marked with their load (testenv.R26).
- `Makefile` (`GOTEST_SLOT`, `PKGS`, `RUN`): targeted runs (testenv.R24).
- `internal/testenv/inputs.go`: `ChildInputs`, `ChildEnv` (testenv.R21).
- `scripts/go-check.sh`: the Go tool with `-trimpath` appended (testenv.R13).
- `scripts/check-signals.py`, `check-signals-test.py`: no kill by name (testenv.R27).
- `scripts/check-docs.py`, `check-docs-test.py`: paths named in living docs exist (testenv.R49).
