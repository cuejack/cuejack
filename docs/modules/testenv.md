# Test environment

## Purpose

Keep automated tests away from the owner's harnesses by construction, not by
careful flags. `testenv.Main`, called from `TestMain`, runs a
package's tests with a temporary `HOME`, `CLAUDE_CONFIG_DIR` and `CODEX_HOME`
and with stub `claude`, `codex`, `launchctl`, `systemctl`, `loginctl` and
`npm` executables first on `PATH`, and clears what an executor session leaves in
the environment (testenv.R4).
`scripts/smoke.py` sets up the same for its whole run.
The rules of the development checks are in testenv-lanes.md (the slot
lanes), testenv-records.md (the hold and run logs), testenv-tooling.md (the build cache, the reports, the logs) and
testenv-gate.md (the test cache, the affected checks, the gate, the full
run). The waits under load and the parallel tests (testenv.R5, R10) are
in testenv-load.md; the feature and architecture maps in testenv-maps.md;
the public source tree in testenv-export.md, the public release in
testenv-public-release.md.

## Rules

- testenv.R1: A stub prints "real harness binary invoked in test" and exits
  97, so an accidental call of a real harness, service manager or npm
  (which `cuejack setup` runs) fails loudly. A test that needs a
  fake harness CLI or npm provides its own and names it explicitly
  (`--claude`, `Runner`, a fake first on PATH). Packages whose tests reach the CLI, integrate, the daemon, hosts or
  MCP servers (`cli`, `harness/claude`, `harness/codex`, `mcp`, `local`,
  `service`, `host`, `executor`, `supervisor`) call it; `host` and `executor`
  call it after their subprocess role dispatch. Tests: `TestHarnessBinariesAreStubbed`,
  `TestAccidentalHarnessCallFailsLoudly`; validation: `scripts/smoke.py`.
- testenv.R2: Tests signal only processes they own, by an identity (pid, group,
  start time) recorded while ownership is certain: every re-executed test role
  records itself at start, and the fake agent its escaped child before it can
  be reaped (`Record`, into the file `CUEJACK_TEST_OWNED` names). Cleanup and
  mid-test signals re-read the identity first and skip a mismatch (`Signal`,
  `host.SignalIdentified`); a pid read from a journal, pid file or `hello` is
  never signalled without its record. `scripts/smoke.py` checks recorded
  identities and the hosts' `host_started` ones the same way, and no script
  matches command lines (`pkill`, `pgrep`). Tests:
  `TestSignalOnlyMatchingIdentity`, `TestStallQuitsRecordedProcesses`,
  `TestUsageReadEndsLeftoverChildren`; validation: `scripts/smoke.py`.
- testenv.R3: A test's session host never outlives its test binary. Hosts
  are detached (setsid) so the product's outlive the daemon, and a package
  timeout kills the test binary before `t.Cleanup` runs; so the `host`,
  `executor` and `ui` test binaries' host role calls `StopWithParent`: once its
  parent is gone (it was reparented) it shuts down like on SIGTERM, which
  stops its adapter, and exits after 20 s if that has not ended it. Product
  hosts (`cuejack __host`) never watch their parent. Test:
  `TestTestHostStopsWithItsTestProcess`.
- testenv.R4: Tests that an executor runs never pass its environment on.
  Before any test runs, `Isolate` unsets every `CUEJACK_` variable (the
  named options that ask a fixture test to write its files are kept aside
  for `FixtureOption`, and no test or child sees them) and
  `Inherited` (`CODEX_PATH`, `CLAUDE_CODE_EXECUTABLE`): the variables
  Cuejack sets for an executor's adapter that its code or adapters read, and
  those that name the session of a shell (harness.R145).
  `CUEJACK_ROLE=executor` would refuse a test daemon's delegations as
  nested, `CUEJACK_SERVICE` would resolve the owner's login shell, and
  `CODEX_PATH` or `CLAUDE_CODE_EXECUTABLE` would point a fake adapter at the
  executor's real harness binary. Tests then set their own. A test child
  that runs the test binary again loses them too before its tests run:
  a re-exec switch or value read in a test uses any prefix but
  `CUEJACK_` (`TZFENCE_` in the host timezone fence test); one read in
  TestMain before `testenv.Main` (`CUEJACK_HOST_TEST_ROLE`) is not cleared yet.
  With the prefix, the child takes the parent's path again and starts
  another child. `Isolate` also unsets every `XDG_` variable: one that names
  the user's folders goes before `HOME` in Cuejack (the systemd unit's
  folder), git and other children, so a test wrote the user's own unit. Without
  them each folder is under the test's `HOME`. `scripts/smoke.py`
  clears the same set at its start. The Makefile unsets nothing. `Inherited`
  and the home variables (`HomeDirs`) are what the plugins declare;
  testenv cannot import them, so a cli test keeps the lists, and smoke's,
  in step (harness.R4). Test:
  `TestExecutorEnvironmentDoesNotReachTests`; validation: `scripts/smoke.py`
  run inside an executor.
- testenv.R6: A test that needs a fresh ledger opens a copy of one, not a
  new file. `Template` builds a file once per test process and writes a copy
  for each test; it refuses a build that leaves files beside it, so a copy
  is a closed, checkpointed ledger. Every test outside the migration
  tests that needs a fresh ledger uses one (`task`, `service`, `delivery`,
  `executor`, `table`, `rc`, `oauth`, `discovery`, `cli`, `menubar`,
  `harness/codex`, `push`): it builds the template with `task.Open` and opens each
  copy with `task.Open`, which runs its full path (no migration pending),
  or puts the copy in a state directory for the daemon to open (`mcp`,
  `local`, `cli`). A copy made by `CopyLedger` gets its own machine id and
  history epoch, as a fresh ledger does, so the daemons or rigs of one
  test stay distinct machines; pairing refuses one shared identity.
  A test of a step after the baseline starts from a new ledger at the
  floor (`atFloor`: the baseline only), fills it and lets `Open` run the
  step. Production `Open` and the migrations are unchanged. A copy opens
  on a new connection, whose connection-local state comes from the DSN,
  so what a migration leaves on its own connection is tested on a ledger
  migrated from scratch and from the floor: its settings, no temporary
  objects, its constraints (`newScratchFixture`). `testenv.Main` builds
  every template made at package level before the first test starts, so
  no test's own clock pays for the build (under -race and load it took
  over 10 s and broke 5 s budgets of whichever test opened a store
  first). A copy of a template that Main did not build (made inside a
  test, or in a process whose TestMain does not call `testenv.Main`) is
  refused, never built late. The package timeout (`-test.timeout`)
  covers the build: Main starts it before the build, panics as Go's
  alarm does when it passes, and leaves the rest to the tests. Tests:
  `TestTemplateBuildsOnceAndCopies`, `TestTemplateNeedsTheEarlyBuild`,
  `TestMainBuildsTemplatesBeforeTheTests`,
  `TestEarlyBuildIsInsideThePackageTimeout`,
  `TestMigrationLeavesItsConnectionReady`, `TestSchemaConstraints`.
  Raw ledger connections in tests use `OpenLedger` (or
  `OpenLedgerReadOnly`): both use the store's DSN builder, including its
  existing 5 s busy policy on every connection. No fixture duplicates the
  options or relies on SQLite's default immediate refusal during a runtime
  write. Legacy-schema fixtures may set their intended journal mode after
  open. Tests: `TestEveryConnectionGetsDurabilitySettings`,
  `TestOpenLedgerReadOnly`, `TestCloseReportsAFailedDelete`,
  `TestOwnerSettingsAcrossMachines`.
- testenv.R8: No test, probe or script may cause a GUI dialog: nobody may be
  there to answer it, and a test that waits on it hangs. A throwaway keychain
  stays unlocked for its whole use and is deleted after it. A case that would
  prompt (a locked keychain, a protected folder read, a permission request) is
  documented, not probed. Validation: review.

- testenv.R12: Cleanup first tries `RemoveAll`. On failure it makes
  directories owner-writable, without following symlinks, and retries.
  The root is private (0700); a concurrent writer of the same user is outside
  the isolation boundary. Read-only module files need no mode change: unlinking needs a writable
  parent. `Isolate` returns cleanup errors; setup errors include any cleanup
  failure. `Main` prints a final cleanup failure to stderr but preserves the
  test exit status: leftover disk state needs attention, but is not evidence
  that a passing test failed. Cleanup touches only the root this call created.
  `Isolate` does not resolve or override Go cache configuration. A test
  that starts the `go` tool uses temporary caches under its isolated home
  by default, and this cleanup removes them, including read-only
  module-cache directories.
  There is no age-based sweep: directory mtime alone does not prove an old
  run has stopped, so killed-run leftovers remain for owner cleanup.
  Tests: `TestCleanupRemovesReadOnlyModuleCache` (the initial removal must
  fail), `TestCleanupLeavesSymlinkTargetAlone`,
  `TestCleanupReportsPersistentFailure`.

- testenv.R14: Test cleanup stops hosts with `StopHosts`: it re-reads the
  records and kills the recorded hosts on every pass until none holds its
  session's lock. A host launched just before the driver stopped may record
  itself after a single kill read the records, then take the lock and hold it.
  A test host records itself before it locks, so a held lock is a recorded
  host's. The caller's bound (5 s, scaled under -race; 10 s in host tests)
  covers a starting host's record and lock and the release after the kill;
  on expiry cleanup fails
  naming the directory. A host that records and locks between the last pass
  and `RemoveAll` is left to `StopWithParent` (testenv.R3); one that starts
  after `RemoveAll` cannot record and exits. Test:
  `TestStopHostsKillsAHostRecordedLate`.
- testenv.R18: `StubServiceManagers` also sets the test's own empty `HOME`,
  where launchd and systemd units live. The package `HOME` of `Main` is
  shared by the package's tests and by every `-count` run, so a unit one
  test wrote was there for the next (a refused install then saw a unit;
  status before install saw one). Test:
  `TestServiceStubGivesEachTestAnEmptyHome`.
- testenv.R19: `HotJournal` makes a real hot rollback journal: a
  transaction on a small page cache spills pages into the main file, and
  the database and its `-journal` are copied while it is open; the
  source rolls back. It fails unless the copy's journal has SQLite's
  journal magic and its main file differs from the committed one. Test:
  `TestHotJournalIsJudgedByItsCommittedState` (task).
- testenv.R20: `Main` sets `SHELL` to a stub login shell: `-ilc` runs the
  command in the test's own environment, anything else prints the Marker
  and exits 97. So a command that takes the owner's login shell
  environment (cli.R110, supervisor) never runs the owner's rc files or
  takes their PATH; a test that needs a login shell's variables provides
  its own `SHELL`. Test: `TestLoginShellIsStubbed`.
- testenv.R57: A repository above the temporary roots is not the tests'.
  `Isolate` sets `GIT_CEILING_DIRECTORIES` to the parent of its root, the
  temporary directory where `t.TempDir` makes the tests' directories too;
  `scripts/smoke.py` sets it to its run root. So a stray repository there or
  above (git's "dubious ownership") never makes a plain test directory part of
  one, and the repositories a test makes below it are found as before.
  `worktree` calls `Main` for its git tests; with a ceiling set,
  `worktree.Checkout` leaves the answer to git (worktree.R8).
  `check-docs-test.py` runs `check-docs.py` with the fixture's parent
  as the ceiling, so its no-history fixture never reads the history of a
  repository holding the temporary directory. A ceiling cannot override an
  explicit repository, so `Isolate` also unsets git's repository-local
  variables (`worktree.RepoEnv`, git's own `rev-parse --local-env-vars` list:
  `GIT_DIR`, `GIT_WORK_TREE`, …) and smoke those git lists at its start: an
  inherited `GIT_DIR` never takes a fixture's git commands elsewhere. Smoke
  puts a stray empty repository in its root and checks that its plain
  directory is still outside git. Tests:
  `TestStrayRepositoryAboveTempRootIsIgnored`, `TestRepoEnvIsGitsList`;
  validation: `scripts/smoke.py`, `check-docs-test.py`.
- testenv.R59: A test that reaches a loopback server through a CONNECT
  proxy uses `ConnectProxy`. It reads the tunnel through the server's
  buffer, so no byte is lost: Go's server reads ahead, sometimes the first
  byte of the client's TLS hello, and three tests' own proxies dropped it
  ("first record does not look like a TLS handshake"). The test's cleanup
  closes both ends of every open tunnel and waits for them, at most 10 s; a
  dial takes at most 5 s. Tests: `TestConnectProxyKeepsTheFirstBytes`,
  `TestConnectProxyEndsItsTunnels`.
- testenv.R69: No test binary reaches the real launchd or systemd, whatever
  its PATH and HOME: the job's label and the owner's user id are the same in a
  test. `supervisor.command`, the one runner of the managers, runs only a
  script in a test binary, and every stub is one; without a stub it refuses.
  Test: `TestNoTestReachesARealServiceManager`.

## Code map

- `internal/testenv/testenv.go`: `Isolate` and `Main`.
- `internal/testenv/service.go`: recording `launchctl` and `systemctl` stubs with a test's own `HOME`, the old launchd label's state kept apart (supervisor.R9, testenv.R18).
- `internal/testenv/owned.go`: owned-process records, identity-checked signals (`SignalRecorded`), the lock holder, the host stop at cleanup, the parent watch for test hosts.
- `internal/testenv/ready.go`: `Ready`, the wait for an in-process daemon's ready line.
- `internal/testenv/serve.go`: `Serve`, an in-process daemon started on `Ready` and stopped at cleanup.
- `internal/testenv/scale.go`, `scale_race.go`: `Scale`, step bounds under -race.
- `internal/testenv/refused.go`: `RefusedSocket`, a socket file that refuses every call.
- `internal/testenv/eventually.go`: `Eventually`, a poll under a `Scale`d bound.
- `internal/testenv/await.go`: `Await` and `Stacks`, a bounded wait that names what did not end (testenv.R30).
- `internal/testenv/connectproxy.go`: `ConnectProxy`, the tests' CONNECT proxy on loopback (testenv.R59).
- `internal/testenv/deletehost.go`: the delete-only test host's arguments and lifetime.
- `internal/testenv/ledger.go`: raw fixture connections with the store's DSN policy; `HotJournal` (testenv.R19); `UnknownCleanup`, the cleanup facts as an older ledger left them.
- `internal/testenv/walmeter.go`: `WALMeter`, the ledger's log frames, commits and checkpointed pages from SQLite's own files (task.R212, executor.R51).
- `internal/testenv/template.go`: `Template`, a file built once per test process and copied per test.
