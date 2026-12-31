# Menu bar island card

## Purpose

The cards the island plays (menubar-island.md): their sides, how they
are drawn and kept, and their corners. Part of the menubar module; split
from menubar-island.md by responsibility.

## Rules

- menubar.R230: The island card. Four sides, each an image drawn once, keyed by
  the logo art (a known harness's
  logo; for any other harness, a generic client's open-ended name, its
  initial) × side × verdict × finalizer × size × scale, and kept with the
  tiles and badges in one cache of at most 256 images that releases the
  least recently used (a layer keeps its own reference): the face (paper
  `#edebe4`, a hairline frame, small brand stars on two of its corners,
  the harness logo in its maker's colours; each star is the app icon's, six arms, upright (`drawStar`, also the
  tile's stars; `TestStarIsTheAppIcons`); on a report's actual verdict, the
  card's typed `Verdict`, a one colour band lies over the face's foot,
  edge to edge, taking no room from it: `live` for GO upright, `fail` for
  NOGO with the frame rose and the whole image drawn reversed; a report
  without a verdict turns to the plain face, no band); the corner stars
  stand centred on the frame's corners, which break around each with an
  even 0.8 pt gap (as a playing card's index; frame 2.9 pt in), at the
  same places on every face, symmetric about the centred logo; the band
  covers the star at its end wholly and the frame under it is not broken
  (the owner, rule A, 2026-12-21); the back (the inverse of the app icon: the
  brand card with an unbroken white frame and one white star in the
  middle, one for every harness); the waiting side (a dashed `text3`
  outline, the logo in `text3`); the failed side (a failed task's report:
  the card in `fail` with the frame and a clear cross in ink, no star and
  no logo, one for every harness, as the terminal's failed card; a NOGO
  keeps its reversed face, also when its task failed; a report that
  nothing says failed shows the plain face). A play of one card draws the
  same card at its own size (36 × 48, in the pill 33 × 44): the same
  drawing scaled as vectors, never a scaled image. A swarm's finalizer (`TaskRow.Finalizer`,
  the member's `SwarmMember.Finalizer` in the same read, carried by
  `MotionCard`) has the plain card's layout; its only mark is a 1 pt rim
  along the card's outer edge, drawn last: brand on every face, paper on
  the back and the failed side, none on the waiting side (the owner, 2026-12-21). One table (`islandSides`) gives the
  sides a play's own cards show before and after their motion (the owner,
  2026-12-21; each play stands alone): a deal face to face, a report
  back to face (with its verdict) or to the failed side, a cancel face (it burns), a start
  waiting to face. The caller's hand stands on its face at 55 %, a queued
  card of it waiting; a queued own card of a deal or a cancel stays
  waiting. Tests: `TestIslandCardSides`, `TestIslandPlaysEveryKind`,
  `TestMotionWatchSwarmCards`, `TestSwarmRowsFollowTheirWaits`,
  `TestIslandCardCorners`, `TestIslandImagesBounded`,
  `TestIslandCardRender` (sampled points of 8x renders: the rims, the
  back's corners and star, the band over the covered star, the logo
  unmoved, the failed side's cross, the large card's pixels against the
  row's).
  A need's play has two gold sides more (menubar.R251): the question's ? and
  the cut card of an unknown end, as the popover's (menubar.R233), without
  logo or rim.

The notice rows in Claude Code show this card too (claude.R124): their
sprites are drawn by `drawCard`, so a change of the card fails
`TestTerminalCardsAreTheIslandsCard` until they are written again.

## Code map

- `internal/menubar/appkit/card_table.go`: the card's numbers and colours,
  also the source of the popover's cards (menubar.R233)
- `internal/menubar/appkit/island.go`: the sides' table, the image keys
  and the logo art, where the corner indexes stand (pure; the page of the island)
- `internal/menubar/appkit/island_card_darwin.go`: the card, tile and
  badge images, their bounded cache, the island's blurred snapshot
  (menubar.R226)
