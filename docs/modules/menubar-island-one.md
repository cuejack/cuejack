# Menu bar island: a play of one card

## Purpose

How the island plays exactly one card (the owner, 2026-12-22). Part
of the menubar module; the island itself is menubar-island.md, the card's
sides menubar-island-card.md.

## Rules

- menubar.R231: One card. A play whose cards are exactly one (`oneCard`;
  the caller's hand does not show and does not count) has no tile and no
  row: the card stands in the tile's place with two lines beside it. On a
  notch the island is 340 × 90 pt with the card 36 × 48 at 16, 28 and the
  lines at x 64 (y 38 and 57); the pill 320 × 68, the card 33 × 44 at 14,
  11, the lines at x 57 (y 15 and 33). The first line is the executor's
  name (`MotionCard.Name`: a task-named executor's nickname, else its
  shown name, else its harness's label) and what happened: " · GO"
  (`live`), " · NOGO" and " · failed" (`fail`), " · reported",
  " · canceled", " · started" (`text2`); the name is cut as in R228, the
  word never. The second line is the task's title (`MotionCard.Title`),
  cut, with its ellipsis. A deal's first line is its known caller's name and
  " · dealt" (`text2`; the name is cut before the word), and the caller's
  logo is a 16 pt badge at the card's lower right corner; with no known
  caller the executor's name stands there. An approval's words and motions
  are menubar-island-bond.md. Without a title the
  one line stands on the card's middle.
  Motion: a report lifts the card 4 pt (120 ms), turns it from its back
  (365 ms, the side swapped edge-on in the same animation group, at most
  2 % past full, one sheen) and lands it: lightly in 220 ms, a failure
  heavier in 380 ms; as it lands the word fades in after the name
  (180 ms) and a failure's `fail` edge along the island (220 ms). Nothing
  is scaled, dimmed or grown for a failure: the reversed face with its
  band (or the failed side's cross), the edge and the word carry it. A
  deal's card comes from under the island's top edge at half size (450
  ms), whole inside the shape at every frame, then the badge; a cancel
  burns the card, its four embers falling to the island's floor; a start
  lifts the waiting card, which shows its face and lands. The head (card
  and lines) blurs in and out as it stands at that moment. Reduce Motion
  shows the end at once. Tests: `TestIslandOneCard`,
  `TestIslandOneCardWords`, `TestIslandHoldsItsContent`,
  `TestIslandSpringAndLength`, `TestIslandCardRender`.

## Code map

- `internal/menubar/appkit/island_one_darwin.go`: the card's place, its
  motions and its badge (`islandHero`, `cardTurn`, `cardStart`)
- `internal/menubar/appkit/island.go` (menubar-island.md): what one card is,
  its layouts, words and timeline
