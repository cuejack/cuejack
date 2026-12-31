# Menu bar Home motion

## Purpose

How the popover moves: the one-shot events
of a new model on Home, the ambient breath, hop and orbit, and the
burn, the snuff, the settle and the dim. The look is menubar-look.md's, the status item's motion
menubar-motion.md's. Part of the menubar module.

## Rules

- menubar.R212: Motion. Only an event or a live thing moves. Ambient: one
  breath (opacity .45-1, 2.4 s) on a working task
  card's edge and the now strip's dot; a working agent's Aurora turns
  (menubar.R60); the hop (lifted 2 px, tilted −6°, every 1.4 s) on an owner need's
  card; the orbit; spinners. Each starts where the clock (and its key's
  phase) says, so a render never restarts it; all pause while the
  popover is closed. One-shot, on Home after a new model while the
  popover shows (a render while it was closed is the start): a new row grows from nothing and slides in from the left
  (240 ms); a removed row fades and moves right, then its gap closes
  (200 ms); a row whose order changed glides from its old place (300 ms);
  a task the model had not had is dealt from its caller's logo in one of
  three variants picked at random once per render, so every card of one
  hand plays the same: Packet pop (a packet of
  five on the logo, its middle card springs out and travels to the row's
  card, 320 ms), Charlier cut (the upper half turns up 28° on its corner,
  the card slides out of the gap, 320 ms) or thumb riffle (the packet's
  corner riffles open, the top card springs off it in a low arc, 330 ms);
  each lands on the row's card; at most six, 90 ms apart; at most
  six removed rows slide out, the rest leave at once); a card
  that reports turns face up (the old face to its edge in 120 ms, the
  new one with a 6 % give in 140 ms, lifted 3 px on the way); a NOGO turns
  up as any paper (110 ms to its edge), then goes half a circle and stands
  on its head (230 ms), its rest being a drawing upside down, not a
  transform; a failure without a verdict drops into place
  once (220 ms). Every box is measured in the final layout before the
  first effect starts. Each render owns the effects: it ends every
  one-shot of the one before and empties the effect layer, so a view
  change or a newer model leaves nothing in flight. Transform and opacity
  only, but a row's height while it enters or leaves; nothing keeps a
  transform after its event. Under Reduce Motion each one-shot is a
  120 ms fade (a moved row fades in place),
  the breath and the hop stop (the card stays lifted), the orbit stands
  at fixed slots and spinners are static. Usage's figures and bars appear
  at their value: no roll, no growth (the owner R5, R6). Tests:
  `workspace-tree.test.cjs` (the breath's CSS and phase), `TestWebTokens`
  (no roll), `render.cjs` (no roll or growth on a refresh),
  `workspace-tree.test.cjs` (the hop's phase across renders),
  `home-render.cjs` (each deal variant by `Math.random`: one per hand, every
  card lands on its slot, nothing left; a deal, a turn and a slide-out while the popover
  shows; nothing left of them after their end; the first task of a new
  branch lands on its slot; a view change clears a deal; a NOGO turns,
  then goes half a circle and keeps no transform; under Reduce Motion only 120 ms fades; ten removed rows:
  six slide out, in order).
- menubar.R222: The burn: a card burns
  away only on evidence that its task was canceled. Which tasks a read
  canceled is decided once, in Go: the presentation's `canceled` (this
  Mac's, and each paired Mac's tree) lists each task that the read has in state canceled, as a chain link, a
  swarm member or an agent's task (`taskFactsOf`), and only on a complete
  read
  (decision 2026-12-18; the status item's cancel, R220, reads the same
  list). The page burns a card only when its source's list has its task
  and the read of that source passes the one test of Home's claims, `evidence`:
  that source's view is fresh (this Mac: online, read, not stale, no
  failed read) and complete (status.R47: this Mac's `status.complete`;
  a paired Mac's `complete`, carried from its view through
  shapeMachines). The burn of rows and of hand cards, the settle
  (R224), the snuff and the sink (R223) and the gather (menubar.R218)
  use it and nothing else; on a read without it the view takes its new
  state with no claim and no claim plays later. A task row that leaves Home while its own branch
  card's chain (same source and workspace) marks the task `canceled`
  (menubar.R112) stays as the outgoing copy while its card burns, then
  slides out; a row that leaves without that link (none, a cut chain,
  another end, another machine's link, a task the list does not have)
  only slides out. A hand card
  whose member turns `canceled` burns from its last face in the place it had
  in the hand (`holdBurning`), also when its new place is past the six shown;
  when the burns end the page renders again and the hand reorders by a glide. Without the
  evidence the end state shows at once (the ash outline, the row's slide
  out), with no burn later. The outgoing rows take their places in their
  old order (one after another when they were adjacent) before any is
  measured, and each canvas is a child of its card, so it moves with its
  own row while earlier rows burn out and slide away. At most six burns in one render,
  90 ms apart (with the rows that slide out); the rest show their end
  at once. Each burn picks one of three variants at random, once, never
  a setting: A, embers from the bottom-right corner (520 ms); B, a flare
  (110 ms) then fine ash (460 ms in all); C, a burn-through from the
  center (540 ms). The card is drawn once
  on a canvas inside the card (so it moves with its row) from its paths as they show
  (`cardPixels`; the page loads no image) and hidden while it burns; a field
  of the variant's gradient and seeded value noise, computed once at the
  card's device size, keeps the face above a threshold that sweeps the
  field's own range, with an ember band (`ember`, glowing `ember-glow`)
  at the front and a `char` band behind it, light only during the burn
  (per-pixel work on a card of at most 36 × 48 device
  pixels). A Web Animation on the canvas is the clock, so a render's
  clear ends the burn at its end state. A canceled card is then the ash
  outline: a dashed gray edge, no fill, no logo (replacing the 40 %
  look, which stays for a member that ended otherwise). Under Reduce
  Motion the card takes the ash outline with a 120 ms fade. Tests:
  `home-render.cjs` (each variant by `Math.random`, the row stays while
  it burns, no burn without the link, nothing left after; a swarm's
  canceled hand cards 90 ms apart, the ash outline; no canvas under
  Reduce Motion, with the canceled card's 120 ms fade; no burn on a
  stale, failed, cut (`notShown` or `tasksLeftOut` without `complete`)
  or not complete read, nor for a task its source's list lacks, nor
  from another machine's link, nothing left;
  a swarm's canceled members on a stale, cut or not complete read show
  the ash at once; four adjacent removals keep their order and each
  canvas stays on its card on every frame; a paired Mac's views
  through the fit and shapeMachines: a whole one burns and sinks, a
  fitted one that keeps the canceled link burns and sinks nothing, a
  fit that leaves a live executor out sinks and snuffs nothing),
  `TestHomeChainCanceled`, `TestHomePeerCutIsNotComplete`,
  `TestPresentationListsCanceledTasks`.
- menubar.R223: The snuff: a session or context that closed leaves
  quietly. It plays only for an agent that left the live set of the
  shown sources (working, idle or waiting on the user), on a read of its
  source that is evidence (R222), never for one that changed state, was
  pushed past the eight planets shown or that a cut left out. Its agent row (Lobby, Connected agents, a workspace's agents)
  slides out as any row while its circle shrinks to .7 and fades
  (160 ms, ease-in); a planet that left an orbit that stays sinks from
  its last place along the radius into the logo's center and shrinks to
  nothing (220 ms, ease-in; at most six; not on a still orbit). No fire.
  Under Reduce Motion the row's fade carries the circle and no planet
  moves. Tests: `home-render.cjs` (the planet sinks, the circle goes
  out; ten executors whose states change while all stay live: no sink;
  a paired Mac's fit that leaves a live executor out: no sink, no
  snuff), `TestHomePeerCutIsNotComplete`.
- menubar.R224: The settle and the dim. A card that stops being an
  owner need (Allow once, Always allow, Reject, Answer, or any end of the
  need) lowers from its lift and tilt to its place with its new face
  (220 ms, ease-out; a report's turn takes precedence), only on a read of
  its source that is evidence (R222): a stale or cut view settles
  nothing. A keyed view
  whose stale look changes (a paired Mac's view going stale or coming
  back) shows its old look laid over the new one, fading out (200 ms,
  linear; an inert copy, removed at the end); this Mac's stopped view
  dims with a 200 ms opacity transition. Under Reduce Motion the settle
  is a 120 ms fade and the dim and its recovery a 120 ms opacity change
  (the crossfade and this Mac's transition). Tests: `home-render.cjs` (the
  card settles in 220 ms with transform only; a stale view settles
  nothing; a 200 ms crossfade, both ways, nothing left; under Reduce
  Motion a 120 ms crossfade both ways and a 120 ms transition).

## Code map

- `internal/menubar/web/index.html`: `MOTION` (deal, turn, glide,
  slideIn, slideOut, gather, burn, snuff, sink, settle, crossfade) with
  `BURNS`, `noise`, `cardFace` and `spark`; `ORBIT`; `homeSnapshot`,
  `canceledTasks` and `homeMotion`; `phaseAt` and `breathAt`.
- `internal/ownerview/home.go`: `ChainLink.Canceled`.

## Tests

`make test PKGS='./internal/ownerview ./internal/menubar' RUN='TestWeb|TestHome'`; `make
menubar-shots` (through bin/heavyslot) runs `home-render.cjs`, which
checks the motion in headless Chromium and writes
`menubar-swarm-canceled-*.png`.
