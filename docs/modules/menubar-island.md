# Menu bar island

## Purpose

The island: a black shape that grows out of the notch (or, without a
notch, a floating pill under the menu bar) and plays the status item's
plays at the top of the screen, so a play is seen also when the system
hides the item. Island is the default mode (Off / Strip / Island; the
Panel mode was removed, the owner 2026-12-21). Part of the menubar module; the
setting, the queue and the strip are
menubar-motion.md, where and when a play shows menubar-island-buffer.md, a play of one card menubar-island-one.md, the ear
that stays while something needs the owner menubar-island-ear.md, the island
card menubar-island-card.md, the play log
menubar-playlog.md.

## Rules

- menubar.R226: The island. With the route `island` (menubar.R227) a play runs
  in a borderless, non-activating `NSPanel` at the maximum window level
  (`kCGMaximumWindowLevel`, 2147483631), clear, without shadow,
  ignoring the mouse, on all spaces and stationary but not over a
  full-screen app (no full-screen auxiliary behavior). So it is drawn over
  what other notch apps draw (their windows lie just below this level; no rule
  names an app); it takes no mouse events, so their clicks and hover should
  still work (this awaits a real screen); the click on the ear is
  menubar.R252. A play covers an open menu for its few seconds (accepted).
  While the popover is open the island is at the popover's level (25) and
  behind it (`islandLevel`, `frontIsland`), from before the show until
  `popoverDidClose:`; when the show shows nothing it goes back to the top at
  once. Nothing is done for the lock screen: its shield is in a window server
  space of its own (level 300), and the inference is that spaces are ordered
  before levels; for the screen saver see menubar.R227. It is on the main
  screen (`NSScreen.mainScreen`: where the keyboard focus is), its top at the
  screen's top, centred on the notch (from `safeAreaInsets.top` and the
  auxiliary top areas) or on the screen without one. Its shape is one
  `CAShapeLayer` filled black whose path has the same steps closed and open,
  so Core Animation interpolates it: on a notch display closed the notch
  (radius 9), open the wide card, 340 × 112 pt (a play of one card has its
  own size and content, menubar.R231), its top flush with the screen (square
  top corners, continuous bottom corners, radius 20): it covers the menu bar
  beside the notch, about three status items a side, during a play (accepted);
  without a notch a pill 6 pt under the band, 70 × 18 closed and 320 × 92 open
  (radius 9, 22). It opens on a `CASpringAnimation` (response 0.38 s, damping
  fraction 0.82) and closes on one (0.30 s, 0.95), each run for the settling
  time the play's length counts (to within 0.002, moving under 0.02 a second).
  The content is clipped to the shape by a mask layer with the same path and
  springs. Layout (from the open shape's top left; the pill's in brackets):
  the caller's logo tile, 38 [34] pt, at 16, 24 [14, 12]; the first line, mono
  12 semibold, and the second, mono 10, at x 64 [58]; the count, mono 10
  `text3`, right-aligned 16 [14] pt in; the row of 18 × 24 cards, 5 pt apart,
  left-aligned at 16, 76 [14, 58], fitted once to the body less 16 pt a side
  (at most six cards, the first ones kept, "+N" counting the rest; the timing
  counts the play's own cards the row shows). The tile: the deal's first
  caller's logo (a ring when no caller is known), with two or more callers a
  badge of the newest other caller's logo (the newest wins) at its lower right
  corner, 0.58 of the tile in a 2 pt black ring; another kind the Cuejack
  mark. The content shows only while the shape holds it whole, its corners
  too: it blurs in from the moment the opening shape first does (`holdsAt`),
  and the shape closes only when it has blurred out, so its side cuts no card
  and no word at any frame. The head (tile and lines) is rendered once and
  blurred once (`CIGaussianBlur`, 8 pt) into an image that cross-fades with
  the sharp content (opacity and scale .96 to 1 in x and y, never z, which
  would draw the letters at 1 pixel a point; 240 ms, ease-out); the plays
  start 120 ms later, their cards 140 ms apart. The plays (the cards' sides
  are R230): a deal flies each card from the tile's centre (scale .45, faded,
  to its place, 450 ms, ease-out; the tile dips to .92 at each) into a gentle
  fan (3° a card about its foot, at most 9°, the outer cards lower; a swarm
  keeps its hand's fan, R221); two or more reports settle as one wave (X2; the
  owner's model S: the orange back turns to the face with its band): the cards
  lift 3 pt together (120 ms) and turn 90 ms apart in row order, the wave
  holding 260 ms before each failure (`waveOf`); each turn is 365 ms in one
  animation group, its side swapped as a discrete keyframe at edge-on, never a
  timer, and lands lightly (220 ms), a failure heavier (380 ms); when every
  card of the batch is GO one light runs along the row (6 ms a point) and the
  tile turns 200 ms after its start; then the tile turns (365 ms) to the
  batch's verdict from explicit evidence only (`MotionEvent.Rejected`,
  `Broken` and `Passed` count the whole batch, shown or not): a `fail` crossed
  ring for any failure (a NOGO or a failed task), Cuejack's star when every
  card is GO, which glints once in brand as a sheen crosses the tile (0.9 s,
  before the hold), else it keeps the mark (no turn, and no time counted for
  one: the same tile decision draws the turn and places the hold); with any
  failure in the batch (R5, also one "+N" counts) the shown cards without one
  dim to 40 %, each shown failed card rises 3 pt, never scaled, the shape
  grows 8 pt on its own spring (0.32 s, 0.80) and a 1.5 pt `fail` line runs
  along its sides and foot below the band; a cancel burns each card (the
  simplified burn, 730 ms) to its ash outline while four embers per card (a
  fixed random source per card) drift down and settle as ash (up to 1 s more);
  a start lifts each card on an arc out of the waiting row (cards at .7 at the
  row's right end) into the hand (450 ms), and the cards still waiting close
  up (240 ms). The end holds 2.5 s after everything has ended
  (`islandPlan.last`, R232); the content blurs out (160 ms) and then the shape
  springs closed. No two animations hold one property at one time: the
  opening's last value stands until the grow begins, a failed card's rise
  takes over when its turn has landed, and no animation's held start or end
  covers another one while that runs. Under Reduce Motion the island stands
  open (grown on a failure) with every end state at once (no flight, turn,
  lift, sheen, burn or ember) and fades in and out (120 ms) around the 2.5 s
  hold. The render server runs every animation; the app adds them once and
  runs no frame timer, and orders the window out at the end (measured without
  a notch, by a probe process with a real island window: idle event loop 0.21
  %, a play every 5 s, the four kinds in turn, 0.36 % of one core (three plays
  in 17 s, one following another: 0.33 % over the idle loop): the setup and
  the one snapshot per play; menubar.R221's rule). A play's snapshots are its
  own: each is released once its layers hold it, so repeated plays keep no
  memory. Tests: `TestIslandLevel`, `TestIslandPathKeepsItsSteps`,
  `TestIslandSpringAndLength`, `TestIslandDealsFromTheTile`,
  `TestIslandTileBadge`, `TestIslandRowFits`, `TestIslandRowPlaces`,
  `TestIslandEmbersRepeat`, `TestIslandFittedRowTiming`,
  `TestIslandPlaysEveryKind`, `TestReducedIslandFadesInAndOut`,
  `TestIslandTileVerdict`, `TestIslandFlareFromTheWholeBatch`,
  `TestIslandSnapshotsDoNotStay`, `TestIslandReportHoldsFromTheLastMotion`,
  `TestIslandHoldsItsContent`, `TestIslandWave`, `TestIslandWaveLayers`,
  `TestIslandPlanKnowsItsEnd`, `TestIslandFailureHandsOver`.
- menubar.R228: The text. `MotionWatch` carries a play's callers: the
  distinct known callers of all its cards in arrival order, each with
  its key, harness, shown name and the name's typed source
  (`AgentPresentation.Name` and `NameSource`), its nickname and, for a
  task-named executor, its title (the recorded name, typed, never parsed
  from the shown name). The whole caller set decides: only a play whose
  cards all have one known caller keeps `CallerKey`, shows that caller's
  logo and name and its hand on the table; a read or a queue merge that
  adds another caller, or a card without one, makes the play mixed (no
  key, no name, no hand); the first card's harness stays the strip's
  deck. A deal's lines: a task-named executor's nickname on the first
  line and its title on the second; another name on the first line and
  the harness's label on the second; without a name the label alone; two
  or more known callers "N callers" and their distinct labels (the tile
  shows the first caller's logo and the newest other's badge, R226); each line
  whole when it fits, else cut with "…", on a separator (-, _, space)
  when one lies in the last 40 % of what stays; never a fade, never a
  swarm count; "N dealt" (all the play's cards) at the right. A mixed play
  with fewer known callers, or nothing known: "Dealt N", dim, no count.
  Another kind has one line beside the tile: a report the parts that are
  not zero, in this order: "2 GO · 1 NOGO · 1 reported · 1 failed" (NOGO
  and failed in `fail`; "failed" is only a failed task, "reported" a
  report without a verdict), "2 canceled", "2 started · 1 waiting" (the
  caller's queued cards in `text2`); a line wider than its room is set smaller. A row of reports does not tell
  its end first: until the wave ends the line counts the new ones as
  "6 reported" (`untold`; a row that others join keeps its counts: "4 GO · 1
  reported"); as the tile turns (without a turn, when the last card has
  landed) that fades out (90 ms) and the counts come in (180 ms) at the same
  left edge; the parts both lines start with stand still. Reduce Motion
  shows the counts at once. In a name or a title a line break (the Unicode
  ones too) is a space here; the stored text keeps it. A play of one card has its own words (menubar.R231). A caller is known when the read
  names the executor's originator, a session row of that source (an
  attached session too); a task submitted with `--originator ID` that no
  session row has has an unknown caller. The strip shows no name. Tests:
  `TestIslandNameRule`, `TestMotionQueueMergesTheCallers`,
  `TestMotionWatchCallerName`, `TestMotionWatchMixedAcrossSources`,
  `TestMotionWatchAttachedCaller`, `TestIslandWordsWaitForTheWave`,
  `TestIslandRowWordsComeWithTheTile`, `TestIslandTextStaysOnOneLine`.

## Code map

- `internal/menubar/appkit/island.go`: the route, the item's place, the
  island's path, layout, text, springs and timeline, the card sides'
  table and image keys, the row's places, the embers (pure)
- `internal/menubar/appkit/island_darwin.go`: the screen and its notch,
  the island's window, layers and plays
- `internal/menubar/appkit/island_frames_darwin_test.go`: every play's
  frames, enlarged, from the real layers off screen
  (`CUEJACK_ISLAND_FRAMES=DIR make test PKGS=./internal/menubar/appkit
  RUN=TestIslandFrames`), to look at a change of the island
- the card, tile and badge images and the blurred snapshot:
  menubar-island-card.md
- `internal/menubar/appkit/geometry.go`: point, size and rect, shared by
  the pure and the native code

## Not yet

The busy-notch case (another app's island at
the notch) and a real full-screen space are unprobed.
