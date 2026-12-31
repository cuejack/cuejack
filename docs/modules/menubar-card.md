# Menu bar task card: its value and its drawing

## Purpose

A task is one card on every end (decision "2026-12-22 —
One card on every end"). Go decides once what the card shows; each place only
draws it. The rows that carry it are menubar-home.md's and menubar-swarm.md's,
the island's own drawing menubar-island-card.md's.

## Rules

- menubar.R235: One value per card. `cardOf` decides a task's card
  (`TaskCard`) from the typed facts of one read (`cardFacts`: the ledger's
  state and reason, whom it waits for, its report and verdict, its last
  activity): `face` (the drawing), `state` (how it moves and which words stand
  beside it), `harness` and `name` (the logo or the initial), `finalizer` (the
  rim), `urgency` (0 first), `label` (VoiceOver: "HARNESS task, WORDS") and,
  on a result, `result`: the word beside the card (GO, NOGO, else Succeeded or
  Failed), from which every place takes its words, its chip (`verdictChip`)
  and its sign. `open`: the task has not ended. A card at work also has `silent`: the time 10 minutes after
  its last activity, and the face, urgency and label from then on, so a
  client's clock turns it with no new read. The page infers nothing. A task
  waits by one request, the service's one selection (`Status.TaskWaits`,
  service.R137): the card's face and words, the row's line and button and the
  page take its kind, its id and who decides it, never the ledger's reason or
  another request of the task. A request that waits stands before a result: a
  task that reported and still asks has the request's card, gold for the owner
  and blue for its caller, and its `result` stays beside it. Blue is only for
  a request that its caller can answer. When the read does not say who decides
  (its request is past the bounded list), the card is at rest and its words
  claim nobody: "needs an approval", "asks a question". A NOGO is "verdict
  NOGO", never "failed"; a task that failed with a NOGO is the NOGO; a report
  without a verdict is "reported". The value is on each row (`card`; a swarm
  member's row has none, its member has it), on each chain link (`linkCard`:
  an open task runs, waits or is queued, as its own card says; a swarm's runs
  while a member works; one that left no result is ended, a canceled one is
  canceled, a failed one failed) and on each swarm member (`MemberPresentation`: the finalizer's
  result is the published one with the swarm's `verdict` (status.R44), also
  when its own task has no row, and a failure when the swarm failed without a
  report; another member that ended has none of its own). A hand and a folded
  project are those cards by `urgency`. The plays' cards take their result
  from the same function (`MotionCard.ResultFace`), in the island (its words
  and counts too) and in the strip. Tests: `TestCardOfFacts`,
  `TestCardNeedPastTheRequestPage`, `TestOwnerNeedOfAWorkingTask`,
  `TestRowIsOfOneRequest`, `TestLinkCards`, `TestWordsAgreeWithTheirCards`,
  `TestPublishedSwarmCards`, `TestPlayCardsShareTheResult`,
  `TestStripNogoStaysInItsCard`, `TestHomeRowStates`.
- menubar.R249: What a task gave (its card's `result`) and what it still waits
  for are two facts, and Go gives both together on every place that shows a
  task: a row, a swarm member and a page have `card` and beside it `need`
  (`TaskNeed`, `needOf`; absent when it waits for nobody). A need has the
  request's own card, who decides it (`for`: owner, caller or unknown), its
  kind and id, its words (`word` "Approval", `asks` "needs approval", `line`
  what it asks) and `action`, the word of its button; a request that the read
  does not have has no id and no button. A member has its need itself, so a
  cut status that kept the request and lost the task's row keeps the button.
  The popover and the phone draw this value and join nothing. A result that is
  no verdict has its word beside the card only when a need is there. Work
  that no host can resolve (`TaskWait.close`, service.R137) has the need
  "Delivery unknown" with the button Show and `command`, what the owner runs to
  end it; no place offers Resolve for it. Resolve in the popover is accepted by
  the fact that offers it: the task's current attempt is uncertain, also after
  its report, at the generation that the page showed. Accepted: a request past
  the first 100 open ones has no card; the overflow warning stands.
  Tests: `TestHomeNeedsYouAgreesWithFollowUp` (the resolution, to the ledger),
  `TestTaskValuesAreOneEverywhere` (each state by each decider, on a row, a
  member, a cut status and a page; the popover and the phone read its cells),
  `CardsTests.taskValuesAreOneEverywhere`.
- menubar.R236: An open page draws one read, its own detail
  (`TaskPage.decide`; `PageOf` gives the phone's task read the same
  value): its card, its state word, a parent's `swarm` with its
  members' cards, `link` (its own link in the chain) and its actions. The list
  gives only its place, its names and the other tasks, so the list and the
  page can differ until the next read of both. What the page needs beside the
  task is in the detail (`page`, swarm.R27). A page with a report shows the
  report's card; what the task still waits for is `need`, its own line with
  its card and its action. The silent time counts from the detail's typed last
  activity. A failed read of the detail (`unread`) keeps the page: it says
  "Not read · page of HH:MM" with Retry (`readAt`), and offers none of Stop,
  Resolve, Accept, Review and Answer, as also when the status could not be
  read; the next good read clears it. On a page no button leads to the page
  itself: Review and Answer go to the request's card on Home, a form
  question's too (menubar.R237). Accepted: when more than 100 approvals wait
  at once, the status's list is cut, and Review of one past it shows Home
  without its card. A read that a click made the poll skip has not failed.
  Tests: `TestTaskPageCard`, `TestPageKeepsItsLastReadWhenOneFails`,
  `TestPublishedSwarmCards`, `TestHomeNeedsYouAgreesWithFollowUp`,
  `TestWebSwarm`.
- menubar.R233: One card (decision "2026-12-22 — One card on every end"). Every
  number and colour of the card is in
  `appkit/card_table.go`; the island's `drawCard` draws from it, and the
  popover's cards are SVG paths generated from it into `index.html`
  (`cardArt`: five sizes, each with its faces, and a finalizer's own under
  `FACE*`; their state colors as the tokens
  `card-*`: roles of the chosen theme (menubar.R267), one fixed set in light). `cardSVG` only sets
  them as attributes and adds the logo; the page has no other drawing of a
  task. The phone's card faces are Swift
  paths from the same shapes (rc.R404). After a change of the table,
  `CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit
  RUN=CardsAreTheTables` writes the page and the phone's files again; `make
  check` runs the same tests and fails when one is stale. The marks of a need (!, ?, …) are in the table too, for the
  popover's and the terminal's cards. From 16 wide a card at work, silent or at
  rest has paper's frame and corner stars in its edge's color, further in
  (`edgedInset`), clear of the edge and the logo; they stand still, the edge
  alone breathes. A hand (a swarm's, a folded project's)
  lays its cards over each other, the most urgent first, equals in roster
  order, then "+N". A folded project shows its four most urgent cards before
  its count of branches: its rows' and its swarms' members' but the canceled
  and the ended; its VoiceOver words count its tasks and needs; the minute
  clock draws it again. In its line
  the names of the project and the machine shrink and are cut; the hand,
  "+N" and the count of branches stay whole. Tests:
  `TestPopoverCardsAreTheTables`, `TestPhoneCardsAreTheTables`,
  `TestPopoverCardsLookLikeDrawCard`, `TestEdgedCardsHaveTheFrame`,
  `TestWebSwarm` (faces, order, the rim), `home-render.cjs` (a folded
  project's cards, its row's height; long Latin and wide names in every row).

## Code map

- `internal/ownerview/card.go`: `TaskCard`, `cardFacts`, `cardOf`, `taskCard`,
  `linkCard`, `memberCard`, `presentSwarm`, `PageCards`, `PageOf`,
  `TaskNeed`, `needOf`, `memberWait`,
  `ResultFace`.
- `internal/menubar/controller.go`: `TaskPage.decide`.
- `internal/menubar/web/index.html`: `cardSVG`, `cardNow`, `stateCard`,
  `taskCard`, `linkCard`, `cardHand`, `foldedHand`, `pageHead`, `pageStill`,
  `pageUnread`, `needWord`, `needAction`, `verdictChip`.
- `internal/menubar/appkit/card_table.go`: the numbers (menubar-island-card.md).

## Tests

`make test PKGS='./internal/ownerview ./internal/menubar' RUN='Card|TestWebSwarm'`; `make menubar-shots`
(through bin/heavyslot) for the browser checks.
