# Remote Control: conversation scrolling

## Purpose

The iOS conversation's reading position and following through live pages,
sends and keyboard changes. Part of the rc module. Conversation content,
folded rows and their identities are in rc-conversation.md;
connection freshness is in rc-conversation-freshness.md.

## Rules

- rc.R109: The conversation page's place (`ScrollFollow`, `follows`).
  The page follows when the owner's scrolling stopped within 60 points of
  its end; only the owner's scrolling decides it, never content that grows.
  Following, new content, a taller row or the keyboard keeps the bottom in view. Not following, nothing moves: the row
  the owner reads stays in place (`ReadingRow`: when the topmost row in view gets
  another place in the content, the page moves by the same distance; the prompt
  card and the report card count; a move during the owner's scroll is made up
  once, when it rests, never under the finger) as items are
  replaced, an older page comes (rc.R449) or rows above change height. Then a
  small round jump button shows above the composer, in the middle of the width (at
  the right it covered a long answer's Copy and a sent message's time), while the bottom is
  not in view ("Jump to latest"); a new last item that is not the owner's
  own input, a report card or a first open prompt puts a `text` dot on
  it ("New messages"). A tap goes to the bottom and follows. The owner's
  own send always does; a sent message that settles into its item never
  moves the page. A replacement without the row that was read shows the new rows
  without following.
  Tests: `ScrollFollowTests`,
  `testRemovedReadingTargetDoesNotLeaveAnEmptyPage`; the phone app's checks
  (`ScrollTests`: a real drag, then a page over it, a row above that grows, a
  fresh tail, an older page and rows that go keep the read row, and growth
  during a drag; `ReadingTests.testAnOlderPageDoesNotMoveATallPrompt`); the button in `ios-shots`
  (15-chat-new-messages).
- rc.R150: A following conversation keeps the final layout's real bottom,
  including a tail that shrinks while the keyboard closes and the cleared
  composer becomes shorter. The layout uses a bottom size-change anchor
  only while following. `ScrollFollow` also checks the bar's inset
  (SwiftUI's container height leaves the insets out and its offset starts above the bar;
  counted twice, the end read as 116 points lower than it is, so a page scrolled to its
  end did not follow and kept the button; found 2026-12-26)
  and the final offset: an offset-only callback outside the bottom
  bound requests a correction even when content and container sizes did
  not change again. A request can change the layout, so a request
  needs a cause from outside the layout: rows or their content that changed, another viewport or inset, another text size, the owner's scroll,
  tap, send or jump. Each cause gives four requests; a height that changes by
  itself spends them and never renews them, so a cycle of any length ends.
  Without a bound, a page a little taller than the screen asked forever in one
  frame and never drew (found 2026-12-24). When none is left and the end
  is below the view, the jump button shows; at the end or past it, never. A one-point tolerance avoids rounding loops; short
  content stays at its top. Only the owner's scrolling can infer a new
  follow state: an idle callback for a programmatic scroll cannot adopt a
  transient offset as the reading position. Send and Jump end
  the old scroll intent; its late completion cannot reverse the action.
  These corrections use layout
  and geometry events, with no delayed scroll. Away from the bottom,
  rc.R109's reading policy still applies.
  Tests: `ScrollFollowTests` (offset-only corrections, the end under a bar, at or past the end,
  short pages, non-user idle and heights that change by themselves, viewports in turn);
  `TurnTests.testAPageJustOverTheScreenDraws`,
  `testAPageScrolledToItsEndFollowsAndHasNoJumpButton`; the phone app's checks
  (`BlankConversationTests`: long live pages, sent-input settlement,
  multi-line draft clearing, keyboard dismissal, compaction resets and
  a removed reading target).
- rc.R151: A page shows its rows without a touch, whatever their heights: the
  thread lays out every row it shows (`VStack`). A lazy layout guesses the height
  of the rows it did not draw; at its end it could then draw no row, and report
  nothing to repair from (found 2026-12-25: some percent of synthetic pages, also with
  no scroll request of ours; one page with a strip above it at each opening). So the rows are bounded: a page that follows its end lets the
  oldest go when it has more than 300 rows and keeps 180 (an open hand whole, from its
  head: a run of hundreds of delegations is not bounded, accepted 2026-12-25), at a new item and when it
  follows again (Jump, by hand); they stay in the
  phone's copy and come back near the top as an older page does (rc.R449). A page
  that is read upwards keeps what it showed until it follows again, with no
  limit: accepted (2026-12-25), for the review's simulator had 90 MiB at 300 plain
  rows, 311 MiB at 1,500 (645 MiB resident). An image loads
  when it comes into view. Send, jump and following go to a stable end target
  outside the page's item identities. Measured on a simulator with 1,500 items: a
  page that follows takes 15 to 35 ms of the main thread for a new item and 66 MB;
  with all of them shown (mixed rows, a debug build), 140 to 170 ms and 560 MB. Tests:
  `OlderPagesTests.aLongPageThatFollowsLetsOldRowsGo`; the phone app's checks
  (`ReadingTests.testAJumpLetsOldRowsGo`, `ChatTests.testAPageOpensWithItsLastRows`, `BlankConversationTests`).
- rc.R449: Older messages load by themselves (`OlderPages`) when the top is less
  than one screen away, one read at a time, only while the page is `fresh`
  (rc.R125). Only the page's opening and the owner's scroll give reads, four each:
  a page can fold into one row, or be all hidden, and leave the top near, and must
  not read the whole history by itself. What moves the top away spends nothing
  more. A page that came shows, 60 items at once, while the top is near and no
  scroll runs: a scroll view keeps its row in place only at rest (during a flick
  it kept the offset, and the owner was 30 messages higher). What stands above the first row, the
  spinner too, is outside the rows' layout and is no reading target. A failed
  read shows "Older messages did not load." with Retry in its place, beside
  the retries of rc.R126; there is no other button. A read, its
  failure and its retries belong to the window that asked
  (`ConversationState.window`): a fresh tail drops them, and its own layout
  decides whether to read. VoiceOver has "Show older
  messages" there. Tests: `OlderPagesTests`;
  AppModel `ConversationFreshnessTests.anOlderFailureEndsWithItsWindow`; the phone app's checks
  (`ReadingTests.testOlderMessagesLoadNearTheTopAndMoveNothing`,
  `ReadingTests.testAShortPageDoesNotReadOnAndOn`,
  `ReadingTests.testAFailedOlderReadHasItsRetry`).

- rc.R458: The thread keeps its left edge wherever it is scrolled. The page goes to a
  row by its id, whose anchor is its middle, or down by a distance (`ReadingRow`); `scrollTo(edge: .top)` also moves sideways
  to the rows' own left edge, 16 pt in, and is not used here. Tests:
  `ReadingTests.testTheThreadKeepsItsLeftEdge`, `testAnOlderPageMovesNothingSideways`.

## Code map

- the phone app's ScrollFollow.swift: owner scroll
  intent, insets and bottom-bound geometry (rc.R109, rc.R150); which items show and
  when an older page is read (rc.R151, rc.R449).
- the phone app's FollowScroll.swift: the scroll view's events into
  `ScrollFollow`, its scroll requests, and the row that is read (`ReadingRow`).
- the phone app's ConversationScreen.swift: content targets,
  composer sends and the real-thread synthetic probe.
- the phone app's ScrollProbe.swift: growth, tail and older-page
  controls used by `ScrollTests`.
- the phone app's ScrollFollowTests.swift:
  offset-only, inset, short-page and scroll-phase regressions.
- the phone app's BlankConversationTests.swift: a long transcript,
  live replacements, compaction, sends and keyboard dismissal; removed
  reading targets recover without following the next append.
