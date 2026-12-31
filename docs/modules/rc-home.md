# Remote control: Home in the iOS app

## Purpose

The iOS side of decision "2026-11-03 — Home with branch cards"; what its rows
say and do is in rc-home-rows.md, the task page in rc-task-page.md. The app
decodes the
Mac's shaped view (menubar-home.md) and renders it; it computes no row
facts itself.

## Rules

- rc.R181: `task.read` answers the task's Now lines (`now`, status.R32)
  and the handle of its executor (`executor`, service.PageFacts; absent for a
  swarm's parent) besides its view; a cancel's answer has neither, and no
  `now` decodes to an empty list. Tests: `TestChannelCalls`,
  `HomeDecoding` (CuejackKit).
- rc.R182: A workspace's `card` (menubar.R111-R113) decodes with defaults
  for absent fields; a view without cards still shows its agents as rows.
  Tests: `HomeDecoding`, `HomeDecoding.branchCardAndNow`.
- rc.R183: The first tab is Home. Each machine's projects show once, the
  machine named on the project header; a project is one card: its
  session rows, its directory swarms, a row per task of each branch, then the
  closed line (rc.R445). A session row's logo carries its executors' planets (rc.R64,
  rc.R87) as status only: the logo takes no tap and opens no tree; the
  row opens its conversation. The orbit spans the machine's projects: an
  executor in another project (a directory workspace outside every
  repository is in its orchestrator's project, status.R38, unless its
  tasks have several originators or one without a row) still orbits
  its orchestrator. An executor with a branch card shows only
  as card rows; one without a card (a local directory workspace,
  menubar.R111) is a plain row under its orchestrator, in the
  orchestrator's project; one that orbits no row is its own row in its
  project unless it has a card (`SessionRow.home`). A branch's name is on the row of its first
  task, over that task's line; its other tasks follow, and its swarms stand
  under the name. A branch with no row shows its newest task and opens it. A
  row leads with its task card (rc.R384), in the column of the logos, and
  opens the task page, or what the task waits for (rc.R185). Rows carry no plan (this replaces rc.R156, rc.R157). The app runs
  the clock from the rows' timestamps (`HomeClock`: the menu bar's words
  and 10-minute silence) under a per-minute timeline.
  Tests: `HomeDecoding`, `HomeClockTests`, `homeRowsKeepTheOrbit`,
  `homeRowsOrbitAcrossProjects`;
  simulator captures.
- rc.R357: A branch's first line is the menu bar's (menubar.R193, R194):
  the name first (`title`), then the status group: "N tasks"
  (`cardCount`), the newest three tasks as small cards (9 by 12 pt; none for a
  single task, whose card leads the row), the round, then the row's time, each
  kept whole: how long a request waits (gold for the owner's), else the
  liveness of the branch's work, else the age of a task that does not work. A
  branch at work with a sign in the last minute has no "now": its step says it. All of it is on
  the name's line, so a row's height does not depend on its name: where the room
  is short "N tasks" goes first, then the name is cut at its end. Only at an
  accessibility text size the group goes under the name, between its whole parts
  (`FlowRow`), and a row's nickname, line and chip stand under each other. The count is the Mac's `tasks`; the cards are the
  chain's last three links, each with the Mac's own `card` (rc.R384). VoiceOver reads
  `cardChainWords`, with the count. Tests: `cardNameCountAndRest`, `HomeTests.testALongNameKeepsItsRow`; simulator captures `home-cards-dark`,
  `home-cards-cjk-dark`.
- rc.R358: A card at rest (`dim`, menubar.R195) shows its name in the
  muted ink and the medium weight and its small cards at half opacity; text
  never takes opacity. Tests: `cardNameCountAndRest`; simulator capture
  `home-cards-dark`.
- rc.R185: A row decides nothing, and has
  no button on Home: while its task waits for a request that the Mac's read has,
  a tap on the row opens that request (`Router.open`), a question's sheet over
  the page, any other request's item in Need you, outlined once
  (`TaskNeed.item`: nothing carries an option). So does a request that the
  caller answers. The menu of the held row has "Open the task". A gold name says
  that the owner must act. The task's page and its swarm's keep the button
  (`NeedAction`), by the same way. Tests: `cardRowNeverDecidesAnApproval`
  (CuejackKit); `DoorsTests.testARowOpensItsQuestion`,
  `NeedYouFoldTests`; simulator captures.
- rc.R367: A row that waits says the request's own line after the nickname, as
  each row does, cut to one line; the whole request is in Need you, where the
  decision is made after it was read (rc.R377). The block with three lines of the
  request under a row, its Review button and the gold wash went on 2026-12-24.
  Tests: `cardRowNeverDecidesAnApproval` (CuejackKit); `NeedYouFoldTests`.
- rc.R377: The phone sends a one-time decision only after it read the
  approval's request and its card showed it (`RequestRead.decidable`,
  enforced in `AppStore.decide`, the one path of every surface). The
  approval card (Need you, a conversation) reads `approval.read` of that
  approval: one bounded read when the card shows and when the connection
  is made or replaced, Retry after a failure. It shows the read's
  verbatim `request` in full: the bytes of that member as the Mac wrote
  them (`JSONText.member`, no decode into values), laid out one member
  per line, with a string's line feeds and tabs as themselves
  (`JSONText.readable`), in the monospaced face in a block that scrolls.
  Every control and format character (Unicode Cc and Cf: direction
  controls, zero-width characters) and the line and paragraph separators
  show as their JSON escape, as in the menu bar's `ReviewText`: no
  character is invisible or reorders the text, the escape names the same
  character, and a backslash of the request stays the two characters
  JSON writes for it. Every other byte is unchanged. A tool call's content (a patch body) is part of
  it. The request is open at once, in a box of at most 260 pt
  that scrolls (`RequestBox`); until its end was seen, a round button in the
  box goes there. An option is enabled only when the end of that text was on the
  screen (`requestShown`: the last line of this text lay in the visible part of
  the box and of the page, clear of the bars, as iOS says it
  (`onScrollVisibilityChange`), with the tab chosen, no sheet, no More on Mac popover, and in a
  conversation no image viewer, table view or Stop task dialog over it
  (`PageCover`, `ChatTests.testNothingUnderACoverCountsAsSeen`), and the app
  active; a short request at once; another or a later text starts from not
  shown), the read is of the same approval and
  pending, and the read offers the option with the same id and kind. Nothing is
  enabled for: a read not answered or failed; another approval's answer;
  an answer with no request, the host's mark of a request it did not
  keep or an empty one; a request whose text is over the bound of
  rc.R378 ("too large to show here. Decide on the Mac."); an ended
  approval. Reads are kept only for
  approvals that still wait, also when the answer comes. `approval.read`'s answer is unchanged.
  Tests: `AppBoundary.decisionOnlyAfterTheRequestWasReadAndShown`,
  `requestTextIsTheMacsBytes`,
  `requestTextShowsHiddenCharactersAsEscapes`,
  `ContractTests.nativeChannel` (CuejackKit),
  `aReadOfAnApprovalThatLeftIsNotKept`;
  `RequestTests.testALongRequestIsReadToItsEnd`,
  `testALateRequestAboveThePageIsNotShown`, `testATextAboveThePageOrBehindASheetIsNotShown`,
  `testAnotherTextStartsAsNotShown`, `testAPopoverCoversTheRequest`.
- rc.R378: The request's text is prepared within bounds. The phone reads only the answer's envelope (rc.R379); the
  executor's JSON is never decoded into nested values. `JSONText` walks
  the text in one pass with no recursion.
  The bound, 256 KiB, is on the UTF-8 bytes of the text as shown, and
  the pass stops there: a request that does not fit is not shown in part
  and enables no decision. Nesting is laid out on lines down to 24
  levels; anything deeper stays on its line as written, so depth grows
  neither the text nor the stack. Tests:
  `requestTextIsBoundedInSizeAndDepth`, `ContractTests.nativeChannel`,
  `ReadTests.taskApprovalQuestionItem` (the review's 4.5 KB nested case;
  a request 200,000 levels deep; a bound on the produced text).
- rc.R379: Every approval answer on the phone has one reader,
  `ApprovalEnvelope`: the card's read, a decision's
  receipt, the record read again after a lost answer, and the relay
  watch (`OwnerClient.approvalAnswer`). It walks the body's top-level
  members once, with no recursion and no parse of the whole body, and
  decodes only metadata: each a JSON string of at most 16 KiB as written
  (else absent), `relayed`, and the options when they are a flat list of
  at most 64 KiB. The request stays text, for the card. `Approval` has
  no decoder. So a request that nests deeply and still fits the card
  cannot make a recorded decision read as unconfirmed. Tests:
  `RecordedAnswerTests.deepRequestAnswersAreRead` (600 arrays in
  2.4 KB through OwnerClient and OneShot, and a 16-level control),
  `envelopeReadsBoundedMetadataOnly`.
- rc.R368: The one-time decision of an approval has one word pair on
  every surface that decides, "Allow once" and "Reject"
  (`ApprovalOption.oneTimeWord`): Need you, its
  card from a notification and a conversation's card. Its allow is the
  view's one primary button, the `brand` fill (rc.R385). Gold means
  "needs you" and takes the owner there (Review, Answer, the badge); it
  never means agreement. "Deny" and "Approve" stay for a new
  connection (rc.R99). The menu bar: menubar.R198. Tests:
  `cardRowNeverDecidesAnApproval`; simulator captures.
- rc.R369: A failure is rose with a cross (`Ink.fail`): the verdict NOGO (its chip and chain dot), a failed outcome
  of the Agents bar (rc.R292), a failed
  or errored step, a refused or failed write ("Not saved", a refused
  pairing, a failed table or hide action) and a failed read. A
  connection's trouble ("not reachable", "did not answer", "No answer
  from the Mac", not paired, another build, stale) and limits near
  their end are caution amber (`Ink.caution`), never gold. Gold
  (`Ink.needs`) is push.R1's owner needs only: the eyebrows and wash
  of Need you, Home's banner edge and the name of a row that waits, the badges,
  Review, Answer, Resolve of an owner need on a page. A request the caller answers, a report's questions
  and an open ask are not gold. Destructive controls (Stop task,
  Remove) are a danger outline with `fail` text and no icon. No view
  writes a color out: every color is a role token of Theme.swift.
  Tests: `FailureColorTests.noErrorLineTakesGoldOrTheBrand`,
  `colorsAreRoleTokens` (they read the app's sources); simulator
  captures.
- rc.R186: The status stream's cursor, and a view's `revision`, is the
  delivery cursor (status.R32): a new now line or activity minute (a
  thought's too) reaches an open subscription with no ledger change, and a
  sub at the current cursor gets no body. Tests:
  `TestHomeActivityReachesStatusStream`, `TestThoughtLivenessResubscription`.

- rc.R189: A Home row decodes `lineAt`, optional (a row that is no open
  ask has none). `HomeClock.line` renders the row line with its age ("Asked 12m
  ago", "Asked just now") on the app's minute timer: on the card row, in the
  task page's branch chain and under the task page's title (menubar.R120).
  `HomeClock.chainLine` adds a link's row line when the row's kind is
  `waits`, never from the link's dot. The app computes nothing else about
  an ask. Tests: `HomeClockTests.askLineAges`, `HomeClockTests.chainLineFollowsTheRow`
  (CuejackKit).
- rc.R224: A Home row decodes `nickname`, optional: the nickname of the
  task's executor (menubar.R136), absent from an older Mac and for a row
  whose agent is not an executor. A row reads "Nickname · status"
  for example "Saiph · Entry 2: the prompt hook…", in the row's one type
  style; a row without a nickname shows the status alone. The status is
  the row's line with its age (rc.R189). `HomeClock.rowText` gives the
  two parts; the app reads the nickname from its field only. VoiceOver
  reads the same text. Test: `HomeClockTests.rowSaysNicknameThenStatus`
  (CuejackKit); simulator capture (1-sessions).
- rc.R225: The nickname part of a card row is never cut: the view gives
  it its full width, and only the status part is cut with an ellipsis
  (the verdict chip follows it). The row shows no role and no elapsed
  time; the task page shows them (rc.R184). Tests:
  `HomeClockTests.longRowKeepsTheNicknameWhole` (the parts; no test
  measures the layout), simulator capture.
- rc.R428: A pull on Home and on Need you makes every paired Mac connect and
  read its status again (`AppStore.readAll`), whatever Home's filter. The
  spinner ends when each read answered or failed. A Mac that did neither
  within 15 s ends it too, and is in a gap from then on, with the marks of any
  other gap (`ReadGap`); a failed read is one already. The kept list stays. In
  the background it reads nothing. Tests: `aPullEndsWithItsReads`,
  `aPullDuringAPull` (no test
  makes the gesture).
- rc.R429: The owner feels one haptic for each decision, at the root
  (`AppStore.feel`, `sensoryFeedback`), and that one place asks whether the
  press got its answer on its screen: nothing is felt when the press's fence no
  longer holds (the screen or the connection ended). Success: the Mac's answer
  to this very press recorded it (`RecordedChoice.confirmed`; a prompt
  "answered"). Error: a refusal, no answer, a record that was only read again,
  also with the same choice, a choice of another device or of the terminal that
  came first, and an outcome the app does not know. Decisions are an approval,
  a question's answer or decline, a prompt's answer, a new connection and a
  swarm's Accept. A sent message, a Stop and a relay to the agent are no
  decisions. Tests: `aDecisionIsFeltOnce`,
  `aRecordReadAgainIsNotFeltAsSuccess`, `aPressOfALeftScreenIsNotFelt` (the
  connection's and Accept's calls have none; the simulator has no motor).
- rc.R190: The app has no notification-mode control; there is no mode
  (task.R152). Nothing in the app reads `notificationMode`.

## Code map

the phone app's Models.swift (`BranchCard`,
`ChainLink`, `TaskRow`, `TaskView.now`), `HomeClock.swift` (`rowText`,
`RequestRead`), `JSONText.swift`;
the phone app's HomeView.swift
(`HomeProject`, `BranchRows`, `Pill`,
`NeedAction`), `NeedYouView.swift` (`RequestBox`), `AppStore.swift` (`readAll`, `feel`).
