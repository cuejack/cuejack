# Owner inputs: custody

## Purpose

What the Mac keeps of a session's open inputs: which inputs are open,
how an input is matched in the conversation, the marker line, the
`Inputs` read and how long an entry stays open. Part of the inputs
module; its purpose, other rules and code map are in inputs.md.

## Rules

The Mac owns the custody of a sent input: a client shows what
the conversation's answers give (rc.R219) and keeps no list of its own.

- inputs.R15: `Store.OpenInputs(originator, handle, at)` reads a
  session's open inputs: `recorded`, until it moves; `unknown` or
  `delivered` without its conversation item (inputs.R16), for 24 h from
  when it was recorded; `refused`, for 30 min from the refusal. A
  session that ended (its handle is not active) keeps only its refused
  ones, so "The session ended before it took the message" stays
  visible; no item can come for the others. Newest first, at most 64
  in one read, with the count of the older ones left out. After these
  times an input is still read by id (`input show`). Test:
  `TestOwnerInputListRetention`.
- inputs.R16: An input is matched when its session's conversation holds
  the user item that its plugin marked as that owner input, as typed
  data on the harness's own record (`ConversationItem.Input`,
  harness.R47; Codex codex.R84, Claude claude.R85). Never the text. A
  read of the conversation that sees such an item calls
  `MarkInputItems` once, at its end (rc.R220), which sets `item_at`
  (task.R170) once, only on inputs of that session's binding, and
  writes nothing when no open input was seen. `input show` says it
  (`itemAt`). Tests: `TestOwnerInputItemMatch`,
  `TestSessionConversationCarriesInputs`.
- inputs.R17: An input's id goes outside the text where the harness
  records it: Codex keeps it as the item's client id. Claude Code records
  none, so there the marker line ends in the first 8 digits of the id
  (`[From the user, iPhone · 3fa9c1d2]`), and the conversation read
  completes them from the session's own inputs (`Store.InputIDs`); digits
  that two of them share name none. `harness.OwnerInputText` builds the
  line and `harness.OwnerInputIn` reads it back, and the two older forms
  too, which stand in transcripts (`[From the user on device "phone",
  through Cuejack · inp_…]`, with and without the id). The line alone
  proves nothing: only a plugin reads it, and only on a row that its
  harness's own record says Cuejack submitted (harness.R47); the core
  never does. Tests: `TestOwnerInputMarkerCarriesTheId`,
  `TestOwnerInputShortIdIsCompleted`, `TestTranscriptOwnerInputId`,
  `TestOwnerInputEvidence`.

- inputs.R18: `Inputs(handle, keys)` (owner; RC `agent.inputs`,
  rc.R233) is the custody lookup. For each request key, at most 16, in
  the request's order: `recorded` false when the session has no input
  under it (also a key of another session), or the input without its
  text (id, state, reason, `itemAt`; `cut` counts the text) and `open`,
  whether it is still one of the session's open inputs (inputs.R15). It
  also gives the open list as a conversation answer does. It reads only:
  it never records, gives or moves an input, whatever keys it gets. A
  read never sends an input: only `SendInput` with the owner's key does.
  A row read that fails fails the lookup: a partial read is never
  evidence that an input is not recorded or not open. Tests:
  `TestOwnerInputLookupByKey`, `TestInputsLookupFromPage`,
  `TestOwnerInputReadsFailOnARowError`, `failedLookupChangesNothing`.
- inputs.R19: An entry of the open inputs carries `openUntil` when its
  time there ends by itself: the absolute time, by the Mac's clock,
  after which inputs.R15 no longer lists it (a refused one 30 min after
  its refusal; an unknown or delivered one 24 h after it was recorded).
  A recorded one has none. It is computed from the same columns and
  times as the list's query (`OwnerInput.OpenUntil`), so a client can
  stop showing the entry at that time with no read (rc.R237). The field
  is optional; an older client ignores it. Tests:
  `TestOwnerInputListRetention`, `TestSessionConversationCarriesInputs`,
  `entryEndsAtItsTimeWithNoRead`.
- inputs.R25: No warning while an input is on its way. The ledger says
  `unknown` from the claim on, so that a crash never repeats an input. While
  this daemon still gives it, each read (the open inputs, the lookup, `input
  show`, a repeat of the key) says `recorded`: a push session until its
  harness call ends, a pull session from `sending` to the report, at most the
  push session's 10 s. The marks are in memory (`givingInputs`): after a
  restart the input is unknown. A row whose mark is gone is read again,
  because the outcome is written before the mark goes. The ledger's own
  state decides every move. Test: `TestInputOnItsWayIsNotAWarning`.

## Code map

- `internal/task/inputs.go`: the ledger: record with key match, claim, settle, refuse, the end hook (called from `undeliverable`), `OpenInputs`, `MarkInputItems`, `InputsByKey`, `InputsOf`.
- `internal/harness/ownerinput.go`: the marker line, built and read (inputs.R17).
- `internal/service/conversation_inputs.go`: one read's custody (snapshot, matches, search, one write; rc.R219, rc.R220) and `Inputs` (inputs.R18).
