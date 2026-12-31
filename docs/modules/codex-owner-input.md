# Codex plugin: owner input and stop

## Purpose

How the Codex plugin gives the owner's input to a thread, stops its
running turn, and which input timings a session declares. Part of the
Codex plugin module; its purpose, other rules and code map are in
codex.md.

## Rules

- codex.R17: Legacy owner input (selected timing is R64-R66). Owner input (inputs.md, harness.R9): `Input` reads the
  thread's newest turn (`thread/turns/list`, one, descending); one in
  progress gets `turn/steer` with its id as `expectedTurnId`, else
  `turn/start`; either with the input id as `clientUserMessageId` and
  one text item. Only a well-formed answer confirms: the history must be
  a turn list whose turns have ids and statuses, else nothing is started;
  `turn/start` must answer `turn.id`, `turn/steer` the steered `turnId`.
  Any other answer is an error that is not a rejection, so the input stays
  `unknown` and is never given again. A failed turn read gives nothing
  and is a rejection; a steer whose turn ended is
  refused by the app-server (-32600, codex.R1). `Ready` has refused a
  thread with active flags (an approval or a question waits) before, and
  Codex takes approvals and answers only as answers to its own server
  requests, so the text never answers one. A `turn/start` can race a turn
  the human starts, as for digests (codex.R2). Tests:
  `TestOwnerInputStartsOrSteers`, `TestOwnerInputNeedsWellFormedAnswers`.
- codex.R105: Pictures (harness.R116): each of `UserInput.Images` goes after the
  text as a `localImage` item with its path, in `turn/start`, `turn/steer` and
  `thread/queue/add` alike. Codex reads the file itself. Test:
  `TestOwnerInputStartsOrSteers`.
- codex.R19: Owner stop (inputs.R7, harness.R11): `Stop` reads the
  thread's newest turn (`thread/turns/list`, one, descending); a turn
  that is not the one named or not `inProgress`, or no turn, is
  `ErrTurnMovedOn` and nothing is sent. A failed read or an answer that
  is not a turn list sends nothing and is a rejection. Else
  `turn/interrupt {threadId, turnId}` once: the app-server refuses a
  mismatched id and an ended turn with -32600, a proven refusal
  (codex.R1, R10); an internal error, transport loss or a timeout leave
  it unknown, and it is never sent again. Accepted residual (rc2 plan,
  section 7): the app-server checks the id, then submits an interrupt with
  no target (`turn_processor.rs:1635-1658`), so if turn A ends and queued
  work starts turn B in that window, B is stopped. Esc in Codex's own
  terminal sends the same untargeted interrupt. No test can close the
  window; if Codex offers an atomic expected-turn interrupt, Cuejack uses
  it. Test: `TestOwnerStopNamesItsTurn`.

## Owner-selected timing

- codex.R64: A loaded controllable session declares queue, steer and
  interrupt. A known home without control declares queue only. Queue uses
  `thread/queue/add` and the input id as `clientUserMessageId`, including
  when the shared server controls the session; it never steers. A controllable
  idle session starts that exact queue item through the atomic idle gate,
  including after an interrupted turn. Test:
  `TestOwnerInputTimingsFollowControlReach`.
- codex.R65: Now uses `turn/steer` for the named current turn, with
  `expectedTurnId`. A different running turn is refused. At idle it starts the
  owner's turn through the exact queued submission's atomic idle gate,
  including when `turnId` is absent or empty. It never uses legacy
  `turn/start` or steers a concurrent human turn. A proven gate rejection
  refuses the input only after its own queued item is proven removed;
  an unconfirmed start or removal goes to codex.R111. Timing-omitted `Input`
  retains R17's behavior. Tests: `TestOwnerInputStopAndSendNamesOneTurn`,
  `TestOwnerInputIdleNowUsesAtomicStart`,
  `TestOwnerInputIdleNowCannotSteerAConcurrentHumanTurn`,
  `TestOwnerInputIdleNowUnconfirmedStartStaysUnknown`.
- codex.R66: Stop-and-send checks the named running turn, interrupts it,
  waits for its completion, then queues the owner's input and starts that exact queue item with
  `thread/queue/start` (atomic start-if-idle), under the same claimed input
  id. `turn/start` is not safe here: it can steer a concurrent turn. A different running turn refuses the send and is not
  stopped or steered. A proven start rejection removes only this input's
  queued item before refusal; unproved removal goes to codex.R111. Unknown
  interrupt outcomes never start or repeat input. Test: `TestOwnerInputStopAndSendNamesOneTurn`.
- codex.R111: Who starts a queued input. Codex starts an item added to an idle
  thread itself, before it answers the add, so our `thread/queue/start` and
  the delete then find no item. After an interrupted turn it does not, so our
  start stays. Both use Codex's idle gate. When neither the start nor the
  removal is proven, `turnHolds` reads the newest turns (`thread/turns/list`,
  5, summary) until the input's time ends: a turn whose `userMessage` has the
  input id as `clientId` is the delivery. Without it, or with a history that
  cannot be read, the input stays unknown, with the cause (inputs.R2). Nothing
  is sent twice. Tests: `TestOwnerInputThatTheQueueStartedIsDelivered`,
  `TestOwnerInputIdleNowUnconfirmedStartStaysUnknown`.

## Code map

- `internal/harness/codex/client.go`: sequential bounded app-server RPC connection.
- `internal/harness/codex/plugin.go`: the push plugin: address, socket, `thread/read` gate, send and receipt; `Reach` and `Probe` for status.
