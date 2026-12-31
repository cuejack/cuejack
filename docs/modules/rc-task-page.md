# Remote control: the task page in the iOS app

## Purpose

The page of one task, the ways to it and from it, and an executor's
conversation as it is read from there. Home is in
rc-home.md, a swarm's page in rc-swarm.md, the conversation in
rc-conversation.md.

## Rules

- rc.R184: The task page (`TaskRoute`): title, role · model · elapsed ·
  machine, project/branch; Now with times; the branch chain with verdict
  chips (rc.R424); its conversation (rc.R425); the plan only when recorded, collapsed; a link to the report
  row ("Report", rc.R371); what the task waits for (menubar.R249) with who
  decides it, its button and, beside a report, its own small card
  (`NeedLine`); "Message NAME" opens the conversation of the session NAME that delegated
  the task (an executor takes no owner input, inputs.R14), absent when that
  session is not a row; Stop task (rc.R370) cancels at the attempt and
  generation read (rc.R9, rc.R426). How the task stands has one source, the list
  (`StatusView.value(task:)`: its member, its row, else its chain link): the
  title's card and rim, the result's word, the need and its button, the chain,
  and whether Stop is offered (`TaskCard.open`). The page's own read gives the
  text (report, Now, plan) and the fence of a write, and never changes that
  state: when it is late or fails, the text is old and the state is the list's;
  when it says that the task is over and the list does not yet, the list is
  read at once (`AppStore.readNow`). Only when the list does not have the task
  does that read give the state, whole (`TaskPageModel.value`); after the list
  drops it, its last value stays until a read sent since then answers. The
  page reads again when the list says that the task changed. As TaskScreen, whose
  heading follows the same rule, it attaches the machine's connection
  whenever it is made or replaced, and reads again back in the
  foreground, under TaskPageModel's lifetime fences. Accepted: a report that
  lands in the milliseconds between two reads of one page answer gives one
  mixed answer until the next read. Tests:
  `TaskReportBoundary.theListSaysHowATaskStands`,
  `CardsTests.taskValuesAreOneEverywhere`; simulator captures
  (`task-page-reported-*`); source review (no UI test drives a connection
  change).
- rc.R365: The task page shows at once the last view this phone read of
  the task (2026-11-26): `TaskPageModel` keeps each view it
  reads in the phone's cache (`DiskCache.task`: at most 20 per machine
  and 256 KB each, deleted with the machine) and opens with the opener's
  view, else the kept one. Such a view is display only (`fresh` false):
  under "Now" a small spinner and "Updating…" mark the whole older
  view, with or without Now lines (a plan only too, `TaskNow.mark`), its Now card and its plan are dimmed,
  every line shows its own time (the newest is never "now",
  `TaskNow.clock`). The page's own
  read makes it fresh. With no view to show, Now is its heading and the
  spinner while the read waits; a failed read shows its reason and makes the
  view an older one until a read succeeds, also while it is read again. Tests:
  `TaskReportBoundary.pageShowsTheKeptViewUntilItsRead`,
  `TaskReportBoundary.planOnlyKeptViewIsMarkedUntilItsRead`,
  `TaskPageMarkTests`, `TaskPageWords.olderViewIsNeverNow`,
  `TaskPageMarkTests.olderViewIsMarkedWhateverItHolds` (AppModelTests);
  simulator captures.
- rc.R370: A task's stop is "Stop task" on the task page and in the
  executor's conversation, and asks first (one
  form, rc.R426, with `TaskAsk`'s words: "Stop this
  task?", "It does not start again by itself.", "Stop task", "Keep it
  running"). A turn's Stop (rc.R17) still asks nothing. The menu bar:
  menubar.R200. Tests: `TaskPageWords.stopTaskWords`,
  `DoorsTests.testStopSurvivesAnotherReadOfItsAttempt`.
- rc.R424: Each task of a branch is a way to its page. In the branch list of a
  task's and a swarm's page (`BranchSection`) each row but the page's own opens
  its task; on Home a branch card with no row and no swarm opens its newest
  task, over its whole face. A task that the list has as a swarm opens the
  swarm's page, any other the task page (`TaskLink`): one route type each, on
  the Home tab's stack, so each page goes back to the one before. The page of a
  task that the Mac no longer has keeps the branch's title and says the Mac's
  reason. A chain holds the Mac's newest tasks only; the older ones have no way
  on the phone. Tests: `DoorsTests.testARestingBranchOpensItsTasks`.
- rc.R425: "Conversation" on the task page and on the report page
  (`ConversationRowLink`) opens the view-only page of the agent that works or
  worked on it, the one that rows without a card open; its first row is the brief. Whose it is comes from the Mac's typed evidence
  (`StatusView.worker`): the list's row, member or agent of the task, else, for
  an ended task, the `executor` of the page's read. Without one (a swarm's
  parent, or no answer yet) the row is absent; also for a row that opens
  nothing, and on a report page that this same conversation opened. A conversation whose lines the retention deleted says so itself.
  The conversation of an executor that is on no list is titled by its task.
  Tests: `TaskReportBoundary.theWorkerOfATask`, `TestChannelCalls`,
  `DoorsTests.testATaskPageOpensConversations`,
  `DoorsTests.testAReportOpensTheConversation`,
  `ChatTests.testADelegationLeadsToTheAgentsConversation`.
- rc.R426: An act on a task (Stop task, Stop swarm, Accept) has one form
  (`confirms`): the dialog's value is a `TaskAsk`, which holds the act, its
  words and its target (`TaskTarget`: connection, task, attempt and
  generation), and the press sends that target and looks nothing up. A dialog
  opens only on this page's own finished read (`TaskPageModel.target`): none on
  a kept or an opener's view, while a read waits, or after one failed; Stop
  shows only on a finished read and is inactive while a newer one is out. What
  is read while the dialog is open changes nothing in it: the Mac judges the
  target (rc.R9, rc.R394), so another read of the same attempt does not stop
  the act, and an attempt that the task left is refused, "The task moved on.",
  with nothing changed. The phone itself refuses only what the Mac cannot say:
  a pairing that ended (`TaskAsk.lost`). The conversation's Stop task is the
  same, from a fresh conversation (`ConversationModel.target`). A read that
  answers for another task is a failed read. Message is a way, not an act;
  Answer and Review read their own record before a write (rc.R377). The other
  confirmations hold what they show too: Revoke its grant, a table's Remove
  its person; Close, Leave and Forget act on their page's one table or machine
  by its id or pairing. Tests: `TaskReportBoundary.onlyAFinishedReadCanAct`,
  `cancelAfterConversationClosedIsNotPublished`,
  `DoorsTests.testStopSurvivesAnotherReadOfItsAttempt`, `testTheMacRefusesAnOvertakenStop`,
  `testAKeptPageOffersNoStop` (no UI test opens a swarm's or a conversation's
  dialog).
- rc.R427: An executor's conversation says what was asked first and nothing
  twice, by typed items (service.R45). A folded prompt that carries the brief
  is labelled "Brief" and shows the brief's start; another prompt is "Prompt
  from Cuejack". Opened, each shows its whole text and, last, its task's id to
  select and copy: the page's one id. The report of the very attempt that the
  card at the thread's end shows is left out while that card shows
  (`ConversationRows.once`); any other report, also an equal one, stays whole
  at its place, a long one folded, with the bytes left out (`EarlierReport`).
  Each plan has the task page's form (`PlanFold`) without a count: the timeline
  keeps at most 50 steps and not how many there were. Tests:
  `theCardsReportIsSaidOnce`, `executorUserItemsAreNotTheBrief` (CuejackKit),
  those of service.R45; simulator captures `4-executor`, `9-report-card`.

## Code map

the phone app's HomeView.swift (`TaskPageScreen`, `TaskLink`,
`BranchSection`, `confirms`), `TaskScreen.swift` (`TaskPageLife`, `FoldedSummary`, `PlanFold`),
`TaskReport.swift` (`TaskPageModel`, `TaskTarget`, `TaskAsk`, `ReportCard`, `TaskNow`),
`DiskCache.swift` (`task`); `DoorsProbe.swift`;
`internal/rc/channel.go` (`task.read`).
