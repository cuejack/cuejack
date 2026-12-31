# Host: lifetime

## Purpose

The host process itself: who owns a session directory, how a host starts,
when its link ends, when an adapter may start beside what an earlier one left,
and the look at the adapter's processes each second. Part of the host module;
its purpose, other rules and code map are in host.md.

## Rules

- host.R1: One host owns a session directory through `host.lock`, held
  until its process exits (host.R78). A host
  that cannot take it, or whose session is closed, acts on nothing and exits
  non-zero saying why. While it is held, `Launch` starts nothing and returns
  `ErrHostRunning`; the daemon reports that and retries. The `Running` probe
  blocks forks while it holds the lock, so no child keeps it. The adapter
  runs in its own process group, registered from its start. One `stopping`
  state (shutdown, close or a journal failure) prevents further adapter
  starts and sends; shutdown stops an adapter also while it initializes. The
  host never signals a process an earlier host recorded. No adapter starts
  while the previous adapter's group or recorded descendants exist (bounded
  wait; host.R111). A live group id is the old group unless the process
  with that pid is shown to be another than the leader `adapter_started`
  recorded: on macOS by the kernel's start time in UTC (`startUtc`), another
  process when it is more than 2 s later; on Linux by the boot id and the
  start ticks of `/proc/<pid>/stat` (`bootId`, `startTicks`), another
  process when either differs. A record without them compares the UTC start
  with the record's time on macOS and blocks on Linux. A group without a
  process of its pid, a start that cannot be read or compared, or another
  platform blocks. Owner resolution reads the group the same way (host.R14).
  Recorded descendants are compared by their start in UTC (host.R66).
  Tests: `TestOrphanAdapterGroupKeepsTurnUncertain`,
  `TestOrphanAdapterGroupBlocksNextAdapter`,
  `TestAdapterFenceSeesAReusedGroupID`,
  `TestAdapterFenceAcrossTimezones`, `TestAdapterFenceInADSTFold`,
  `TestAdapterFenceLinuxIdentity`, `TestCloseRefusedWhileActive`,
  `TestSignalDuringInitializeStopsAdapter`,
  `TestRelaunchWhileOwnerExiting`,
  `TestRunningProbeDoesNotLeakLockIntoForks`,
  `TestFailedStopDoesNotReuseAdapter`.
- host.R103: The link's listener closes only when the host ends. Any other
  `Accept` error ends the host process at once, as a crash does: one line
  in host.log names the error, the process exits with status 1 without a
  stop and without a record, and the lock is free. A host that stops
  accepting would otherwise keep the lock while every dial waits in the
  backlog, and the daemon would never start one that serves. What follows
  is the crash path: the adapter normally exits on its stdin's EOF, and
  the next host checks, never signals, the recorded group and descendants
  (R1); it recovers a running turn as interrupted or uncertain and never
  sends its prompt again (R5). An unsynced journal tail is what a crash
  leaves; an acknowledged record was synced. The daemon starts the next
  host when the session is wanted, on its backoff (up to 5 s), also when
  every start fails the same way. No retry in the host: Go already retries
  the transient errors of accept(2). Tests: `TestAcceptFailureEndsHost`.
- host.R104: `Launch` takes `host.lock` itself and hands it to the host
  it starts (descriptor 3, named by `CUEJACK_HOST_LOCK_FD`), so the
  session is owned from the moment `Launch` returns: `Running` is true and
  a second `Launch` starts nothing while the first host starts. The host
  keeps that descriptor only when it is the directory's own `host.lock`,
  closes it on exec and removes the variable, so no child of the host
  holds the lock after the host exits. A host started any other way takes
  the lock itself, and a loser still exits saying why (R1). The
  binary-swap window is accepted (no compatibility with older builds,
  federation.R110): while a daemon of this build runs and its executable
  path holds a build before this rule (a rollback, between the app swap and
  the daemon restart of an install), each launch succeeds but
  the child loses the lock to its inherited descriptor and exits. The
  driver relaunches on its bounded backoff (up to 5 s), the work waits
  with host-unreachable and nothing is sent; the daemon's restart on the
  executable's build runs it once. Tests: `TestLaunchOwnsSessionAtOnce`,
  `TestInheritedLock`, `TestHostOfAnotherBuildWaits`, `TestMain`.
- host.R109: A link call whose connection reaches EOF before the answer
  fails with "the link to the host closed before it answered", then the
  link error. The EOF tells only that this connection ended at the
  host's side: the host process ended (a signal, a crash, a journal
  failure, its exit after `close`), or the host closed this one
  connection (its peer ended, for example on a frame over the limit).
  The driver steps a session one at a time and ends the step that sent
  `close` (executor.R61), so its own calls (a sleep too) never meet the
  session's close: for them it is no expected end and stays an error in
  the daemon log. A host ended by SIGKILL or SIGTERM while its sleep held
  session/close gave the line "sleep: acp: peer disconnected: EOF". Test:
  `TestRestartRecoveryWithoutNonce`.
- host.R112: While an adapter runs, turn or no turn, the host looks at its
  processes each second (host.R13), so an idle session pays for it. On macOS
  the look reads the kernel's process list in the host itself
  (`kern.proc.all`) and starts no process: a `ps -A` for each look cost 3 to 9 %
  of a core per idle session, and `ps` never shows the CPU of ended children.
  It reads only the pid, the parent, the group and the start. The kernel's
  start is the one `ps` prints, so the identity is host.R66's: a host that
  journals with one reader and checks with the other, also across an update,
  sees the same process. The look that a report asks for (`reportProcesses`)
  is the same one. The other readings (a stop's snapshot, a check by pid, the
  background work) stay `ps`: they are rare. Linux keeps `ps`: `/proc` gives
  a start in ticks since boot, and procps makes the time from it with a boot
  time and a rounding of its own, so a second reader could give one process
  two identities. The tick stays one second: a longer one can miss a process that detaches. Tests:
  `TestPeriodicLookStartsNoProcess`,
  `TestWatchedTableGivesTheIdentityOfPS`,
  `TestRecordedIdentityOutlivesTheReader`.

## Code map

`internal/host/`: `spec.go` (the lock, `Launch`), `link.go` (the link's
listener and client), `host.go` (`watchProcesses`, the adapter's start),
`procs_darwin.go` and `procs_linux.go` (`watchedTable`).
