# Service: task and context views

## Purpose

What the task, context and approval views carry: attempts and their reports,
the activity lines, provider and options, request sizes and the wait for a
missing report. Part of the service module (service.md).

## Rules

- service.R14: The task view lists every attempt with its own structured report
  (outcome, summary, branch, commits, checks, questions, late), so an earlier
  attempt's late report is readable in full without changing the task's state or
  current report. The task's own report shows once, on the task, not again on
  its attempt. A refused owner resolution shows on its attempt. An agent's
  read adds, in full, the first approval and question that wait for it. Tests: `TestAttemptReportsAreReadable`, `TestQuestionTools`.
- service.R30: A task waiting with reason `no-report` whose current attempt is
  idle carries `reasonDetail` (the facts of the idle event that made it
  no-report, `task.IdleText`: the end of its wait, task.R81, or the prompt
  end's detail, task.R58, or the plain end, and what a message can do,
  task.R247) and
  `activityAfterIdle: {count, latestAt}` once activity came after the idle
  turn end; the task view (MCP `task`, `task show`) and the open tasks of
  `agent show` both have them. Test: `TestIdleWithBackgroundJobAndLaterActivity`.
- service.R22: The task view's activity is the last 20 timeline lines (parts
  folded, service.R21) by default, 1 to 200 per call, and it shows the context's adjustment once there
  is one or settings are known: revision, the revision last answered and last
  applied, the settings in effect and those unverified, and a failed revision's
  error with `blocking` (new turns wait until a new adjust replaces it).
  Tests: `TestTimelineBounds`, `TestAdjustRefusedAtApplyTime`.
- service.R25: Task (while not terminal) and context views and watch
  statuses carry `hostUnreachable` (executor.R10): the reason, with `since`
  on views; on a watch a change is a status delta.
  Test: `TestHostUnreachableIsVisible`.
- service.R27: `approvals` lists each request's size (`requestBytes`), never
  its body, so a page of 100 stays small; `approval` returns one request
  verbatim (at most 1 MiB, host.R8). The ledger has every body from the
  journal (journal.R1), so `hello` never carries one. Test:
  `TestManyLargeApprovalsFlow`.
- service.R29: Task and context views carry `provider` and `options`
  (task.R71): `requested` (the task's own call; a context's, its first),
  `ran` (the settings the task's latest accepted turn ran with, from its
  attempt: `effective`, `unverified`, `sources`; every attempt view has
  its `settings`; `ranUnreadable` when that recorded value cannot be
  decoded, which leaves the rest of the task readable, task.R246), and `context`, the context's settings now: `resolved`
  (the snapshot with the adjustment on top) and `sources` at once;
  `effective` and `unverified` together from the session's latest report
  (its latest accepted turn, else its first setup, task.R57), never from
  the request; the first setup's `sideEffects` while the settings in
  effect are still its own; a failed setup's `unmet` and `error`.
  `highPermission` is the session's mode now: it governs the task's turns
  that have not ended. A one-line form (`OptionsLine`: requested, ran,
  then the context's settings where they differ) goes on watch statuses
  and MCP task lines. Tests: `TestProviderDelegateRequestedThenEffective`,
  `TestProviderOptionsValidatedInTwoStages`, `TestContinuationKeepsAdjustedOptions`,
  `TestContextOptionsTrackTheLatestReport`.

- service.R60: The task view lists the task's sends (messages.R25):
  `sends`, the newest 20, oldest first, each with `messageId`,
  `attemptId`, `to`, `sibling` (a sibling's handle; else the
  originator's), `text` as one line within the timeline's line limit
  (`host.OneLine`, 160 bytes), `state` (the delivery state of its message
  now) and `at` (when the import bound it); `sendCount` counts them all.
  Both are left out for a task with none. They stay after the task ends.
  Test: `TestWatcherSendsListedUnderTheTask`.

- service.R96: Task reads carry optional `latestPlan` with full bounded
  entries, source binding and semantic revision (task.R113-R119). CLI task
  show labels a terminal task's plan as last reported, an empty plan as
  no steps and an invalid first plan as unavailable; MCP task exposes the
  same data. Content is untrusted display text. Tests:
  `TestPlanHumanViewsOnly`, `TestPlanTaskShow`, `TestPlanTaskTool`.
- service.R97: Plans use the existing task-data access checks. They create
  no notice, push, model delivery or attention flag. Test:
  `TestPlanHumanViewsOnly`.
- service.R98: Federation task snapshots keep latestPlan within its 16 KiB
  encoded bound. The notice-plus-task bound is 208 KiB; a page is at most
  720 KiB, below the 1 MiB transport bound. Plans create no federation
  notices. Test: `TestNoticePageOfLargestItemsDecodes`.

- service.R119: TaskQuery.ExecutorIncarnation scopes an executor bridge's
  Task read. One task-store read transaction resolves the caller's context
  from that incarnation, checks its current route holder and workspace ID
  against the local task's, and reads every returned ledger fact. Reports,
  attempts, messages, sends, context settings and activity use that same
  snapshot; interleaved claims cannot mix holders or data from later owners.
  A supplied originator cannot change that scope. The existing Task path
  builds the agent view; an unknown role or incarnation is refused. The
  snapshot holds the ledger's one connection, so a requested workspace
  head (git) is read after it ends, never inside it.
  Tests: `TestExecutorTaskScope`, `TestExecutorMixedClaimScope`,
  `TestExecutorTaskDataSnapshot`, `TestExecutorTaskHeadOutsideSnapshot`.
- service.R120: Executor reads never use remote task lookup, including a
  cached remote task that names the same workspace. A missing task, another
  originator's task, another workspace or a task without the same recorded
  workspace is permission_denied with "your originator can add it to
  referenceTaskIds or forward it" and that a task on a paired Mac cannot be a
  reference, only forwarded (one text for every refusal: it does not say
  which case it is), unless the brief of the executor's
  current turn carries it as a reference (mcp.R77;
  `TestExecutorTaskReadsReferences`, `TestExecutorReferenceFollowsTheTurn`,
  `TestSwarmMemberReadsInheritedReferences`). A swarm member also reads the other
  members' tasks without a workspace (swarm.R13). Tests: `TestExecutorTaskScope`,
  `TestExecutorTaskRefusesRemote`, `TestExecutorTaskWithoutWorkspace`,
  `TestExecutorTaskOverAgentSocket`.
- service.R121: Executor reads apply to ended tasks and closed contexts.
  They return reports, messages and activity without acceptance, steering,
  pre-wake or other task changes. They omit owner-only bindings and pending
  control requests for the originator. Read scope grants no control powers.
  Test: `TestExecutorTaskScope`.

- service.R148: `Service.Usage` (`GET /v1/usage`, both sockets) is the
  token usage read (usage.R8): the owner reads every row, an agent the
  turns of the tasks its originator holds now. The originator's task view
  of a task it holds has `usage`, the same read for that task and the
  caller as its holder in one snapshot (task.R176; no groups, no remote
  count), priced (usage.R104); the owner's view (`cuejack task show
  --json`) has its per-attempt rows (usage.R7) and the same `usage`, read
  with no holder: one path for both. The attempts, their rows and the
  total are read in one ledger snapshot (the usage fold on that reader,
  task.R259), so a turn end committed meanwhile is in none of them; an executor's view (service.R119), an
  assignee's, a reference's and a remote task's have none, and a paired
  machine's read of the task it delegated here (federation) has none.
  Tests: `TestUsageScope`, `TestExecutorTaskDataSnapshot`,
  `TestTaskUsageUnderItsHolder`, `TestTurnUsageReachesTheTaskView`,
  `TestUsageBothSources`, `TestEveryTurnOfATaskCounts`,
  `TestTaskViewUsageIsOneSnapshot`.
- service.R126: `GET /v1/tasks/{id}/now` (`Service.TaskNow`, owner only;
  the agent socket answers permission_denied) reads a task's Now lines
  (status.R32) for its page; an unknown task is not_found. The local
  client's `TaskNow` and the remote control's `task.read` (rc.R181) use
  it. Tests: `TestStatusNowLine`, `TestChannelCalls`,
  `TestSelectedDetailRefreshesEveryPoll`.
- service.R130: A status task and a task view carry `askedAt`, optional
  and additive: the time of the task's oldest open ask (task.R144), left
  out when none is open. An ask and an answering message each write an
  event, so they move the snapshot mark (status.R6). Owner clients show it
  as the Home row's wait with its age (menubar.R120, rc.R189). Test:
  `TestAskDigestAndWire`.
- service.R147: Task views (`Task`, `TaskDetail`) and task notices carry
  `executor`: the nickname (roster.R49) of the executor agent of the
  task's context, made by `task.Nickname` from the handle that the ledger
  read gives as its own field (`task.Task.Executor`, `Notice.Executor`); a
  notice also carries the task's `profile`. Empty for a peer task and for
  a context without an executor agent. Display only: nothing resolves by
  it (roster.R52, messages.R2). It stays on this machine: `fitTask`
  removes it from every answer to another machine, the snapshot never has
  it, and a task that another machine runs shows none (`remoteDetail`).
  Tests: `TestTaskViewsCarryTheExecutorNickname`,
  `TestTaskOutputsCarryTheExecutorNickname`.
- service.R227: The originator's own reads of its task (`Task`) and task
  list (`Tasks`), on the agent socket, carry ages computed at the read with
  `Ago` from the ledger's recorded times and the service clock (`now`):
  `lastActivityAgo` on a working task, from the recorded time of its
  newest activity line by sequence, else its last update; it is read
  (`task.Store.ActivityTimes`, through the task's attempts and
  `activity_attempt`, task.R218) only for the working tasks a read shows
  it on, and a failed read gives no activity age; `askedAgo` beside
  `askedAt`; `approvalAgo` and `questionAgo` of the first approval and
  question that wait for it (`task.Waiting.At`; on `Task`, of the
  approval the view shows while it waits, as its own state says:
  pending, undecided, not escalated (`task.Approval.Waits`), wherever it
  stands in the waiting list). An age states elapsed time
  only, never stalled or idle, and nothing orders
  or decides by it. An owner's, an executor's, an assignee's and a paired
  machine's reads carry none, so no age crosses a machine wire, and a task
  another machine runs shows none. Tests: `TestTaskViewsCarryAges`,
  `TestExecutorTaskDataSnapshot`.

## Code map

The code is in the files of service.md.
