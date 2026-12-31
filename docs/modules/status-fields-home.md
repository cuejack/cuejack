# Status snapshot: Home facts

## Purpose

The optional, additive fields of the status snapshot that the Home
pages read: a task's verdict, wait and now line, the delivery cursor, a
workspace's chain of tasks and rounds, and whether a workspace is at
rest. Part of the status module; its purpose, other rules and code map
are in status.md and status-fields.md.

## Rules

- status.R31: A task carries facts for Home, optional and additive:
  `verdict` (its current attempt's report's verdict); `wait`, from ledger
  facts: `workspace` (submitted and held by its workspace, task.R70, with
  `waitKind` queue, report, turn or background and `waitOn` the holding
  task), `queued` (other submitted), `starting` (working, its attempt's
  intent not yet acknowledged), `approval`, `question`, else `input`
  when messages wait for its next turn while it does not work; `queued`
  counts those messages. Tests: `TestStatusWaitsVerdictsAndChain`,
  `TestStatusNowLine`.
- status.R32: A working or input-required task carries `now`, outside the
  revision like its activity line: the first non-blank line of the newest
  agent message of its current attempt's retained timeline (a continued
  part never counts), else a neutral label of its newest tool call's ACP
  kind (`display.ToolActivity`), never the call's title or input. The
  owner read `TaskNow` (service.R126) gives the first lines of the newest
  three messages, newest first, else that label. One query for all
  tasks (`task.Store.StatusNow`). `DeliveryCursor` is what an owner
  view's stream compares: the revision, plus a hash of each working or
  input-required task's now line (if any) and the minute of its latest
  activity of any kind (a thought too: the row's clock source, though
  never a now line). A read with `Delivery` waits on it, so a new line is delivered
  within the 5 s rebuild, activity alone at most once a minute per task;
  the revision itself still leaves them out (status.R6).
  Tests: `TestStatusNowLine`, `TestChannelCalls`,
  `TestHomeActivityReachesStatusStream`,
  `TestDeliveryCursorCoversThoughtLiveness`, `TestThoughtLivenessResubscription`.
- status.R33: A worktree or directory workspace carries `chain`: its
  tasks in delegation order (the newest `task.ChainLimit`, `chainMore`
  counting the others), each with its id, context, profile, title, state,
  reason, accepted, `reported` and the report's `verdict`; and `rounds`,
  every report (task.R33) with a verdict of a task there (the branches view's count,
  service.R42, for all originators); and `chainVerdicts`, the verdicts of
  the tasks `chainMore` leaves out, so retained round labels stay
  absolute. Each task's report is its public one, the selection the
  branches view uses (a swarm parent's published report), and a parent's
  `accepted` and open count follow its publication's own acceptance. A
  swarm counts once, by its parent: its members' contexts
  are in no link, `chainMore`, `chainVerdicts`, `rounds` or open count,
  before and after their closure. Two queries for all workspaces
  (`task.Store.StatusChains`).
  Tests: `TestStatusChainCountsTheSwarmOnce`, `TestStatusWaitsVerdictsAndChain`,
  `TestStatusChainCarriesCutVerdicts`,
  `TestCanceledReviewLateGOIsNoRound`, `TestHomeTruncatedRound`.
- status.R39: Removed (2026-11-20): `createdAt` on a
  workspace; cards of one name are told apart by a number (menubar.R194).
- status.R40: A worktree or directory workspace carries `atRest`: it has
  tasks (a canceled one counts as any other), none of all its tasks is open (the ledger's count over every
  task, not the retained chain: a state that is not terminal, or
  with a public report, a failed one too, not accepted in an open context,
  status.R33), and each agent placed in it is
  idle, gone or stopped. It is read before any cut, so a bounded view
  (status.R35) keeps it (menubar.R195). Tests:
  `TestStatusAtRestCountsEveryTask`, `TestCanceledWorkspaceIsFinished`,
  `TestUnacceptedReportKeepsTheCard`, `TestHomeCardAtRest`,
  `TestStatusChainCountsTheSwarmOnce`.
- status.R49: A worktree or directory workspace carries `finished`, the handle
  of the session that holds it with no open task of its own: the holder of its
  newest such open context, by the predicate of `task.Store.CountIdleWorkspaces` (service.R235)
  in one query for all workspaces (`IdleHolders`), without git. It is
  `unlisted` when that holder has no session row (a session that ended, a one-off
  originator, an executor): the work is finished all the same, and nobody else
  would close it. A session that comes back has its handle here again. When the
  query fails it is left out for all, and the rest of the status is whole. It says neither that the workspace is at rest
  (status.R40) nor that it can close (service.R237). Tests: `TestFinishedWorkspaces`,
  `TestCanceledWorkspaceIsFinished`, `TestStatusWithoutFinished`,
  `TestIdleWorkspacesReadTasksByContext`.

- status.R44: A swarm's parent, which has no agent, is its own row:
  the workspace that holds its members' executors (the finalizer's first)
  carries `swarms`, optional and additive, each with the parent's
  `taskId`, `contextId`, `title` (else its brief's first line), `state`,
  `reason`, `accepted` (its publication's acceptance), `verdict` (the
  published report's, its finalizer's), `caller` (the
  handle of the session row here that started it, else left out),
  `createdAt`, `updatedAt` and its roster (swarm.R24). The members stay
  the executors' rows with their tasks (status.R4, swarm.R5): agent
  counts and the orbit count real executors; an end hides them as rows. A swarm
  none of whose executors is shown is left out; a live one (open, or a
  publication with a report not accepted) is
  counted as a task whose agent is not shown (status.R43). The members'
  steps stay out of the revision, as the agents' (status.R6). The menu
  bar's and the phone's workspace presentation embeds the status
  workspace, so both ends get the rows as they are. Tests:
  `TestStatusSwarmRowAndSessionRoster`, `TestPresentationCarriesSwarms`,
  `TestStatusChainCountsTheSwarmOnce` (the verdict).
- status.R45: A bounded reader (status.R35) keeps a swarm row while one
  of its members' executors stays, and counts each row it leaves out in
  `notShown.swarms`; ShortTitles cuts a row's title as a task's. A kept
  row keeps with it, for each member it names as waiting for the owner,
  that member's executor row and its owner-resolution task, so the needs
  the phone builds from the kept tasks name every owner wait the kept
  rows show (measured at the phone's bound, 15 swarms of 32 members all
  waiting for resolution: 10 rows kept in 959,470 of 1,048,565 bytes,
  as the wire encodes them). Tests: `TestStatusSwarmFitsWithItsMembers`,
  `TestSwarmRowsFitTheFederationView`,
  `TestPhoneSwarmRowKeepsItsResolutions`,
  `TestPhoneSwarmRowsAtTheMessageBound`.
- status.R46: A snapshot carries `doneToday`, optional and additive (left
  out at 0): the work done since this daemon's local midnight (the
  owner's local day, as Usage's days): each task whose current report
  was accepted since then, and each swarm once, by its parent, when its
  publication succeeded or was accepted since then; a member's own task
  never counts. It is in the revision: an acceptance moves
  the mark, and the day's change shows at the next rebuild (at most 5 s).
  Today's tokens are the usage view's `today` (usage.R41), which both
  ends already read. The count reads only the reports accepted since
  then (`results_accepted`) and each one's task by its id, never every
  task: median 0.31 ms before and 0.030 ms after on a synthetic ledger of
  550 tasks, 3.57 ms and 0.031 ms on 5,000 (20 accepted today in each;
  CHANGELOG 2026-12-19). Tests: `TestDoneSinceReadsAcceptedReports`,
  `TestStatusDoneToday`, `TestDoneSinceCountsTheSwarmOnce`,
  `TestStatusDoneTodayEndsAtMidnight`.
- status.R48: `endedApprovals` (optional, additive) says how approvals that
  left `approvals` ended: `approvalId`, `taskId`, and how each stands in the
  digest's own words, from the same function (`approvalStands`): `choice`,
  `by`, `end`. A cancel is no answer, and a policy's answer is nobody's.
  `tool` is the kind of its tool call, as in `approvals`.
  `caller` is the handle of the agent that holds its task now (also of each row
  of `approvals`), `decider` of the agent that decided it, recorded with the
  decision; each is left out when no row of this status is that agent. The
  ledger keeps the event at which an approval stopped waiting (`ended`): a
  host's later word on a decision is no end, also on one from before the ledger
  had this, which has none. The list is the newest 64 by it, cut by its index
  before anything is joined, and it is read in one snapshot with `approvals`
  (`StatusApprovals`): no approval is in both. Known: an option whose id is
  literally "cancelled" reads as a cancel once its host confirms it; no harness
  offers one. With 100,000 ends the plan is a search of
  that index and 64 rows by key, 1.6 ms. A bounded hint for a reader that
  compares two reads, not a history. Outside the revision (an end already
  changes `approvals`); a cut read (status.R35) leaves it out. A machine's
  `reads` counts its answers, outside the revision too, so a reader knows a
  new answer from one it has seen. Tests: `TestEndedApprovals`,
  `TestEndedApprovalsReadIsBounded`, `TestApprovalEndsStep`,
  `TestStatusApprovalsAreOneSnapshot`, `TestLateReceiptIsNoEnd`,
  `TestStatusSaysHowAnApprovalEnded`, `TestStatusNamesTheHolderAndTheDecider`,
  `TestDigestReadRequestEnd`.

## Code map

The code is in the files of status.md.
