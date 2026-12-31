# Remote Control: the app's pending inputs

## Purpose

How the app shows owner inputs that no conversation item carries yet:
the pending bubbles, the phone's cache, this phone's own sends, how a
send leaves the list by typed evidence, which answer owns the list, the
end time of an entry and a refused read. Part of the rc module's
conversation input and stop; its purpose, other rules and code map are
in rc-conversation-controls.md.

## Rules

- rc.R221: The app draws one pending bubble per entry of `inputs`, after
  the items, oldest first, in the states of rc.R167, whatever device or
  CLI sent it. It keeps no custody: each tail and live answer replaces
  the list, so closing the screen, a relaunch and a reconnect lose
  nothing recorded (which answers own the list: rc.R236). An entry whose id is the `inputId` of a shown item is not drawn, in
  the same update. Nothing is matched by text. Tests: AppModel
  `PendingIdentityTests.recordedInputSurvivesReopen`,
  `deliveredWaitsForItsItem`, `bubbleAndItemNeverTogether`; CuejackKit
  `PendingIdentity.conversationCarriesOpenInputs`. Tests:
  `PendingIdentity.olderPageNeverReplacesCustody`, `receipt`.
- rc.R222: The phone's conversation cache (rc.R192) keeps the list with
  the items, display only; the first live answer replaces it. It is
  written by the ownership of rc.R236: an older page changes the kept
  items only; every other accepted answer writes its open inputs, and
  makes the record when none exists. An available answer is the
  evidence of the items too: the record takes its items, also when it
  has none (the history after a clear). An unavailable answer says
  nothing about the items, so those on disk stay. Tests: AppModel
  `PendingIdentityTests.unknownAndRefusedSurviveRelaunch`,
  `unavailableAnswerReplacesCachedInputs`,
  `firstUnavailableAnswerCreatesTheCache`,
  `availableEmptyResetClearsCachedItems`.
- rc.R223: The app keeps, by machine and session, only what the Mac
  cannot know: this phone's sends that no answer carries yet, with their
  whole request, on the disk until the Mac has them (rc.R433). So a send,
  a refusal and Try again outlive the screen and the app. Test: AppModel
  `PendingIdentityTests.sendWithoutReceiptSurvivesClose`.
- rc.R234: How one of this phone's sends leaves the app's list, by typed
  evidence only: a live answer has its key in `inputs`, or an item with
  its key (`inputKey`) or its receipt's id; or the lookup says it is
  recorded and no longer open (its item was seen outside the shown
  page, or its time on the Mac ended). Recorded and open: it shows the
  Mac's state, which never moves back. Not recorded: it stays. Absence
  from an answer removes nothing. The lookup runs after each fresh
  answer and every 5 s while the screen reads, only while such a send
  exists, with the newest 16 keys. Try again exists only for this
  phone's own send without an answer or refused with a 4xx, and repeats
  its request with its key; an entry from the Mac's list, and any state
  the Mac gave, is never sent again. One that the Mac refused, so that the session
  never got it, has Retry when its whole text is here (the Mac's list cuts at 4
  KiB): that press is a new message with a new key and the running turn, and the old
  one leaves the page. With files the text goes back into the field and one line
  says that they must be chosen again: the phone kept them only until the Mac had
  the message. The action judges the send as it is when it runs, not as the
  view that drew the button saw it. A lookup that fails changes nothing. No read sends an input: the kit's repeat-to-read is deleted.
  Tests: AppModel `PendingIdentityTests.retryOfARefusedInputIsANewMessage`,
  `FilesTests.testRetryOfAMessageThatWasNotGiven`, `PendingIdentityTests.lostReplyLeavesWithItsItem`,
  `lookupDecidesASendNoAnswerCarries`,
  `lookupFollowsTheMacAfterAnOlderPageMatch`, `macEntryHasNoRetry`,
  `staleRetrySendsNothing`, `failedLookupChangesNothing`. Test: `keyed`.
- rc.R235: An unavailable conversation has no live cursor, and its
  stream ends after the answer (rc.R58). While the screen shows a
  recorded or unknown entry of it, the app reads the list again with
  `agent.inputs`, after the answer and every 5 s, and the kit's state
  takes it. With a live cursor the stream owns the list and the
  lookup's list is ignored. Only entries that can still change state
  are read for; an entry in a final state leaves by its end time
  (rc.R237). Test: AppModel
  `PendingIdentityTests.unavailableConversationKeepsCustodyMoving`.
  Test: `PendingIdentity.custodyReadIsTakenOnlyWithoutALiveRead`.
- rc.R236: Read ownership, one rule for the kit's reducer and the
  phone's cache. What an answer may change is decided from its read
  before anything is applied. An older page's answer contributes items
  and the next older cursor only, whatever else it carries, also when
  no item is held; one that says the conversation is unavailable has no
  items to give and changes nothing. Every other accepted answer (a
  tail, a reset, a live read, an unavailable one) owns the control and
  custody state: the turn, the prompts, the open inputs, the live
  cursor and whether the conversation is available. An owning answer
  that says unavailable keeps no cursor, so the custody read (rc.R235)
  can always bring its inputs. Tests: CuejackKit
  `PendingIdentity.olderPageNeverReplacesCustody`,
  `olderUnavailableAnswerChangesNothing`. Tests:
  `availableEmptyResetClearsCachedItems`,
  `firstUnavailableAnswerCreatesTheCache`.
- rc.R237: An entry of the Mac's list is not shown after its
  `openUntil` (inputs.R19), with no read; the screen's 5 s tick moves
  the clock only when an end time was crossed. The time is the Mac's,
  absolute, and is compared with the phone's clock: a phone clock ahead
  by some minutes hides the entry that much early, one behind shows it
  that much longer, until the next answer drops it. Only the Mac's
  entries end this way: this phone's own sends have no end time, so a
  wrong clock never loses a send or its Try again, and the Mac's record
  is not changed. An entry without the field (a recorded one, an older
  Mac) stays until an answer drops it. Test: AppModel
  `PendingIdentityTests.entryEndsAtItsTimeWithNoRead`.
- rc.R238: A read that the Mac refuses with a sentence (rc.R219's
  failure when a page cannot fit, or any other typed refusal) shows
  that sentence, at most 400 bytes of UTF-8 cut between characters,
  where an unavailable conversation shows its reason, with the
  navigation bar's Retry (rc.R125). The header has one reason line:
  while Retry stands for a refused read, that read's sentence shows,
  before the reason of an earlier accepted unavailable answer. A read
  with no answer has no sentence of the Mac's and shows Retry alone. No
  new screen or control. Tests: AppModel
  `PendingIdentityTests.refusedReadGivesTheMacsSentence`,
  `refusedReadShowsBeforeAnOlderUnavailableReason`; the phone app's checks
  `FreshnessTests.testRefusedReadShowsTheMacsReason`.

## Code map

- the phone app's ConversationState.swift:
  `workingTurn`, `stoppableTurn`, `queue`.
- the phone app's ConversationModel.swift (`SentInput.meta`,
  `detail`, `delivered`), `ConversationScreen.swift`: the bubble, the
  note and the Stop button.
