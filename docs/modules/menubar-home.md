# Menu bar: Home and branch cards

## Purpose

Home (decision "2026-11-03 — Home with branch cards") in the menu bar. The Go
presentation (`homeCard`) computes each card from the status's facts on read;
the menu bar page and the iOS app (rc-home.md)
only render it. These rules replace the plan on rows (R98, R99), the
per-workspace disclosure of R17 and the folder-name merge of R43.

## Rules

- menubar.R111: The list tab is Home. Each selected machine's projects
  (status repositories with rows outside Lobby) show apart, this Mac first;
  the project header names the project and, once, the machine (a paired
  machine's source tag), counts its branch cards and folds the project
  (page memory only). Sessions are rows of their project, after the place
  label when it differs from the project name; each worktree, and each
  directory workspace with tasks, is a branch card (`WorkspacePresentation.card`);
  a scratch directory outside every repository shows in its orchestrator's
  project, named by its directory (status.R38).
  An executor in a card workspace shows only as card rows. A directory
  workspace in the main checkout that owns a card keeps it: the main-row
  fold (R17, R50) takes only those without one. Rows carry no plan. Lobby, Connected agents and one Tables row (R118) follow.
  Tests: `TestHomeBranchCard`, `TestHomeDirectoryCardSurvivesMainFold`,
  `TestPresentationDirectoryWorkspaceInMainCheckout`,
  `TestWebWorkspaceTreeDisclosure`, `TestWebMergedMachines`,
  `TestWebMachineSections`, `home-render.cjs`,
  `PlanDecoding.additivePlanData`.
- menubar.R112: A card's chain (the task page's list; the card's top shows
  its newest three, menubar.R193) has one dot per task of the workspace in
  delegation order (status.R33): `no` for a report with verdict NOGO, `ok`
  for another report, `run` for working or pending, `wait` for submitted,
  `off` for ended without a report; a link whose task's state is
  canceled also carries `canceled`, the burn's evidence (menubar.R222). The first task of each round carries
  `R<n>` (round = verdicts before it + 1, counting the verdicts of the
  tasks a cut chain leaves out, status.R33's `chainVerdicts`). The card's round is the status's
  `rounds`, one more while a task runs or waits after the last verdict;
  none before the first verdict. Tests: `TestHomeBranchCard`,
  `TestHomeTruncatedRound`, `TestHomeChainCanceled`.
- menubar.R113: Only tasks that run, wait or need the owner are rows: working,
  starting, queued, approval, question, no report, uncertain, and completed
  not accepted. A finished task is a dot only. A row has its executor's
  harness logo and "Nickname · status" (menubar.R136): no role and no elapsed
  time, which the task page shows (menubar.R116). A row needs the owner
  (its `need`, menubar.R249) exactly when the service's selection says so
  (`Status.TaskWaits`, service.R137), as its card does; a task that reported
  says what still waits, the owner's or its caller's ("Needs approval",
  "Asks a question", "Status unknown", "Delivery unknown"), with its result's chip and the button
  of its request; an agent of the menu bar list with such a task needs the
  owner too. Each row carries its `card` (menubar.R235). The card's top shows
  as a badge the count of owner needs of its rows and of its swarms' rosters, each
  once, also of a member whose row the status left out, else a silent working
  row's liveness, else the newest one's. Times are timestamps (`clock` live,
  age or seconds with `clockAt`; `startedAt`; a link's `at`): the page (and
  the app, rc.R183) turns them into `now`, `4m`, `silent Nm` (from the time
  that its card's `silent` gives) on each render and once a minute while Home
  shows, so the clock needs no snapshot. Tests: `TestHomeRowStates`,
  `TestHomeBranchCard`, `TestWebRestyledRows`,
  `TestHomeNeedsYouAgreesWithFollowUp`.
- menubar.R114: Row lines are facts: a working row's status `now` line
  (status.R32), else the fixed word "Working": a tool title and its
  arguments stay in detail views; a workspace wait names its holder's role ("Starts when worker
  reports"; status.R31); starting says "Starting the session"; an
  approval its detail or summary with Review (menubar.R203); a question its summary with Answer; reported not accepted
  "Report ready" with the verdict chip; uncertain "Status unknown" with
  Resolve, also beside a report; queued messages add "a message waits for the next turn".
  Tests: `TestHomeRowStates`, `TestHomeNoToolTitleFallback`.
- menubar.R115: Labels come from owner configuration: a row's role is its
  context's profile, else its harness; no built-in worker or reviewer
  word. Test: `TestHomeRowStates`.
- menubar.R116: A row opens the task page, which stands alone: title, role
  · model · elapsed · machine, project/branch; Now (the newest three
  message lines with times, `GET /v1/tasks/{id}/now`, service.R126); the
  branch chain as a list with round labels and verdict chips; the plan
  only when one was recorded, collapsed; the report; owner resolution;
  Stop task (menubar.R200) while the task is open. No Message: the menu bar has no composer
  and an executor takes no owner input (inputs.R14).
  Tests: `TestSelectedDetailRefreshesEveryPoll`, `home-render.cjs`.
- menubar.R117: Stop (`task-stop`, the page's generation) reads the task
  again, refuses an ended task or another generation, and cancels its
  current attempt only after the owner's yes (menubar.R255).
  Test: `TestOwnerActionsUseCurrentRouteEvidence`.
- menubar.R118: Tables is one row: "No open table" or the count, with New
  and Join. Tests: `TestWebTablesSection`, `home-render.cjs`.

- menubar.R120: An open ask (`askedAt`, service.R130) is the wait of a row
  that works or waits (`waits`, line "Asked", `lineAt` and an `age` clock
  from `askedAt`, no elapsed time); a row that needs the owner (approval,
  question, owner resolution) or a report keeps its row. `lineAt` is
  generic: a client shows "LINE Nm ago" ("just now" under a minute) on its
  own clock, on the card row, in the task page's branch chain and under the
  task page's title. A chain link adds its card row's line when that row's
  kind is `waits` (`chainLine`); the link's dot keeps its own meaning (an
  asker stays `run`) and is never read to decide the line. Tests:
  `TestHomeRowStates`, `TestHomeAskKeepsOwnerWaits`, `TestTaskPageChainShowsAsks`,
  `TestWebWorkspaceTreeDisclosure` (workspace-tree.test.cjs).
- menubar.R136: A row of an executor's task carries the executor's
  nickname (roster.R49) as its own field `nickname`, made from the
  executor's handle (`task.Nickname`), never read back from the shown
  name's text. The row's text is "Nickname · status", for example "Saiph ·
  Entry 2: the prompt hook…": the nickname first, in the text font and
  never cut; the status line is cut after it with an ellipsis, inside
  the popover's width. A fix round shows the same nickname. A row whose
  agent is not an executor (a peer task under its assignee) shows the
  status alone. The row model keeps `role` and `startedAt` for the task
  page and the app. Display only (roster.R52); the presentation is the
  owner's own, on this Mac and on the phone through RC. The iOS card row
  shows it too (rc.R224, rc.R225). Tests: `TestHomeRowNickname`
  (review-regressions.cjs `row-nickname`); `home-render.cjs` checks a
  9-letter nickname with a long status in a real browser at 380 px.

- menubar.R193: A card's top keeps its name whole first (decision
  "2026-11-20 — Branch cards count their tasks"): after the name, "N
  tasks" when the workspace has more tasks than three, then its newest
  three as small cards (menubar.R233, each its link's value, menubar.R235; a single
  task has none, its row has its card, unless it failed or got NOGO and has no row), the round, then the liveness or the badge. Go sends
  `tasks` (the chain and `chainMore`); the page takes the chain's last three
  links, and the chain stays whole for the task page
  (menubar.R116). The count, cards, round and liveness or badge are one
  status group: where it does not fit beside the name, it goes to a
  second line, so it never cuts the name. The chain's
  label reads "36 tasks. Last 3: reported, verdict GO, working." Tests:
  `TestHomeCardCountsTasks`, `TestHomeFixture`, `home-render.cjs`,
  `HomeClockTests.cardNameCountAndRest` (a 19-character CJK title with a
  silent row at 380 px).
- menubar.R194: A card's title is Go's `title`, unique among the
  project's cards: a label no other card has stays, and is reserved; the
  cards of a shared label, in creation order (`seq`), take their
  workspace name when no other card has it as its title (task.R49 keeps
  live names apart), else the label with " · 2", " · 3"… the first
  number free (a number, which no client's time format
  folds together). The tooltip keeps the branch and path; status.R38's
  label is unchanged. Tests: `TestHomeCardTitleOnClash`,
  `TestHomeFixture`, `home-render.cjs`,
  `HomeClockTests.cardNameCountAndRest`.
- menubar.R195: A card is at rest (`dim`) when its workspace's status
  says `atRest` (status.R40: read from every task and agent before any
  chain or byte cut), it has no row, and it is not a kept
  worktree. It
  is drawn as a dimmed agent row
  (menubar.R26): muted name in the regular weight and faded cards, never
  opacity on text, its name at 4.5:1 or more; a task that starts ends it.
  Tests: `TestHomeCardAtRest`, `TestHomeFixture`, `home-render.cjs`.

- menubar.R198: The one-time decision of an approval has one word pair
  on the needs-you card, "Allow once" and "Reject" (`oneTimeWord`, by
  the option's kind; the phone: rc.R368); any
  other option keeps the name its harness gave it. Each choice but Reject
  once asks with the whole request (menubar.R255). Test:
  `TestWebApprovalReview`.
- menubar.R203: A card row never decides an approval. It offers only Review, which sends nothing
  and shows that approval as a needs-you card (its line and every
  option) when the list has none of it; its options are
  the one path to a decision (menubar.R198). The card leaves with its approval. Test:
  `TestWebApprovalReview`.
- menubar.R199: A failure is the `fail` token (rose; menubar.R207), which
  has a dark and a light value: the NOGO chip with its
  cross, and the Failed part of the Agents outcome bar (menubar.R172).
  Amber (`caution`) warns only; gold (`needs`) is an owner need only. The page's error line (`#error`) is
  `fail` too. Test: `TestWebApprovalReview`.
- menubar.R200: The task page's stop is named "Stop task", as on the
  phone (rc.R370); its question is menubar.R117's. Tests:
  `TestWebApprovalReview`, `home-render.cjs`.
- menubar.R201: A Lobby with no session draws no section (rc.R372). Test: `TestWebApprovalReview`.
- menubar.R204: After Review the approval's card is in the list's
  viewport and has the focus (an outline), whether the list had the card
  or Review added it, and wherever the list was scrolled: the page
  scrolls to the card after its render restored the old offset. Review stays local; an option's question stays.
  Review finds its row in one lookup over the workspace's card rows and
  its swarm members' rows (`swarmRows`, also in a workspace with no card).
  A click on the island's ear (menubar.R252) takes the same way (`ring`) to the
  first need that Go counts; a paired Mac's is its line, and that Mac shows
  also when the filter hid it; a question shows its form. The card's top comes to
  the top of the list; a refresh keeps the ring and scrolls nothing, and the ring
  goes when Go no longer counts the need. Home is then what the owner chose last:
  a task page or a kept result that Go has or still reads does not show. Its
  dismissal waits for the action under way, goes again when refused and goes
  before the tokens; a page that the owner opens ends that.
  Tests: `TestWebApprovalReview`; `home-render.cjs` in a 380 by 620 page
  scrolled to its end (`make menubar-shots`; shot `review`; the ear's in
  `questions-render.cjs`), `TestDismissalWaitsForALatePage`, and a
  member's quiet and gold Review in a full roster.

## Code map

- `internal/ownerview/home.go`: `homeCard`, `taskRow` and their facts.
- `internal/menubar/controller.go`: `TaskPage`, `readDetail`, `task-stop`.
- `internal/menubar/web/index.html`: `home`, `projectSection`,
  `branchCard`, `taskRow`, `taskPage`.
- `internal/menubar/web/home-render.cjs`: screenshots from
  `TestHomeFixture` (`CUEJACK_HOME_FIXTURE=DIR`).
