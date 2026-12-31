# Owner inputs

## Purpose

Let the owner send text to a session the user started, entered there as
the user's own input, as if typed in its terminal (decision "An owner
message from Remote Control is the user's input", 2026-10-13). It is a
separate owner-intent path, apart from peer messages: a peer `send` is
never the owner's intent and never takes it (messages.R10), and agents
have no tool for it. The owner socket serves it (`POST /v1/inputs`,
`GET /v1/inputs/{id}`, CLI `input send|show`), and a paired device
(the iOS app) sends it through the RC API (rc.R10, rc.R16).

The core knows no harness. It gives an input through the session's
attached plugin (harness.md): a push session takes it now through
`harness.Inputter` (Codex, codex.R17); a pull session's driver takes it
from its poll (the Claude Code Mod, claude.R24).

The custody of a session's open inputs (R15-R19) is in inputs-custody.md, its
pictures and files (R20-R23) in inputs-files.md.

## Rules

- inputs.R1: `SendInput(to, text, key)` (owner; the paired device's id
  from the RC listener, none for a local owner call) persists the input
  (`owner_inputs`: id, key, device id, recipient handle, its session
  binding, text, state, reason) before anything is given or returned. The text is 1 byte (none with files, inputs.R20) to 16 KiB of UTF-8 without control
  characters but tab, newline and carriage return; `to` is a roster
  handle; `key` is required. A repeat of the key returns the original with
  `deduplicated` and its state now; the same key with another recipient,
  text, files or device is `conflict`. Tests: `TestOwnerInputToAPushSession`,
  `TestOwnerInputToAPullSession`, `TestInputFromPage`.
- inputs.R2: States, which every read returns: `recorded` (not given
  yet, or on its way: inputs.R25), `unknown` (given, not confirmed: shown so with the cause, never given again),
  `delivered` (the harness confirmed it took the input) and `refused`,
  with the reason. An input moves to `unknown` in its own transaction
  before the harness is called, and from `recorded` only, so two
  callers never both give it; `delivered` and `refused` are final. A
  refusal says why: nothing was given (the session could not be opened,
  its harness takes no input, it waits on its user), or the harness
  proved it did not take it. Tests: `TestOwnerInputToAPushSession`,
  `TestOwnerInputToAPullSession`.
- inputs.R3: A push session is given the input in the request, bounded
  to 10 s and apart from the caller's context: `Open`, then `Ready`
  (any error, such as an approval or a question that waits, refuses it
  with that reason; the text never answers a dialog), then the claim,
  then `Inputter.Input`. nil is `delivered`; an error wrapping
  `harness.ErrRejected` is `refused`; any other error leaves it
  `unknown`. A repeat of a key whose input is still `recorded` (a crash
  before the claim) gives it then; one already given is never given
  again. Nothing gives it later by itself: a newer message may
  have replaced it. At its start and every minute the file sweep refuses each
  input still `recorded` for a push session after a minute, with files or without
  ("The computer did not hand this message to the session. Send it again."). The claim
  needs an active recipient, in its one statement: a session that the owner hid
  meanwhile is given nothing, and the answer is the recorded state. A session out of Cuejack's reach (`Open` or `Ready` fails with
  `harness.ErrOutOfReach`) whose plugin is an `InputQueuer` gets it in
  its harness's queue instead, after the claim, with the same outcomes:
  `delivered` means queued (harness.R31). Tests:
  `TestOwnerInputToAPushSession`, `TestOwnerInputToASessionOutOfReach`,
  `TestPushInputNotGivenIsRefused`, `TestHiddenSessionIsGivenNothing`.
- inputs.R4: A pull session's input waits for its driver. Only a poll
  that says `inputs: true` hands one over: the first recorded (insertion order, not time) eligible input to
  that session, before any notice, and the poll returns at once for it
  (an older driver that does not say so is never handed one, and the
  input stays `recorded`). The plugin's delivery setting
  does not hold it: it is not a delivery. The driver reports under its
  waiter (`POST /v1/waiters/input`): `sending` right before it gives it
  (the claim; a poll never hands it over again), then `delivered` or
  `refused` with the reason, from `unknown` only. The ledger checks in
  the transaction of the move that the waiter serves the session now: a
  missing waiter is `invalid_argument` (a pull report never takes the push
  claim), a replaced one `conflict`, a released one `not_found`, and
  nothing moves. Tests: `TestOwnerInputToAPullSession`,
  `TestOwnerInputReportsNeedTheCurrentWaiter`.
- inputs.R5: Only a session the user started that has not ended takes
  input. An executor is refused (`invalid_argument`: executors are
  view-only here; no generic path serves them), and so is a joined
  client; a gone or left session is `conflict`; all before anything is
  recorded, and the ledger checks it again in the insert's transaction.
  When a session ends (the end evidence of messages.R8), its inputs
  still `recorded` are refused in that transaction ("The session ended
  before it took the message. It was not sent."); an `unknown` one
  keeps its state. An input to a pull session that the owner hid (roster.R17)
  waits 7 days for its return (roster.R18); after them it is refused ("The session
  is hidden and did not come back in 7 days. The message was not sent."), by the
  file sweep or by the contact that brings the session back, before it does. Tests:
  `TestOwnerInputToAPullSession`,
  `TestOwnerInputListRetention`, `TestOwnerStopOfAPullSession`.
- inputs.R6: The session gets one line that marks the text as the
  user's, then the text: `[From the user]`, or `[From the user, iPhone]`
  with the paired device's name (`[`, `]`, `·` and line ends in it
  replaced). With files it says how many: `[From the user, iPhone · 2 files]`;
  that count is the only sign that the list at the end is Cuejack's (claude.R132). The words are needed: the same way brings other agents'
  messages. The id is inputs.R17. One text for every harness
  (`service.InputText`). In Claude Code's terminal the row has no such line
  (claude.R132). Tests: `TestOwnerInputToAPushSession`,
  `TestOwnerInputToAPullSession`, `TestOwnerInputMarkerCarriesTheId`.

- inputs.R24: The first input that a paired device sends to a session has one
  more line under the marker line: "[The user's phone shows ```mermaid blocks as
  diagrams.]" (56 bytes with its line end). Agents write no diagram for a terminal; the line says what
  the phone does (rc.R460), not where the owner reads, so it stays true in the terminal. "First" is
  judged when an input is handed over: no input from a paired device was delivered
  to the session yet (`Store.FirstDeviceInput`), nothing else is kept. So the line comes for sure;
  two that are handed over before either is delivered both have it, and one after a
  hand-over of unknown outcome has it again: harmless. It is part of the
  marker: `harness.OwnerInputIn` and the Claude Code row (claude.R132) take it out. Tests:
  `TestFirstDeviceInput`, `TestOwnerInputToAPushSession`,
  `TestOwnerInputMarkerCarriesTheId`.

- inputs.R7: Owner stop.
  `SendStop(to, turnId, key)` (owner; the paired device's id from the RC
  listener) persists the stop (`owner_stops`, task.R87) before anything
  acts on it or answers, with inputs.R1's key rules (the
  same key with another recipient, turn or device is `conflict`) and
  inputs.R5's target check: an executor is `invalid_argument` ("Cancel
  the task instead."), a joined client too, an ended session `conflict`.
  States: `recorded` (not acted on), `unknown` (the harness was asked,
  no answer: shown so, never asked again), `ended` (the harness ended
  the turn) and `refused` with the reason; it moves to `unknown` from
  `recorded` only, in its own transaction, before the harness is asked.
  A push session is stopped in the request, bounded to 10 s apart from
  the caller's context: `Open`, `Ready` (a session that waits on its user
  is refused; the page shows no stop then either; a session out of
  Cuejack's reach is refused "Not stopped: Cuejack cannot stop this
  session's turn. Stop it in its terminal.", harness.R31), the claim, then
  `harness.Stopper.Stop` (harness.R11): nil is `ended`,
  `harness.ErrTurnMovedOn` is `refused` "The turn moved on.", another
  `ErrRejected` `refused` with its text, anything else (a timeout) stays
  `unknown`. A repeat of a `recorded` key acts on it then. The session's end refuses its recorded stops in
  that transaction; an `unknown` one keeps its state. Tests:
  `TestOwnerStopOfAPushSession`, `TestOwnerStopOfAPullSession`.
- inputs.R8: A pull session's stop waits for its driver. Only a poll that
  says `stops: true` hands one over (`stop`: id and turn id), before any
  input or notice, not held by the delivery setting, and the
  poll returns at once for it; an older driver is never handed one, and
  the stop stays `recorded`. The driver reports under its waiter (`POST
  /v1/waiters/stop`), checked as inputs.R4: `sending` (the claim) right
  before it acts, then `ended`; or `refused` with the reason, from
  `recorded` (it did not act) or `unknown` (the harness refused the
  turn). The Claude Code Mod is claude.R28. Test:
  `TestOwnerStopOfAPullSession`.

## Code map

- `internal/task/inputs.go`: the ledger: record with key match, claim, settle, refuse, the end hook (called from `undeliverable`), `OpenInputs`, `MarkInputItems`, `InputsByKey`, `InputsOf`.
- `internal/service/inputs.go`: `SendInput`, `Input`, `InputReport`, the push path; the poll hand-over is in `originators.go`.
- `internal/harness/ownerinput.go`: the marker line, built and read (inputs.R17).
- `internal/service/conversation_inputs.go`: one read's custody (snapshot, matches, search, one write; rc.R219, rc.R220) and `Inputs` (inputs.R18).
- `internal/harness/attached.go`: `Inputter`; `internal/harness/codex/plugin.go`: its Codex implementation.
- `integrations/claude-code/plugin/hooks/register.js`: the Mod's `input` (claude.R24).
- `internal/cli/inputs.go`: `input send|show`; `internal/local/api.go`, `calls.go`: the routes.
- `internal/service/stops.go`: `SendStop`, `StopReport`, the push path; the poll hand-over is in `originators.go`; the ledger is `internal/task/stops.go` (task-stops.md).

## Owner-selected timing

- inputs.R9: An input optionally carries `timing` (`queue`, `steer`,
  `interrupt`) and `turnId`. The ledger persists both before the harness
  acts. Both belong to the key comparison. Omitting timing preserves the
  existing API behavior. A retry never repeats an uncertain control.
  Test: `TestOwnerInputTimingIsPartOfTheReceiptAndKey`.
- inputs.R10: Explicit queue uses a push plugin's native input queue after
  Ready, or its existing out-of-reach queue path. It does not steer a
  running turn. A plugin without that timing refuses it; no fallback.
- inputs.R11: A push control uses `TimedInputter` after the input claim.
  Stop-and-send is one server operation under that input's key, not two
  phone writes. An error after a control may have acted leaves the input
  unknown; a proven non-acceptance refuses it.
- inputs.R12: Pull controls require the current driver's capability. A poll
  without `timedInputs: true` receives only legacy or queue input. An old
  driver never silently turns a control into queued input. Controls pass
  queued inputs, so an After turn prompt cannot hold a newer Now or Stop
  input; within that priority inputs go in the order recorded, whatever
  their times. An old driver can still receive eligible queue input. Tests:
  `TestOwnerInputTimingNeedsANewPullDriver`,
  `TestOwnerInputControlsPassQueuedPullInput`,
  `TestOwnerControlsGoInRecordedOrder`.
- inputs.R13: A session out of reach accepts explicit queue only. A steer
  or interrupt is refused rather than sent with another timing. Test:
  `TestOwnerInputTimingDoesNotFallBackOutOfReach`.
- inputs.R14: Executors stay view-only. Owner input remains separate from
  peer messages; no timing uses a peer notice or impersonates its sender.
