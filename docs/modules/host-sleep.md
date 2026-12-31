# Host: sleep

## Purpose

Stop the adapter of an idle executor session so that it holds almost no
memory, and continue the same session at the next prompt (decision "2026-10-27
— Next directions"). Only the adapter's process group stops; the host stays
with its journal and link. The daemon decides when
to ask (executor-sleep.md); the host decides last. Part of the host
module; its purpose, other rules and code map are in host.md.

## Rules

- host.R53: `_cuejack/sleep` names the incarnation and `quietMillis`, how
  long the journal must have been still. Under the gate that admits
  prompts, the host refuses (an answer with `refused`, no `adapter_sleep`
  journaled, nothing stopped) unless: the session is open and the host not stopping;
  its hosted plugin announces every cycle the session starts by itself as
  a wake first (`harness.Waker.AnnouncesSelfStarts`: Claude yes; Codex no,
  since a goal continuation comes with no wake; a generic ACP agent has no
  plugin), so a sleep never interrupts work the agent started on its own;
  a ready adapter runs that is not being stopped; the last turn does not
  block (host.R7); no steer is open; no permission request and no question
  waits; the last wakes record holds no wake and no running cycle
  (host.R33); the journal gained no record for `quietMillis`; and no
  process of the adapter runs outside its group (`background`, host.R21),
  since a stop would end it; a helper that the CLI runs there for itself
  (harness.R141) does not count. The listing that decides this also gives
  the adapter's descendants to record (`adapter_processes`), so the stop knows
  each helper that the check left out; when one cannot be kept, the sleep
  refuses as unchecked, and after the adapter's exit nothing is recorded.
  Recording a new process changes the journal, so it can
  refuse this sleep and starts the quiet window again. The stop ends what was
  recorded and what it can identify then (host.R13); a helper started after
  the listing, or one that ps cannot identify after the adapter's exit, can
  stay, and the answer is still `asleep`. A prompt admitted first wins: the sleep then
  refuses; a prompt that comes during a sleep waits for the gate and
  starts a new adapter. A wrong incarnation is stale. Tests:
  `TestSleepRefusedWhileOwed`, `TestPromptRacesSleep`,
  `TestTheCLIsFileWatcherKeepsNoSessionAwake`,
  `TestSleepEndsAWatcherAsNewAsItsListing`,
  `TestNoProcessIsRecordedAfterTheAdaptersExit`,
  `TestAnAgentsFileWatcherKeepsItAwake`,
  `TestOnlyAnnouncingHarnessesSleep`, `TestCrashAtEachJournalStep`,
  `TestPowerCutAtEachJournalStep`.
- host.R54: Any request or notification the adapter sends after the first
  check, up to the first byte that ends the session, refuses the sleep
  and the adapter runs on. The sink counts each such frame as it arrives.
  The process listing runs outside the host's lock; then, under the lock,
  a changed count refuses (nothing journaled) and every other check is
  made again. Else the host journals `adapter_sleep` (the adapter's pid
  and since when the journal was still) and marks the adapter stopping.
  The first write that ends the session is `session/close` when the
  adapter advertises `sessionCapabilities.close`, else stdin EOF; it
  checks the count again in the peer's write order, after every queued
  write and right before its first byte (`Peer.StartIf`, `Peer.CloseIf`),
  without the host's lock. It is made only once a byte is out: each
  attempt at the first byte is one nonblocking write made right after the
  count is checked, in the poller's write callback (`SyscallConn`), so
  while the adapter's full stdin pipe takes no byte, a frame still writes
  nothing, also when the pipe then becomes writable; the count is checked
  again at least every 20 ms. A changed count writes nothing: the host
  journals `sleep_aborted` (which undoes `adapter_sleep`), the adapter is
  no longer marked stopping, and the answer is `refused`. The bound of
  10 s covers the writer queue and the write: a first write still at zero
  bytes is abandoned, writes nothing and leaves stdin open; one that sent
  a byte is ended by closing its stdin, then joined. After
  the first write: stdin EOF, a grace of 5 s for the exit, then the stop
  of host.R13, whose evidence the answer does not carry. A failed close changes
  nothing. The answer says `asleep`, or `interrupted` after host.R58.
  Tests: `TestSleepAndWakeWithResume`,
  `TestFrameDuringTheCheckRefusesTheSleep`,
  `TestFrameBeforeTheFirstWriteAbortsTheSleep`,
  `TestFrameInTheWriterQueueAbortsTheFirstWrite`,
  `TestFrameWhileFirstByteBlocked`,
  `TestSleepWhenCloseFails`, `TestCloseBoundCoversTheWrite`.
- host.R55: A new adapter for an existing session that is not a turn's
  recovery sends `session/resume` (no history replay) when the adapter
  advertises `sessionCapabilities.resume`; else `session/load` as before.
  A resume that fails or does not answer within the setup bound (2 min)
  leaves its adapter in an unknown state: the host stops it, and a fresh
  adapter loads the session with a setup bound of its own. `session_loaded`
  records `method` (`session/resume`) or, after a failed resume,
  `resumeError`. Recovery
  (host.R5) always loads: it searches the replay for the prompt nonce.
  What any load replays is history and is never journaled as activity;
  the nonce search does not decide that. The replay lasts while the
  adapter's reader can deliver frames of the load: it ends with the
  answer, or, after an error or a timeout of the wait, when that reader
  has ended.
  Every setup then applies the session's targets again (profile settings
  and applied adjustments, host.R17), so a woken session keeps its model,
  mode, effort and speed. Tests: `TestSleepAndWakeWithResume`,
  `TestWakeLoadsWithoutResume`, `TestWakeAfterResumeHangs`,
  `TestLoadReplayIsNotActivity`, `TestLoadReplayLastsWhileTheReaderHoldsIt`.
- host.R56: `hello` carries `adapter`: `running` while an adapter process
  runs and is not being stopped, `asleep` when the last adapter ended by a
  sleep (until the next adapter starts; a restarted host keeps it from the
  journal), else empty; and `quietSince`, when the journal last gained a
  record (at start, the last record's time). Tests: `TestSleepAndWakeWithResume`, `TestCrashAtEachJournalStep`.
- host.R57: A crash during a sleep leaves what a host that is down after an
  idle turn leaves: the restarted host says `asleep`, no turn is
  uncertain, and the next prompt starts an adapter that continues the
  session once the previous adapter's processes are gone (host.R1).
  Test: `TestCrashAtEachJournalStep` (`adapter_sleep`).

- host.R58: The safety net, for work that still begins after the first
  write that ends the session. An adapter's exit is handled only after
  its reader has passed every frame it read; a stop waits for that (at
  most 10 s), and a stop that times out is incomplete: the sleep answers
  `interrupted`, never `asleep`, `hello` says no `asleep` while the old
  adapter's exit is not handled, and no adapter replaces it until it is
  (a prompt is `busy`, so the daemon asks again). So a request read
  before the exit is journaled with that adapter and ends with it, never
  pending for a later one. At the exit of an adapter a sleep stopped, work
  it began on its own and that is still unfinished (a held permission
  request or question, a wake, a running cycle) is recorded once as
  `sleep_stopped_work` (what began; on the last turn, so the count is in
  the journal) before the exit settles it as any exit does: a held
  request is lost (host.R8), and the wakes are cleared with the reason
  "the executor went to sleep and stopped work it had started on its
  own". `asleep` is then false and the answer says `interrupted`. Work
  that finished before the exit is not stopped work; nothing is re-run, and the uncertain-turn path stays for prompted turns.
  The ledger tells it once (executor.R28). Tests:
  `TestWorkAfterTheCloseIsStoppedAndTold`,
  `TestPermissionDuringSleepIsLost`,
  `TestRequestReadBeforeTheExitIsLostWithIt`,
  `TestReaderHeldPastTheStopBound`.

- host.R59: `_cuejack/wake` (a pre-wake, executor.R29) names the
  incarnation and a signal. Under the gate that admits prompts, it
  refuses (an answer with `refused`, nothing journaled) unless the
  session is open, the host not stopping and `hello` would say `asleep`;
  then it journals `adapter_prewake` (the signal) and starts the adapter
  as a prompt does (host.R55: `session/resume` when offered, the
  session's targets applied again), without a prompt. A start that fails
  answers an error as a prompt's does. A prompt that comes meanwhile
  waits for the gate and finds the started adapter (host.R1). Tests:
  `TestPrewakeStartsTheAdapterWithoutAPrompt`,
  `TestPromptDuringPrewakeUsesItsAdapter`, `TestCrashAtEachJournalStep`
  (`adapter_prewake`: the session still sleeps after the restart).
- host.R60: The state counts, from the journal, the pre-wakes by signal
  and those used: a `prompt_intent` within `PrewakeWindow` (5 minutes)
  of the last pre-wake, with no sleep between. The pre-wake marker
  belongs to the adapter's life: a prompt or a sleep clears it, and a
  `sleep_aborted` restores it, since the same adapter runs on. A prompt
  after the window clears it unused. `hello` carries the counts
  (`prewakes`) and, while the adapter runs and the marker stands,
  `prewokeAt`. Tests: `TestPrewakeCountsFromTheJournal`,
  `TestPrewakeStartsTheAdapterWithoutAPrompt`,
  `TestAbortedSleepKeepsThePrewake`.
- host.R91: A refusal of host.R53 for a state that holds the adapter
  awake carries `awake`, a typed reason of a closed set: `background`
  (the processes outside the adapter's group, with their count),
  `unchecked` (they could not be listed), `wake` (the wakes its harness
  scheduled, with their count), `cycle` (a cycle it started runs),
  `approval` and `question` (those that wait, with their count) and
  `harness` (its harness does not announce its self-started work). A
  refusal for a passing state (closed or stopping, no ready adapter, a
  blocking turn, an open steer, a journal changed within `quietMillis`,
  a frame during the check) carries none; the daemon adds `owed`
  (executor.R47). `AwakeReason.String` gives the words every view shows
  after "awake: ", such as "1 background process"; `harness` has none,
  since every row of a harness that does not sleep would repeat it, and
  stays only in the typed reason. The refusal text stays the diagnostic; nothing is decided
  from it. Tests: `TestSleepRefusalNamesWhatHoldsIt`,
  `TestSleepRefusedWhileOwed`, `TestOnlyAnnouncingHarnessesSleep`,
  `TestAwakeReasonWords`.

## Code map

`internal/host/sleep.go`: the method, the checks (`awakeLocked`) and
their typed reasons (`AwakeReason`), the
stop, `hello`'s adapter state and the pre-wake (`wake`). `host.go`: `quietSince`, the resume in
`setupSession`, the exit after the reader (`adapterExited`). `state.go`:
the records and `State.Asleep`. `internal/harness/wakes.go`:
`AnnouncesSelfStarts`.
`internal/acp`: `ResumeSession`, `CloseSession` and their capability
checks, the conditional writes (`StartIf`, `CloseIf`) and the client's
`Done`. `internal/acp/acptest/agent.go`:
`FAKE_ACP_RESUME` (`hold` holds a resume), `FAKE_ACP_CLOSE`; `fake:cycle-ask` in `wakes.go`.
