# Host: stop and recovery

## Purpose

How the host stops an adapter and proves its processes are gone
(termination evidence), how it recovers a turn after a restart or a lost
adapter without re-executing it, and how the owner resolves an uncertain
turn. Part of the host module; its purpose, other rules and code map are in
host.md.

## Rules

- host.R13: The CLIs run tool commands outside the adapter's process group, so the
  group alone is not termination evidence.
  - To stop an adapter, the live host:
    1. snapshots its descendants by parent pid;
    2. fsyncs that exact set (`stop_snapshot`), or the fact that it could not be
       taken, before any signal;
    3. kills the group, then every descendant seen earlier and not in the
       snapshot that still has its identity (a job its parent's exit left
       behind; one whose identity changed is gone), then the snapshot's
       processes and the groups they lead.

    Immediately before signalling, it re-reads each target's start time and group
    and skips a mismatch, which it journals as unverifiable. On every path the
    adapter's own group is signalled only while its leader is unreaped or once
    that pid is verifiably free: a reaped adapter is released before its exit is
    journaled, and `DiscoverCatalog` kills before it reaps. Residual: a reap and pid
    reuse between check and signal. Once the adapter exited it signals the
    descendants seen earlier again while they keep their identity (a kill
    skipped because a read of their identity failed, as ps can under load,
    is not the last try). Finally it confirms the group, the snapshot and
    every descendant seen are gone.
  - While an adapter runs, its descendants are journaled each second, identified
    by pid and start time.
  - After a restart, the journaled set (periodic and stop snapshots) is checked,
    never signalled.
  - Process listing, reading its output included, has one bound (10 s,
    8 MiB; `StartDrained`); a timeout means unknown. A pid
    is gone only on `kill(pid, 0)` ESRCH, never from `ps` output (procps skips
    unreadable `/proc` entries and exits 1 silently). Nil or EPERM means it
    exists; only the `ps` identity shows it is ours. Else unknown: the
    verified adapter group is still killed and the stop is unverifiable.
  - Anything that survives or is unverifiable leaves the turn `uncertain`.
  - `host_started` records the host's own group and start time, for
    identity-checked cleanup (`SignalIdentified`).

  Boundary: work that detached before the host observed it is not tracked. Tests:
  `TestEscapedDescendantKilledBeforeStopEvidence`, `TestReportListsTheTurnsProcesses`,
  `TestRestartWithSurvivingDescendantIsUncertain`, `TestStopSnapshotDurableBeforeSignals`,
  `TestKillSnapshotChecksIdentity`, `TestHungPSStillStopsAdapter`, `TestFailedPSIsNotStopEvidence`,
  `TestReapedAdapterIsNeverSignalled`, `TestListingReadsOutputThatLagsTheExit`,
  `TestListingOutputSharesTheBound`, `TestFailedIdentityReadStillStopsTheJob`.
- host.R66: A process identity (`Proc`: pid, group, start) has one
  reading, the same for every reader whatever its locale and time zone:
  `ps -o lstart=` runs with `LC_ALL=C TZ=UTC0`, and the start is kept as
  RFC 3339 UTC to the second (`2026-11-03T06:35:09Z`). The macOS
  adapter leader's start (host.R1) uses the same reading, and the look of each
  second gives the same text from the kernel (host.R112). Without it, ps
  prints the start in the caller's language and time zone, which differ
  between a shell and the launchd daemon, so a host, a later host, the
  daemon's cleanup and a test or script could disagree about one process. A
  recorded start in any other form (empty, or the local-time text an older
  Cuejack journaled) is unknown: it never matches, so `SignalIdentified` skips
  it, and a pid that exists with it is `unreadable` (`classify`), never gone;
  a pid that no process has is gone in any form. Such a record still shows a
  reused pid when the process with the pid now started more than 2 s after the
  journal record that holds it (`Proc.Seen`): the recorded one ran then, so it
  is gone, as a leader record without a start (host.R1). A host from before
  the upgrade keeps its own readings until it ends; a later host that replays
  its journal treats each other such record whose pid is in use as unknown:
  recovery or a new adapter waits for it (host.R1, host.R5), and the fence
  error says how to settle it.
  - Owner settlement: a resolve with `confirmStopped` (host.R14) journals,
    in its `resolved` record (`settled`, `group`), the turn's records that
    are unknown in this way; a purge with `confirmStopped` makes the
    delete-only host journal them first (`processes_settled`, host.R45).
    Replay drops them from the last adapter's recorded descendants, so the
    next prompt, a restart's recovery, the earlier-adapter checks and the
    delete-only host no longer wait for them. A record with a
    current-form start is never settled: a visible one still refuses.
    Nothing is signalled on such a record.

  Residual: on Linux ps derives lstart from the boot time, so a clock step
  can move it. An open session whose next adapter waits for such a record
  without an uncertain turn has no settlement of its own; the owner closes
  it and purges with `confirmStopped`. Tests:
  `TestIdentityIgnoresLocaleAndZone`, `TestOldFormStartIsUnknown`,
  `TestOldFormRecordSeesALaterHolder`,
  `TestSettlementKeepsComparableProcesses`,
  `TestLegacyResolveSettlesTheAdapterFence`,
  `TestLegacyEvidenceOfAClosedSessionNeedsPurgeConfirmation`,
  `TestConfirmationNeverSettlesAVisibleProcess`,
  `TestPurgeConfirmsUncomparableProcesses`.
- host.R5: Recovery never re-executes, after a host restart or after losing
  the adapter while the host lives. Termination evidence is host.R13: the adapter's
  processes are gone, either stopped by this host or observed gone within a bounded
  wait after a restart. Without that evidence the turn is `uncertain`, and no new
  adapter opens the session.

  With the evidence, `session/load` is searched for the nonce. Found means the
  turn is `interrupted` and its partial activity is handed over. Missing means
  `uncertain`, which blocks the session until owner resolution (host.R14).
  The search streams over the replayed user text, chunk by chunk, with the
  answer a search of the whole text gives: between chunks it keeps only the
  last bytes of the nonce line's length minus one, so a long replay (from
  claude-agent-acp 0.106.0 also the history before each compaction) does not
  grow it.

  Tests: `TestRestartRecoveryFindsNonce`,
  `TestRestartRecoveryWithoutNonce`, `TestNonceScanStreams`,
  `TestAdapterCrashIsInterruptedWithPartialActivity`,
  `TestOrphanAdapterGroupKeepsTurnUncertain`,
  `TestLoadReplayIsNotActivity`.
- host.R14: `_cuejack/resolve` records the owner's verification that an
  uncertain turn's work stopped. It names that turn like any control,
  needs a reason of at most 4 KiB, and acts only on an `uncertain` turn,
  which becomes `resolved` and no longer blocks. Unless recovery already
  proved termination, the turn's own execution processes (its adapter's
  group and the descendants recorded for it, not an adapter started later
  for a history load) must be gone. Each recorded process is judged
  alone (`classify`): `visible` (it exists with its recorded start
  time), `gone` (no process has the pid, or it has another start time)
  or `unreadable` (its identity cannot be read, including any ps failure
  for it); ps keeps every row it read whole, also when it exits
  non-zero. A visible process is always refused (`conflict`), also with
  `confirmStopped`. When the stop could not observe every process (the
  snapshot's `unverifiable`, replayed with the turn) or one is unreadable
  now, an empty list proves nothing and resolve conflicts unless
  `confirmStopped` asserts the stop. Its `basis` is `verified` or
  `owner-asserted` (owner evidence, not host verification). A repeat
  returns the resolved turn; any other phase conflicts. The prompt is
  never resent. The daemon sends it only after the owner-socket
  `resolve` operation. Tests: `TestOwnerResolutionUnblocksUncertainTurn`,
  `TestResolveNeedsExecutionGone`, `TestUnverifiableStopNeedsOwnerAssertion`,
  `TestResolveRefusesVisibleBesideUnreadable`,
  `TestFailedListingKeepsRowsOnlyForClassify`.

- host.R52: A turn that ended without a report and without a cancel is
  idle (host.R10) also when the host restarts after its `turn_end` and
  before its `idle`: recovery records the missed `idle`. `turn_end`
  carries the turn's harness error (host.R21), classified before the record
  is durable, with `classified`; one function (`idleOf`) makes the idle
  from that record at the turn end and in recovery, so a Codex diagnostic
  that only the lost host saw survives the restart. A `turn_end` without
  `classified` (an older host) gives the harness error "Unknown. The host
  restarted before it recorded the turn's harness error": unknown is never
  a clean idle (a routine run is then a failed check, schedule.R22). A
  recovered idle has no background list; it records `backgroundUnknown`.
  Tests: `TestRecoveredIdleKeepsTheHarnessError`,
  `TestCrashAtEachJournalStep`.
- host.R101: `turn_end`, and the `idle` made from it (`idleOf`), carry
  `toolsFailed`, the number of the turn's tool calls, when the turn
  started at least one and each one's latest ACP status is `failed`.
  A call counts only from a valid `tool_call` of the turn; a
  `tool_call_update` for a call the turn did not start (one of an
  earlier turn) changes nothing. A call still pending or running, any
  other status, no call, any tool frame of the turn without a readable
  id, or more calls than the turn remembers (512) gives none: the host
  does not claim what it did not see. Only the count is carried, never
  tool output (task.R236). Tests: `TestToolFailureCounts`,
  `TestIdleRequiresCompleteCurrentTurnToolEvidence`,
  `TestIdleNoticeSaysEveryToolCallFailed`.

- host.R110: An adapter can live on after its agent process ended (killed,
  out of memory, crashed). The host treats it as lost when a prompt's error
  says so: ACP's `-32002` with this session's id in `data.sessionId`, from any
  adapter, or the error its plugin knows (`LossReader`, harness.R136). It
  stops that adapter by host.R13 before it records the turn's end, so the
  wakes go (host.R33) and the next prompt starts a new adapter (host.R55).
  A stop without evidence leaves the turn `uncertain` (host.R13, host.R14).
  - The failed prompt is never sent again: neither error proves that nothing
    ran (host.R5). The turn's harness error says that the agent had ended,
    whether the journal has activity or a report for this prompt, and that the next message starts it
    with its memory.
  - An agent that ended between two turns is seen at the next prompt.
  Tests: `TestAdapterThatLostItsAgentIsReplaced`,
  `TestPromptWithoutASessionIsNotSentAgain`,
  `TestUnprovedStopOfALostAgentIsUncertain`.
- host.R111: A new adapter waits for all recorded descendants of the previous
  one: nothing shows which of them can still write. An adapter that exits by
  itself while idle has no stop, so before the wait the host signals the
  recorded descendants of an adapter it started itself, by identity as in
  host.R13; never a group by its remembered id, which can be another's now.
  An earlier host's are only checked (host.R1). When something stays, the
  prompt is refused before any intent (task.R38). The error names up to 5
  recorded programs by pid and name and says to end them; what cannot be
  attributed it calls so, and tells nobody to end it. Tests:
  `TestNextPromptEndsWhatAnExitedAdapterLeft`, `TestLeftProgramIsNamed`,
  `TestProgramsNamesEachOnce`,
  `TestUnattributedGroupBlocksAndIsNotSignalled`,
  `TestOrphanAdapterGroupBlocksNextAdapter`.

## Code map

`internal/host/`: `procs.go` (process identity, signals), `lost.go` (a lost agent), `toolfail.go` (the turn's tool call statuses, `toolFailure`). The stop, recovery and resolve paths are in `host.go`, `link.go` and `state.go` (host.md).

`internal/procrun/` (a leaf package, so `internal/worktree` uses it too): `group.go` (`RunGroup`: a bounded child in its own group, killed on every end), `drain.go` (`StartDrained`: output read within the command's deadline; `WaitExit`: only what a reaped command left).
