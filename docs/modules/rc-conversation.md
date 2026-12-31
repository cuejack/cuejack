# Remote Control: conversations

## Purpose

RC2 of Remote Control: a paired device reads an agent's conversation through
`service.Conversation` (service-conversation.md). An executor's
conversation comes from its context's kept timeline and is read-only; a
session the user started reads its own from its harness plugin (rc.R15)
and takes owner input and stop (rc-conversation-controls.md). The iOS app
draws it (the agent's text in its bubble is rc-agent-text.md).
Freshness and retry are in rc-conversation-freshness.md. Scrolling is in
rc-conversation-scroll.md. Images (rc.R111) are in
rc-conversation-images.md. The running turn's dots are in
rc-conversation-turn.md. Cuejack's own calls and notices are in
rc-conversation-cards.md; turns that a notice started and that say nothing are in
rc-conversation-quiet.md.
Part of the rc module; the channel's calls and the conversation stream
are in rc-channel.md (rc.R56, R58).

## Rules

- rc.R12: Reads. `conversation.read` with `handle` gives the tail, or
  with `before` the page before that cursor; the live read is the
  conversation stream (rc.R58), only within this daemon's epoch: another
  epoch, or none, gets a fresh tail. Every answer carries the epoch. The
  calls use only `rc.Owner`'s `Conversation` and `ConversationItem` with
  the owner role fixed (rc.R7), and an executor still takes no input
  (inputs.R5). `conversation.item` reads a tool's input and output
  (service.R46); any other item is 404. Answers are encoded as they are
  measured (local.R28). Tests: `TestConversationFromPage`,
  `TestChannelResume`.
- rc.R15: A user's own session's conversation.
  `Conversation` reads it from the session's attached plugin when it
  implements `harness.Conversation` (harness.R10): the Claude Code
  transcript (claude.R27) or the Codex thread's stored items (codex.R18);
  any other session's, and a joined client's, is unavailable. The target is
  the session's recorded address and, from its current waiter only, its
  driver's report. Items are bounded as service.R45 (user and agent text 16
  KiB, thinking 4 KiB, a tool as name, 160-byte summary, status, error flag
  and whether input or output exist; its input, 4 KiB from the start, and
  output, the last 8 KiB, come from the plugin's `Item` when opened). A user
  item that starts with the inputs.R6 marker line is an owner input: the
  line (with its id, inputs.R17) is taken out, `owner` is set, `device`
  names the paired device and `inputId` is the input's id, all from the
  plugin's typed statement on the harness's own record (harness.R47); a
  pasted line stays text. `inputKey` is that input's request key
  (rc.R233). A tail or an older page over
  60 items or 256 KiB as sent is read again with as many items as fit (the
  first read leaves 1 KiB for that read's cursors), so its older cursor
  stays exact. The answer carries `turn` (`id`, `running`; absent when
  unknown) and `waitingOnUser`. Cursors wrap the plugin's: `p<cursor>`
  older, `q<digest>.<cursor>` live (the digest is the turn, the waiting
  state and the open inputs, rc.R219); a live read returns when items came or that state changed, else
  after its wait, reading the plugin once per interval (Claude and Codex
  2 s, including idle Codex threads) and the session's report each time.
  Plugin hints wake this read (rc.R117); the status revision does not. A
  plugin's reset, or more changes than a page holds, give a fresh tail with
  `reset`. No conversation is read for a session no device has open: the
  status rebuild reads none, and an unsub or a channel's end cancels the stream's read,
  so reads stop within one interval. Tests:
  `TestSessionConversationFromItsSource`,
  `TestSessionConversationPagesAndBounds`, `TestSessionConversationLive`,
  `TestSessionConversationReadsOnlyWhileOpen`,
  `TestIdleConversationReadsAShortTurnsReply`.
- rc.R117: An open session conversation reads immediately when its plugin
  signals a possible change (harness.R32, service.R90), then pushes the
  resulting page over the existing conversation stream (rc.R58), with no
  new wire event or cursor. A turn start wakes an idle wait and a turn end
  reads completed items. An unsubscribe or channel end cancels the read
  and its plugin watch. The 2 s timer repairs a lost signal. This adds no
  partial text stream: Codex stored items and Claude complete transcript
  rows remain the content sources. Tests:
  `TestChannelConversationWakesOnPluginSignal`,
  `TestIdleConversationReadsAShortTurnsReply`.
- rc.R72: The app's quieter conversation. `ConversationRows` folds each run of
  tool items without `event` (Cuejack's
  housekeeping calls too, rc.R456) and thinking items into one steps row; any other item ends a run and is its
  own row, an approval included. The folded line says what was done (rc.R438).
  Opened, a row lists one line per step
  (name, summary, status; a thought is "Thought", which opens its text).
  What is open is kept in memory only (`OpenSteps`): a row is open when
  one of its step ids is, so it stays open through live reads and older
  pages; closing it closes all its steps; a fresh tail that replaces the
  items keeps the open steps and thoughts whose ids it still holds and
  forgets only the ids that are gone. While a session's turn runs, the
  last row stays folded and changes in place; the dots name what runs
  (rc.R436).
  Cuejack's own items are in rc-conversation-cards.md. Tests: `ConversationRowsTests`.
- rc.R438: The folded line: what the steps did, not how many or which tool:
  "Edited 3 files +12 −3, ran 2 commands". The lines are the sum of
  `step.lines` (harness.R135) in the line's own
  grey; one edit of the run whose lines are not known leaves the sum out, and a side
  without lines is left out. A tool item carries `tool.step`: `kind` (harness.R115; absent for
  a tool its plugin does not know, a question and a call that gave another
  agent work or words; Cuejack's own kinds are in rc.R456) and `on`, a
  short key for each file, page or agent, at most 64, which only tells two
  apart. Only what is done counts: a call that completed without an error,
  and a command that ended, with a failure too. A call with no status, a
  cancelled one or a status the app does not know is not in the line.
  Calls of one kind count together; files, pages and agents count once
  each, "64+" when a call has 64 keys, and without a number when a call does
  not say which ("Edited files"). At most two kinds, in the order edit,
  delegate, screenshot, image, run, web, page, search, read, look, Cuejack's
  kinds, other, then
  "and more". Pages opened beside a web search are its sources ("Searched the
  web · 4 sources"). `look` is "Looked at files": the harness does not say
  whether files were read, listed or searched. An unknown tool, and a run in
  which nothing is done, is "Used a tool". Thoughts count only in a run
  of nothing else ("Thought"). A failure shows without opening, "· ✕ 1
  failed", in `fail` on that part only, never the part that a narrow line cuts. Tests:
  `TestSessionConversationSteps`, `TestConversationItems`,
  `ConversationRowsTests.theFoldedLineSaysWhatWasDone`,
  `ConversationRowsTests.failuresShowWithoutOpening`,
  `ConversationRowsTests.theFoldedLineSumsAnEditsLines`.
- rc.R470: Pages can overlap. A page can begin with a call that its result brought
  from far back (claude.R27), so the next older page has items after that call. The app
  puts each item that it does not hold at its `order` (`ConversationState.applyOlder`); a held
  one keeps its copy, and the turn, the inputs and the live cursor stay. Accepted: one
  or two rows can come in below the topmost one (more only when an early call of a
  large parallel batch ends last), and move what is under it. Tests:
  `TestOlderPageOverlapsACallBroughtByItsResult` and `OverlappingPages`, which read the
  same recorded pages (`Fixtures/overlapping-pages.json`).
- rc.R465: A completed edit whose change is known names its lines in its step's line,
  "Edit clock/clock.go +3 −2", with the file and its folder when it is one file.
  Opened (service.R46), it shows the change in the block that a Markdown diff has
  (rc.R463), with the lines and files left out counted; several files have a line
  each. Its input is not shown, and its output only when it is more than the diff.
  Any other edit shows its input and output. Tests:
  `ConversationRowsTests.anOpenedEditIsItsFiles`.
- rc.R479: An opened command (service.R242) is text in the code font with its own lines,
  wrapped to the width, with the bytes left out said where it ends; its other fields are
  below it as "Input". Past 12 lines at its width it is folded, with "Show all" and "Show
  less" (`Folded`, a report's too). An opened step's own line wraps. Any other input keeps
  its lines and scrolls sideways; an input shows control and format characters as their
  escapes, as an approval's request does (`JSONText.visible`). A step opened while there
  is no connection loads its detail at the next catch-up, if it is still open; the answer
  of an earlier read never replaces that of a later one. Tests:
  `ConversationGapTests.aStepOpenedWithoutAConnectionLoadsOnceConnected`,
  `ConversationGapTests.aLateDetailDoesNotReplaceANewerOne`,
  `ConversationGapTests.aStepClosedDuringTheCatchUpIsNotRead`,
  `ChatTests.testALongCommandFolds`,
  `ConversationRowsTests.anOpenedCommandIsApart`.

## Code map

- the phone app's ChatProbe.swift: synthetic pages for `ChatTests`; `EditsProbe.swift`: its edits.
- `internal/rc/channel.go`: `conversation.read`, `conversation.item`,
  `conversation.image` (rc.R111), `agent.stop` and the conversation stream; `internal/rc/rc.go`: the
  machine list in the status view.
- `internal/rc/owner.go`: `Conversation`, `ConversationItem` and
  `ConversationImage` on `rc.Owner`.
- `internal/service/conversation.go` (service-conversation.md): the items.
- `internal/service/conversation_sources.go`: a session's conversation from its plugin (rc.R15).
- the phone app's ConversationImages.swift: the image tiles and the
  viewer (rc.R111); `ConversationModel.loadImage` their states.
- the phone app's ConversationRows.swift: the folded rows (rc.R72) and their line (rc.R438).
