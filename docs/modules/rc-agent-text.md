# Remote Control: agent text

## Purpose

How the iOS app draws an agent's text in the conversation
(rc-conversation.md): the bubble, its Markdown (the kit's parser) and its
tables. Part of the rc module; nothing here reaches the Mac.

## Rules

- rc.R88: The app's agent bubbles. An agent item's text sits in a left bubble
  (raised surface, at most
  about 85% of the column) that mirrors the owner's right bubble; code and
  tables are rc.R450. Inline code and bare addresses are monospace on a light
  surface (the design's `.code`) and break after a run of
  `/ . - _ ? & = #` (a zero width space; the link keeps the whole
  address). Steps rows, event lines, notice chips, notice lines, prompt
  and question cards are not bubbles. The page's top bar is opaque (the
  bar color), so scrolled text never shows through. Checked by
  `MarkdownTests`, the phone app's checks (it builds) and `ios-shots`.
- rc.R450: An agent's message is one bubble (the owner, 2026-12-28). One that
  holds a code block, a diff, a drawing (rc-diagrams.md) or a table, also in a
  list or a quote (`MarkdownBlock.holdsWide`), is as wide as the column. Such a
  block of the
  message itself (`isWide`) is a band in it, from edge to edge on the page's surface, without corners
  of its own; what is in it starts where the text does, and the bubble's
  hairline goes round it. Longer code scrolls sideways in its band, never the page. No block's width
  depends on what follows, so a message that comes wraps its text anew once, when an ordinary
  fence or table begins. A line such as ```` ```npm test``` ```` is a fence until its closing marks
  come: it can change the width more than once. A message with text only is rc.R88's. An opened edit's diff
  (`ToolDetail`) stands in no bubble and keeps a box of its own. Tests:
  `MarkdownTests.aCodeBlockOrATableIsWide`, `MarkdownTests.aMessageThatComesGetsWideOnce`,
  `ChatTests.testAMessageWithCodeIsOneWideBubble`.
- rc.R463: A block named `diff` or `patch` is a code block with colored lines
  (`MarkdownDiff`): added in the live color, removed in the fail color, the `@@` line in the
  info color, the file's lines quiet. They are content here, no state, and each line keeps its + or -. Tests:
  `MarkdownTests.aDiffsLinesSayWhatTheyAre`.
- rc.R464: `~~text~~` is struck through, with exactly two tildes on both sides, outside of code spans and escapes: "~5" stays.
  The plain first lines of a report (`TaskReportText`) keep the tildes: struck words are withdrawn. An item that
  begins with `[ ]` or `[x]` has a box in place of its bullet (beside its number),
  empty or with a check; VoiceOver says "Not done" or "Done". Nobody can tap it. Tests:
  `MarkdownTests.strikethrough`, `MarkdownTests.boxesOfAList`.
- rc.R468: No text of an agent is cut. Each Markdown block takes the height that it needs
  (`BlockView`), in a bubble, an item, a quote and a report. The cause of the cut items of
  2026-12-25: an `HStack` offers its children a fixed height, a `VStack` in it serves its least
  flexible child first with an equal share, and a numbered list, tall and with few
  long items, got 165 of its 170 pt: a long item was offered 40.2 of 42.3 pt and dropped a line. So a
  stack of wrapping texts in an `HStack` has a fixed vertical size too (a prompt's and a
  question's options, `CardRow`). A line limit and a folded report's height cut by design.
  Tests: `ListTests.testNoTextOfAnAgentIsCut` (five widths, two text sizes, what SwiftUI itself
  calls truncated), `ListTests.testItemsStartAtOneLineAndWrap`.
- rc.R469: A list's number has digits of one width and takes its own room, so the texts of items 1 to 9
  start at one line and those of 10 to 99 at theirs. No item's width depends on another: a list that grows
  from 9 to 10 while a person reads it moves none of the earlier items. Tests: `ListTests.testItemsStartAtOneLineAndWrap`.
- rc.R452: "Copy all": the whole text on the clipboard as it was written, Markdown
  included. A quiet button stands beside the agent's last message before each
  owner's message, and beside its last one of all when no turn runs
  (`ConversationRows.answers`: the page's items and whether a turn runs now, nothing
  remembered). Whether one runs is the page's `turn`, an executor's
  its task's state; a stopped session without a `turn` runs none. Accepted: an owner's message
  that joined a running turn gives the words before it a button, and an answer
  whose next turn no owner's message began has none from then on; when one did,
  the button is away until that message is an item.
  The button stands in the free room at the right of a bubble with text only, and in the bottom
  right corner of a wide one (rc.R450). That bubble keeps the button's room at all times: at the
  right of its text, lists and quotes, and below a band that ends it. So the button moves no row,
  wraps no text anew and covers nothing when it comes or goes. There it answers in that room and outside
  the bubble (8 pt of the page's margin, up to 12 pt below it), 44 by 44 pt, so it takes no touch
  of a link, a drawing, code or "Table view". The last 6 pt of the blank in a band that ends the message, where
  the sign reaches in, take no touch, with and without the button. It shows a check for
  2 s after a tap. VoiceOver has the action on every message of the agent. A message
  that the Mac cut has neither. It is no menu on a held message: that lies over
  the page, and iOS takes its preview out while the menu still covers a request
  (rc.R377). A hold selects text. Tests:
  `ConversationRowsTests.theAnswerIsTheLastMessageBeforeAnOwners`,
  AppModel `TurnSignTests.aRunningTurnHasNoAnswerYet`;
  `ChatTests.testOnlyAnEndedTurnsAnswerHasTheButton`,
  `ChatTests.testAMessageWithCodeIsOneWideBubble`,
  `CopyAllTests.testTheButtonTakesNoTouchOfTheMessage`,
  `ChatTests.testCopyAllAndTextStaysSelectable`,
  `ChatTests.testNothingUnderACoverCountsAsSeen`.
- rc.R373: Received text is revealed at a fixed pace (`TextReveal`). Text that a live answer adds to an
  agent bubble (a new item, or more text of a held one) shows over
  150 ms, from what the bubble showed to all of it, on a monotonic
  clock; more text during a reveal continues from what shows. What shows
  is always a prefix of the received text: the reveal never runs ahead,
  and its wait is bounded by the 150 ms. Only a live merge is paced: a
  fresh tail, an older page and the cache show whole. The conversation's
  answer carries the turn with its items (`turn.running`, rc.R17), so
  the turn's end is known with its last text: the dots (rc.R436) of a
  turn that an answer ended stays while that answer's text is still
  being revealed, then leaves. Stop and Send follow the real turn, not
  the held dots. Reduce Motion turns the pacing and the hold off. Tests:
  `TextRevealTests`, `TextRevealTests.addedTextShowsOverTheFixedTime`,
  `TextRevealTests.moreTextContinuesFromWhatShows`,
  `TextRevealTests.onlyALiveMergeIsPaced`,
  `TextRevealTests.workingLineWaitsForItsText` (the pace, the prefix,
  the bound, the dots, the off switch),
  `TextRevealBoundary.liveAnswerIsPacedAndEndsByItself` (AppModelTests);
  no test draws the frames.
- rc.R116: Tables (the owner, 2026-10-30). A table whose natural width (each
  cell on one line) fits the column shows as a table, with its alignments and a
  hair
  line between columns (fainter than the row line). A wider one stacks,
  one block per row with a thin line between blocks: the first column's
  cell is the block's bold title, every other column one line "header
  value" (the header muted and smaller, the value left aligned and
  wrapping); an empty cell is left out. The rule is width only, decided
  in the layout pass (ViewThatFits), so the table keeps its first height
  (rc.R109). "Table view" under a stacked table opens it full screen:
  "Table · N rows", the header stays while the rows scroll, the first
  column bold, alignments and the column lines kept. The columns share
  the screen's width: natural widths when they fit, else each at least
  widest piece a line never breaks inside (a Latin word, a code piece,
  one CJK character with its closing mark; at least 80 pt, a piece over
  240 pt breaks) and the
  rest by how much more each wants, so long text wraps on screen; only
  when the minimums do not fit does it scroll sideways. Copy puts the
  table's own Markdown lines (the ones the parser read) on the
  clipboard. × or a pull down past the top closes. The app is portrait;
  only the table view turns with the phone and uses the landscape width.
  Tests: `MarkdownTableTests`, `MarkdownTableTests.stackedRows`
  (CuejackKit), `TableTests` (the phone app's checks, the table probe), `ios-shots`
  (18-chat-table-stacked, 19-table-view).

## Code map

- the phone app's Markdown.swift: the parser.
- the phone app's MarkdownDiff.swift: what each line of a diff is.
- the phone app's MarkdownTable.swift: the
  stacked blocks and the table view's column widths (rc.R116).
- the phone app's MarkdownView.swift: the blocks and inlines;
  `ConversationScreen.swift` (`AgentText`): the bubble and its bands (rc.R450);
  `WideProbe.swift`: the messages of its test and pictures.
- the phone app's MarkdownTableView.swift: `TableBlock`,
  `TableViewer`, `TableLayout`, `TableWords` and the orientation mask; `TableProbe.swift` and
  `UITests/TableTests.swift`: the UI test.
- the phone app's ListProbe.swift and `UITests/ListTests.swift`: the lists' UI test.
