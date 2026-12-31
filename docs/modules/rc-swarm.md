# Remote control: the swarm and the done pile on the phone

## Purpose

The iPhone app's side of the swarm. The
Mac's view gives each workspace its swarms with their rosters (status.R44,
swarm.R24), the
members' task rows as `swarmRows` (menubar.R213) and the view's
`doneToday` (status.R46); the phone shows them and accepts a published
swarm. Task cards, the deal, the turn and the motion kit are
rc-cards.md's. Part of the rc module.

## Rules

- rc.R391: Swarm row. A swarm is one row: under its
  branch's name before the task rows; in a workspace with no branch card a row of
  its project's card after the sessions, or a card of its own after the Lobby's
  rows for a Lobby workspace (status.R38 says which). Its members are
  no rows of their own: their task rows are `swarmRows`, never card
  rows, and their executors are planets of the swarm's caller's row
  (`SessionRow.nest` with `memberCallers`, over the project and Lobby
  agents together, before they are split into display groups), counted
  there, or no row at all when the caller has no row; never a
  project or Lobby row of their own. A Lobby caller's row has its orbit
  and count as a project's (`lobbyRows`).
  Line 1: the title (wraps; opens the parent page), the hand, the age
  (`updatedAt`) and a chevron that opens the roster (kept open across
  reads). The hand is one 15 x 20 card per member, the most urgent first
  (the card's `urgency`), equals in roster order, at most six, then "+N" in
  `text3`; each lies over the one before by 2 pt with a 1 pt ring of the
  surface; the hand, its
  "+N" and the age keep their whole width, so the title wraps first; each card
  is the member's own (`SwarmMember.card`, rc.R384; menubar.R235), and it
  moves as a task's does (rc.R388, rc.R397): the finalizer's shows the
  published result, so a NOGO stands on its head. The member's
  words, its request's kind and its action are its `need`'s (menubar.R249,
  `SwarmMember.words`), also when a cut status lost its task's row. Line 2: "N members · N working" or
  "none working"; while it stops and after its end "N members". Line 3
  only when one must act or the swarm ended, the first of: an owner need
  ("Needs you · NAME needs approval" / "needs an answer" / "status
  unknown", "+N", a tap on the line opens that
  request, rc.R185; "Stopping ·
  NAME status unknown" while it stops), a request the caller decides
  ("NAME · Approval · Caller decides", `text2`), a request of an
  unknown decider ("NAME · Approval", `text2`, no decider named), a
  stall ("NAME has not reported", `caution`),
  stopping ("Stopping · NAME still running"), the report ("FINALIZER ·"
  and the card's result, GO, NOGO, Succeeded or Failed, with a check or a
  cross; a quiet Result opens the parent page), a failure without a report, "Canceled". A roster
  stays open across reads while its swarm may still show: a complete
  read of its machine (live, nothing cut) without the swarm, or the
  machine's removal, closes it. The members'
  new tasks are dealt from the caller's logo to their hand cards
  (rc.R387, at most six per read). Tests: `SwarmsTests.handIsByUrgency`,
  `memberWordsFollowTheCard`, `reasonLineOrder`,
  `membersAreTheCallersPlanets`, `realSwarmStatuses` (with the scenes
  "mixed": an owner's and a caller's approval of one member,
  "project": a caller in the swarm's own directory, and "paged": an
  approval and a question past the request page),
  `openRostersArePruned`, `TestPhoneSwarmViews`
  (the phone's views of the owner statuses of real swarm ledgers that
  menubar.R213's tests read, `swarm-views.json`); simulator captures
  `swarm-*`.
- rc.R392: Roster and member page. The open roster lists each
  member in roster order in 44 pt rows: its task card (harness logo,
  face), its name (wraps, never cut, and never widens Home; the row
  opens its member page), a Finalizer tag, its selected request
  ("Approval · LINE"), step or state word, and its age at
  the right; a tap on a row that waits opens its request (rc.R185), on the parent's
  page the row has the button instead; then "Started by CALLER" and Details (the
  parent page). Beyond eight members the roster scrolls inside
  the card. A member's page is its
  task's page (rc.R184's facts) with "Member of TITLE" (opens the
  parent page, a 44 pt target), the member's name, Finalizer, its
  nickname, provider and model in its meta line (from its task row, or,
  without one, from its executor: the member's handle listed with its
  task, the nickname only by `nameSource` nickname), its role, and its
  request as each task's page has it (rc.R184). Tests: `SwarmsTests.realSwarmStatuses`; simulator captures
  `swarm-roster`, `swarm-member`.
- rc.R393: Parent page. Its cards and words are the list's alone, one
  read; its own read gives only the report and the fences. The swarm's title, Details or Result opens
  the parent task's page: its state word (working, waiting, stopping,
  completed, failed, canceled), the title and the hand, "Swarm · N
  members · started by CALLER · age · machine", the branch path, line 3
  (its button only beyond eight members, never Result: the page is the
  result), MEMBERS with their role lines,
  the branch's chain with "This swarm" (rc.R424), REPORT · FINALIZER once the
  report exists. At the foot: "Message CALLER" (the caller's
  conversation); Stop swarm, a danger outline, only while the swarm runs
  by the list, asks "Stop all N members of TITLE?" and
  cancels the parent at the attempt and generation it read (rc.R9,
  swarm.R19); Accept, the view's one primary button, only while a report
  exists and is not accepted by the list, enabled only by a read of the parent
  that has the report and names `attemptId` and `generation` explicitly
  ("Accept waits for the task's read from the Mac." until then; the
  phone never fills in a missing or null fence, and Stop swarm needs it
  too; only a finished read of this page, rc.R426), with "Accept closes the N member contexts.", asks
  to confirm and calls `task.accept` (rc.R394); after acceptance
  "Accepted". The page reads when it opens, when the machine's
  connection is made or replaced, when the report is published, and
  back in the foreground; a report that it has before the list opens at once,
  and the list is read at once (rc.R184). Simulator captures `swarm-parent`,
  `swarm-parent-report`.
- rc.R394: An accept (`task.accept`) names the task, the attempt id and
  the generation the device read, as a cancel does (rc.R9): it accepts
  the owner's task's report (`service.AcceptAt`, the owner's role) only
  while the task is at that attempt and generation, in the acceptance's
  transaction; a swarm parent's acceptance closes its members' contexts
  (swarm.R20). A stale attempt or generation is 409 "The task moved
  on.", a missing fence or an unknown field 400, a task without a report
  409; nothing changes then. The fence is refused before dispatch
  unless the arguments name `attemptId` (a string; a swarm parent's is
  "") and `generation` exactly once each, not null: a missing, null or
  repeated field is 400. An exact repeat finds the task accepted
  and returns it, so an accept with no answer is pressed again safely.
  The phone's task read keeps `attemptId` and `generation` as optionals,
  nil when absent or null (an explicit "" and 0 are values); it sends
  an accept only with explicit values from the read the page shows.
  It takes the answer as the acceptance only when it echoes the task
  and, explicitly, the attempt id and generation it sent, and has a
  nonempty `acceptedAt`; any other answer leaves the outcome unknown. The op is
  general; the phone shows it only on a swarm's parent page.
  Tests: `TestAcceptFromPage`, `TestAcceptSwarmParentFromPage`,
  `TestDeviceIDIsNotARequestField`, `TestOpArgShapesAreRecorded`,
  `AcceptAnswerTests`, `TaskViewDecoding.fenceOnlyFromExplicitValues`.
- rc.R395: Done today. The view carries the
  snapshot's `doneToday` (status.R46), absent at 0. The field is optional
  and additive: an older phone ignores it, so the wire version stays
  (federation.R110 keeps no older builds). Home's bar has the
  done pile chip before "+" (at the large title's right until 2026-12-24): a 32 pt `well` capsule with the pile
  (three small cards of the one drawing, rc.R404, the top one paper once
  something is done) and the sum of the shown machines'
  counts, in a 44 pt target, read "N done today"; the gather's target.
  No roll. Tests: `TestPhoneViewCarriesDoneToday`,
  `SwarmsTests.doneTodayDecodes`; simulator captures.
- rc.R396: The gather. The read that ends a swarm
  decides its gather, in the same update that applies the read
  (`MachineModel.apply`): a swarm finished (accepted, or ended with its
  report) in the machine's read before and gone from a current one
  (`MotionEvidence.holds`, rc.R397: not stale, `complete`) keeps its row
  (`GatherKept`): at its index in its branch card, its project's
  directory swarms or the Lobby, drawn from that read before with its
  hand, no action, not read out. Home's first drawing of the read already
  has the row at its place; no view adds a row back. A machine's first
  read, a read that is not evidence (it is still the next read's
  baseline), a swarm last read unfinished (it slides out as any row,
  rc.R389) and a repeat of a read keep nothing; a swarm back in a read
  is live again: in that read's update its earlier gather retires (its
  live hand shows, its held cards do not fly, its old time to leave does
  nothing), and its next end is a new gather (`GatherFlow.revive`). Home records, per member of each hand it draws, the
  latest frame and face of its card in the hand's order (`GatherHands`).
  Home in front (its tab, no page over it, the app active) takes each
  kept row once (`GatherFlow`); a row kept while Home was away is taken
  on its return, and its hand shows until its cards fly. Its cards fly
  from those frames to the done pile, at most six in one gather, in one
  of three ways picked at random once per gather, every card of it the
  same (`GatherStyle`, `GatherKeys`): direct (280 ms ease-in,
  60 ms apart), stack (the cards gather on the card nearest the pile, 1 pt
  steps, 140 ms ease-out
  and 20 ms more per card, one card lifts 2 pt; then the stack flies,
  180 ms ease-in) or arc (300 ms, 50 ms apart, even sideways on a
  parabola 24 pt above the higher of its ends, from −24° upright); each
  ends on the pile at .8, fading in its last 15 %. At the launch the
  row's hand turns into the flights in one update, with no fade, and
  stays hidden; the row leaves as its last card leaves it, on that
  card's own clock (the stack: at the takeoff), once, while the page
  glides up, and a branch card clips it as it closes. A row with no card
  to fly leaves at once. The pile chip gives once, 180 ms (.92 by 63 ms,
  back by the end), when the last card lands by the gather's own clock
  (`GatherPulse`, `GatherKeys.give`), only if that gather is still the
  current one; none under Reduce Motion. A gather in place (below)
  picks nothing: its cards fade. The forced way of the captures
  (`-cuejack-gather`) holds only on the synthetic gather previews
  (lists-gather, lists-gather-return), never on Home's own reads. A
  taken gather waits (`GatherPending`) while the pile has no settled
  place on screen (as when a page goes back to Home): it flies once the
  pile is on screen, has not moved for 250 ms (monotonic clock) and,
  after Home was left, is back at the place it had then (on the way back
  the title lays it out beside "Home" for a while), to that frame; 1 s
  after Home came to the front it flies to the pile where it is, or
  gathers in place while the pile is off screen. One generation fences
  every step: a newer gather lands the flights and rows of the one
  before; leaving Home's front (its tab, a page over it, the background)
  lands the flights and their rows and drops a held gather (its rows
  wait for the return); a new filter and a Reduce Motion change land
  every taken row; a machine Home does not show keeps no row. Under
  Reduce Motion each card fades where it was, 60 ms apart, in every way,
  and the rows leave at the launch. Tests:
  `SwarmsTests.gatherKeepsWhatAReadEnds`, `gatherTakesTheLatestCards`,
  `gatherWaitsForTheSettledPile`, `gatherWayPickedOncePerGather`,
  `gatherWaysEndOnThePile`, `gatherKeepsTheRowUntilItsCardsLeave`,
  `gatherReturnShowsTheHand`, `gatherSwarmBackIsLiveAgain`,
  `gatherPileGivesOnce`,
  `gatherForcedOnlyInThePreview`, `finishedSwarms`, `realSwarmStatuses`;
  simulator videos
  `swarm-gather-direct-dark.mov`, `swarm-gather-stack-dark.mov`,
  `swarm-gather-arc-dark.mov` (`-cuejack-gather
  direct|stack|arc`), `swarm-gather-return-dark.mov`.

## Code map

- the phone app's Models.swift: `Swarm`,
  `SwarmMember`, `Workspace.swarms`, `swarmRows`, `lobby`,
  `TaskRow.swarm`, `StatusView.doneToday`, `notShown`.
- the phone app's Swarms.swift (AppModel): `SwarmReason`,
  `hand`, `reasonLine`, `countLine`,
  `finished`, `SwarmMember.words`, `memberHandles`,
  `lobbyRows`, `swarmPlaces`, `executor(of:)`, `GatherHands`,
  `GatherPending`, `GatherStyle`, `GatherKeys`, `GatherKept`,
  `GatherFlow`, `GatherPulse`.
- the phone app's SwarmViews.swift: `SwarmHand`,
  `SwarmRowView`, `SwarmReasonLine`, `SwarmRoster`, `SwarmMemberRow`,
  `SwarmCard`, `SwarmPageScreen`, `NeedLine`, `DonePileChip`.
- the phone app's Gather.swift: `GatherStage`, `GatherLayer`.
- the phone app's OwnerClient.swift,
  `OneShot.swift`: `accept`.
- `internal/rc/channel.go`: `task.accept`; `internal/rc/rc.go`:
  `View.DoneToday`; `internal/service/tasks.go`: `AcceptAt`.

## Tests

AppModelTests `SwarmsTests`;
CuejackKit `AcceptAnswerTests`;
`make test PKGS=./internal/rc RUN='TestAccept|TestPhoneViewCarriesDoneToday|TestOpArgShapesAreRecorded|TestDeviceIDIsNotARequestField|TestPhoneSwarmViews'`.
