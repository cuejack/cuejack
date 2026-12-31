# Menu bar

## Purpose

The macOS owner interface is a second process of the same pure-Go binary:
`cuejack menubar`. It owns no ledger and no daemon setting; its one file of
its own is the dark theme (menubar.R268). The daemon stays
headless. AppKit owns the main thread; the approved 380 × 720 popover uses
embedded HTML/CSS/vanilla JS with system fonts (the headings' one is embedded, menubar.R283) and system light/dark appearance.
Linux exposes an explicit unavailable error and keeps the CLI.

The view of a status that the phone shows too is `internal/ownerview`; it and
`internal/rc` do not reach `internal/menubar` (testenv.R60).

See [Popover presentation](menubar-presentation.md) for list typography,
labels, usage text and headless visual proof.

See [Action and state forms](menubar-forms.md) for the rules.

## Rules

Rules for the native process (R5, R7, R8, R10, R11) are in menubar-native.md.
The Tables section (R51-R53) is in menubar-tables.md.
A form question's card (R237-R239) is in menubar-questions.md.
The sheet that asks the owner before an action (R253-R257) is in menubar-sheet.md.
Connected agents (R56-R58) are in menubar-connections.md.
The first start (R271-R281) is in menubar-first-start.md.
Owner sync and Rename in Settings (R68-R71) are in menubar-sync.md.
Token usage on the Usage tab (R140-R157, R161-R166) is in menubar-usage.md
and menubar-usage-refresh.md;
the Agents card and page (R167-R176, R178) are in menubar-delegated.md.
The look (R207-R211) is in menubar-look.md, the task card's value and drawing (R233, R235, R236) in menubar-card.md, Home's motion (R212, R222-R224) in menubar-home-motion.md, the status item's motion (R219-R221) in menubar-motion.md, its island (R226, R228) in menubar-island.md, where and when a play shows (R227, R232) in menubar-island-buffer.md, a play of one card (R231) in menubar-island-one.md, the island card (R230) in menubar-island-card.md, the play log (R229) in menubar-playlog.md.

- menubar.R1: Read through `local.Client` on the owner Unix socket only.
  Shape actual Status repositories, workspaces, agents, approvals, questions
  and usage. Preserve the wire snapshot; shared `display.TaskState` supplies
  queued, working, pending, delivered and signed. Selected task identity
  remains stable; each poll rereads its current state, activity and report.
  Status icons are idle,
  working and needs-you, with owner needs taking precedence. Snapshot gaps
  remain visible. Tests: `TestShapeOwnerOnlyAndDisplayWords`.
- menubar.R2: Needs-you contains only approvals no live agent can answer
  once (push.R1), questions only the owner can answer and owner resolution.
  A form question's card is menubar-questions.md's. An approval shows its
  summary and its detail (host.R39). Review an approval's full
  request before the chosen option, not just its summary. URL acceptance
  shows the URL, opens it after confirmation and then records the answer.
  Resolution rereads the task and checks the explicitly supplied generation;
  evidence and confirm-stopped are the owner's input. Oversized review text
  refuses and directs the owner to the CLI. All writes use the owner socket.
  Review strings visibly escape control/format characters; a URL is parsed
  and shown on its own trusted line, independent of the question message.
  Tests: `TestApprovalCardStaysAfterClockBack`,
  `TestOwnerActionsUseCurrentRouteEvidence`,
  `TestURLReviewShowsControlsAndParsedURL`, `TestSelectedDetailRefreshesEveryPoll`,
  `TestWebApprovalNeedShowsDetail`.
- menubar.R3: Decode one bounded JSON string from the main page frame (at
  most 6 × 16 KiB + 1 KiB, room for a copy action's text of at most
  16 KiB with every character escaped; each other argument has its own
  smaller bound). Reject unknown actions, fields, wrong types,
  action-inappropriate arguments, invalid IDs and missing generation,
  revision or evidence before any effect. Accept page actions only while
  the popover is open. The page's press is the owner interaction; an
  action that loses or opens something asks first (menubar.R255). Notification
  permission is requested only by the explicit Enable handler while open,
  rechecked on the event thread. Besides Quit, three actions do not go through
  the worker: `copy`, which writes its text to the general pasteboard
  (menubar.R19), `sheet-answer` and `ready` (menubar.R254). No arbitrary shell action, TCP listener,
  remote page, framework, external font or network fetch. CSP blocks
  network, frames and form submission; data is inserted with
  textContent, never HTML. Tests: `TestBridgeValidation`,
  `TestSwitchesActAtOnceAndClosedActionsDoNot`,
  `TestQueuedPermissionRechecksOpen`, `TestWebMarkAndNoMarkupInsertion`.
- menubar.R4: Notify only owner needs, failed tasks, unaccepted completed
  results with confirmed absent originators, a reachable daemon becoming
  unreachable, and fresh usage reaching 90% and 100% with a known reset
  identity. Liveness is aggregated per actual originator binding,
  keeping joined:<handle>; live wins over gone, and unknown is never
  absence. Stale, errored, reset or unidentified windows never alert. At
  a start (launch, login or crash restart) the first successful snapshot
  is a quiet baseline: current items and usage thresholds count as seen;
  a failed one is not. A restart never repeats a notification and may
  skip an event from while the menu bar was not running. Item IDs
  deduplicate in process memory; a poll coalesces into one notification.
  Observations while the popover is open count as seen and never notify
  later. Visibility is sampled when the observation is applied, so a
  close during a poll still notifies its unseen items. No normal start or
  completion notifications. Tests: `TestPolicyDedupCoalescingAndOpen`,
  `TestPolicyResultsAndWindows`, `TestRestartBaselinesCurrentItemsAndUsage`,
  `TestFailedSnapshotDoesNotEstablishNotificationBaseline`,
  `TestPollLivenessAggregatesActualBindings`,
  `TestWorkerCloseDuringPollNotifiesUnseenApproval`.
- menubar.R287: The lists behind the notifications (tasks, pull originators,
  agents) are read again only when the status has another run, count of the
  ledger's commits (`commits`, task.R268) or revision than at their last complete
  read, after a failed status or list read or a poll that a click cut, and each minute for what only time
  changes: a waiter that falls silent is told up to a minute later. The count is
  read before the status, so a commit during a poll makes the next one read. Between,
  the policy observes each status with the last lists. Test: `TestListsAreReadForAnotherStatus`.
- menubar.R137: The owner's needs are the shared selection
  `attention.Needs` (push.R1), the one the phone's pushes use, so the
  menu bar and the phone cannot disagree about what needs the owner. The
  notification policy tells each approval, question and resolution of it
  once as "Your call · KIND" and each connection as menubar.R56 says; a
  question that was escalated is told like a URL question. A session's
  prompt is in the selection for the phone only: its own terminal and
  row show it, and the menu bar does not notify it. Every other need has
  a card, counts in the header and sets the needs-you icon, a form question
  as an approval does. Test: `TestNeedsAreTheSharedSelection`.
- menubar.R6: Service install asks with the exact binary, state, effects and
  command (menubar.R255) and runs the CLI's preflight and supervisor code
  only after yes, including when the daemon is down. Start and restart run it
  at once. Tests use a fake plan, fake effects and recording UI.
  Test: `TestInstallAsksAndStartActsAtOnce`.
- menubar.R9: Status updates preserve resolution evidence, confirm-stopped,
  workspace form visibility and path, focus, selection and scroll. Drafts
  are keyed by task identity independently of changing task data. A delivered
  detail removes the obsolete resolution form while retaining its drafts.
  Test: `TestWebDraftsFocusAndCheckedSurvivePolls` runs the actual embedded
  script in a synthetic Node.js DOM, without WebKit (skipped if Node is absent).

- menubar.R12: The header and workspace agent counts include only
  `working`, `idle` and `waiting-on-user`. Unknown states, `unverifiable`
  included, do not move a row out of its workspace or Lobby placement
  (menubar.R96-R97). An unverifiable row has a warning, a session's only while
  something waits for it (menubar.R262), and exposes its reason on request; no
  diagnostic prose sits in the list.
  Workspaces with no live agents omit their count.
  Task display words are unchanged. An attached `session` is hidden only
  when it is `unverifiable`, has the typed `dormant` fact, no waiting message,
  no need and no
  non-final task it originated, holds or executes (`openTasks`, which
  covers work outside the bounded task list, or a non-final task in the
  row). Completed (also unaccepted), failed, canceled and rejected tasks
  are final. A dormant session with open work stays visible in its existing
  placement. No reason text decides visibility. A loaded session returns at
  the next poll. The status snapshot stays intact. Tests:
  `TestShapeCountsOnlyKnownLiveAgents`,
  `TestWebDraftsFocusAndCheckedSurvivePolls`,
  `TestWebIdleSessionsSharePresentation`, `TestPresentationDormantSessions`,
  `TestWebDormantSessions` (actual embedded script).
- menubar.R13: Replaced by menubar.R263 (2026-12-23): Hide with Undo, no
  question.
- menubar.R49: A status or health read that times out (`local.ErrSlow`,
  local.R26) is a slow daemon, not a stopped one: the daemon stays online
  and no "The daemon stopped" notification comes. Only a refused connection
  or a missing socket is offline. After a failed status read the fresh
  health read decides online/offline; a timeout never proves absence.
  Reading (when it shows, menubar.R121) and failed reads retain the last
  list, show a header spinner, unknown count and Retry (menubar.R101). A
  failure shows its typed words under the tabs (menubar.R134); no error
  text of a read, raw health error or retry suffix appears. The next poll is
  in 5 s. Tests: `TestSlowDaemonIsNotOffline`, `TestListReadKeepsSnapshot`,
  `TestListReadingPublishesBeforeIO`.
- menubar.R66: Settings has the row "Keep activity of closed work"
  (no sub-line) with a choice of 7, 30, 90 or
  365 days or Forever; the current value is selected (30 when unset), and
  a value set elsewhere, such as 14 by the CLI, is shown as one more
  choice. A pick sends `keep-activity` with `days` (0 for Forever, at
  most 3650) and the settings revision; the controller patches
  `activityRetentionDays` (local.R58). A pick that deletes more (fewer
  days than now, or any days after Forever) asks first: the question says
  when older activity goes and that it does not come back.
  Tests: `TestKeepActivityAction`, `TestWebKeepActivity`.
- menubar.R67: The task page draws a retention cut's statement
  (service.R81), the first activity line of a task with
  `deletedActivity`, as a line: the first row of "Activity · last N",
  wrapped, where N counts the executor's lines only; alone, under
  "Activity", without a click. Tests: `TestWebKeepActivity`,
  `render.cjs` (make menubar-shots).
- menubar.R128: A failed settings read keeps the last good settings and
  their revision (`settingsRead` stays as it was); only a good read sets
  `settingsRead`. Zero values never stand in for unread settings.
  Test: `TestFailedSettingsReadKeepsLastGoodSettings`.
- menubar.R129: Without a good settings read (`settingsRead` false) or
  online daemon, every setting control in Settings (the switches and the
  "Keep activity" choice) is disabled, so a click sends nothing and no
  patch carries revision 0. The daemon refuses a stale revision anyway
  (compare-and-set, 409, local.R7). Test:
  `TestFailedSettingsReadKeepsLastGoodSettings`.
- menubar.R197: An action's busy state (the spinner, the disabled
  controls) and its admission (no second action) last until its
  follow-up poll's list is published, which shows the action's effect;
  a failed action has no follow-up poll and ends them once its error is
  published. Every worker exit, a cancelled publish too, ends them. Each
  update carries its busy state, which the page shows; a click and the
  popover's opening show the worker's. A click that waits behind a
  running poll runs after that poll's current read or page: the poll
  checks before each outbound read and each page (status, service
  manager, settings, machines, grants, devices, each task and
  originator page, agents, setup, each detail read, tokens, limits) and,
  from the first check that finds the click, starts none. A skipped part
  keeps its last view and its "not read" mark (menubar.R134); a poll
  with any skipped part makes no item observation and sends no item
  notification; a real status failure keeps its bounded health read. The
  action's own poll reads them all. So the wait is at most one read's
  bound. Tests: `TestActionBusyLastsUntilItsPoll`,
  `TestWaitingClickSkipsTheRestOfThePoll`,
  `TestWaitingClickStopsEachReadAndNotification`,
  `TestActionAdmissionEndsWithItsPublishedList`,
  `TestWorkerExitEndsActionBusy`,
  `TestWorkerKeepsUIResponsiveDuringBlockedIO`.

## Code map

- `internal/ownerview/shape.go`: `Shape`, the owner's view of a status with
  its needs, for the popover, the island and the phone's server.
- `internal/menubar/model.go`: the popover's `Model` around that view, its
  icon and paired machines.
- `internal/menubar/notifications.go`: pure Go notification policy.
- `internal/menubar/bridge.go`: bounded typed message validation.
- `internal/menubar/controller.go`: owner reads and actions, fakeable UI/service effects.
- `internal/menubar/worker.go`: serialized I/O and main-thread UI queue.
- `internal/menubar/liveness.go`, `review.go`: binding aggregation and safe reviews.
- `internal/menubar/instance_*.go`: single-instance admission and install handoff.
- `internal/menubar/web.go`, `web/index.html`: embedded popover.
- `internal/menubar/appkit/run_*.go`: native boundary and platform error.
- `internal/menubar/appkit/icons.go`: state/appearance resource selection.
- `internal/menubar/appkit/startup_darwin.go`: framework/class preflight and guarded resources.
- `internal/menubar/appkit/abi_darwin.go`: length-aware strings and foreign blocks.
- `internal/cli/menubar.go`: composition and reuse of service commands.
- `scripts/build-app.sh`: app packaging; the CLI links to its binary.
