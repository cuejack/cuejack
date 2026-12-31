# Menu bar island: the ear and the needs' plays

## Purpose

In Island mode the menu bar icon can be hidden, and its badge with it. So what
waits for the owner stays on the island: it plays once, then a small still ear
stands beside the notch until nothing waits (the owner, 2026-12-22). Part of the
menubar module; the island is menubar-island.md, its buffer
menubar-island-buffer.md, an approval's play
menubar-island-bond.md.

## Rules

- menubar.R250: The ear. It shows a hand and a count: the number that the
  icon's badge stands for (`Model.Counted`, set once with the icon, all paired
  Macs), so connections count too. Only in Island mode, whether the icon shows
  or not, and also while the popover is open.
  - On a notch it is a part of the island 42 pt wide out of the notch's right
    side, as high as the notch; without one a capsule 64 × 22 in the plays'
    place. Each further digit adds 6.8 pt. It is mono 11 semibold in `needs`.
    The hand is a full one, its fingers on whole pixels at 12 pt: an outlined hand is a blot at 1 pixel a point.
  - Evidence (`Model.Ear`): it is gold while a fresh read says that one of
    the needs waits (`NeedsFresh`, as the icon's hop). A failed or old read, or
    needs of Macs that are away only, leave the count, in `text3`, with a dashed
    line along the ear's edge. No read is no ear. After a daemon's restart both
    the badge and the ear miss a paired Mac's needs until it answers.
  - It is the island at rest, on the plays' one stage: `islandStage.rest` is the
    shape, `home` says it (the ear, or the closed shape). A play springs out of
    it (its content goes in 120 ms) and leaves to what the newest read asks for
    then: the ear, or the notch when the need was answered; never to the
    notch first. In place of a play that is cut (the popover opens) the ear
    stands at once, but not when another play waits: one check (`earFree`) says
    whether it may show. While a play shows or waits the ear changes nothing
    (`earTick`), but that a resting ear goes at once on leaving Island mode.
  - It comes out of the notch on the opening spring; the capsule fades in from
    0.8 of its size (240 ms). The count and the gold change in place: what is
    new fades in (180 ms), the hand stands still, the shape makes room for a
    digit; nothing rolls. With the last need gone it settles: the
    content lowers 2 pt and fades (120 ms), then the shape goes into the notch;
    the capsule fades and shrinks (220 ms). No play tells it. At rest it has no
    animation and no timer. Under Reduce Motion every change is a fade of 120
    ms; a play fades in over the ear and out from over it.
  - It stands on the display with the focus, looked up once a second, and fades
    in on another when the focus goes there. On a full-screen display none
    comes; one on another display then stays there. While the popover is open it
    stays where it is. When its own display's
    sentinel (R227) is covered, it goes at once, also when a play is cut then.
    It fades in after that when every read since wanted an ear (a wanted ear
    under a play that is cut then counts as hidden too); else the next one
    comes as the first does. Its click is R252's. A screen reader has "2 need
    you", with "not updated" when dashed, on that button.

  Tests: `TestEarCountsTheIconsNeeds`, `TestEarShape`,
  `TestEarStaysUntilNothingWaits`, `TestEarFollowsTheNewestRead` (random orders
  of reads, plays, the popover, modes, displays and Reduce Motion),
  `TestEarAndFullScreen`, `TestEarComesBackAsItWent`, `TestCoveredCutShowsNoEar`, `TestEarGoesWithTheMode`,
  `TestEarAfterACutPlay`, `TestCapsuleSettlesInPlace`; to look at it: `TestEarFrames`.
- menubar.R251: A need's play. An owner's question, and a task whose work has an
  unknown end, play once each: when the needs selection that alerts
  (`attention.Needs`, `Need.Alerts`: not an unknown end after the task's report)
  has them. What waits in the buffer is only which needs are not told yet, by
  id (`hearNeeds`). The row is built when its turn comes, from the newest read
  (`NeedRow`): only needs that still wait, by a source whose last read is good.
  With none left there is no play.
  - A need that was told is never told again while the menu bar runs, also when
    it goes back to its caller and returns: what was told is kept as long as the
    read has the question or the unknown end. One let go by (the popover is
    open, Strip, a full-screen display) counts as told. A source's first read (a
    restart of the menu bar) and the first after a gap or a cut are no news:
    then only the ear shows. A need not told yet may play once after a daemon's
    restart or a failed read. A connection has no play.
  - One card: gold, with ? or the cut card with its dots (the popover's faces,
    R233), hops once (4 pt, 420 ms) and stands. "NAME · asks a question" or
    "NAME · status unknown" (`ownerview.NeedWords`), then the task's title;
    never what is asked. Two or more: "N need you" and the names. One card a
    task, however many questions it has.
  - It goes through the buffer as every kind (R232), but takes no joins: a need
    that comes while a row of needs shows has its own play after it. In Strip it
    has no place and is dropped (reason "strip").
  Tests: `TestNeedFacts`, `TestNeedRow`, `TestNeedsAreToldOnce`,
  `TestNeedsAreReadWhenTheirTurnComes`, `TestNeedRowTakesNoJoins`,
  `TestDroppedNeedsAreLogged`, `TestNeedWords`,
  `TestNeedRoute`, `TestIslandTellsTheTruthAndCloses`,
  `TestPopoverCardsLookLikeDrawCard`.

- menubar.R252: A click on the ear opens the popover under it, on Home at the
  first need (R204); a second click, a click outside and Escape close it.
  - Only the ear's shape takes the click: not the notch, a corner or a play.
    The island's window ignores the mouse, and one window cannot do both: once
    `ignoresMouseEvents` is set, to true or to false, it holds for the whole
    window; a clear window that never sets it takes the mouse where it is drawn
    (measured). So a second window lies on the ear at rest, filled with its
    shape in black at 2 %, with the island's level and place behind the
    popover. It comes when the ear has arrived, keeps its place while the ear
    changes, and goes at once as the ear goes, as a play in the island comes
    until that is over (also under one that fades out), and in another mode.
  - In it is a button, "2 need you", "Opens Cuejack". It acts as the mouse goes
    down: the popover closes by itself as the mouse goes up outside it, and a
    button that acted then opened it again (measured). The pointer is the arrow;
    there is no hover effect.
  - Where it opens is Go's: `Model.Counted` names the needs behind the ear's
    number (source, kind, id) in Home's order: this Mac's, its connections, then
    each paired Mac's. The page opens at the first and finds its card. A card
    that is not counted is no target: a form that left the list, a relay key.
    A need whose answer the daemon has recorded from here (a question, an
    approval, a connection, a resolution) is none from that moment, whatever the
    last status said or a later one fails to say (`needOver`); one whose answer
    is not confirmed still counts.
  - The popover hangs from a third window, at level 25 (it takes that window's
    level), which stays until the popover has closed: the ear may change or go
    meanwhile. The icon opens the popover at the icon, as it was left.
  - `showAnywhere`, for a notification's action (R48): under the icon when that
    shows; else under the ear; else under the middle of the menu bar on the
    display with the focus. A hidden icon is parked at a corner of the screen,
    so the popover never hangs from it.
  Tests: `TestEarClickShape`, `TestEarButton`, `TestEarOpensThePopover`,
  `TestEarClickGoesAtOnce`, `TestRevokeFromANotification`, `TestIslandLevel`,
  `TestEarStaysUntilNothingWaits` (where the click is); `questions-render.cjs`
  (the first need), `TestCountedNeedsInHomesOrder`, `TestKeptCardsAreNotCounted`,
  `TestRecordedAnswerEndsTheNeed`, `TestEveryRecordedDecisionEndsItsNeed`.

## Code map

- `internal/menubar/motion_need.go`: the ear's count and evidence, the needs of
  each read and what of them plays (pure)
- `internal/menubar/appkit/island_ear.go`: the ear's look, shape, places and
  timing (pure)
- `internal/menubar/appkit/island_ear_darwin.go`: when it comes, changes and
  goes (`earTick`), its layers and its hand
- `internal/menubar/appkit/ear_click_darwin.go`: the click on it, and where the
  popover hangs
- `internal/menubar/appkit/island_stage_darwin.go` (menubar-island-buffer.md):
  the stage it stands on, and the plays' way out of it and back

## Not yet

An ear for "N working" (it waits for the owner). A list in the island that opens on
the click: only if the quick look is missed (the decision log, 2026-12-23).
Unprobed: a real notch, a real full-screen space and a real screen saver.
