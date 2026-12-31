# Menu bar island: an approval binds its card

## Purpose

How the island plays an approval: a briar winds round the card of the task
that waits, lets go when it is allowed and drags the card down when it is
rejected (the owner, 2026-12-22). Part of the menubar module; the island is
menubar-island.md,
its buffer menubar-island-buffer.md. The island has no answer button: a
click goes where it went before. A question's
play is menubar-island-ear.md's.

## Rules

- menubar.R240: Approval plays. The unit is one approval, by its id: its tool,
  whom it waits for, how it ended and who decided it are never mixed with
  another approval's. `MotionWatch.Approvals` has each as its source's newest
  good read says it (`Approval`), from the read the menu bar makes anyway:
  status.R48's `endedApprovals` and the `approvals`, for the owner by the needs
  selection that alerts (`StatusApproval.NeedsOwner`).
  - That an approval waits is told once it has been seen waiting for 4 s
    (`approvalWait`: with a read every 5 s, two reads in a row). Only a new read
    of its source counts: the same one published again does not, and a paired
    Mac's answer is one read however often it is shown (`reads`). The count
    decides nothing else: the newest answer's facts always replace the old ones,
    and a count that goes back is as a gap.
  - One answered before that is told by its answer, once: the read that has its
    end is enough, also when no read saw it wait (the owner, 2026-12-25). Its
    task needs a row for the card.
  - One that has left the list with no known end is forgotten, without a play.
  - A source's first read, and the first after a gap or a cut, is no news; only
    later changes play, and a need of the owner's of an approval that was known
    to wait. A cut read changes nothing.
  - The queue keeps, by approval, only what the owner has seen of it on the
    island and which way it stood that is no news (`Told`). The play that waits
    is what the newest facts tell beyond that (`ApprovalCards`), made again at
    each read: that it waits, once; that it needs the owner, each time it turns
    to them; an answer, always; ended, only when its wait was seen
    (and not when its task has gone: the cancel burns the card). What has
    nothing to tell any more leaves the queue with the reason "settled" in the
    play log; what is dropped by R227 is no news later.
  - A task has one card. The request that a task waits by is the one that its
    card in the popover stands for (`service.TaskWait`): only that approval's
    wait is told. One behind another request (`Behind`) has no wait on the
    island: behind the owner's question or a resolution nothing there says that
    the caller decides, and a row that is joined lets such a card go. It is still
    followed, so its answer is told, and its wait when the task waits by it
    again. Between that wait and the answers not told yet the card shows one
    whole, by `BondOrder`: needs the owner, rejected, ended, allowed, waits. It
    names no tool when the others of the task ask for another one. The popover's
    card changes at once, the island after its two reads.
    Of an approval's silent changes only a return to the caller is taken as told:
    a turn to the owner behind another request stays, and plays when the task
    waits by it.
  - The wait that a card shows before its answer is one that the island showed of
    that approval;
    without it the card comes unbound and the play binds it first. With it, the
    card opens bound, still for 160 ms; the binding is not played again.
  - The buffer (R232) has approvals as every kind. While a play shows, an answer
    changes the card in its place; this is the one join of a play of one card,
    and only for that card's own task.
  - Route: the island, as every kind (R227); in Strip with a visible item
    there is no play (the mark's need hop is the sign), and what
    waits drops with the reason "strip" in the play log. The mark has no
    one-shot for it.
  - Words, of the answer from the start. One card: "NAME · Command"
    (`bondTools`, by the ACP kind of the tool call: Command, Edit, Read, Delete,
    Move, Search, Web; none for another kind, and never the call's title), then
    "Waits for HOLDER" (who holds the task now), "Needs you · approval"
    (`needs`), "Allowed by DECIDER" or "by you", "Rejected by …", "No longer
    waits". Who is not known has no name ("Waits for its caller", "Rejected")
    and no badge; the badge at the card's upper right corner is who decided. A
    row: the caller ("Approvals" when not known, "N callers"), the names, and
    the counts that are not zero in the order "need you, allowed, rejected,
    ended, waiting". Counts wider than their room show the ones
    that matter first (`BondOrder`), whole, then "+N" for the other cards
    (`bondCounts`). The names follow `BondOrder`: as many as fit whole, then
    "+N" (`bondNames`). What of the count needs the owner is `needs` gold, the
    rest grey. More than two counts take the second line and the names the first
    (the tile is the caller).
  - For a screen reader the island is one text with the words that show, of
    every kind of play (`speak`); like them it never has a call's text.

  Tests: `TestIslandTellsTheTruthAndCloses` (random orders of asks, claims,
  answers, missed and cut reads, restarts, late and failed drawings: every word
  shown was true in the newest read when its play started, an unseen need of the
  owner's is shown, and the island closes), `TestApprovalCardsKeepTheirOwnWait`,
  `TestApprovalBehindAnotherRequest`, `TestMotionWatchApprovals`, `TestApprovalCardsAreWhole`,
  `TestPeerApprovalNeedsTwoAnswers`, `TestMotionWatchApprovalCards`,
  `TestPresentationKeepsTheApprovals`, `TestApprovalsWaitAsTheyStand`,
  `TestApprovalWords`, `TestApprovalWordsFitAndAreSpoken`, `TestApprovalRoute`,
  `TestIslandApprovalsBuffer`, `TestStripDropsApprovals`,
  `TestTickApprovalsCutNothing`.
- menubar.R241: The briar. Its ways are data in one table
  (`bond_table.go`): three windings at 36 × 48 and three at 18 × 24, chosen
  by the task's id, so a task keeps its own. A strand is one centre line:
  drawn whole under the card, and its front stretches once more over it,
  clipped to the card's shape. It is iron, whomever the approval waits for (the
  owner, 2026-12-25): the words say who. Two details: a bend's
  tight corner is rounded to a radius of at least 1 pt (`roundKinks`), and a
  piece that lets go ends in a taper, never a flat cut.
  Motion: it binds in 540 ms (grows 440, draws in); a wait that turns to the
  owner: the card stirs once, 460 ms; allowed 800 ms (from the tip
  back to the root, the last wrap first, each piece loosening, falling and
  withering, the free card settling); allowed when its wait was never told
  1180 ms: it binds and lets go at once, the same in 640 (`bondQuick`);
  rejected 1150 ms (more wraps, two pulls, the card darkens and sinks, inside
  the island), after 440 to bind when its wait was never told; ended fades in 240 ms.
  Several cards of one play move together. Under Reduce Motion each shows
  its end at once, by the content's fades.
  Drawing: each winding, size and state is drawn once per scale into
  images that are kept (at most 18) and shown by their part; growth is a
  stroke mask; the render server runs all of it and nothing is drawn per
  frame. The strands are computed and the images drawn on a thread of their
  own (`drawBonds`), one drawing at a time; the main thread only looks them up.
  The tick asks for them when an approval begins to wait for its play
  (`bondsWait`), and the play waits for them, at most 1.5 s from then: past
  that it shows the card, its motion and its words without the briar (reason
  "undrawn" in the play log), and what comes late is there for the next play.
  The wait belongs to its play and goes with it; a play that takes the place of
  another with none of its approvals has its own. An image that cannot be drawn
  is not tried again and is left out alone; no other image is touched. A layer that holds others is scaled by `transform.scale.x` and `.y`:
  `transform.scale` scales z too, and Core Animation then paints its contents
  at 1 pixel a point. A row of six at 2x, off screen: 108 layers to bind, 72
  to turn to the owner, 142 to allow, 114 to reject, 238 to bind and
  let go at once; 9 images, 617 KB in all. The app's CPU while a bond comes and is allowed, by a probe process with a real
  island window (a pill at 1x, a loaded machine): one card 0.79 % of a core
  over 6.8 s, a row of six 0.93 % over 7.6 s; the first time, with the
  drawing, 2.0 % and 2.3 %; idle 0.12 %, a row of six dealt and reported 0.43
  %. The window server's was not above that of a dealt row. Not covered: a
  notch, 2x, a battery. Known: the growing tip is cut by its mask, not tapered. Tests: `TestBondStrandsAreRound`,
  `TestBondPartsCoverTheBond`, `TestBondLetsGoFromTheTip`, `TestBondWindings`,
  `TestBondCostIsBounded`, `TestBondsAreDrawnOffTheTick`,
  `TestLateBondsAreLeftOut`, `TestBondWaitsAreTheirPlays`,
  `TestBondImagesCoverEachChange`, `TestQuickAllowShowsItsBinding`; to look at
  it: `TestBondFrames`, `TestBondDesktops`.

## Code map

- `internal/menubar/motion_approval.go`: the approvals of the newest reads and
  what they tell beyond what the owner has seen (pure)
- `internal/menubar/appkit/motion.go` (menubar-motion.md): the queue's `hear`,
  `tell` and `shows`
- `internal/menubar/appkit/bond_table.go`: the windings, as data
- `internal/menubar/appkit/bond.go`: the strands, their parts and pieces, the
  timings and the words (pure)
- `internal/menubar/appkit/bond_darwin.go`: the images, the masks and the
  card's motions
