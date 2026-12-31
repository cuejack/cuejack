# Service: conversation

## Purpose

The service's `Conversation` operation for a paired device (rc-conversation.md):
one session's conversation as a neutral item list, paged and bounded. An
executor's comes from its context's kept timeline (task.R50, task.R86).
Part of the service module; its purpose, other rules and code map are in
service.md.

## Rules

- service.R90: A session's live read subscribes to its optional
  `ConversationChanges` capability before the first source read, then
  reads `After` on a hint or the page's repair interval (default 2 s).
  A hint received during a read stays pending. Each read fetches the
  session's current report again. A hint alone never ends the wait: the
  existing page, state and deadline rules decide its result. A turn start ends
  an idle wait, and a turn end reads completed items immediately. Every
  return cancels the watch; a request without a wait opens none. Accepted
  `Observe` and load reports notify the plugin only after storage succeeds;
  stale or replaced reports do not notify it. Core code parses no harness
  report or notification. Tests: `TestConversationSignalDuringRead`,
  `TestConversationTurnStartWakesIdleReaders`,
  `TestConversationSignalsStayQuietAndStop`,
  `TestConversationLostSignalRepairsByTimer`,
  `TestIdleConversationReadsAShortTurnsReply`. The synthetic signal tests
  require the result without advancing the fake clock, so neither a repair
  timer nor the request deadline can satisfy the hint assertion.

- service.R45: `Conversation(handle)` is owner-only. An executor's items
  come from its context's kept timeline lines, across its attempts; a
  user's own session's comes from its plugin (rc.R15); any other agent's
  conversation is unavailable ("Conversation not available yet."). Items,
  per attempt in line order: the prompt is `user`,
  without the two lines of ids that start each turn (`task.TurnHead`; the item
  names its task), with the first 1 KiB of the task's brief as `brief` when the
  attempt's turn is the brief; a message is `agent` and
  a thought `thinking`, with a part that continues the line right before it
  joined; a call's tool lines are one `tool` (name, title, or the agent's words on its command (harness.R143), as a 160-byte
  summary, last status, error when failed, and whether input or output
  exist); a permission request is an `approval` with its ledger id, state
  and decision now, and its decision line updates it; a normal turn end and
  idle are left out; a report is a `report` (its outcome in `state`, its
  summary in `text`, its attempt in `attemptId`) and a plan a `plan` (`plan`:
  the steps that the timeline kept, uncounted); a
  stopped or failed turn and every other line, question lines included, are a `note`. An attempt with 200
  kept lines (also exactly 200) starts with the note "Older history of this
  task is not kept." Bounds: user and agent text 16 KiB, thinking 4 KiB,
  keeping the start; `cut` counts the bytes left out. A page is at most 60
  items and 256 KiB as sent (the whole encoded answer, envelope included,
  with the caller's epoch and cursors counted at their greatest length) for
  the tail, an older page and a live read; it is built newest first and
  always holds one item. An item is ordered by its first line (`order`,
  twice its sequence; the note just before); `before` is the oldest order
  of a page, so each item is on one page. The tail reads the head first and
  builds from lines up to it. A live read (`after`: the head, a digest of
  the current task and closing, and the retention floor: the oldest kept
  line of the newest attempt) returns each item with a line after the
  cursor, whole, and the task when it changed, waiting up to 30 s and
  re-reading after commits, at most every 250 ms (task.R266). More than a page of changes, more than 8
  attempts, or an attempt with new lines whose retention dropped a line
  since the cursor (it has 200 kept lines and its oldest is not the
  cursor's floor) resets it to a fresh tail. Tests: `TestConversationItems`,
  `TestConversationMessageTurnHasNoBrief`,
  `TestConversationReportsNameTheirAttempts`, `TestConversationPlanIsNotCounted`,
  `TestConversationPaging`, `TestConversationRetentionResets`,
  `TestConversationEncodedPageBound`, `TestConversationLiveWaitAndReset`,
  `TestConversationAccessAndDetail`.
- service.R241: A thought without words (only white space, and nothing cut) is no
  item, for a session of any harness and for an executor: `wordless`, asked by both
  builders of items. The Claude reader leaves out an empty one itself too: there it is
  about filling a page, here about what is an item. Codex's models give no summary
  unless asked, so nearly each of their thoughts is one. The cursors
  are of the source, so they count it: a session's page can hold fewer items than its
  source gave, or none, and `before` alone says whether older ones exist. A live read
  does not end for it. An executor's page is filled without it. Tests:
  `TestSessionConversationLeavesOutWordlessThoughts`,
  `TestExecutorConversationLeavesOutWordlessThoughts`,
  `TestTranscriptPageIsFullWithoutEmptyThoughts`.
- service.R46: `ConversationItem(handle, id)` reads an executor's tool
  item: its last input (4 KiB, the start) and its output, joined as the
  transcript gives it (an extended output is its new part, another one
  replaces it, service.R26), cut to the last 8 KiB, with the bytes left
  out. A completed edit whose change is known (harness.R135) has `edit`, its files and
  their diffs, in place of its input and of the diffs at the start of its output
  (`outputDiff` on an executor's line); other output stays. Any other edit has its input and output.
  Any other item, or one whose lines
  are gone, is not found. Tests: `TestConversationAccessAndDetail`,
  `TestConversationEditLines`.
- service.R242: An input with a `command` text gives it apart as `command` (4 KiB, the
  start, `commandCut` counts the rest), with its own lines; `input` is then the other
  fields as "key: value" lines, cut by itself, without a description that the step's
  line shows whole. `host.CommandInput` decides it from the input as JSON, before any
  cut: the host for an executor's call, the service for a session's
  (`ConversationTool.Args`). A `command` that is no text, any other input, and an
  executor's line kept by an earlier build stay as they are; a list is not joined, as that
  loses where its words end. A command alone is an input (`EntryTool.HasInput`, in the
  ledger `toolHasInput`): the item, its detail and the watch ask only these. Tests:
  `TestCommandInput`, `TestConversationCommandSteps`, `TestConversationCommandAlone`.
- service.R78: Images (harness.R30). A session's item carries its
  plugin's images as `images` (`ref`, `mime`, `width`, `height`): at most
  8, each ref at most 512 bytes, a type other than `image/*` left out.
  `ConversationImage(handle, ref, longest, maxBytes)` is owner-only and,
  for a session whose plugin implements `ConversationImages`, reads the
  image through it (any other agent, or a ref the plugin does not find,
  is not found: "This image is not on the Mac now."). It is scaled with
  the standard library only: an image within the edge and the bytes is
  sent as it is; else one of at most 32 megapixels is averaged down to
  the edge (premultiplied), sent as PNG when it has alpha and fits, else
  as JPEG at quality 85, 75, 65, 50 or 35, the first that fits; an image
  the standard library cannot decode is sent as it is when it fits.
  Nothing that fits is `tooLarge`. Tests: `TestFitImage`,
  `TestConversationImages`. The files of an owner input: inputs.R22.

- service.R95: Stopped session history remains readable through the same
  plugin and bounded conversation pages (R45). The owner-socket route
  `GET /v1/agents/{handle}/conversation?before=` carries these pages for
  the menu bar; the agent socket is denied. Reading does not start, load
  or resume the session. Peer `send` to a stopped session is refused with
  `conflict`, says `stopped` and says nothing was queued. Owner input is
  also refused. Old keyed receipts keep their existing retry semantics.
  Test: `TestStoppedSessionHistoryAndSend`, `TestStoppedConversationRoute`.

## Code map

`internal/service/conversation.go`; `internal/service/conversation_images.go`
(service.R78).

## Owner input timing

- service.R110: The status snapshot carries each live session's
  `inputTimings`, from its harness observation, and `inputFiles` (inputs.R21). Executors and stopped
  sessions carry none. The core does not choose by harness name.
- service.R111: `SendInput` accepts and returns the selected timing and
  target turn, with the existing owner and device checks and receipt
  states. Omitting timing preserves existing callers.
- service.R112: A repeated key reads the same input, even after support
  changes. A different timing or turn with that key is a conflict.
- service.R113: An unsupported timing is refused with a reason. A control
  is never silently changed into queue input. Approval and question waits
  still prevent push input before the claim.
- service.R114: Only the input's recorded-to-unknown claim permits the
  harness control. Unknown receipts are read with the same key, never
  re-executed. Tests: `TestOwnerInputTimingIsPartOfTheReceiptAndKey`,
  `TestOwnerInputTimingDoesNotFallBackOutOfReach`.
