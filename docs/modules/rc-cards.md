# Remote control: tokens, task cards and motion on the phone

## Purpose

The look and motion of the iPhone app's cards. It owns the role tokens in Swift, the task card of a
task row, the Need you colors and the one primary button, and the events that
move
once: deal, turn, the failure's drop, rows that slide and glide. The
swarm row, hand and roster come with the status's data (status.R44-R55) in a
later part. Part of the rc module; the rows and the Aurora are rc-rows.md,
Home rc-home.md, the forms rc-forms.md.

## Rules

- rc.R383: Role tokens are `Ink` in the phone app's Theme.swift, dark only: `bg`, `well`,
  `chip`, `raised`, `sep`, `border`, `text`, `text2`, `text3`, `brand`,
  `brandSoft`, `onBrand`, `live`, `glow`, `needs`, `needsBg`, `onNeeds`, `caution`,
  `fail`, `info` and the four chart kinds; the earlier names are gone,
  not aliased. A view uses role names only; no file but Theme.swift
  writes a color value (the Live Activity keeps its own copy of the
  same values, the widget does not build Theme.swift). Orange is the
  brand: the primary button, the current tab, a selection, today's bar
  (the other days `brandSoft`, rc.R264); never a state. Green is alive, gold an owner need, amber caution,
  rose a failure with a cross, idle and queued `text3` (rc.R369). The
  tab bar: the current tab `brand`, the others `text3`, the Need you
  badge gold with `onNeeds`; inside a tab the tint is neutral. Switches
  are `brand`. Section labels track 0.05 em. `Motion` holds
  the curves and durations. Tests:
  `FailureColorTests.colorsAreRoleTokens`,
  `noErrorLineTakesGoldOrTheBrand`; simulator captures.
- rc.R384: A task is the one card of every end. What it shows is the Mac's
  `card` value (menubar.R235, CuejackKit's `TaskCard`), on a task row, a chain
  link, a swarm member and a task's own
  read (`TaskView.page`, `ownerview.PageOf`), with what the task waits for
  beside it (`need`, menubar.R249, `TaskNeed`); the phone infers none of it
  from a state, a reason or a request, and only turns the card at the value's
  `silent` time (`TaskCard.at`, its fraction of a second kept). One clock turns
  its face, its place in a hand and VoiceOver's words (`OnClock`,
  `MachineModel.clock`): the minute's, and while the machine is stale the last
  time its cards were seen current. A read without the value shows a card at
  rest. `TaskCardMark` draws it with its motion: the breath of a card at
  work; an owner need lifted 2 pt, tilted −6° and hopping every 1.4 s; an
  ended card at 40 %. A stale machine's cards keep their faces and stand
  still. Sizes: a row 21 by 28 pt, a hand 15 by 20, a branch's tasks 9 by
  12, a page's title 36 by 48 (rc.R184); they do not grow with the text. A branch
  card's rows of an owner need come first, the rest in the Mac's order
  (`ownerFirst`). The row's text stays "Nickname · line"; the chip beside it is
  the card's `result`: a verdict always, any result beside a need
  (`ResultChip`). Session logos stay round. VoiceOver reads the
  card's `label`. Review, Answer and Resolve are the need's `action` (`NeedAction`), the gold
  pill only for the owner's, else the quiet pill; a need without its
  request has none. A branch card's badge
  and wash are the Mac's `needs` count. Tests:
  `CardsTests.cardIsTheMacsValue`, `aStaleMachineHoldsItsClock`,
  `taskValuesAreOneEverywhere`, `ownerRowsFirst`, `TestHomeFixture`,
  `TestChannelCalls`; simulator captures `home-cards`, `home-needs`,
  `task-page-kept`.
- rc.R385: One typed selection, the Mac's `needs` (rc.R382), colors
  every surface: the badge, the banner, Need you's cards, Home's rows
  and cards, the planets' color and order (`Agent.ownerNeed`, set when
  the view is decoded; `NeedItem.confirmed`). Only an item it names is
  gold: the `needsBg` wash with a `needs` ring, the need's own gold card (the
  item's `face`: !, ? or the cut card) at the eyebrow, in Need you, in a conversation and on Home. Visibility is
  separate: an item of a view whose selection is unknown stays listed,
  neutral. The fold of requests that agents answer draws plain cards. A
  notification's card is outlined once in `text2` (caller focus, never
  gold). One primary button per view: only the queue's first card
  draws its primary choice in `brand`; every later card, and every card
  while a notification's card is on top, draws it as an outline
  (`primaryAllowed`). A conversation chooses its one primary record
  once (`ThreadPrimary`: its first pending approval the view still has,
  else the open prompt) and passes its identity down. A permission's
  primary is chosen by the typed option kind: exactly one `allow_once`
  option (`SessionPrompt.primaryOption`), never `allow_always`; with
  none, or several, every permission option is secondary; a reject is
  outlined. A connected agent's ring and dot are gold only when the
  selection names a record of an executor it delegated to (its
  originator, `Glow(connected:in:)`); its row's glow word gives only
  the neutral glows. No view reads a `needsYou` flag, a glow word or a
  waiting state for gold. Tests: `CardsTests.primaryIsTheOneAllowOnce`,
  `oneThreadPrimary`, `selectionMarksAgents`,
  `AuroraTests.connectedGoldOnlyFromTheSelection`,
  `FailureColorTests.goldOnlyFromTheSelection` (source),
  `PushModelTests.cacheWithoutTheSelectionIsUnknown`; simulator
  captures `2-need-you`, `need-you-approval-unread`.
- rc.R386: Home's Need you banner (rc.R160) leads with the hand and
  reads "Needs you · ACTOR · ASK" on one line (`NeedItem.who`: a task's
  executor by its nickname, else the agent's name or a connection's client;
  `asks`), with the gold count and a chevron, in a 1 pt `needs` edge; it counts
  the same list as the tab's badge, from Home's view (`homeNeeds`), and shows only
  when that has an item. At an accessibility size the actor and the ask have
  lines of their own; there each part of Home wraps between whole words and
  stays inside the page (a section's buttons go under its title, `HeaderRow`;
  a table's time under its counts), since one wide row moves every edge; VoiceOver reads "Needs you, ACTOR, ASK, N needs"
  as one button. Tests: `CardsTests.needYouBannerNamesTheActor`;
  simulator captures `home-cards-dark` and, at the largest
  accessibility text size, `home-cards-ax5-dark`, `home-rows-ax5-dark`,
  `home-tables-ax5-dark` and `44-sessions-ax5`.
- rc.R387: The deal (Packet pop). A task row that
  a newer view of a machine adds is dealt (`DealWatch`): a machine's
  first view is a baseline and deals nothing; a machine missing from an
  update (removed, unpaired, no view) is forgotten, so its next view is
  a baseline again. One update deals at most six new rows, in display
  order across all machines, 90 ms apart; the rest show at once. A
  fly card (18 by 24 pt, the card's back, the one shadow)
  springs out of the caller's logo (0-115 ms), travels ease-out to the
  row's card and lands as it (320 ms in all), at the size of that card alone,
  21 by 28 pt or a hand's 15 by 20 (`DealKeys.landing`); the row's card stays
  hidden until then, so nothing shows twice. Packet pop: one packet of
  card backs per caller burst sits at the caller's logo; each card pops
  out of its middle; when the burst's last card has left, the packet
  squares and fades. The caller is the executor's originator (rc.R64);
  without its logo on Home the card pops in place. A flight starts from
  layout evidence only: when the row's card reports its frame in Home's
  coordinate space, never after a fixed wait; the card follows its
  frame if it moves. A newer view that changes a held row in any field
  (same task included), or removes it, settles that row at once: its
  card shows and its flight is dropped, so the row's own event (rc.R388)
  runs on the shown card. A dropped flight's late steps do nothing (each
  flight and packet has its own identity). Leaving Home or its filter,
  the background and a Reduce Motion change settle every flight. Deals
  run only on Home in the foreground; under Reduce Motion nothing flies
  and the row fades in (120 ms) with no positional animation. Tests:
  `CardsTests.newRowsAreDealt`, `sixFlightsPerUpdate`,
  `changedRowsSettle`, `removedMachineStartsAgain`,
  `cardRowsNameTheirCaller`; simulator video `deal-turn-dark.mov`
  (`-cuejack-screen lists-deal`).
- rc.R388: A card's one-shot events: a report turns it face up
  (Turn: 120 ms ease-in to edge-on with the old face,
  then 140 ms ease-out with the new face and a 6 % give); a failure
  or a NOGO turns, then drops 3 pt into place with opacity .6 to 1 (220 ms);
  the NOGO's face stands on its head from edge-on. One generation per card fences the steps: a
  newer event, the card leaving the screen or a Reduce Motion change
  first sets the older one's end state, and a stale step does nothing.
  Under Reduce Motion each is a 120 ms fade, the need stays lifted and tilted without the hop, the
  breath stays at full opacity. Source review; simulator video
  `deal-turn-dark.mov`.
- rc.R389: Home's rows move: a new session row, branch card or task
  row comes in from 12 pt left with its height and opacity, a removed
  one leaves 12 pt right, 240-300 ms ease-out; reordered ones glide.
  Under Reduce Motion they fade, and a reorder or Need you's fold
  changes at once without moving. Each branch card is its own card
  (rc.R183). No model test: the moves are SwiftUI transitions with no
  state of their own to assert. Source review; simulator videos
  `deal-turn-dark.mov` (rows come in), `motion-dark.mov` (a session row
  leaves) and `motion-reduced-dark.mov` (Reduce Motion).
- rc.R390: Usage and Agents figures appear at their value: no digit roll and no bar or
  column growth; a figure keeps monospaced digits. The Tokens chart's
  bar fills are rc.R264's. Replaces the motion part of rc.R287 and
  rc.R295. Simulator captures.
- rc.R401: The deal's three ways (the owner, 2026-12-17). Each update
  that deals picks one way at random, once, for all its cards; a flight
  never changes its way; not a setting (`DealWatch`, `DealStyle`). Packet
  pop is rc.R387's (320 ms). Charlier cut (320 ms): a packet of two lower
  and two upper backs on the caller's logo; the upper half tips up to
  −28° (+4° per card) about its bottom-left corner by 120 ms and falls
  back by 224 ms, then the packet fades by the end; the card slides from
  between the halves to (+12, −6) at −4° by 120 ms (ease-out), then
  travels ease-out to its slot. Thumb riffle (330 ms): a packet of five;
  the lower four fan about their bottom-left corner to (i+1)·4° by 30 %
  and close by 60 %, fading at the end; the top card turns to 20° by 30 %,
  is half-way at 65 %, 14 pt above the straight line (min(0, dy/2) − 14)
  at −14°, then lands (`DealKeys`). The cut and the riffle draw their own
  packet with each card. Every way lands as the row's card on its slot
  (layout evidence, rc.R387) and follows the slot if it moves; Reduce
  Motion is rc.R387's (nothing flies, the row fades in). Tests:
  `CardsTests.dealWayPickedOncePerUpdate`, `dealWaysLandOnTheSlot`;
  simulator videos `deal-pop-dark.mov`, `deal-cut-dark.mov`,
  `deal-riffle-dark.mov` (`-cuejack-screen lists-deal -cuejack-deal pop|cut|riffle`).

- rc.R404: The phone writes no number and no color of a card by hand.
  `App/Activity/CardArt.swift` (every face at four sizes, a finalizer's own,
  the light list's values; a state's color as a role of the theme,
  rc.R440) is written from the Mac's table by its test with
  `CUEJACK_UPDATE_CARDS=1`; the same test fails when it is not what the table
  gives (without the phone app it skips, testenv.R67). The harnesses' logos
  are harness.R142's. `CardFace` (CardView.swift, in the app and in the
  widget) is the only code that draws a card; another size is a `zoom` of the same paths. A
  face this build does not know is a card at rest; a harness without a logo
  has its initial. Tests: `TestPhoneCardsAreTheTables`,
  `CardsTests.everyFaceHasItsDrawing`.

## Code map

- the phone app's Theme.swift: `Ink`, `Motion`, the button
  styles (`DecisionButtonStyle` with `primaryAllowed`, `DangerButtonStyle`,
  `QuietPillStyle`), `Eyebrow` with the need's gold card, `Card` with the needs wash,
  `Breathing`.
- the phone app's Cards.swift (AppModel): `ownerFirst`, `DealWatch`,
  `DealStyle`, `DealKeys`,
  `StatusView.cardRows`, `NeedItem.confirmed`, `NeedItem.actor`,
  `SessionPrompt.primaryOption`, `ThreadPrimary`.
- the phone app's Models.swift:
  `StatusView.markOwnerNeeds`, `Agent.ownerNeed`.
- the phone app's TaskCard.swift: `TaskCard`,
  `TaskNeed`, `TaskValue`.
- the phone app's CardView.swift: `CardFace`, `CardArt`, `HarnessLogo`;
  `CardArt.swift` and `HarnessLogos.swift` beside it are generated.
- the phone app's TaskCardView.swift: `TaskCardMark`, `LinkCard`, `NeedHop`, `OnClock`,
  `DealStage`, `DealLayer`, `PacketFly`, `CardFrames`.
- the phone app's HomeView.swift, `SessionsView.swift`: the rows,
  the banner, the deal's wiring.
- The burn, the snuff, the settle, the pair turn and the dim:
  rc-motion.md (rc.R397-R400).
