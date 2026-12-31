# Test environment: lanes

## Purpose

How development checks share one machine: the machine-wide lanes of slots
(`scripts/heavyslot`), their queues, priority and hold bounds, and the
scripts that take a lane themselves. Part of the testenv module; its
purpose, other rules and code map are in testenv.md; the reports are in
testenv-tooling.md; the gate is in testenv-gate.md. The iOS targets and
the scripts that take their lane (testenv.R16) are in testenv-lane-scripts.md. The hold log and the run log (testenv.R36,
R37, R54, R55) are in testenv-records.md.

## Rules

- testenv.R9: Development checks run in machine-wide slots of a lane
  (testenv.R22).
  `bin/heavyslot` (`scripts/heavyslot`; the exit status passes through)
  takes an exclusive flock on one file for every checkout,
  `cuejack-dev/heavy-check.lock`, `.1` and so on (the light lane:
  `light-check.lock`, `.1`, `.2`) in the user's configuration directory
  (`os.UserConfigDir`, `~/Library/Application Support` on macOS), outside
  cache cleaners (never
  `/tmp` or `~/.cuejack`). It refuses a directory that is not the user's
  with mode 0700, and a file (opened with `O_NOFOLLOW`) that is not the
  user's regular file with mode 0600. It writes its worktree, target,
  pid and start time into the lock and runs the command as the leader
  of a process group of its own, with standard input from /dev/null (the
  group is not the terminal's foreground group). It forwards SIGINT,
  SIGTERM and SIGHUP, from the terminal or sent to it alone, to the whole
  group, and holds the lock until every process of the group has exited,
  saying so while a process outlives the command; then it returns the
  command's status. So a wrapper (`sh -c`) that dies
  of a signal cannot leave its build running outside the slot. The kernel
  frees the lock when the helper exits; a SIGKILL to the helper alone
  frees it while the group still runs. Waiters take the lane's slots in arrival order: each
  appends its pid, start time, class and record to the lane's queue
  (`heavy-check.lock.queue`); only the first tries the slots and leaves
  the queue when it gets one. A
  flock on `heavy-check.lock.queue-mutex`, never replaced, guards each
  change, which replaces the queue by rename, so a process that dies at
  any point leaves a whole queue. The start time is RFC 3339 UTC, read
  with ps in the C locale and UTC, so waiters whose shells set different
  locales or zones agree. An entry goes only on proof that its
  process is gone (pid absent, or ps shows it started at another time), never for
  time, so a killed waiter or holder never blocks the queue; an entry whose
  start is in another form (written by an earlier helper) goes only when
  its pid is free. A waiter whose own entry was removed says so and queues
  again. A helper built before the queue ignores it and can pass the
  queue; one built before lanes shares the heavy lane and its queue
  (its three-field lines are normal entries). A helper built before the
  lane followed the machine knows only the first two slots, and its
  simulator takes both: new holders take the last free slot first, so
  those two stay free as long as they can; a new holder runs beside it,
  and it waits at the head of the queue, not passed, until both are free.
  On a machine with one slot, an old Go run on `.1` can be beside a new
  simulator. That costs load or a wait, never a deadlock, and ends when active
  checkouts merge main (every make target builds the helper again from its
  checkout's source). Helpers built before the move from cache to
  configuration use a different lock: let their checks finish, then rebuild
  helpers in every active checkout before starting more checks. A waiter
  prints the holders and its place when it starts to wait (again when either changes), and the time waited with both every 60 s.
  `HEAVY_CHECK_PARALLEL=1` skips the slot. Tests and their timeouts do
  not see the slot; the helper's tests use their own lock files and end
  with their test, also an aborted one: a command that waits for a file
  also ends when the file's directory or its parent helper is gone, and
  after 60 s. These tests give the helper a small machine, whose heavy lane
  has one slot. Tests:
  `TestTwoHoldersSerialize`, `TestKilledHolderReleases`,
  `TestParallelEscapeSkipsTheSlot`, `TestCheckoutsShareOneSlot`,
  `TestSymlinkAtLockPathIsRefused`, `TestWrongModeLockIsRefused`,
  `TestExitStatusPassesThrough`, `TestTermReachesTheCommand`,
  `TestWaiterEndsWithItsTest`, `TestWaiterEndsWhenItsTestAborts`,
  `TestWaitersTakeTheSlotInArrivalOrder`,
  `TestDeadWaiterAndHolderAreSkipped`, `TestCrashBeforeCommitKeepsTheQueue`.

- testenv.R22: Two lanes, each with its own queue, chosen by cost. `light`
  has one slot for each 3 CPUs, at least three: `make check`, a `RUN`-filtered `make test`, `ios-kit`,
  `ios-contract`, `relay-interop`, `menubar-shots`. `heavy` has one slot
  for each 6 CPUs and each 20 GiB of installed memory, whichever allows
  fewer, and at least one (24 CPUs and 128 GB: four; 8 CPUs, or 32 GB: one):
  `make test` of whole packages or the module, `make race`, `make smoke`,
  every target that builds the iOS app or boots a simulator, and any timed
  measurement. Every hold takes one slot; there is no setting. Unreadable
  memory gives one slot, said. Memory is the limit: a simulator with its build
  uses about 6 GB; the rest of a place is for the agents. A light hold uses less than one
  core on average. With two heavy slots or more, a heavy command gets
  `GOMAXPROCS` and go's `-p` (appended to `GOFLAGS`) of half of the CPUs, and
  the helper says so; with one it keeps the caller's. A timing failure under
  load keeps its path (marked, rerun alone, testenv.R31). `make help` prints
  the rule. The lanes do not wait for each other. A caller names its lane with
  `-lane`; the Makefile targets set it, and a bare call takes the heavy lane.
  The head of a lane's queue takes any free slot of the lane. Order within a
  lane is first come, first served (the queue of R9). A dead holder's slot is
  free at once (flock), a dead waiter's entry goes (R9). The helper sets
  `HEAVYSLOT_LANE` for its command, which the scripts of R16 read. A run with
  `HEAVY_CHECK_PARALLEL=1` takes no slot and otherwise runs as with one: its
  command leads a group of its own, the helper forwards signals to it and
  waits for the group. Decision:
  the decision log, "2026-12-24 — The heavy lane follows the machine". Tests:
  `TestLightLaneHoldsThree`, `TestHoldersFollowTheMachine`,
  `TestHeavyLaneHoldsWhatTheMachineCarries`, `TestOldHelperSharesTheLane`,
  `TestDeadLightHolderFreesItsSlot`, `TestUnknownLaneIsRefused`,
  `TestEntryOfAnEarlierHelperIsNormal`, `TestNoSlotRunEndsItsChildOnTerm`,
  `TestScriptTakesTheHeavyLaneItself`.
- testenv.R23: `-urgent` (`make … URGENT=1`) queues a waiter after the
  urgent waiters already queued, ahead of every other; it never stops a
  holder, and it says so when it starts to wait. Only the orchestrator's
  gate of a merge candidate and a task whose brief says it is urgent use
  it. Test: `TestUrgentWaiterGoesFirst`.
- testenv.R28: Every hold has a bound (`-max-hold`): `HOLD` per make
  target (check 15m, test 20m, race 40m, ios-testflight 60m, others 30m;
  about twice the longest measured run), `slot_max_hold` for a script that
  takes its lane itself (default 30m),
  30m for a bare call. A run that hangs without using the CPU would else hold
  the lane for all. Past the bound the helper sends SIGTERM to its own command
  group, SIGKILL 10 s later, says so in the holder's output, writes a note
  beside the lane's lock that the waiters print, frees the slot and exits
  124. It signals only that group, and never after its wait saw the group
  gone; a process that left the group (setsid) is outside it, as in R9.
  The holder record names the bound. Test:
  `TestHoldBoundEndsTheCommandGroup`.
- testenv.R61: A lane's command and its children yield to everything else on
  the machine; an `-urgent` one keeps the caller's priority. macOS: the QoS
  clamp `utility` (`taskpolicy -c`), below the daemon and its agents
  (supervisor.R2) and the owner's apps. `nice` changes no priority there. Linux: `nice -n 10`. A simulator is started by launchd
  and does not follow. A lower priority frees no memory: for that the lane
  has its slots (testenv.R22). Test: `TestCommandYieldsUnlessUrgent`.

## Code map

- `scripts/heavyslot/main.go`: the lanes, their slots, queues and hold bounds (testenv.R9, R22, R23, R28).
- `scripts/heavyslot/yield_darwin.go`, `yield_other.go`: the lower priority (testenv.R61).
- `scripts/heavyslot/memory_darwin.go`, `memory_other.go`: the installed memory (testenv.R22).
- `Makefile` (`SLOT`, `LIGHT_SLOT`, `HOLD`, `LANE`, `URGENT`, `help`): which target takes which lane (testenv.R16, R22).
- `scripts/heavy-lane.sh`, `heavy_lane.py`, `check-lanes.py`: a script that takes its lane itself, and the check (testenv.R16).
