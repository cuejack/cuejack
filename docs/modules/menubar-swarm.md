# Menu bar swarm and now strip

## Purpose

How the popover shows a swarm and today at a glance. The owner
status gives each workspace its swarms (status.R44, swarm.R24) and `doneToday`
(status.R46); the page shows them.
The look is menubar-look.md's and the motion kit menubar-home-motion.md's. Part of the menubar
module.

## Rules

- menubar.R213: Swarm row. A swarm the owner has not accepted
  is one row in the branch card of its workspace, under a `sep`
  hairline, before the card's task rows. A workspace with no branch card
  (a repository directory with no worktree, a directory outside every
  repository, which is in the caller's project or the Lobby, status.R38)
  gives the swarm a card of its own under its caller's row, else at the
  end of its project or the Lobby. Its members' task rows are the
  workspace's `swarmRows` (each with `swarm`, the parent task), never
  card rows; their executors are no agent rows there; another task in
  the worktree stays a row. One typed selection says who must act: a
  member row needs the owner (its gold Review, Answer or Resolve, the
  card's badge) and a member executor needs the owner (its planet) only
  by the member's `wait` from the status's needs selection, never by the
  task's own owner flag; the request's data (approval, question,
  resolution) stays the row's; `caller` and `unknown` are neutral. Line 1:
  the title (wraps; opens the parent page), the hand, the age, a chevron
  that opens the roster. The hand is one 13.5 × 18 card per member
  (menubar.R233), over each other, the most urgent first, equals in roster
  order, at most six, then "+N" in `text3`; each card is its member's value
  (`card`, menubar.R235), decided from typed data: the
  member's `wait` from the status's needs selection (`owner` gold, lifted
  and hopping; `caller` blue; both with the ! or ? of its `reason`;
  `unknown` the card at rest),
  its task's state (a canceled member the ash outline
  (menubar.R222), another ended member at 40 %, the finalizer paper
  after a published report with its verdict, rose with a cross after a
  failure), its
  executor's status (working, its edge breathing, or amber and
  still when its row is silent), a turn that ended
  without a report (`input-required`, `no-report`: the card's back, even
  when its wait is unknown) and the swarm's
  `ending` (the card at rest); a finalizer's result has the rim. Line 2: "N
  members · N working" ("none working"); while it stops and after its end
  "N members". Line 3 only when one must act or the swarm ended, the
  first reason of: an owner need (hand icon, "Needs you · NAME needs
  approval" / "needs an answer" / "status unknown", "+N" for more, the
  member's gold Review, Answer or Resolve; "Stopping · NAME status
  unknown" while it stops); a request the caller decides ("NAME ·
  Approval · Caller decides", `text2`, no button); a request of an unknown
  decider ("NAME · Approval", no decider named); a stall (hourglass,
  "NAME has not reported", `caution`); stopping (spinner, "Stopping ·
  NAME still running"); a published report (the finalizer's card's
  own word, `result`, menubar.R235: a `live` check and "FINALIZER · GO", or
  "· Succeeded" without a verdict; a cross and "· NOGO" or "· Failed" in
  `fail`; with a quiet Result that opens the parent page); a failure without a report (cross, "FINALIZER failed ·
  no report"); "Canceled". The branch counts the swarm once as the
  status gives it (status.R33: the parent's link only). The card's needs
  badge and liveness also read the members' rows. The caller's session
  row says "caller of N swarms", and its orbit carries the members'
  live executors (the swarm's `caller`; a member's context belongs to
  its parent, so it has no originator), each executor once. A paired
  Mac's swarms are rows without actions. Every task card state has
  VoiceOver words. Tests: `TestSwarmRowsFollowTheirWaits`,
  `TestSwarmFixture`, `TestWebSwarm` (swarm.test.cjs: rows, hand, lines 2
  and 3, an unknown wait neutral; and the owner statuses of real swarm
  ledgers, `testdata/owner-swarms.json` from `TestOwnerSwarmStatuses`: a
  directory and a Lobby swarm, one in a directory of its own beside its
  caller's single tasks (shot `swarm-folders`), a form question the caller decides, an
  approval the owner decides with delivery held, a stall, 32 members, a
  published and an accepted swarm, an approval and a question past the
  request page),
  `home-render.cjs` (inside 380 px with a CJK title, contrast, shots
  `swarm`).
- menubar.R214: Roster. The chevron opens the roster under the row,
  kept open across renders: each member in roster order with its task
  card (harness logo, state), its name (opens its member page), a
  Finalizer tag and its step, request ("Approval · SUMMARY") or state
  word (a verdict as the chip of a task row), and at the right its action (a gold Review, Answer or Resolve
  for an owner need; a quiet one for a request the caller decides) or
  its age; then "Started by CALLER" and Details ›. With the roster open
  and at most eight members, line 3 hides its button, so one gold button
  shows; beyond eight members the roster scrolls inside the card and line
  3 keeps it. Tests: `TestWebSwarm`, `home-render.cjs` (shot
  `swarm-roster`, one gold Review).
- menubar.R215: Parent page. The swarm's title or Details opens the
  parent task's page (the `task` action; its detail has `members`): Back,
  the state word (working, waiting, stopping, completed, failed,
  canceled), the title and the hand, "Swarm · N members · started by
  CALLER · age · machine", the branch path (the page stands still on a
  snapshot that is not current, as Home does), line 3 (its button only
  beyond eight members), MEMBERS (each with its role line), the branch's
  chain with "This swarm", and once the report exists REPORT · FINALIZER
  with Accept, the one primary button, and "Accept closes the N member
  contexts." (after acceptance "Accepted"); a detail page is routed
  before Home's forms are built, so a form's button never takes the
  primary (its draft waits for Back). Stop swarm, a danger
  outline, only while the swarm runs. Both are bridge actions with the
  task and the generation the page shows: `task-stop` on a parent asks
  "Stop all N members of “TITLE”?" (menubar.R255) and
  cancels the parent (swarm.R19); `accept` reads the parent again, needs
  members, a report not yet accepted and the same generation, asks
  "Accept the report of “TITLE”? This closes its N member contexts." and
  accepts it (swarm.R20). Tests: `TestSwarmStopAndAccept`,
  `TestSwarmStopWording`, `TestWebSwarm`, `TestWebOfflineRefusesDaemonActions`,
  `home-render.cjs` (shots `swarm-parent`, `swarm-parent-report`).
- menubar.R216: Member page. A member's page is its task's page with the
  back link to its parent ("‹ TITLE"), the member's name and Finalizer
  tag as its title, "Member of TITLE · nickname", the member's role (the
  roster's), its harness and profile when no task row gives them, and
  its request's action (a gold Review for an owner need) with the request;
  Stop task stays there. A needs card of a member names the member and the swarm.
  Tests: `TestWebSwarm`, `home-render.cjs` (shot `swarm-member`).
- menubar.R217: Now strip. After "N working": a `sep` divider, the
  done pile (three 9 × 12 cards, the top one filled) and "M done today",
  the sum of the counted sources' `doneToday` (this Mac's status; a
  paired Mac's view as `MachinePresentation.doneToday`); then, only from
  a current good read of Usage's tokens (not a failed one, not while a
  newer read runs), a divider and "X tokens", the Tokens card's today
  figure. Opening the popover asks for the tokens on every tab, so Home
  has them. Gaps and the side padding are 4 px, so the strip fits 380 px
  with large figures and a Mac it does not count (25 working, 123 done
  today, 123.4M tokens and the offline icon); beyond that only the
  tokens figure is cut, the chevron stays. No roll.
  Tests: `TestMachineDoneToday`, `TestWebSwarm`, `home-render.cjs` (the
  strip's words, contrast and fit).
- menubar.R218: Swarm motion, with menubar.R212's kit and
  owner: the members' new tasks are dealt from the caller's logo to
  their hand cards (Packet pop, 90 ms apart, at most six in one render);
  the finalizer's card turns face up on the report (120 + 140 ms, a
  failure then drops); the hand reorders by a glide. At each render
  that shows Home the page keeps each swarm of this Mac, whether it was
  finished (ended with its report, or accepted; the owner status keeps
  such a row while a member executor is listed) and the boxes and faces
  of its hand cards (at most six, in the list's content), settled:
  measured before any deal, turn or glide of that render starts, with
  no effect's class or transform. A later render first decides whether it shows Home (live, the
  first at the popover's open, or back from a page); then each kept
  finished swarm that is gone flies from those boxes to the strip's
  done pile (at most six cards in one render) in one of three ways
  picked at random once per render, every card of it the same: direct (280 ms ease-in, 60 ms apart), stack (the cards
  gather on the card nearest the pile,
  140 ms ease-out and 20 ms more per card, one card lifts 2 px; then the
  stack flies, 180 ms ease-in) or arc (300 ms, 50 ms apart, even
  sideways on a parabola 16 px above the higher of its ends, from −24°
  upright); each ends on the pile at .8, fading in its last 15 %, and
  the pile gives once (180 ms) as the last card lands; it needs no node or container of
  the last view, so a swarm in a directory or the Lobby gathers too,
  and an outgoing row, when there is one, slides out as its last card
  leaves (the stack: as it flies). A flying card is the hand's own drawing in its size and ends in the size of the pile's cards. A row last seen not finished slides out as any row. No gather
  on a read of this Mac that is not evidence (menubar.R222: fresh and
  `complete`); such a render still updates what the page keeps, so the
  row is not gathered later. A paired Mac's rows only slide out.
  No new data field.
  Every box is measured before the first effect; a
  new render or a close ends them all: a turn's later stage starts only
  in the render that started it (the card keeps its new face). Under
  Reduce Motion each is a 120 ms fade (a gathered card fades where it
  was). Tests: `home-render.cjs` (four
  cards land on their slots, six of 32 travel, the turn; on real
  ledgers' statuses: members dealt from a Lobby caller, a newer model or
  a close ends a turn, the accepted row gathers live, at the open and
  back from a page in a worktree, a directory and the Lobby, not on a
  stale or cut read nor at the next current read, two rows fly
  six cards with one give, fades under Reduce Motion; each gather way by
  a counted, varying `Math.random` and captured in the update's own
  browser turn: one pick per gather, every card the same, every card
  ends on the pile, one give as the last lands; under Reduce Motion the
  120 ms fade where the card was and no give).

## Code map

- `internal/menubar/web/index.html`: `swarmCards`, `swarmHand`, `holdBurning`,
  `swarmReason`, `swarmRow`, `memberRow`, `rosterList`, `swarmPage`,
  `needAction`, `memberWord`, `callerSwarms`, `swarmMembers`, `looseSwarms`,
  `executorsOf`, `nowStrip`, `homeMotion`, `swarmFinished`,
  `goneSwarms`, `gatherSwarms` and `MOTION.gather`.
- `internal/ownerview/home.go`: `swarmRows`,
  `swarmParents`, `TaskRow.Swarm`; `presentation.go`:
  `WorkspacePresentation.SwarmRows`, member executors' needs;
  `internal/menubar/model.go`: `MachinePresentation.DoneToday`; `controller.go`,
  `bridge.go`: `accept` and the swarm's `task-stop`.

## Tests

`make test PKGS='./internal/ownerview ./internal/menubar' RUN='TestSwarm|TestWebSwarm|TestMachineDoneToday'`;
`make test PKGS=./internal/service RUN=TestOwnerSwarmStatuses` (with
`OWNER_SWARMS_FIXTURE=$PWD/internal/ownerview/testdata/owner-swarms.json`
and `GATE_FRESH=1` it rewrites the real statuses);
`make menubar-shots` (through bin/heavyslot) for the browser checks and
the shots.
