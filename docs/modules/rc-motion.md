# Remote control: the burn, the snuff, the settle, the pair turn and the dim on the phone

## Purpose

Small motions of the iPhone app (2026-12-17): the cancel's burn of a
card, the snuff of a session that closes, the settle of a card that stops being
an
owner need, the pair turn of the Mac's card and the stale look's dim.
They follow the discipline of the deal and the gather (rc-cards.md
rc.R387-R389, rc-swarm.md rc.R396): evidence only, a first view is a
baseline, one generation per one-shot, at most six per update, only on
Home in the foreground. Part of the rc module.

## Rules

- rc.R397: The burn. A card burns only on a cancel's evidence, with the face it
  had on the clock when the burn began. A task
  row that a newer view removes from its branch card burns its card when
  that card's chain has the task's link with `canceled` (menubar's
  `ChainLink.Canceled`, true when the task's state is canceled); no link
  (as in a cut chain), a link without it, or a card that is gone is
  today's removal only. A swarm member whose state turns `canceled`
  on a newer view burns its hand card and its roster card. A machine's
  first view is a baseline; a machine missing from an update is
  forgotten. The evidence is the card's own (machine, workspace, task)
  and counts only on a read that passes the one test of the phone's
  claims, `MotionEvidence.holds`: the machine's read is current (not
  stale) and its view is complete (`complete`, status.R47: nothing left
  out on the Mac, by its task window, its roster cap or the fit of this
  view). The burn, the settle (R399), the snuff and the sink (R398) and
  the gather (rc.R396) ask it and nothing else; such a read, and a
  machine that is not live (Home not in front, another filter), is
  remembered and burns nothing, then or later: the end state shows at
  once. One update starts at most six burns, in display order (members,
  then rows; machines in order), 90 ms apart (`BurnWatch`), and at most
  six burns run at any time (`BurnStage`); any other shows its end state
  at once. Each burn has one event clock, its start held by the stage:
  every view of it (the hand and an open roster) joins it where it is,
  never restarting or doubling it, and a view that shows up after its end
  shows the ash. Each burn picks one of three looks at random, once
  per event (never mid-way, not a setting): A corner embers (520 ms), B
  flare and ash (a 110 ms flare: scale 1 to 1.05 to 1.03 and a pale
  ember wash .55, then the dissolve, 460 ms in all), C center
  burn-through (540 ms); the field, its bands and colors are the design
  page's, drawn on the CPU per frame from a field computed once per
  burning card (`BurnRaster`: the card's mask and its light). Each
  burn's threshold runs from just under its field's lowest value to just
  over its highest (`BurnField.range`), so the first ember shows just
  after the start and nothing is left at the end; the ember fades over the
  last 15 %. A burning row is kept at its place in its card while its
  card burns, as a picture only (no action, no target, hidden from
  VoiceOver), then leaves as any row (rc.R389). After the burn a canceled
  card is the ash outline (the table's `canceled` face) at full opacity; it fades in over
  120 ms; a member that ended otherwise keeps 40 %. The
  ember colors (`Ink.ember`, `emberGlow`, `char`) show during the motion
  only. One generation fences every step: a newer view that brings the
  row back or uncancels the member ends its burn; leaving Home's front
  (its tab, a page over it, the background), a new filter and a Reduce
  Motion change end every burn at its end state, and a stale step does
  nothing. Under Reduce Motion the card fades to the ash (120 ms) on the
  same event clock: the burn's span is that fade, a view that mounts
  midway joins it at its point, one that mounts after it shows the ash,
  and the kept row leaves 120 ms after it.
  Tests: `BurnTests.canceledRowsBurn`, `burnKeepsTheFaceItBeganWith`, `noEvidenceNoBurn`,
  `baselineBurnsNothing`, `sixBurnsPerUpdate`, `lookPickedOnce`,
  `membersBurnWhenCanceled`, `rowBackEndsItsBurn`, `burnClearsTheCard`,
  `rasterFrames`, `cutOrStaleReadBurnsNothing`, `sixActiveAndOneClock`,
  `keptRowHasNoAction`, `realCutViewsClaimNothing` (the Mac's views from
  `TestPhoneMotionViews`: a task-window cut and a fit that keeps the
  canceled link burn nothing), `lateReducedMountJoinsTheFade`,
  `HomeDecoding.chainLinkCanceled`; simulator videos
  `burn-a-dark.mov`, `burn-b-dark.mov`, `burn-c-dark.mov`,
  `burn-swarm-dark.mov`, `burn-reduced-dark.mov` (`-cuejack-screen lists-burn -cuejack-burn A|B|C`).
- rc.R398: The snuff. A session row that leaves Home (a project's rows
  and the Lobby's) leaves as any row (12 pt right, faded) while its round
  avatar, with its orbit, shrinks to .7 and fades (160 ms ease-in); the
  Lobby's rows now slide in and out as a project's. A planet whose
  executor left its caller's whole set of executors (not one that a
  reorder only moved past the eight shown planets, which just goes;
  `SessionRow.sinking`) sinks along its radius into its caller's logo and
  scales to 0 (220 ms ease-in). No fire. Both only on a read that is
  evidence (R397) of the departing row's own machine: a project's rows
  follow their machine's read; the Lobby's change animates only when
  each machine whose rows changed has evidence, whatever another
  machine's read. On one that is not, the rows change at once and no
  planet sinks, since a cut may omit a live executor or session. The
  snuff rides its row's removal: it plays only when that removal is
  animated, never as an animation of its own. Under Reduce Motion the row fades (120 ms) and so does the
  planet. Tests: `BurnTests.planetSinksOnlyOnDeparture`,
  `sessionExitFollowsItsOwnMachine` (two machines, one cut and one
  complete, a session leaving each),
  `realCutViewsClaimNothing` (a fit that leaves a live executor out
  sinks nothing); simulator video
  `motion-dark.mov` (`-cuejack-screen lists-motion`).
- rc.R399: The settle. A task card or hand card that stops
  being an owner need (Allow once, Always allow, Reject, an answer;
  `TaskCard.settles`) lowers from its
  lift and tilt to its place (220 ms ease-out) with its new face; a turn
  face up or a failure's drop runs as before. It runs only when the
  newer read of the card's machine is evidence (`MotionEvidence.holds`,
  R397): a stale or cut read answers no need, so it settles nothing. Under
  Reduce Motion it is the 120 ms fade into the new state. Tests:
  `BurnTests.settleWhenTheNeedEnds`, `staleViewSettlesNothing`;
  simulator video `motion-dark.mov`.
- rc.R400: The pair turn and the dim. While the pair sheet pairs, it
  shows the Mac's card back (60 by 80 pt); when
  the Mac pairs it turns face up with the Turn (120 ms ease-in to
  edge-on, then 140 ms ease-out with a 6 % give) to the card mark, the
  white card with the `brand` star (both faces from rc.R404's table). Under Reduce
  Motion it fades (120 ms). A machine's stale look (opacity .6 on Home's
  projects and the Lobby's rows) comes and goes over 200 ms linear, a
  120 ms fade under Reduce Motion. Tests: `BurnTests.staleDimFades`;
  simulator videos `pair-turn-dark.mov`
  (`-cuejack-screen pair-turn`, a synthetic pairing) and
  `motion-dark.mov`.

## Code map

- the phone app's Burns.swift (AppModel): `BurnVariant`,
  `BurnField`, `BurnRaster`, `Burn`, `BurnRow`, `BurnWatch`, `BurnStage`,
  `MotionEvidence`, `StatusView.burnMachine`, `burnCards`,
  `SessionRow.sinking`.
- the phone app's Burn.swift: `BurnCard` (the burn and the ash),
  `BurnEffect`.
- the phone app's TaskCardView.swift (`TaskCardMark`),
  `SwarmViews.swift` (`SwarmHand`, `SwarmMemberRow`): the
  ash, the burn, the settle.
- the phone app's HomeView.swift: the kept rows,
  `HomeMotion.session`, `snuff()`, `staleDim(_:)`;
  `Orbit.swift`: the planet's sink; `SessionsView.swift`: the wiring.
- the phone app's SettingsView.swift: `PairCard`.
- the phone app's Theme.swift: `Ink.ember`, `emberGlow`, `char`;
  `Motion.settle`, `snuff`, `sink`.
- the phone app's Models.swift:
  `ChainLink.canceled`.

## Tests

AppModelTests `BurnTests`, `SwarmsTests`;
CuejackKit `HomeDecoding`.
