# Test environment: tests under load

## Purpose

How tests stay correct when several agents test on one machine at once:
waits for a state or a step instead of a total deadline, and which tests
run in parallel. Part of the testenv module; its purpose, other rules and
code map are in testenv.md.

## Rules

- testenv.R5: Tests do not fail on load. Several agents test on one machine
  at once, and -race makes migrations and JSON handling many times
  slower, so a fixed total deadline fails a correct run. A test that
  serves a daemon in process gives it a `Ready` as its ready output and
  waits for the ready line (both sockets listen) or for the daemon to
  stop; a daemon that does neither is left to the package timeout. A
  wait for work that advances in steps fails when no step was observed
  for a step limit (`executor` tests: `stepLimit`; their task wait counts
  any change of the task or of its host's journal as a step, never a
  read's own time, `TestProgressIsStableWithoutAStep`), not at a total. A step bound measured without -race is scaled for it by `Scale`
  (3 times). A deadline stays only where the test measures time. A test
  that needs a state before it acts waits for that state, not for a sleep
  or for text that also reads before it: the daemon stops once the
  notices wait is in its handler (a goroutine stack names it; a request
  that ends first fails the test at once with its error), and a
  pairing's first error is awaited, not the text "not tried yet". Tests:
  `TestUnixSocketLifecycleAndOwnership`,
  `TestNoticesWaitSocketDeadlinesAndShutdown`,
  `TestPairBackUnreachable`,
  `TestNoticesWaitForTheHandlerEndsWithTheRequest`,
  `TestManyLargeApprovalsFlow`,
  `TestHelloStaysBoundedWithManyPendingApprovals`,
  `TestSlowJournalAppliesBackpressure`, `TestServeWaitsForReady`,
  `TestServeFailsWhenTheDaemonStopsBeforeReady`,
  `TestClaudeChildLeavesNothingBehind`, `TestCrashAtEachJournalStep`,
  `TestStdioTimeoutEndsOnlyItsOwnChild`, `TestUsageVersionBound`,
  `TestVersionCheckCannotHang`. A test waits for the state its check
  reads, not an earlier one: a close preview names the turn it waits for
  until that turn ended, and a turn's options are recorded before the
  adapter reads the prompt, so a check of either waits for the turn's
  end. A host window that a test's late report must reach is one step
  bound (`lateReportEnv`). A window that checks that a session does not
  step opens only once the driver says it waits after a step that left
  no ledger wake pending (`SetWaited`). A wait never looks for a state
  the code under test leaves on its own (the poll can miss it); such a
  test steps the code by hand (the delivery test of an interrupt that
  landed). A deadline never also covers a process start the test does
  not measure: the test waits for the event it means, or a call that
  starts one outlasts the code's own bound (host prompts: 3 min past the
  2 min setup bound). The Tokens page's script test has a clock that only
  the test moves (`tokens.test.cjs`): the page holds an answer back while
  its spinner shows, so on the real clock a slow run reads the spinner.
  A goroutine that draws with AppKit or Core Animation is locked to its
  thread, a subtest's too (`islandTest`): transactions, graphics states and
  autorelease pools belong to the thread, and load can move an unlocked
  goroutine to another one. A socket that must refuse a call is bound and
  never listens (`RefusedSocket`): a listener that closed still takes calls while a child
  that a parallel test forked holds a copy of it, until the child's exec,
  and the call reads EOF (`TestClientSaysWhenToStartTheDaemon`). A package's limit only ends a hang (testenv.R24).
- testenv.R10: Tests that start processes run in parallel when each owns
  its state (its temp root, processes and journal). A test stays serial
  only when it changes process-wide state (`t.Setenv`, a package hook
  such as `signalGroup` or `psTimeout`) or asserts an elapsed-time bound;
  Go runs the serial tests before the parallel ones resume. A test that
  waits out a bound of the code under test, where its claim does not
  depend on the bound's length, sets a short bound for its own host
  through a test-only seam (`service.Waits`, `CUEJACK_TEST_PS_TIMEOUT`),
  never by changing the production default. No test replaces another
  package's process-wide variable (`crypto/rand.Reader`, `time.Local`),
  even serially: a goroutine an earlier test left (an http2 health check)
  still reads it; the code takes a seam instead
  (`task.Store.SetHandleRandom`). Tests: `TestHungPSStillStopsAdapter`,
  `TestBlockedWriteCannotDelayCancel`, `TestCrashAtEachJournalStep`.
  `internal/local` tests run in parallel too, each with its own daemons
  and state, for the reasons of the ledger packages below (a restart on
  a used state directory is safe: local.R80), also a test whose
  machines call each other (`newFedDaemon`). Such tests hold one of two
  pair slots while the package's other tests run beside them; under
  -race they stay serial (`pairParallel`): all of them at once starved
  their daemons (views, sends and calls passed their bounds), and two
  at a time beside the other tests doubled the package's time.
  Their daemons keep the product's remote wait (8 s); a test whose
  claim is not about it and whose remote work outlasts it sets its own
  with the reason (the delayed controls test). The view worker's backoff and malformed-owner-answer cases run
  on `testing/synctest`'s virtual clock, through the real worker and client
  decoder; TLS and socket lifecycle stay in the local integration tests.
  Tests: `TestViewWorkerBackoff`,
  `TestOwnerSyncRefusesAnswersThatAreNoDocument`.
  The ledger packages (`task`, `rc`, `service`, `mcp`, `cli`, `delivery`)
  run their tests in parallel too, each on its own ledger copy. A test
  there stays serial when it patches a package variable (a clock, a crash
  hook, the migration list, a timeout), sets the
  environment or working directory, stubs the service managers, reads
  goroutines or profiles, asserts an upper elapsed-time bound (two calls
  inside a real delivery window are one), or starts a
  daemon on a state directory that a daemon of this process used before:
  a child that a parallel test forks keeps the old daemon's lock until it
  execs, so the new daemon can find the lock taken.
  A lock-semantics test can run in parallel when it owns its connections and
  controls the locking order. `TestImmediateTransactionsSerializeWriters`
  pins two connections and gives only its contender a zero busy timeout: it
  observes refusal at BEGIN before any read, then reads committed state after
  release. It does not require writer/scheduler fairness within 5 s. The
  production busy timeout must not be raised to make contention pass. Normal
  timeout and durability pragmas remain separately asserted by
  `TestEveryConnectionGetsDurabilitySettings`.
- testenv.R46: An `executor` test whose wait saw no step (`stall`)
  reports its message and dump first. Then it sends SIGQUIT to the hosts,
  fake agents and bridges the test recorded, and to the groups they lead,
  through the identity check (testenv.R2). Go writes their goroutine
  stacks to host.log and adapter.stderr, which the failure shows. The
  wait is only for processes that still have their recorded identity. The
  identity reads and the wait end together, at 5 s or a second before the
  test's deadline. Tests: `TestStallQuitsRecordedProcesses`,
  `TestStallCollectionEndsAtItsDeadline`.
- testenv.R47: A flake fix searches its file and its package, and the
  other packages' tests that use the same helper, for the same cause (a
  bound that also covers a fake's start, an assumed order) and fixes
  every instance in the same branch; its report lists what it searched
  and found (else one cause comes back). Untested (a process rule).

## Code map

- `internal/testenv/ready.go`: `Ready`, the wait for an in-process daemon's ready line.
- `internal/testenv/serve.go`: `Serve`, an in-process daemon started on `Ready` and stopped at cleanup.
- `internal/testenv/scale.go`, `scale_race.go`: `Scale`, step bounds under -race.
