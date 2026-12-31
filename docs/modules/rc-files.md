# Remote Control: pictures and files from the phone

## Purpose

How the phone sends pictures and files with a message
(decision "2026-12-24 — Pictures and files from the phone"). The Mac's side is
inputs-files.md; the
composer's other rules are in rc-composer.md. Not in this version: video and
a share extension.

## Rules

- rc.R430: Choosing. The + left of the field shows only in a session whose
  row says `inputFiles` (inputs.R21): Camera, Photos (several at once), Files.
  The photo picker is the system's and needs no permission; without the
  camera's one line names the Settings app. The chosen files stand in a row
  above the field, pictures as tiles, other files with name and size; a tap
  shows one, × removes it, and the row scrolls. A choice counts from the tap
  on: until it is read the row shows a spinner and Send waits, also on another
  page of the session, for the choices are the app's (`FileChooser`). One that
  is read after its Mac was forgotten or revoked the phone is not kept. A file
  over the limits of files.R1 is not added and is not read; one line says why
  ("backup.zip is 48 MB. One file can have 8 MB."). A picture goes also without
  words. Tests: AppModel `DraftFileTests.limitsAndTheirLines`,
  `FileSendsTests.aChoiceCountsFromTheTap`; `FilesTests`.
- rc.R466: Pasting. With a picture on the clipboard the field's own menu offers Paste,
  and ⌘V does the same, in a session that takes files. A pasted picture is a choice
  (`FileChooser.take`) like one of the photo picker: same scaling, removal of the
  metadata, limits and lines. Each item of the clipboard goes one way: one that has a
  picture is the picture, and its address, HTML or words are left out; any other pastes
  as text at the cursor, as always. Messages of iOS 27.3 does the same. A pasted picture leaves the
  words, the selection and an input method's open letters as they are. The clipboard's
  content is read only by the system's paste, so no permission is asked; whether it has
  a picture is asked by kind. An image file copied in the Files app is a picture; other
  files are not taken. How (`PasteField.swift`): the text view below SwiftUI's TextField
  has a paste delegate, and as SwiftUI's class offers Paste for text only, that one view
  gets a subclass at run time that offers it for a picture too. When the view is not found, or
  something already observes it (KVO gives it a class of its own), text
  pastes as before and a picture alone does not. `allowsEditingTextAttributes` offers it without a
  subclass, but then pasted text keeps its font and color and ⌘B formats the draft. Each picture of a paste
  counts at once, in the chooser of that moment, and they are read in their order; a revocation
  meanwhile keeps none of them. Tests: `PasteTests`, AppModel
  `FileSendsTests.pastedPicturesKeepTheirOrderAndTheirChooser`.
- rc.R431: A picture is drawn anew before it is kept: upright, sRGB, the
  longest edge at most 2000 pixels, and none of its metadata (place, camera,
  time). A screenshot, and any other PNG or picture with transparent parts,
  is a PNG; a photo is a JPEG. A PNG over 3 MiB, which no harness takes as an
  image (files.R11), becomes a JPEG of quality 0.95. A picture chosen under
  Files is a file: it goes unchanged, with its metadata. Tests: AppModel `PictureTests`.
- rc.R432: The upload. `files.have` says how much of each file the Mac has;
  `files.push` gives 48,000 bytes from there, base64 in one call that fits one
  relay frame, so nothing waits behind a long message. At most two parts are open
  of a channel's four calls (one after a lost connection), written in order,
  and the Mac runs a channel's parts in that order.
  Through the relay they keep a pace of 12 a second after a burst of 60, of
  the 20 and 200 that a phone has there (relay/README.md); the direct route
  has no pace. After a lost connection, on any route, or a return from the
  background it asks again and goes on from the Mac's answer. A file whose bytes
  are all there and that is not whole yet gets one empty part, which ends it. It
  waits for a connection as long as it takes; three rounds in a row that the Mac
  answered and that gave it nothing more end it, with the last refusal, and so does
  a file on the phone that is not of its size any more. Tests:
  CuejackKit `FileUploadTests`; `TestPhoneSendsFiles`,
  `TestPhonePartsRunInOrder`; the phone app's checks
  (`filesThroughTheRelay`).
- rc.R433: The message. Every message to a session, with files or without, goes one way
  (`FileSends`): its record on the disk, its files' bytes, then `agent.input` with the text
  and the files' names, hashes and sizes under the one key of rc.R168. The app does this,
  not the screen: a message goes on when its page closes and after the app ended. `asked`
  is written when the channel is up, right before the call. So what was not written waits, goes by itself
  when the connection is back, over the Mac's present connection (it can be paired again
  meanwhile), and has Cancel. What was written and has no answer is never sent again by itself: it has
  Retry (rc.R234) and no Cancel, and no later refusal takes that back. The page shows an end
  (refused, no answer, canceled) only once the record says it, in one write. While the phone
  cannot write, the message stays in its place, says "Waiting for this phone's storage", has no button,
  holds what is behind it, and tries again. The wait for the channel is a call's own (`awaitChannel`), so it
  counts in the background's time. `files_missing` sends the bytes
  again and then the same key. A refusal keeps the message, with Retry and Cancel. A receipt is
  final: a revocation ends only what still goes. When the phone cannot write the record nothing
  goes: the text stays in the field, a message with Retry stays as it was, and a line says why. A page
  whose connection ended (revoked, forgotten) sends nothing until it has a new one; the line says the Mac's reason. Tests: AppModel
  `FileSendsTests`, among them `everyMessageBehavesAlike`, `textsOfflineOutliveTheApp`,
  `aNewConnectionTakesOver`, `aFailedMarkWaits`, `aRefusalShowsOnceItIsKept`, `aCancelIsKeptFirst`,
  `whatWaitsGoesInTheBackground`, `anEndedPageSendsNothing`,
  `aFailedMarkEndsWithTheStorage`, `aRevocationLeavesACancel`.
- rc.R476: The order. A stored counter gives each message its place, never the clock; the page
  shows a session's messages in that order, also one that was read late. A message waits for
  those of its session that stand before it with the same timing or a stronger one, until each has its
  answer: the Mac runs a channel's calls side by side. Stop and send passes all others, Now passes
  After turn. What has a receipt, was refused, may be recorded or was canceled holds nothing. A
  Retry takes a new place at the end, or does not go. One message of a Mac uploads at a time: a free
  way goes to the first in the order, and in its session to the strongest timing; a running upload is
  not stopped. A text waits for no other session. Tests: AppModel
  `FileSendsTests.aTextWaitsForTheFileBeforeIt`, `aTextWaitsForTheTextBeforeIt`,
  `twoTextsKeepTheirOrderOverAReconnect`, `aTextWithoutAnAnswerHoldsNothing`, `nowPassesWhatWaits`,
  `nowPassesAFileThatWaits`, `anotherSessionWaitsForNothing`, `aFailedMessageHoldsNothing`,
  `anUncertainMessageHoldsNothing`, `aLateRecordTakesItsPlace`, `aRetryWithoutAPlaceDoesNotGo`,
  `aRetryLeavesTheDraft`, `theOrderOutlivesTheApp`, `DraftFileTests.messagesGoInTheOrderSent`.
- rc.R434: What the phone keeps. A message is one record in a
  folder of its own, with its files, from its first file or Send on: its key is made
  then, and the session's draft names it (rc.R166). Send makes the record
  outgoing in one write. So a draft whose key is on its way, or has no record
  any more, is no draft: it is empty after a start, and nothing goes twice. The
  record goes when the Mac recorded the message, at Cancel and at Forget; a start
  removes a draft's record that its session does not name, and in a readable
  folder each file that its record does not name. A removal renames the folder
  first (`<key>.gone`), so a canceled message is never sent; the deletion can fail
  and is done at a later start. When the rename fails the message stays and
  goes once it works (rc.R433). What cannot be read
  stays as it is, and the next start or return to the app looks again. All is
  protected as the text is, at most 128 MiB for a Mac. A revocation ends the
  uploads and keeps the message, not sent. Tests: AppModel
  `DraftFileTests.filesStayWithTheDraft`,
  `DraftFileTests.nothingGoesOnAnUnreadRecord`,
  `DraftFileTests.aStartRemovesWhatNoRecordNames`,
  `FileSendsTests.aDraftIsSentOnce`, `FileSendsTests.aCancelIsKeptFirst`.
- rc.R435: Showing it. The message is in the conversation at once: a ring on
  each picture and file for what the Mac has of it, and one line, "Sending 1.2
  of 2.1 MB", with Cancel; "Not sent: …" with Retry and Cancel, all still there. Its pictures are
  the conversation's tiles from the start (rc.R111), above the bubble, with a row
  with name and size for each other file. This phone shows its own without a
  read, reduced to the sizes that the Mac would send, and keeps those in its
  cache. An upload's progress changes no height, so it gives the page's end no
  new scroll requests (rc.R150). Without files:
  "Sending…", or behind an upload "Waiting for the message before it" with Cancel. Without a
  connection every message says "Waiting for the connection". Tests: AppModel `FileSendsTests.theLineAndTheRings`,
  `FileSendsTests.theCacheHasReducedPictures`, `FilesTests.testALongPageFollowsTheUpload`.

## Accepted limits

- The app ends while a chosen file is still read: the draft comes back with the
  files that it shows, and nothing says that one is missing.
- A folder that the phone cannot read does not count for the 128 MiB.

- With a table copied on a Mac whose app adds a picture of it, the picture is pasted
  and not the words (rc.R466), as in Messages.

## Code map

- `internal/rc/channel.go`: `files.have`, `files.push`, the files of
  `agent.input` and the reason `files_missing`.
- CuejackKit `FileUpload.swift`: `MessageFile`, the pace and the upload;
  `OwnerClient.input(files:)`.
- App `PasteField.swift` (rc.R466), `Picture.swift` (rc.R431, the one decoder), `ComposerDraft.swift` (the
  records and the limits), `FileChooser.swift` (what is chosen),
  `FileSends.swift` (the one way of every message), `ComposerFiles.swift` (the menu, the
  pickers, the row, the rings), `ComposerFilesProbe.swift` (the states for the
  shots).
