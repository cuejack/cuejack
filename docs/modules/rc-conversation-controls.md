# Remote Control: conversation input and stop

## Purpose

What the owner gives a user's own session from its conversation page
(rc-conversation.md): text as the user's input (rc.R10, inputs.md) and a
stop of its running turn (inputs.R7), and how the app shows a session out
of Cuejack's reach, whose harness queues input and which only its terminal
stops (harness.R31). How the app shows pending inputs (rc.R221 to
rc.R223, rc.R234 to rc.R238) is in rc-conversation-pending.md. Part of
the rc module.

## Rules

- rc.R16: Input in the conversation. Owner input (rc.R10, inputs.R1 to
  R6) settles in the session's own items: the user item whose `inputId`
  is the input's id (inputs.R16; Codex keeps it as `clientId`,
  codex.R17, Claude Code's transcript records it, claude.R85). Nothing
  is matched by text. An owner input item names its `device`.
  `waitingOnUser` tells a client that the session waits on its user in
  the terminal, so it offers no input then. Test: `TestInputFromPage`.
- rc.R219: Every answer of a session's conversation (tail, older page,
  live; `conversation.read` and the stream, rc.R12, rc.R58) carries
  `inputs`: the session's open inputs (inputs.R15) that no item carries
  yet, newest first, each an input view (rc.R10) with `text` cut to its
  first 4 KiB and `cut` bytes. At most 8; `inputsCut` counts the older
  ones left out (the app shows no line for it). Both fields are
  optional: an older client ignores them, and an executor's answer has
  none. An input whose item the read saw is marked (inputs.R16) and
  left out. One budget, 256 KiB as encoded, holds the metadata, the
  inputs and the items: the inputs come first and the items fill the
  rest (rc.R15); the open prompts take the room left (service.R158).
  When the metadata and inputs alone are over it, or a page with items
  has no room for its newest one, the inputs' texts are cut further
  (halved, down to none) with their `cut` counts. When that is not
  enough the read fails `unavailable` with a bounded sentence ("... its
  newest item is too large."), which the app shows (rc.R238); no answer
  is over the budget. Prompts never cause this. Residual: an item that
  is too large by itself (its id has no bound in the contract) makes
  the session's conversation unreadable while it is the newest. The live
  cursor's digest holds each entry's id and state, so a state move
  answers a live read within its interval. An unavailable conversation
  still carries the list (rc.R235). Tests:
  `TestSessionConversationCarriesInputs`,
  `TestSessionConversationFitsOneBudget`, `TestConversationFitsPrompts`,
  `TestConversationCountFitsAtExactBoundary`,
  `PendingIdentity.conversationCarriesOpenInputs`,
  `WriteTests.inputKeepsItsKeyUntilAnswered`.
- rc.R220: One custody read per public read: one bounded snapshot of the
  open inputs, the typed matches of every page the read looks at, one
  UPDATE at its end. A tail looks for the items of `unknown` and
  `delivered` inputs that its page does not hold in older pages of the
  same source, until each is found, the conversation starts, or 8 pages
  (480 items). A live read's reset is the same read as a tail, and so
  is a live read that falls back to a tail because its page is over the
  bounds. No item's time ends the search: a tool call that its recent
  result brings back carries an old time. An input not found stays an
  entry: right for one not written yet, and the stated cut beyond 480
  items. An older page that cannot be read ends the search the same
  way. A live read without a reset and an older page never search.
  Tests: `TestSessionConversationSearchesOlderPages`,
  `TestSessionConversationResetIsOneCustodyRead`.
- rc.R233: Typed evidence for a request key. An owner item carries
  `inputKey`, its input's request key from the ledger, beside
  `inputId`. `agent.inputs` takes `handle` and at most 16 `keys` and
  calls `Inputs` (inputs.R18): per key not recorded, or the input and
  `open`; and the open list. A lookup: no args of a send are accepted,
  and nothing is recorded. Tests: `TestInputsLookupFromPage`,
  `TestSessionConversationCarriesInputs`, `PendingIdentity.answer`,
  `WriteTests.inputKeepsItsKeyUntilAnswered`; CuejackKit
  `PendingIdentity.custodyReadIsTakenOnlyWithoutALiveRead`.
- rc.R17: Stop. `agent.stop` (rc.R56) takes `handle`, `turnId` and `key`
  and calls `SendStop` with the key's device (inputs.R7);
  the answer is the stop with its state. A client offers a stop only
  while the conversation's turn runs (`turn` with an id and `running`, no
  `waitingOnUser`, not unavailable). The key is made once per turn's
  stop and kept until the daemon answers, as rc.R10: after no reply or a
  5xx the next stop is the same one; a 4xx recorded nothing; a repeat
  returns the stop with its state now. In the app the composer's button is Stop
  while the field is empty and a turn runs,
  Send once text is typed. The running turn shows as dots at the thread's
  end (rc.R436), and Stop's outcome in their place (rc.R437). Outcome `ended` means the turn
  stopped; a running command can continue. An executor's stop is
  refused (inputs.R7): cancel the task instead. Tests: `TestStopFromPage`,
  `TestRefusals`.
- rc.R115: A session out of Cuejack's reach (decision "2026-10-30 —
  Read from the harness's record; control only where it allows"). Its
  conversation answer carries `queue` (harness.R31): `note`, `pending`
  and `detail`, its plugin's short words, part of the live cursor's
  state. Owner input goes to its harness's queue (inputs.R3), and a
  `delivered` receipt means queued, not run. The app shows `note` under
  the page's header in place of a diagnostic; a sent message whose
  receipt is `delivered` keeps the look of a message that has not run,
  with `pending` as its line ("Queued · runs when Codex is idle") and,
  when the plugin gives one, `detail` under it (Codex gives "After an
  interrupted turn, Codex waits for the next prompt typed in its
  terminal." only after an interrupted turn, codex.R59), until the item
  with its `inputId` comes. A running turn still shows its dots, but
  the composer never offers Stop (turn/interrupt cannot reach it); the
  agent outputs keep the full diagnostic. Tests:
  `TestOwnerInputToASessionOutOfReach`,
  `TestSessionConversationFromItsSource`; `ConversationStateTests`
  (aSessionOutOfReachHasNoStop), `AppBoundary` (queuedMessageSaysItWaits);
  `ios-shots` (17-codex-queued).

- rc.R120: A stopped session row and its conversation header use one
  presentation path (`Agent.stopped`, `stateWords`, `stoppedLine`). The row
  stays in its list under the R147 disclosure, dimmed, with its name
  (R149 for an unnamed session), visible `stopped`, no glow and
  no sentence. The conversation header detail carries "Its session ended. It comes back when its app resumes it."
  The history stays readable. The page offers Hide (Forget until 2026-12-23) through `agent.remove`, with a
  recorded reason, a full-width neutral outline (a contact brings the
  session back, so it is not destructive) in a full-width bottom bar
  with the composer bar's background; no composer, Stop or prompt answer. `agent.remove`
  still refuses an active attached session. The next status read removes
  an expired or forgotten row; resumed registration restores it. Tests:
  `Aurora.stoppedIsOneState`, `TestDeviceForgetsStoppedSession`.

## Code map

- `internal/service/inputs.go`, `stops.go` (inputs.md): the push paths,
  the queue path and the short stop refusal.
- the phone app's ConversationState.swift:
  `workingTurn`, `stoppableTurn`, `queue`.
- the phone app's ConversationModel.swift (`SentInput.meta`,
  `detail`, `delivered`), `ConversationScreen.swift`: the bubble, the
  note and the Stop button.
