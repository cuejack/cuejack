# Menu bar island: where and when a play shows

## Purpose

Which place a play takes, on which display, and how the island's plays
follow each other in its buffer (the owner, 2026-12-21 and 2026-12-22). Part of
the menubar module; the island itself is menubar-island.md, the events and the
strip
menubar-motion.md.

## Rules

- menubar.R227: Routing. The item's place is sampled with its
  visibility (menubar.R221): drawn (its window in a screen's menu bar
  strip and not occluded) is visible; any other item, occluded or not, is
  parked (an occluded item's sample reads no screen and no geometry).
  The item's occlusion is no full-screen signal (it can be occluded with
  nothing full screen): only the destination decides about full screen, and an
  auto-hidden menu bar without a full-screen app does not stop the island. An
  item whose mark (its 18 pt square on screen, not the window's padding or a
  widened strip) meets a notch (the auxiliary top areas leave it out) is
  parked too: this follows NSScreen's documented areas and is unprobed. The
  destination is one value, `islandDest`, resolved fresh when a play would
  start (also when the icon is not due a sample): the main screen (where the
  keyboard focus and the active menu bar are) by its display identity, its
  frame, band and notch, and whether it shows a full-screen app. Full screen
  is its own signal, independent of the item, because the menu bar can stay
  drawn over a full-screen app (Never hide, or revealed): each screen has a
  sentinel, a clear 1 × 1 pt window in its lower left corner with the island's
  collection behavior, which the system keeps off a full-screen space, so it
  is occluded there; an occluded or missing sentinel is full screen. It stays
  at the status level (25), below a screen saver (1000). Tested: while a
  sentinel is occluded no play runs and what waits is dropped. Not tested:
  that a real screen saver occludes it. A display that cannot be read is
  unknown, and its plays drop too. Sentinels are kept with the icon's sample
  while the setting is not Off and ordered out while it is Off. Unprobed on a
  real full-screen space. A play's route: none when the setting is Off or the
  popover is open; else the play starts on the destination display, the island
  is placed on it, and the play keeps it. Every kind routes alike:

  | Mode | Item visible | Item parked |
  |---|---|---|
  | Island | island | island |
  | Strip | strip (the mark alone under Reduce Motion) | island |

  An approval has no play in Strip with a visible item (menubar.R240), a need
  none in Strip at all (menubar.R251).
  There is no Panel mode (removed 2026-12-21, the owner), so past the gate
  every other kind has a route. One function (`motionStep`) makes the tick's
  one decision whenever a play runs or one is pending, in this order:
  the gate (Off or the popover open: the running play
  ends, every pending one drops); the destination is resolved once; from that value the
  running play ends when it is over, a guard or its route changed, or
  its display shows a full-screen app or stopped being the destination,
  and on a full-screen or unknown destination every pending play drops
  (on another open display they wait); only then the timing guards (beside a
  play in the island its buffer, R232; else the merge window and, for the
  strip, the gap) decide whether the next play starts, on that same
  destination. So a deal
  pending beside a play when its display goes full screen, and a deal
  that arrives during full screen never play later; a play
  on an open destination waits its turn, a parked item's report too. Tests: `TestIslandRoutes`, `TestItemPlaceParksUnderTheNotch`,
  `TestIslandDestinationLeaves`, `TestIslandDestinationAtStart`,
  `TestIslandDestinationEndsThePlay`, `TestIslandFullScreenDropsThePending`,
  `TestIslandBlockedInTheMergeWindow`, `TestIslandOccludedItemPlays`,
  `TestIslandPlayOutlivesOcclusion`.
- menubar.R232: The buffer. In the island (Strip with a parked item too)
  no play covers or cuts another, none is dropped for being late, and there
  is no cap on the length; there is no gap between plays, the strip keeps
  its 3 s (menubar.R221). What waits is merged by kind in arrival order,
  as before (R221), so a waiting play of one card that others join is a row
  before it starts, never during it. The first events gather 400 ms before
  the island opens. Beside a play that shows (`follow`) each tick, at most
  100 ms apart, decides anew from what shows and what waits; nothing is
  scheduled, so nothing has to be taken back:
  - Until everything it shows has ended nothing happens.
  - With nothing waiting, it leaves 2.5 s after that end (`leaveIsland`), to
    the ear when something needs the owner (menubar.R250).
  - What waits joins its row (`stageJoin`) when that is the only play that waits
    and of its kind: once another kind waits none joins, and later ones go
    together into the next play. The cards that played stand as they ended and glide
    to their new places (240 ms), only the new ones play (a report's, a
    cancel's and a start's fade in first), the words that differ change in place and the others stand
    still, burnt cards keep their ash, the tile turns only when the batch's
    verdict changes, a first failure flares the row (R226). The hold counts
    from the new end. A play of one
    card is never joined: the next one of its kind waits as a play, also beside a row
    of needs (menubar.R251; but an approval's answer changes the card it is about, menubar.R240).
  - Else, 1 s after that end and 400 ms after the waiting play's first
    event, the oldest waiting play follows
    (`stageNext`): the old content blurs out (160 ms, a flare's edge with
    it), then the shape springs from its size to the new one (0.32 s, 0.80)
    without closing, and the new content blurs in when that holds it whole.
    Two plays' contents are never on screen together.
  A play that leaves goes on leaving; what comes then
  waits for the close and opens the island again. One value says when a play has ended, `islandPlan.last`: the end of
  everything it shows (the shape's spring, the cards, the light and the
  star's glint, the last speck of ash, the words, both fades of a change
  under Reduce Motion, and the mark's one-shot of a visible item), counted
  from the scene's own start on the layers' clock; a tick reads that clock
  and its own together, once, before anything else, and turns the scene's
  moments into its own by that pair. The hold, the
  close, the earliest join and the earliest next play count from it; there
  is no second one. A scene starts on what the one before left: its content
  leaves as that scene came, and once the new one is set up nothing of the
  old one is kept but its layers that still fade. The mark's one-shot plays
  with each, a visible item's as before, from the still mark (the last one
  is taken off first). Each play takes Reduce Motion as it is when it comes
  on: then the contents change by fades of 120 ms, one after the other (a
  joined row fades in as the old one fades out), and the shape stands at the
  new size; when the setting goes off, the next play moves. A play that
  ends early (R227) ends the open island; what waits then follows R227. The
  play log has a line for each play that follows (dispatch) and each join
  (menubar.R229). Tests: `TestIslandBuffer`, `TestStripKeepsItsGap`,
  `TestIslandPlaysFollowOnOneStage`, `TestIslandReportsJoin`,
  `TestReducedIslandPlaysFollow`, `TestIslandPlanKnowsItsEnd`,
  `TestIslandScenesBeginAtTheEnd`, `TestIslandWaitingJoinCutsNothing`,
  `TestIslandReduceMotionGoesOff`, `TestIslandJoinsKeepOneScene`,
  `TestIslandJoinKeepsTheAsh`, `TestMarkEventsStartFromTheStillMark`,
  `TestTickJoinsCutNothing`, `TestIslandTellsTheTruthAndCloses`.

## Code map

- `internal/menubar/appkit/island_stage_darwin.go`: the open island's stage
  and its scenes: open, follow, join, leave, the blur in and out
- `internal/menubar/appkit/motion_darwin.go` (menubar-motion.md):
  `motionStep` and `follow`, the tick's one decision
- `internal/menubar/appkit/motion.go` (menubar-motion.md): the queue
