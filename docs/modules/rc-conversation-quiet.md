# Remote Control: quiet turns in a conversation

## Purpose

An orchestrator is woken by a notice for each report, and often ends that turn without
a word to its user (`no_reply_needed`, or no text at all). The phone shows such turns as
one line (decision "2026-12-29 — Quiet turns are one line on the phone"). Part
of the rc module; the cards are in rc-conversation-cards.md, the reading place
in rc-conversation-scroll.md.

## Rules

- rc.R480: What folds (`QuietTurns`). In a session's conversation, a turn is a delivered
  notice (rc.R71) and what follows it up to the next user item. Neighbours that fold are one run.
  The rule is a function of the items on the phone alone, so the same history gives the same rows
  whatever reads brought it: neither the Mac's turn nor a stopped session changes them. A notice that a later user item
  follows (a notice or a person's prompt) is past: it folds when no agent text stands between. The newest user item, if it
  is a notice, folds only when its last item is a `no_reply_needed` that succeeded (a harness's note after it, such as a compaction, does not count), also while
  the Mac still says that the turn runs; if the turn goes on, its card comes back. Else it is a card: a last quiet
  turn without the call stays one until the next user item.
  Inside go the steps, the delegations and the messages. All else stands
  alone, with what follows it: a question call, a compaction, a harness's own notice. What
  waits for the user is never in a fold: a notice whose request waits for the owner, by the
  item or by the Mac's last view (a stale one too), and a delegation whose card needs the
  owner. While the page does not follow its end, what once stood alone keeps its row, whatever
  made it stand alone, until the page follows again (rc.R109); the row says how it stands now
  (rc.R457). Accepted: a notice that came during a turn and got no text before the next user
  item folds as well, with the steps after it, also while that turn runs. Tests: `QuietTurnsTests.quietTurnsOfNoticesFold`,
  `QuietTurnsTests.theNewestTurnFoldsByItsCall`, `QuietTurnsTests.theRowsAreOfTheItemsAlone`, `QuietTurnsTests.whatWaitsForTheUserStays`,
  `QuietTurnsTests.whatIsReadDoesNotFold`; AppModel `QuietConversationTests`; the phone app's checks
  (`ReadingTests.testQuietTurnsKeepWhatIsRead`, `ReadingTests.testAnAnsweredNeedKeepsItsRowWhileRead`).
- rc.R481: The line (`QuietRow`): at most three small cards, the newest bad result first and then the
  newest others, the note on the newest notice, the time of the last notice and an arrow. The note is
  on one line that is cut at its end; with more than one notice the count stands before
  it ("4 · Merged; the phone build is next."). When the newest notice has none (an older note would say what is past), it says "4 updates, no reply needed", which wraps and is never cut. It counts
  notices, not digests. It has a finger's 44 pt and its text's height among the rows; at the accessibility sizes it is a column
  and the note wraps. VoiceOver says one label: the count, the whole note, a NOGO or Failed among the cards and the time,
  and "Closed" or "Open". A tap opens the run in place: its turns are the rows that they were, behind one
  thin line, each with its item's id, so older and newer turns move nothing that is read. A run is open while
  one of its notices was opened (`OpenSteps`), so it stays open as it grows. The note of
  `no_reply_needed` (`NoteLine`) is one block with its notice, in a fold or not: directly under it, behind a thin line, and the turn's other
  rows come after it. It keeps its item's id. A note whose notice is not on the phone stays in its place, and so does one after a question or a harness's item (a compaction), which end a fold: also when the turn stands outside a fold (held while read, or waiting for the owner), so no fold moves a note over them. A text of the agent does not end the place. A page that lets its oldest
  rows go never begins between a notice and what its note stands before (rc.R151). A
  call without a note has no line. In a quiet turn, folded or not, the count of
  failed steps is grey, with its cross and words: the agent dealt with it. The
  Mac sends a call that succeeded, which only its result says (harness.R20), as
  a step of the kind `quiet` whose summary is the
  whole note (200 characters), with no new field; a refused, failed or running one is the step "Cuejack: no_reply_needed" of the kind `cuejack`. Tests:
  `QuietTurnsTests.aRunSaysItsNewestNote`, `QuietTurnsTests.aNoteIsUnderItsNotice`, `QuietTurnsTests.whatEndsAFoldEndsTheNotesPlace`, `QuietTurnsTests.onlyAQuietTurnsFailuresAreQuiet`,
  `QuietTurnsTests.anOpenRunHasItsRowsAndStaysOpen`, `QuietTurnsTests.theLineSaysHowManyAndTheWorstFirst`,
  `OlderPagesTests.aLongPageThatFollowsLetsOldRowsGo`, `TestCuejackStepsCountTheResult`, `ReadingTests.testQuietTurnsKeepWhatIsRead`,
  `ReadingTests.testTheQuietLineFitsANarrowPhone`.

## Code map

- the phone app's QuietTurns.swift: which turns are quiet and fold, and the line's words and cards.
- the phone app's ConversationRows.swift (`build`): the runs as rows, and each note under its notice.
- the phone app's CuejackRows.swift: `QuietRow`, `NoteLine`; `QuietProbe.swift`: synthetic turns.
- `internal/service/conversation_events.go` (`StepQuiet`): the call and its note.
