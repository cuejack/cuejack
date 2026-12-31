# Executor driver: sleep

## Purpose

Find the executor sessions that are idle with nothing owed and ask their
hosts to stop the adapter (host-sleep.md), so idle executors hold almost
no memory. Waking needs nothing new: the next prompt starts an adapter
that continues the session. No task or context state changes in the
ledger. Part of the executor module; its purpose, other rules and code
map are in executor.md.

## Rules

Only an executor whose harness announces its own work as wakes sleeps
(host.R53): Claude's, not Codex's, in this slice.

- executor.R24: The owner setting `executorSleepAfter` (local.R40) is the
  window in minutes: absent is 10, 0 is off. The window trades memory
  against wake latency only: the prompt cache lasts one hour from its
  last read whether the session sleeps or not, and a wake takes about 2 s
  and no tokens (decision "2026-11-14 — Hosted sessions"). After each step of a
  session
  whose host answered, the driver checks the session when `hello` shows an
  adapter `running`, a settled last turn (ended, cancelled, interrupted or
  resolved), no approval or question waiting, and no wake or running
  cycle (host.R33). It reads the setting and asks the host to sleep once
  the journal has been still (`quietSince`, host.R56) for the window. It
  steps the session again at the end of the window, at least each minute
  (so a changed setting counts), and otherwise on any change, as
  executor.R17 says. Tests: `TestIdleExecutorSleepsAndAMessageWakesIt`,
  `TestSleepOff`.
- executor.R25: Owed work, read from the ledger at each check and never
  stored (`Store.SessionOwed`), keeps the adapter awake: a close pending,
  a question pending, an attempt not settled, a task of the context still
  `submitted`, or a queued message. Unlike executor.R1, an open task does
  not count: a task waiting for its originator, or a routine's task
  between runs (schedule.R22), owes nothing until a message or a run
  comes. Tests: `TestOwedWorkKeepsTheAdapter`,
  `TestRoutineWaitSleepsAndItsNextRunWakes`.
- executor.R26: The host decides last (host.R53); a refusal, or a sleep
  that work interrupted (host.R54), is no error and the next check comes
  in a minute. Any other failure of the call is a failed step
  (executor.R37).
  A wake is the existing path: work for the session sends its prompt, and
  the host starts an adapter that resumes or loads the session (host.R55).
  Messages, delegations to the context and routine runs reach a sleeping
  executor as an awake idle one; only the start takes longer. A sleep
  writes no ledger event, notice or task state; nor does the wakes clear
  of the adapter's exit (host.R34), since nothing waited on a wake.
  Tests: `TestIdleExecutorSleepsAndAMessageWakesIt`,
  `TestClaudeExecutorSleepsWithoutANotice`,
  `TestRoutineWaitSleepsAndItsNextRunWakes`.
- executor.R27: `Sleepers` keeps, in memory, the contexts whose `hello`
  last said `asleep`, for the status (roster.R37). A step that reaches the
  host sets it from `hello`; a prompt the host admits clears it at once,
  before its turn is imported (the adapter runs again); a step that cannot
  reach the host, or a closed session, clears it. A daemon restart forgets it until each session's first step.
  It is presentation only: nothing is decided from it. Test:
  `TestIdleExecutorSleepsAndAMessageWakesIt`.

- executor.R28: A `sleep_stopped_work` record (host.R58) adds the line
  "The executor went to sleep and stopped work it had started on its
  own." to its turn's task activity and one `interrupted` notice for the
  task's originator: "Executor HANDLE went to sleep and stopped work it
  had started on its own. Any approval or question it waited for was
  lost. Send to the task to continue." (the digest shows that detail). It
  is the only notice of that settlement: the attempt's event
  `attempt.sleep.stopped` (`sleepTold`) keeps every later end of its wait
  (the wakes clear, a lost permission request's rewait, the wait's
  deadline) and a lost question from adding one; their state changes
  still apply. Nothing runs again by itself. Test:
  `TestSleepStoppedWorkIsTold` (a cycle, a pending permission request, a
  pending question).

- executor.R29: A pre-wake starts the adapter of a sleeping executor before
  work comes (decision "2026-10-28 — Pre-wake sleeping executors").
  `Sleepers.Prewake(context, signal)` asks for it only while the context
  is marked asleep (executor.R27): an awake executor, and a Codex one,
  which never sleeps, are left alone. It steps the context's session at
  once. A step that reaches the host, finds `hello` saying `asleep` and
  nothing owed (`SessionOwed`; owed work wakes the adapter by its
  prompt), clears the mark and calls `_cuejack/wake` with the signal
  (host.R59); a step that sees the executor awake drops the request. A
  refusal is no error; a failed call is (executor.R37). A pre-wake
  sends no prompt and writes no ledger event, notice or task state. Work
  that comes during a pre-wake waits for it at the host and runs on its
  adapter. Tests: `TestReadPrewakesAndSleepsAgain`,
  `TestWorkDuringPrewakeUsesItsAdapter`,
  `TestAwakeAndCodexExecutorsAreNotPrewoken`.
- executor.R30: An adapter that a pre-wake started and no prompt followed
  (`hello.prewokeAt`, host.R60) sleeps after `host.PrewakeWindow` (5
  minutes; 5 units in tests) of still journal, or the owner's window when
  shorter, by the rules of executor.R24-R26 otherwise. Tests:
  `TestReadPrewakesAndSleepsAgain`, `TestAbortedSleepKeepsThePrewake`.
- executor.R31: `Sleepers` keeps each session's pre-wake counts from its
  last `hello` (host.R60); the status's `prewakes` sums them by signal
  (`count`, and `used`: a prompt followed within 5 minutes), so the
  owner can judge the signals. They are kept in memory over the sessions
  stepped since the daemon started; each host's journal keeps its own.
  Tests: `TestReadPrewakesAndSleepsAgain`,
  `TestWorkDuringPrewakeUsesItsAdapter`.
- executor.R32: The signals of this slice: a routine's next run is near
  (`routine`, schedule.R32), and a read of a task of the context with
  `TaskQuery.Prewake` (`read`), which the originator's `task` tool and
  `cuejack task show` set (the HTTP read takes `prewake=true`): a
  follow-up is likely. Other reads (the menu bar, the iOS app, waits,
  receipts) do not pre-wake. Tests: `TestTaskToolAsksForAPrewake`,
  `TestRoutinePrewakeTiming`, `TestReadPrewakesAndSleepsAgain`.

- executor.R47: Past its window, an idle executor that stays awake has
  its reason in `Sleepers` (`Awake`), in memory and presentation only,
  as executor.R27: what `hello` shows (an approval or question that
  waits, a wake its harness scheduled, a cycle it started), else owed
  work (`owed`, executor.R25), else the host's typed refusal (host.R91).
  Nothing is stopped for it. Inside the window, with sleep off, for a
  passing refusal, a turn that has not settled or an adapter that does
  not run there is none: an awake adapter inside the window is the
  normal case. A step whose `hello` holds the session and is inside the
  window checks once more at the window's end. A sleep, a prompt the
  host admits, a host that cannot be reached and the end of the session's
  loop clear it; a step that had a prompt admitted checks nothing more,
  since its `hello` is from before the turn. The clear on an unreached
  host is one boundary in the step: a step that returns before its
  host's `hello` matched (no host, a failed dial, a failed hello, another
  incarnation, also with no work waiting) forgets both `asleep` and the
  reason. The owner's status (status.R19), the `agents` tool
  (roster.R37) and the menu bar's and phone's `displayState`
  (menubar.R59) show it as `awake: ` and its words; a kind without words
  (`harness`, host.R91) shows no text there and stays in the typed
  reason (`status --json`, the roster view). Tests:
  `TestBackgroundProcessShowsWhyAwake`, `TestNoReasonInsideTheWindow`,
  `TestHarnessThatDoesNotSleepShowsWhy`, `TestOwedWorkKeepsTheAdapter`,
  `TestSleepOff`, `TestAgentLineSaysWhyAwake`,
  `TestUnobservedHostClearsTheReason`, `TestPresentationAsleepExecutor`,
  `TestStatusShowsAsleep`.
- executor.R48: Each prompt and pre-wake carries the owner's leave-out
  list now for the context's provider (`leaveOut`; harness.R80), an empty
  list when the owner named none, so a change or a removal reaches the
  next adapter start. The driver never starts or stops an adapter for a
  change. Test: `TestOwnerLeaveOutReachesTheSession`.
- executor.R49: A stored list this build cannot read or check is not
  sent (the host keeps the list before) and its error goes to the
  daemon's log once until it changes. Untested beyond the shared
  `report` path.
- executor.R50: A provider without the capability gets no list in its
  params. Test: `TestLeaveOutRefusedWithoutTheCapability`.
- executor.R61: A step whose relay closed the session (the host
  answered `close` and the ledger recorded the session closed,
  `relay`'s typed `closed`) ends there: no prompt, pre-wake or sleep
  goes after it. The host exits after that answer and the step's hello
  is from before the close, so a sleep sent then met the exit and logged
  "sleep: the link to the host closed before it answered" for an
  expected end (one per closing session). A sleep call that fails on an open
  session stays a failed step (executor.R26). Test:
  `TestCloseStepSendsNoSleep`.

## Code map

`internal/executor/sleep.go`: `hibernate` (the check, the call and the
awake reason), `prewake`, `turnSettled`, `heldBy`, `Sleepers` (with
`Prewake`, `Awake` and the counts).
`driver.go`: the calls after `send`, the check time in `outcome` and
`drive`, the pre-wake's kick in `wait`. `internal/service`: the read
signal in `Task` (`tasks.go`), the routine signal in `RunSchedules`
(`schedules.go`). `internal/task/sessions.go`:
`SessionOwed`; `internal/task/settings.go`: the setting;
`internal/task/background.go`: `sleepStopped`.
`internal/executor/leaveout.go`: the leave-out list the driver sends.
