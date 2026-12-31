# Menu bar look

## Purpose

How the popover looks and moves. Home's motion is
menubar-home-motion.md's. Part of the menubar module.

## Rules

- menubar.R207: Tokens. The page's CSS has role tokens on `:root` (by theme,
  menubar.R267) and under `prefers-color-scheme:
  light`, and no other color name but the cards' `card-*`: `bg`, `well`, `chip`, `raised`, `sep`, `border`,
  `text`, `text2`, `text3`, `brand`, `brand-soft`, `on-brand`, `live`, `glow`, `needs`,
  `needs-bg`, `on-needs`, `caution`, `fail`, `info`, the four `kind-*`
  chart colors, the motion curves and durations and the spacing steps.
  The earlier names (`--accent`, `--green`, `--warn`, `--amber`, `--fg`,
  `--muted`, `--primary`, `--need`, and the others) are gone, not
  aliased. Orange (`brand`) is the brand only: the card mark's star, the
  primary button, a switch that is on, a checked box, the current tab,
  the keyboard focus (a 2 px ring, offset 2 px) and today's bar, with
  the other days' bars in `brand-soft` (menubar.R143, R161); never a
  state. Green (`live`) is alive; gold (`needs`) an owner need (push.R1)
  only; amber (`caution`) limits near their end, stall, stale, partial and
  a table near its end; rose (`fail`) a failure, NOGO or an error, with a
  cross where it marks a state. Danger buttons (Stop task, Remove,
  Close, Leave, Revoke…) are outlines with `fail` text and no
  cross; the error line leads with a cross, a failed copy's words too. One
  brand button per view: the view picks it while it is built, the first control
  that offers its main action, and no other is drawn filled; on a needs card
  it is the option of kind Allow once (Always allow is an outline,
  whatever the order of the options); an outgoing copy of a row has
  none. A request the caller decides gets a quiet Review or Answer
  (`chip`), an owner need a gold pill. Labels are mono 11 px uppercase with 0.05 em tracking; buttons
  24 px high with a 6 px radius; cards 12 px radius; elevation by
  surface (menus `raised`, no shadow). Tests: `TestWebMarkAndNoMarkupInsertion`,
  `TestWebApprovalReview`, `review-regressions.cjs` (`gui-review`: the fail token,
  Allow once primary when Always allow is first, Revoke… danger, the
  error's cross, a failed copy's cross), `render.cjs`
  (contrast and type checks in both appearances), `home-render.cjs`
  (one brand button while a needs card leaves; the NOGO row and chips at
  AA, its card reversed in the row and in the chain).
- menubar.R208: Header and now strip. The header is the card mark
  (16 px; the app icon's white card with a `brand` star, a `border`
  edge on light surfaces), Cuejack in `text` (menubar.R283), "N agents" and, when owner needs
  exist, a gold badge with their count (its VoiceOver words "N need you"),
  then the online dot; the table count is gone (the owner R1). Under it the
  now strip, one 28 px button that opens Usage as the tab does (and asks
  for tokens): a dot that breathes in `live` while executors work
  (`text3` and still at 0) and "N working". It shows only from a good
  current status snapshot: after a failed status read the controller
  keeps the whole old model, other Macs' trees too, so the strip is
  empty and nothing in the list moves. On a good snapshot it counts the
  working executors of each selected machine whose view is current (this
  Mac; another Mac with a tree that is not stale); a selected machine
  that is not current or has no tree yet is not counted, and an offline
  icon names it ("NAME: not current, not counted"). With no current
  machine the strip is empty rather than show a wrong count. One answer
  (`fresh`) feeds the strip and every live effect. "Done today" and today's tokens join it once owner status
  carries them. Tests: `workspace-tree.test.cjs` (the click, the count of
  current sources, the
  icon, no strip and still cards after a failed status read, a Mac with no
  tree yet named), `TestWebMachineSections`, `TestWebTablesSection`,
  `render.cjs`.
- menubar.R209: Task card. A task row leads with its card, 18 × 24
  (menubar.R233), as its typed value says (menubar.R235): working the work
  card with a breathing edge, still and amber once it is silent; an owner
  need gold with !, ? or the cut card, lifted and hopping (`cj-need`); a
  request the caller decides blue; a turn without a report the back, its
  words in `caution` (the row lies on `well` or `needs-bg`); reported paper, GO
  with its foot band, NOGO upside down; queued dashed; any other wait the card
  at rest. The value's state is
  the card's `data-st`, its face the drawing's `data-face`, its words the
  card's VoiceOver label. The row stays one line, 24 px high: the card,
  "Nickname · line" at 13 px (the nickname bold, never cut), the verdict chip
  (NOGO with a cross) and the pill at the right. A source whose view is not
  current (menubar.R208's answer: every source after a failed status read)
  shows its cards still: no breath, no hop (lifted and gold stay). Session
  avatars stay round. A task's page and a member's lead their title with the
  page's card at 36 × 48, a swarm's page with its finalizer's. Tests:
  `TestWebRestyledRows`, `TestHomeRowNickname`, `TestHomeRowStates`,
  `workspace-tree.test.cjs` (a stale Mac's cards still), `home-render.cjs`
  (every state's face, 18 × 24 in a 24 px row at scale 1 and 2,
  `menubar-cards-1x.png` and `-2x`; the caution words and their contrast).
- menubar.R210: Needs card. A needs card is `needs-bg` with a 1 px `needs`
  ring: at its left the need's gold card,
  27 × 36 and tilted (`needCard`: !, ? or the cut card), "NEEDS YOU · KIND" in gold, the request's age at the right (from the status's
  approval or question), the executor's nickname in bold before the
  summary, the command in mono on `bg`, every option, and Show task as a
  quiet button. The relay-key and connection cards carry the same label and the ! card.
  The card that Review opens for a request the caller decides (the row's
  `needsYou` is false) is neutral: no gold, "Approval · Caller decides".
  Another Mac's needs are a card of their own, one row each: a phone
  icon (VoiceOver "Act on it in the iOS app"), the summary and the
  machine's tag; no sentence. For work that is not known, and in a build without the app
  (menubar.R288), the owner acts on that Mac: the Mac icon and "Act on" before its tag. Tests: `TestWebMachineSections`,
  `TestWebApprovalReview` (the neutral card), `render.cjs`.
- menubar.R211: Orbit (the owner). A session row's logo
  carries the live executors it delegated (their `originator`,
  rc.R64; working, idle or waiting) as 6 px planets on a dashed
  `sep` ring, radius 17 around the 24 px logo, in a box 24 px wide and
  40 px high, so the ring and the planets reach 8 px past its sides: a
  row with an orbit and a row without one in one list (every list: a
  workspace's sessions, the Lobby, a paired Mac's, both appearances)
  have one logo center and one text start, and a row without one is
  not taller; every agent row's logo has 4 px more before its text,
  so the planets do not reach the text, and the row has no end
  padding, so its text keeps its width (the row less 40 px). At most
  eight, needs you first, then working, idle, queued (a hollow ring), each
  in list order; more give "+N" at the logo's lower left corner; the box's VoiceOver words
  count each state. They move as the iOS app's Orbit.swift: seconds a
  turn working 2.5-4.5, needs you 8-11, idle 12-18, queued 22-26, from
  the handle's seed; a drift of ±40 % along the planet's own sine (none
  when queued); a needs-you planet also bounces (1 to 1.55 every
  0.6-0.9 s); a state change keeps the angle. One animation frame loop
  moves only the orbits the scroll view shows, and runs only while the
  popover shows, such an orbit exists and Reduce Motion is off; a change
  of Reduce Motion stops or starts it. A planet that left is forgotten.
  A list that is not current draws every planet idle and still at fixed
  slots.
  Settings › Appearance › Orbit turns it off on this Mac: the owner
  setting `orbit` of this Mac (absent is on; never synced, like
  `keepAwake`), sent as the `orbit` action with the settings revision.
  Tests: `TestOrbitSwitchPatchesTheSetting`,
  `TestOwnerSettingsShapeAndLocalFields`, `workspace-tree.test.cjs`
  (planet order, "+N", stale, the switch), `TestWebMyMacs`,
  `home-render.cjs` (shot `home-orbit`; it moves after Usage and back,
  stops under Reduce Motion and moves again when it is off; rows with
  and without an orbit in the workspace and the Lobby list line up, the
  planets and "+N" stay between the page edge and the text, a row
  without one is as high with the orbit off; a paired Mac's plain row
  has text the row less 40 px wide, and its reason filled to within
  4 px of it is one line in a 40 px row).

- menubar.R283: The headings' letters. The wordmark (19 px) and
  a project's name over its cards on Home (18 px) are in Grenze Gotisch 600;
  nothing else in the window is. The Chinese characters of a name are in Cuejack
  Song SC (rc.R473). A name with a character that neither font has (Cyrillic,
  emoji, kana) is wholly in the system's font, 600 at the same 18 px: `inLetters`
  lists the characters of the first font, and the page reads those of the
  second from its file. The page asks for the Chinese font (action `song`) when
  it gets the first name with a character that this font may have (Chinese, its
  punctuation, full-width forms), also while the popover is closed, once for each
  page; until it is there such a name is in the system's font, then it changes in
  place: no render, so the focus stays. Without such a name the page never holds
  it: 4.8 MB, about 11 MB of the page's process and 60 ms, measured 2026-12-26. The header and a project's
  row keep their height, and a long name is cut. The first font is one unchanged file
  beside the page, for the iOS app too; `Page` puts its bytes into the page,
  whose Content Security Policy allows a `data:` font and still nothing from the
  network or a file. The licenses are in THIRD_PARTY_NOTICES.md. Tests:
  `TestPageHasItsFont`, `TestTheLettersAreTheFonts`,
  `TestANameIsInTwoFontsOrInTheSystems`, `TestTheFontForAClosedPopover`, `render.cjs` (the two
  sizes, and no other text), `home-render.cjs` (long names, shot
  `heading-names`).

## Code map

- `internal/menubar/web.go` (`headingFont`, `withFont`, `songFont`, `SongScript`): the fonts;
  `internal/menubar/web/page.cjs` does the same for the browser checks.
- `internal/menubar/web/index.html`: the tokens (`:root`), `cardArt` (generated), `cardSVG`,
  `faceOf`, `stateCard`, `taskCard`, `linkCard`, `foldedHand`, `needCard`,
  `needLabel`, `needAge`, `actorLine`, `remoteNeeds`, `headerCounts`,
  `nowStrip`, `orbit`, `primary`, `fresh`; the motion's code is in
  menubar-home-motion.md.
- `internal/menubar/appkit/card_table.go`: the card's table;
  `card_svg_test.go` generates the page's cards from it.
- `internal/task/settings.go`, `internal/service/wire.go`: the `orbit`
  setting; `internal/menubar/controller.go`, `bridge.go`: the `orbit`
  action.

## Tests

`make test PKGS=./internal/menubar RUN=TestWeb`; `make menubar-shots`
(through bin/heavyslot) for the browser checks and shots.
