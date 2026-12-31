# Remote Control: composer

## Purpose

The owner approved the composer on 2026-11-01. It replaces the send interaction
in rc.R17. Pictures and files of a message
are in rc-files.md.

## Rules

- rc.R162: Each session in the RC snapshot carries `inputTimings` from
  the Mac's neutral capability. The phone offers only those timings. An
  old snapshot keeps its single legacy send path. Executors remain
  view-only. The + (Camera, Photos, Files) shows only in a session that takes
  files (rc.R430).
- rc.R163: Tap sends with this device's per-machine, per-session default
  (initially After turn). If that preference is unsupported, the first
  supported choice applies without changing the saved preference. While
  working, a clock, arrow or square badge shows that effective default.
- rc.R164: A 350 ms hold opens available choices up and left. Drag within
  38 pt of a choice to select it, with selection haptics; release sends.
  Release outside a choice cancels. Hold on one choice for 1.2 s to fill
  its ring, then release to send and save that default. Changing a choice
  resets its ring; leaving or replacing support cancels the gesture.
  A screen-level scrim leaves the background at 30 percent and blocks its
  controls. The fan, source and caption stay above it. Measured viewport
  and safe-area bounds keep the fan inside a 16 pt edge margin; drawing
  and drag selection share these positions. Petals are at least 52 pt.
  Labels sit beside or above the petals, and the caption grows upward
  above the fan. A short viewport uses a compact row above the source.
- rc.R165: VoiceOver has Send and the supported timing actions. A working
  session's first supported fan shows "Hold to choose when to send" once
  per installation. Idle timings all send at once and show no fan or badge.
- rc.R166: Draft text and default are stored atomically in Application
  Support, separately by machine and session, protected until first
  unlock. Every edit saves, reopening restores, and sending clears text
  while retaining the default. A failed read or write is shown. Forget
  removes that machine's drafts. The draft's files are kept with it
  (rc.R434). Test: AppModel `ComposerDraftTests`.
- rc.R167: Pending messages use a spinner, waiting clock with time,
  delivered check with time, or unconfirmed warning and Retry. A receipt
  for a native queued input remains waiting until its transcript item
  arrives. Owner transcript items show check and time. VoiceOver retains
  the full status; a tap opens the exact receipt meaning in a popover.
  Unanswered-write warnings remain visible. The bubbles are the Mac's
  open inputs and this phone's sends that no answer carries (rc.R221,
  rc.R223); the states are unchanged. Retry shows on this phone's
  own send without an answer or refused, and on a message that the Mac refused (rc.R234); an unknown entry keeps its
  warning and has no button.
- rc.R168: `agent.input` carries timing and turn id under its one key.
  A bubble keeps its key and selected timing across retries and connection
  replacement, including an unknown receipt. Reads do not create a second
  input.
- rc.R169: Conversation scrolling remains rc.R109. An owner send jumps
  once; status and receipt settlement do not move the reading position.
  Tests: `ComposerTests`, `ScrollTests`, `FreshnessTests`.

- rc.R448: The composer is a view of its own (`Composer`), and its words, default
  and notices are an object (`ComposerText`) that the thread holds and does not read
  in its body: a key runs the composer, never the thread's rows. The object
  outlives the composer, so a draft, and a text that Retry gives back (rc.R234)
  while a prompt stands in the composer's place, is in the field when it returns.
  What the owner typed is never replaced: a saved draft that could not be read
  is read again when the field shows or goes, the app comes back, a message is
  sent or one comes back, and then stands before what was typed; a returned
  message stands after it. Until then nothing is saved over that draft, and a line
  says that it could not be read. New files join that draft's record, so Send with
  files takes it in first: when that changes the field, nothing goes, and a line
  asks the owner to look. While it stays unreadable the message goes with what shows, and
  the draft's words stay a draft (`ComposerDraftStore.unreadMark`). Tests:
  AppModel `ComposerDraftTests.nothingTypedIsReplaced`,
  `ComposerDraftTests.aSendWithFilesKeepsAnUnreadDraft`;
  `ChatTests.testAKeyDoesNotRunTheThread` (the phone app's checks: the runs of the
  thread's body while a text is typed).

- rc.R475: After a send the field is empty, and what went is what stood in it, unfinished
  letters too. SwiftUI gives a text of the app to the text view only with its next update.
  A key or an input method that wrote in between brought the whole old
  text back, in the field and in the saved draft. So Send first ends the keyboard's work
  (`endInput`), which also takes in a key that waits, then takes the text, and empties
  the draft and the text view in one step. The app's other texts in the field, a
  saved draft that joins late and a returned message, go the same way (`ComposerText.write`).
  The keyboard, the focus and the language stay; a later key is the next message's.
  No check of what was sent last: the owner may send the same words again.
  The keyboard's inline prediction is off in this field alone (decided 2026-12-27): its
  grey end is marked text and went with the message. Autocorrection and the word bar
  stay. `PictureField.began` sets it and reloads the input views: the keyboard has read
  the field by then, and the first edit would still predict. Tests: the phone app's checks
  `ComposerTests.testAKeyInTheMomentOfSendIsTheNextMessages`,
  `ComposerTests.testUnfinishedLettersGoAsTheyShowAndDoNotComeBack`,
  `ComposerTests.testTheMessageFieldShowsNoPrediction` (the system's own keyboard;
  skipped when it shows none in a plain field either);
  AppModel `ComposerDraftTests.theTextViewGetsTheAppsTextsAtOnce`.

## Code map

- App `Composer.swift`: the field with Send, Stop, the + and the files, and what
  it holds (rc.R448); `ComposerText.swift`: its text and `DraftView`, which
  `PasteField.swift` is for the text view; `ComposerSendProbe.swift`: the probe (rc.R475).
- App `ComposerSend.swift`: gesture, dwell and VoiceOver actions.
- App `ComposerSurface.swift`: screen scrim, shared safe-area geometry,
  fan, caption, ring and badge rendering.
- App `ComposerDraft.swift`: device draft storage; `Composer`
  restores, saves and clears; `AppStore.forget` removes machine drafts.
- App `ConversationModel.swift`: per-message identity, timing and status.
- App `FileSends.swift`: the way of each message (rc.R433).
- CuejackKit `Outbox.swift` (the check of a text), `OwnerClient.swift`, `Models.swift`: keyed
  timing requests and snapshot decoding.
