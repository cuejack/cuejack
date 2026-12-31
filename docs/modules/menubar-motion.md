# Menu bar icon motion

## Purpose

How the card mark in the macOS menu bar moves.
The popover's deal is hardly seen while it is closed, so the status item plays
the deal and the report itself: on the mark, and a mini deal in the island
(menubar-island.md; the panel was removed on 2026-12-21) or a strip. Since
2026-12-18 it also plays the swarm hand, the burn, a queued card's start and
the settle
(decision "The status item joins the popover's motion"). The gather stays in the popover. Part of the menubar module; the status item and its
images are menubar-native.md.

## Rules

- menubar.R219: Menu bar animation. Settings › Appearance has "Menu bar
  animation", a select of Off, Strip and Island, with an (i) that says
  "Island plays a short deal at the top of the screen, from the notch.
  Strip plays it in the menu bar: it moves other icons and can hide them
  behind the notch. When the icon is hidden, Strip plays it in the
  island." It is an owner setting of this Mac (`menuBarMotion`,
  task.Settings, kept in the local row like the orbit; no ledger step):
  "island" (menubar-island.md; also when unset; a stored "panel" of the
  removed Panel mode, the owner 2026-12-21, reads as "island" in the one
  settings read every surface shares, so the page's select shows Island
  too), "strip" or "off"; any other word, "panel" too, is invalid in a
  change. The page
  sends `menubar-motion` with the word and the settings revision; the
  controller patches only that field. Off is the still mark of
  menubar.R7: one switch covers all menu bar motion. Until the first good
  settings read the menu bar treats the setting as Off (still images, no
  play); Island is the default only for a good read without the field; a
  later failed read keeps the last good value. Tests:
  `TestMenuBarMotionChoicePatchesTheSetting`,
  `TestMenuBarMotionSettingWords`, `TestOwnerSettingsShapeAndLocalFields`,
  `TestWebMenuBarMotionChoice`, `TestMotionGateWaitsForTheSettingsRead`,
  `offline-actions.test.cjs`.
- menubar.R220: Events. `MotionWatch` compares each source's good read
  with that source's last good one. The sources are this Mac and each
  paired Mac (decision 2026-12-18, the owner): its Home task rows (branch card
  rows and swarm member rows, each task once), this Mac's from the
  presentation, a paired Mac's from its shaped tree (`MachinePresentation`).
  Rows are keyed within their source, for a paired Mac by its pairing id
  (each pairing has its own reads), so a task id equal on two Macs is two
  rows. A row never seen before is a deal; a row whose
  kind turns `reported` is a report, each card with its row's typed
  verdict (GO, NOGO or none); a failed task has no row any more, so a
  row that had not reported and left, whose read lists its task in
  `Presentation.Failed` (the tasks in state `failed`, each once with its
  report's verdict; only on a complete read), is a report
  too, its card marked failed (a NOGO stays a NOGO); without that evidence
  it plays nothing; a
  row that left and whose read lists its task in `Presentation.Canceled`
  (R222; only on a complete read) is a cancel; both lists, and the queued
  bit below, are typed facts read from the service's states before the
  display words, from every place the read names a task (`taskFactsOf`:
  chain links, swarm members and agents' tasks; a chain is cut to its newest
  links and does not name every task); a row whose
  last good read had it `Queued` (the typed bit of the service's state
  `submitted`, a workspace wait included, read in `shapeAt` before the
  display words, never from the row's words) and that still lives
  (working, waits or needs the owner) without it is a start. A deal, a
  start and a cancel compare two complete observations of their source:
  after a cut read of this Mac or a paired Mac's return (a gap or a cut)
  the next complete read is only their baseline, so a return plays no
  backlog of burns. Each card carries its
  harness, its verdict, failed and queued bits, its swarm
  (`TaskRow.Swarm`, keyed by source), its executor's name and its task's
  title (menubar.R231). Approvals are menubar.R240. An event carries all its tasks, shown or not. A deal
  and a start also carry the caller's hand on the table: the first
  card's caller's other live rows of the same read (its executor's
  `originator` in that source), none of the event's tasks, oldest first
  by the order the watch first saw them (an arrival number, not a
  clock). A source's first good read is only
  the baseline. A failed or stale read
  of this Mac (not read, stale or daemon offline) gives nothing and keeps
  every baseline: the paired Macs' views come with it. A read that is
  not complete (status.R47: nothing past the roster's cap or the task
  window, no task without its agent, no byte-bound cut; the same bit as
  Home's claims, R222) gives no event of either kind from that source,
  and its next complete read gives no deal: a row can appear or change
  because the cut moved. This Mac's cut read (the status's typed
  `complete`) becomes its baseline; a report needs the row in both
  reads. A paired Mac is good only when fresh by the actual read: the
  service's `reachable` for this read (not the 30 s display grace of
  R122-R123, which is for showing), not the muted last view, with a
  tree. Otherwise (a gap of any length, stale, no view) it gives nothing
  and keeps its baseline, and its next good read is a return: no deal
  for the rows it has; its reports against the kept baseline turn once.
  Only a complete read makes a paired Mac's baseline: its cut read (its
  view's `Complete`) keeps its last complete rows, so a report first
  seen in a cut view, or one the cut left out, turns once on its next
  complete read; a cut read of a paired Mac never seen leaves it unseen
  (its first complete read is the baseline). A Mac
  that leaves the list (unpaired) loses its baseline; a Mac that
  appears, for the first time or again, starts with a baseline read: no
  flood on pairing or reconnect. The other sources' events still come. One read gives at
  most one event of each kind over all sources, this Mac's rows first,
  then the paired Macs in status order: its first six cards in that
  order, the count of all, the GO, NOGO and failed counts of all and each swarm once
  (shown or not, for the caption), and the harness of the first card's
  caller, "" when unknown. `Model.ExecutorsWorking`
  counts the working executors of this Mac and of each fresh paired Mac
  (actual read).
  Tests: `TestMotionWatchDealsAndReports`,
  `TestMotionWatchNothingFromACutRead`, `TestMotionWatchFailurePerCard`,
  `TestMotionWatchVerdicts`, `TestMotionWatchFailedTask`,
  `TestPresentationListsFailedTasks`, `TestMotionWatchEndPastTheChain`,
  `TestMotionWatchSixCards`, `TestMotionWatchPairedMacDealsAndReports`,
  `TestMotionWatchPairedMacStaleOrCut`,
  `TestMotionWatchPairedMacAppearsWithoutFlood`,
  `TestMotionWatchPairedMacReturnAfterAnyGap`,
  `TestMotionWatchPairedMacFirstViewCut`,
  `TestMotionWatchSameTaskIDOnTwoMacs`,
  `TestMotionTwoPairingsOfOneMachine`,
  `TestMotionWatchCancelOnTheListedEvidence`,
  `TestMotionWatchStartLeavesTheQueue`, `TestMotionQueuedIsTheServiceState`,
  `TestMotionQueueWordIsNoStartInEitherRead`,
  `TestMotionWatchCuesNeedTwoCompleteReads`, `TestMotionWatchHandOnTheTable`,
  `TestMotionWatchSwarmCards`, `TestIconFollowsPairedMacs`,
  `TestStatusKeepsStoppedHolderOfLiveTask`,
  `TestStatusKeepsHolderPastTheTaskWindow`.
- menubar.R221: Drawing. While the setting is not Off the mark is
  Core Animation layers in the status button (no image), with the paths of
  assets/brand/menubar-*.svg and their colors: white on a dark menu bar,
  black on a light one (the button's effective appearance), the needs
  badge as menubar.R7's. The render server runs every animation; the app
  adds it and runs no frame timer, so its CPU stays at the still mark's
  (measured: still image 0.10 %, star turning 0.09 %, need hop 0.10 %, a panel
  play every 5 s 0.24 %, a strip play every 5 s 0.51 % of one core). The star
  hole turns (a turn in 12 s, at most 15 frames a second, as path keyframes
  0°-60° that loop) and a need hops (lifted 2 px, tilted −6°, a
  hop every 1.4 s) only on a fresh status read (read, not stale, daemon
  online), with the item's window visible and no Reduce Motion; the star only
  while an executor works on this Mac or a paired Mac fresh by its actual read
  (`ExecutorsWorking`, R220); the need only while a need the icon counts
  (every source's `needCount`, menubar.R7) comes from a fresh source
  (`NeedsFresh`: this Mac's, or a paired Mac fresh by its actual read, not the
  display grace): needs only of paired Macs that are stale or in a gap show
  the badge still, lifted and tilted (decision 2026-12-18). The item's window
  is visible when it is not occluded and its frame lies in a screen's top menu
  bar strip (its top at the screen's top, inside the screen's x range): an
  item the system hides or folds (behind «, or for lack of room) is parked off
  that strip or occluded; an item that is not visible is parked: it has no
  repeating motion, and its plays route as R227 says. No play runs while its
  destination display shows a full-screen app, also with the menu bar drawn
  (R227's destination, read once per tick with a play running or pending,
  before the timing guards; on full screen the pending plays drop). Losing any
  of these stops both loops at once and keeps the last face still (a need
  lifted and tilted). Appearance, Reduce Motion and visibility are sampled
  with the icon (menubar.R7), and visibility at once when the item's window
  moves or changes screen. Plays: an event that finds the queue empty waits
  400 ms for others; events that arrive in that time, while a play runs or, in
  the strip, in the 3 s after it merge, by kind, into the next play, at most
  six cards and "+N", each task counted once (merged deals or starts of one
  caller show the later read's hand without any of the play's tasks; of two
  callers, no hand); a play starts when none runs, 400 ms after its first
  event and 3 s after the last one ended (the island's plays follow each other
  without a gap, menubar.R232). No play starts while the popover is open or
  the setting is Off (pending plays are dropped). A play in progress ends on
  one cancel path when one of these changes, the mode or the play's route
  (R227) changes or Reduce Motion comes on: its rows and the mark's one-shots
  are removed, the item's length is restored, and the play is closed once.
  While the item is visible, a play starts with the mark's one-shot (a parked
  item's play has none): the packet pop at a deal (three ghost cards fan from
  the card's foot when it deals a swarm, 500 ms), the turn at a report, at a
  cancel a ghost that lifts as at a deal (200 ms) and burns away in the mark's
  one color, at a start the star's kick (60° in 420 ms, ease-out, from where
  its slow turn is to where the turn will be, so it goes on without a jump).
  When a need ends (the state leaves needs-you with the card lifted) the card
  settles: it lowers from its lift and tilt in 220 ms, ease-out, under the
  hop's guards, or fades in 120 ms under Reduce Motion; it is not a play.
  Strip: the item widens in one step to the row left of the mark, in the menu
  bar's one color, and narrows in one step at the end (a
  status item's length is not animatable); a play lasts its cards' motions 140
  ms apart, the 2.5 s hold and 300 ms (its length since 2026-12-18). The
  strip's row: a deal's deck is the caller's logo, cards pop out of it 140 ms
  apart (each in 450 ms); a report turns each card face up (365 ms), its edge
  the one color; a card that is itself a NOGO or a failed task is from edge-on
  whole in `fail`, nothing outside the card (`failFace`; test:
  `TestStripNogoStaysInItsCard`): a NOGO with its logo upside down, also when
  its task failed too (menubar.R235), a failed task with a cross in place of
  the logo. The row shows at most six cards: the play's own, then the newest
  of the caller's hand that fit, standing at .55 opacity in place (not dealt);
  "+N" counts the rest and stands before the cards when only held cards were
  left out. A swarm's cards stand together as one hand: half a card apart,
  each turned 10° more (at most 24°) about a pivot below the card. A queued
  card's edge is the one color at 35 %, each card by its own bit: in a start
  only the cards that started take the working face. A cancel burns each card,
  140 ms apart: its mask and an ember layer (the one color; the island's
  `ember-glow`) step through eight frames of the simplified burn (the corner
  shape, one ember edge; 730 ms, 104 ms a frame), drawn once per size and
  color as images and kept. The card's edge is a layer under the ember, so the
  last ember is not covered by a line of edge; no frame keeps a pixel outside
  the card's rounded shape; a piece of face under 2 × 2 pt is dropped; the
  burn reaches its end one frame early, so frame 6 shows the last piece and
  frames 7 and 8 are empty. The card then stays gone and its ash outline (a
  dashed edge) shows: the dashes, about 2 and 1.5 pt, are fitted so a whole
  number runs around the outline (no dash joins another where the path
  closes), with a dash centered on the first corner (the island's ash outline
  too). A start gives each card its working edge with one breath (opacity .45
  → 1, 840 ms). "+N" is sized from its measured text, so 500 tasks show whole.
  Mini cards carry their harness logo (the plugin's, harness.R142),
  the initial for an unknown harness. Reduce
  Motion: no turn, no hop (a need stays lifted and tilted), a one-shot is a
  120 ms fade; the strip does not widen (the mark alone, R227). Native drawing
  needs manual acceptance. Tests: `TestMotionQueueMergesAndSpaces`,
  `TestStripLengthHoldsTheEnd`, `TestBurnFramesStayInTheCard`,
  `TestBurnEndsWithoutSpecks`, `TestAshDashDividesThePath`,
  `TestMotionGateRepeatNeedsAFreshRead`, `TestMotionGateCancelsAPlay`,
  `TestMoreCountFitsAtTheTaskLimit`, `TestStarTurnLoopsSeamlessly`,
  `TestMarkLoopsFollowFreshSources`, `TestIconFollowsPairedMacs`,
  `TestMotionQueueMergesTheHand`, `TestMotionPlayCountsEachTaskOnce`,
  `TestHeldCardsKeepTheirQueuedEdge`, `TestRowCardsKeepTheNewestHeld`,
  `TestRowLayoutFansAHand`, `TestSettleEndsTheHop`,
  `TestBurnFramesShrinkFromTheCorner`, `TestIconCountsTheHeaderNeeds`,
  `TestIslandDrawsANewHarness`, `TestItemOnMenuBarOnlyInTheStrip`,
  `TestItemMoveResamplesAtOnce`.

## Code map

- `internal/menubar/motion.go`: `MotionWatch`, the deal, report, cancel
  and start events and the hand on the table
- `internal/menubar/appkit/motion.go`: the play queue (merge, gap, cap),
  the row's cards and fan, the settle
- `internal/menubar/appkit/burn.go`: the simplified burn's frames
- `internal/menubar/appkit/motion_darwin.go`: the mark's layers and the
  strip
