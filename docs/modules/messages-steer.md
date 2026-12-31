# Messages: steer and interrupt

## Purpose

Messages that reach a running turn: delivery interrupt, steer delivery bound
to a turn, a steer delivered alone, the default steer into a running turn
a steer to an executor and a followUp shown before a report. Part of the
messages module (messages.md,
messages-delivery.md).

## Rules

- messages.R11: A `send` to a task takes `delivery: interrupt` for an
  originator redirecting its executor. It queues the message and, only when
  the task's own current attempt is `running`, marks it
  `interrupt_requested`; the driver relays that as a cancel of that attempt,
  by attempt id and nonce (host.R9), so it never reaches another turn. With
  stop evidence the attempt ends `interrupted` (the task is neither canceled
  nor told), and the next attempt, in a fresh adapter, carries the message
  with the task's other queued messages, interrupt messages chosen first
  (task.R31), so it always runs in that turn. A turn
  that ended first, a turn not yet running or another task's turn makes it a
  followUp; a report that lands first wins (task.R36), unless its host
  holds the followUp (messages.R22). Tests:
  `TestInterruptEndsTheTurnAndRunsTheMessage`,
  `TestStaleInterruptNeverHitsANewerTurn`, `TestInterruptRedirectsTheExecutor`,
  `TestInterruptMessageRunsInTheNextTurn`.
- messages.R13: `delivery` `steer` or `interrupt` binds to the turn the
  recipient's plugin observes running when the send is made (a Codex turn
  id from `thread/turns/list`, a Mod turn id from its report), when the
  plugin takes the mode (`originator.Moder`). A joined handle (it has no
  turn, roster.R12), a plugin without the mode, or no running turn falls
  back to `queue` at once. Why tells an agent observed working with no
  turn to bind (no activity, no running turn, no turn id or one longer
  than 256 bytes) from one not working: the first says only that the
  message is queued, with no running turn or delivery time claimed (the
  harness rules say when a queued message goes); the second that the
  agent gets it when it is idle. An omitted `delivery` is `steer` (R16). The receipt's `delivery` is the mode used and
  `deliveryNote` says why it differs from the request, or that a bound
  message falls back to queue if its turn ends first. What was seen when the message came is recorded in the past
  tense ("When your message reached Cuejack, ..."), and a repeat in any mode returns it until the message is delivered. (For another machine's session: what that
  machine decided.) A ledger write or reread error during the observation fails the
  send or resolver pass; it does not become a queue decision. Dedup compares
  the mode asked for. Tests: `TestRosterNameStorageErrors`,
  `TestSendModesBindToTheRunningTurn`, `TestWorkingWithoutTurnIDQueues`,
  `TestJoinedHandleReadsByPullAcrossReconnects`.
- messages.R14: A steer or interrupt message is delivered alone, never in a
  queue digest, and before it. A steer goes into its bound turn (Codex
  `turn/steer` with `expectedTurnId`, whose accepted answer is its receipt;
  the Mod's `$.session.append` with the full digest text). An interrupt is a
  persisted control: `pending`, then `sending` before the transport acts on
  the bound turn (Codex `turn/interrupt`, the Mod's `$.turn.abort`), and
  only once that move from the state it read was recorded (an ack or another
  move first leaves the turn alone, and the next pass reads again), then
  `ended`; the message then goes alone at idle, saying that only the turn
  ended (a command it started may still run). The harness refuses any turn
  but the running one; a refusal makes the message `stale` and `queue`, so a
  stale steer or interrupt never reaches a newer turn. An interrupt whose
  outcome is unknown stays `sending`; recovery checks that same turn (Codex:
  its status among the last turns; `interrupted` is ended, in progress is
  tried again, else stale; the Mod: each poll hands the message over
  again, alone; a turn that still runs, or that a reloaded Mod does not
  know, is tried again by its id, one it no longer runs is stale). So it
  is neither dropped nor shown twice. A receipt of a stale message says
  that it did not go into its bound turn, never that the turn ended. The
  sender is not told of a later fallback; the message's mode and control
  show it. Tests: `TestSteerGoesAloneIntoItsTurn`,
  `TestStaleControlsFallBackToQueue`,
  `TestInterruptRecoveryChecksTheSameTurn`,
  `TestTurnControlsNameTheirTurn`, `TestPollHandsControlsAlone`,
  `TestInterruptActsOnlyAfterItsTransition`.

- messages.R16: A message to an agent whose turn runs is steered into it
  by default: a `send` to a task (no `delivery`, or `steer`), to
  a sibling (R12) or to a session with no `delivery` (R13). Without steer
  (no turn of that task runs, the adapter or plugin cannot steer, a
  joined handle) it queues for the next turn, saying why; an explicit
  `steer` is not an error. With no turn running, a steer, interrupt or
  followUp goes with the brief of a task not started (R19), else starts
  the task's next turn (task.R31), or, while an attempt the host has not
  acknowledged waits, the turn after it; a steer then goes into that
  turn once it runs (R40). Test: `TestQueuedNoteFollowsThePendingTurn`. `followUp`/`queue`, `interrupt`
  and `reject` keep their meaning; a steer to a peer task goes as R18
  says. Every receipt says the delivery used and why
  (service.R31); a peer message keeps why (`delivery_note`). An executor's
  `ask` (messages.R37) is a steer too, stored unresolved (mode queue,
  control `resolving`, an interrupt `pending`), which no queue digest or
  read takes; the service's resolver (messages.R42) observes the
  originator as R13 does and decides it once: steer bound to the running
  turn, else queue with why. A steer or interrupt from another machine's
  session is stored and decided the same way, an interrupt bound and
  `pending` (federation.R28). No plugin is asked inside a ledger
  transaction. Tests: `TestMessageSteersIntoTheRunningTurn`,
  `TestSiblingSendSteers`, `TestSendModesBindToTheRunningTurn`,
  `TestSteerWithoutSupportQueues`, `TestExecutorSendToOriginatorSteers`,
  `TestSiblingSendBindsAtImport`.
- messages.R17: A steer to an executor binds, in the message's transaction,
  to the task's own current attempt while it is `running` with no interrupt
  or cancel asked, when the session's adapter advertises steering; a running
  attempt's capabilities are in the ledger (executor.R14); while it has none
  yet, the message queues with a note that they are not known. Each message
  records its delivery, note, bound attempt and steer state (`pending`
  until the host answers). A pending steer is the host's: no next turn
  carries it and a task's end does not drop it. The host's answer,
  imported for that attempt only (any other attempt's is ignored), settles
  it once: `steered`, `new_turn` or `unknown` mark it `sent` with that
  attempt and it is never sent again; `queued` makes it a queued message
  the next turn takes (task.R31), or, when the task ended meanwhile, drops
  it and tells its sender (task.R59). A refusal from Cuejack
  (messages.R12) that settles `unknown` is not sent again either: its
  task's originator gets one `sibling` notice with the refusal's text,
  saying its delivery is unconfirmed, whether the task still runs or
  ended. A retry with the same key returns the original with its state.
  Tests: `TestSteerBindsToTheRunningAttempt`, `TestSteerFallsBackToQueue`,
  `TestTaskEndWithASteerInFlight`, `TestSteerWhenTheTurnEndedFirst`,
  `TestSteerIntoANewTurn`, `TestUnconfirmedRefusalTellsTheOriginator`.
- messages.R40: A steer (an originator's or a sibling's) to a task whose
  current attempt is `pending` (its prompt committed, not acknowledged
  by the host), with no interrupt or cancel asked, when the session's
  adapter advertises steering or its capabilities are not known yet,
  queues bound to that attempt (`steer_attempt`, no steer state); its
  note says it is steered into that turn when it runs. The import that
  marks the attempt `running` binds each such message, still queued, as
  a pending steer of it (event `message.steer.bound`), and R17 goes on: a
  task that ends in that turn does not drop it before the host answers.
  An adapter that cannot steer, or an interrupt or cancel asked
  meanwhile, leaves it queued for the next turn with that note; the end
  of the task before the turn runs drops it and tells the sender
  (task.R59). It was never in the pending prompt, so it is sent once.
  Tests: `TestSteerWhileTheFirstTurnWaits`,
  `TestQueuedNoteFollowsThePendingTurn`.
- messages.R22: An originator's queued `followUp` message (delivery
  queue, no sibling sender) to a task whose current attempt runs, with
  no interrupt or cancel asked, is handed to that session's host
  (host.R50) after the ledger committed it and before the send
  acknowledges it: the service waits for the host's answer at most
  `FollowUpHoldWait` (5 s). The host's lock and journal order the hand-over
  against the turn's report, so a followUp whose receipt says held always
  comes before any later report: the host shows it in place of that report
  (host.R51), and the executor handles it and reports again. The receipt's
  `deliveryNote` says what happened: held (a turn that ends without a
  report leaves it to the next turn); not held because the turn reported
  first (the task ends with that report and the message is dropped with a
  notice); not held for another reason (the turn ended or is being stopped,
  the host was replaced; the next turn takes it, or it is dropped if the
  task ends first); or not confirmed (no answer in time, or a refusal such
  as an unknown method, executor.R37: queued, and dropped if the host does
  not hold it and the executor reports first). A repeat hands it over again (the host answers the same). The
  driver also hands over, on each step, each such message still queued
  (`Controls.FollowUps`), which covers a hand-over that did not complete.
  A sibling's message (messages.R12) and a refusal from Cuejack go the
  same way once queued with no steer in flight (queued at once, or a
  steer the host answered `queued`): they have no receipt to wait for,
  so the driver's next step after the import hands them over; a report
  the host records before that is final, and the message is dropped with
  the task's end (task.R59). The originator's steer, its queue fallback
  and its interrupt keep their delivery. Tests: `TestFollowUpShownBeforeTheReport`,
  `TestFollowUpHeldBeforeItsReceipt`, `TestFollowUpHostUnreachable`,
  `TestReportWithoutFollowUp`, `TestSteerWithoutSupportQueues`,
  `TestSiblingSendHeldBeforeTheReport`, `TestRefusedSendReachesTheSender`.
- messages.R23: The import of `followup_shown` marks each named message
  still queued to that attempt's task `sent` with that attempt, with a
  note that it was shown when the executor called task_done; no later turn
  carries it and the task's end does not drop it (task.R59). Shown means
  the host answered the report with it, not that the model read it. A
  followUp whose receipt said it was not held, or not confirmed and then
  not held, is dropped with the task's end and its sender told, as
  task.R59 says. Many followUps are shown in batches (host.R51); each is
  sent once. Tests: `TestFollowUpShownBeforeTheReport`,
  `TestFollowUpAfterTheReportIsDropped`, `TestFollowUpsShownInBatches`.

- messages.R47: A send to a session that messages do not wake then (idle with
  a reason, roster.R59) waits as any other, and its `deliveryNote` says so in
  every mode, `queue` too: "When your message reached Cuejack, agent X was idle, but messages did not
  wake it. Its status said:" and the reason. The first answer of a send to another
  machine's session does not say it; the row and `agent show` do. Test: `TestSendSaysThatAStoppedSessionWaits`.

## Code map

- `internal/task/steer.go`
- `internal/task/followup.go`: `followUps`, `FollowUpToHold`, `NoteFollowUp`
  (messages.R22), `followUpsShown` (messages.R23)
- `internal/service/tasks.go`: `holdFollowUp` (messages.R22)
- `internal/executor/followup.go`: `Holder`, `holdFollowUp` (messages.R22)
