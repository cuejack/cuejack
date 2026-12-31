# Owner inputs: files

## Purpose

The pictures and files of an owner's message to a session (decision
"2026-12-24 — Pictures and files from the phone"). They take the path of
every other message's files: the folder, uses, sweep and quota of files.md,
the check at the hand-over (files.R14) and one shared read-only path. This
page has what an input adds. The phone's side is rc-files.md.

## Rules

- inputs.R20: An input can name 1 to 8 files (`name`, `sha256`, `size`; the
  caps of files.R1), and then its text can be empty. The bytes are here
  first: `SendInput` looks for the key, then takes each file from what this
  Mac holds, and records the input and its uses (owner kind `input`, one per
  file, in order) in one transaction. A file that is not here refuses the
  whole message, `files_missing`, and records nothing: a message never comes
  without its files, and files never make a message. The files are part of
  the key's identity (inputs.R1): an exact repeat is the same input, also
  when the bytes are gone, and another file under that key is `conflict`.
  While the input is `recorded` its files stay, however long it waits
  (inputs.R5 ends the wait for a hidden session); their 7
  days (files.R5) start when it is given to the session or to the harness's
  own queue, which does not say when a turn takes it. Tests:
  `TestOwnerInputCarriesFiles`, `TestOwnerInputNeedsItsFiles`,
  `TestWaitingInputKeepsItsFiles`, `TestWaitingInputOfAHiddenSession`,
  `TestInputFilesStep`.
- inputs.R21: Only a session whose plugin is a `FileInputter` on a Mac with a
  files folder takes files (harness.R116): the status says `inputFiles` for
  it, and a message with files to any other is refused before anything is
  recorded ("This session takes no files. Nothing was sent."). Right before
  the claim and the hand-over, `HandOver` checks the bytes. A session never
  gets a part of a message: with a file gone the whole input is `refused`
  ("Not sent: a file of this message is gone from the computer. Send it again.").
  A file that cannot be read now is not gone (`FileUse.Unread`): the input
  stays `recorded`, a poll looks again, and a push says `unavailable`, so a
  repeat of the key tries again, until inputs.R3 refuses it. The text is the owner's as written, then each
  file by its path, under the recipient's line of files.R12, always at the
  end: Claude Code's row draws that block as one line (claude.R132). The pictures that
  fit the caps of a prompt's image blocks (files.R11) also go as
  `UserInput.Images`, which a harness with native image input takes
  (codex.R105). One text for a push session, the queue and a driver's poll.
  Tests: `TestOwnerInputCarriesFiles`, `TestNoMessageWithoutAFile`,
  `TestFilesKeepTheOwnersText`, `TestInputTextFixture`, `TestPulledInputShowsItsFiles`,
  `TestOwnerInputStartsOrSteers`.
- inputs.R22: The owner sees the files as the owner's: a receipt, an open
  input and the conversation item that carries the input have `images`
  (`ref` `input-file:<use>`, with the size read from the file's head) and
  `files` (name, type, size), never a path, and the item's text is the
  owner's own, not the lines that the session got. `conversation.image`
  reads such a ref from the files folder (hash checked), only for an input
  of that session; the plugin's own images of that item are left out, as they
  are the same. An ended file says why. Tests:
  `TestPulledInputShowsItsFiles`, `TestSteeredInputShowsItsFiles`, `TestOwnerInputCarriesFiles`.
- inputs.R23: A device's upload. `DeviceFilesHave` says how much of each file
  is here; `DeviceFilesPush` takes one part at that length. Both are the parts of
  files between Macs (federation.R111), with the device's id in the place of
  the peer's: a part continues only at its end, a repeat or an overlap writes
  nothing, no device reaches another's part, the hash decides that the file is
  whole, and each part is admitted under the Mac's quota (files.R6), else "the
  Mac has no space for files". A whole file is held 10 minutes for the message
  that names it, longer when it is asked for again. For one device the Mac
  keeps at most 16 parts of 32 MiB, each counted at its whole size from its first
  bytes on (the size is in the part's name), and apart from them 16 held files of 32
  MiB: the oldest go first, which costs only their bytes again. The files of
  its messages that wait for a session have 32 MiB too; past it a message is
  refused (`conflict`) until a session took some. An unfinished part goes 24
  hours after its last bytes. A revocation (rc.R54) drops parts and held
  files, and so does the pairing that ends an earlier device of the same phone; the
  files of recorded messages stay. That cleanup waits 2 s at most for the file lock, so the
  pairing has its answer; the sweep takes what stays. A picture's size is read from its head only, and one of
  over 32 megapixels is not decoded (service.R78). Tests:
  `TestDeviceUploadResumesAndIsBounded`, `TestPairingAgainDropsTheOldUploads`,
  `TestPairingDoesNotWaitForTheFiles`, `TestDeviceUploadRefusals`,
  `TestWaitingFilesAreBounded`, `TestPictureThatClaimsAHugeSize`,
  `TestPhoneSendsFiles`.

## Code map

- `internal/service/inputfiles.go`: the device's upload, the
  hand-over's text and images, the owner's views.
- `internal/service/remotefiles.go`: `filesHave`, `filesPush`: one path for a
  paired Mac and a device; `internal/files/part.go`: the parts, `TrimParts`.
- `internal/task/inputs.go`: `RecordInput` with its uses, `InputsOf`,
  `InputFile`; `internal/task/files.go`: `OwnerInputUse`.
