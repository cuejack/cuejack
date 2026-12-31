# Status API

## Purpose

One owner-only snapshot of the whole machine, shaped as a tree
(repository → workspace → agent → task), with the approvals to answer
and the attention counts, and a change signal so that a client (`cuejack
status`, later an owner app) updates without polling the snapshot in a
loop. Decisions: "Worktrees are shared workspaces with names", "Display
names for task states; poker as brand flavour". The ledger reads are in `internal/task/status.go`, the
operation in `internal/service/status.go`, the route in `internal/local`
(local.R24), the display words in `internal/display`.
The change signal, the long poll and the cost of a read (R6, R7, R8)
are in status-reads.md; what a snapshot leaves out, and how it says so (R35,
R36, R37, R42, R43, R47), is in status-bounds.md.

## Rules

Rules for limits, devices and agent details (R11, R12, R13, R14, R15, R16) are in status-fields.md.

- status.R1: `GET /v1/status?closed=&since=&wait=` is owner-only: the agent
  socket answers 403 `permission_denied` (an agent never sees
  other originators' tasks). The owner sees every originator's tasks. The
  typed client call is `Client.Status`; the CLI `cuejack status` (a noun
  without verbs) prints a table and `--json` the API's shape; `--closed`
  adds closed contexts. `usage=true` adds `usage` and `refresh=true`
  reads it at once (usage.R2, R3). Tests: `TestStatusShowsTheMachine`,
  `TestAgentSocketRejectsOwnerOnlyOperations`, `TestStatusRoute`,
  `TestNounVerbCommands`.
- status.R2: A snapshot is `repositories` (each `repository`: the git
  common dir, the roster's repository key, roster.R4; "" for agents with no
  known directory), each with `workspaces` of three kinds:
  - `worktree` and `directory` (task.R75): a ledger workspace record
    neither removed nor closed (or one a shown context names):
    `workspaceId`, `name`, `path`, `branch` (a worktree's), `state`,
    `detail`, `title` (its display name, else the first task title, else
    its brief line; read apart from the bounded task window), `seq` (its
    place in creation order; it never changes and a removed worktree's is
    never reused; `TestWorkspaceSeqPersists`), and `usedBy`, the handles
    of the executors whose open contexts work in it. An executor is placed
    by its context's workspace.
  - `local`: an existing directory where an agent works that Cuejack never
    creates or removes: an attached session, a joined conversation, or an
    executor of a context without a workspace. It is
    the checkout that holds the agent's cwd (worktree.R8), with its branch,
    or the cwd outside git; `missing` when it does not exist. A session whose
    checkout is the path of a ledger record is placed there (status.R30).
  Worktrees come first by name, then the other workspaces by name and path;
  repositories by key, "" last; agents in roster order. Tests:
  `TestStatusShowsTheMachine`, `TestWorkspaceTitleKeepsItsFirstTask`.
- status.R3: An agent is a session or joined conversation (`handle`, `name`
  with its `nameSource`, always shown, also when another agent shares it: a
  client adds the short id then, roster.R6; `autoName`, an executor adapter
  title, in detail only; `kind`, `harness`, `surface`, `cwd`, `status`,
  `why`, `lastActive`, `lastSeen` (status.R14), `mcp` era without its time,
  `dormant` from the live not-loaded observation) or an executor (also
  `contextId`, `profile`, `provider`, `model`, `effort`, `mode`,
  `highPermission`, `closed`). Status comes from the roster's trusted
  observations (roster.R5); `unverifiable` keeps its `why` ending "It may
  still run." unless the process is gone. `lastActive` is the last trusted observation, set only when
  the status is not working or waiting-on-user. A stopped session stays for 24 hours (R23), and after
  that while it holds a live task (R42); other gone or left sessions are
  never shown; a closed context's executor only with `closed`. Dormant
  attached sessions stay. Dormant and unverifiable attached sessions carry
  `openTasks`: how many open tasks they originated, hold or execute, also
  outside the snapshot window or on a paired machine (status.R14). Neither
  flag changes the status. Model, effort and mode are each what the
  task view has: the setting last reported in effect (after an adjustment),
  else the one the launch applied (a failed launch applied none), else the
  requested one, else the profile's; `highPermission` marks a mode that
  skips the owner's approvals. They change only with settings, so they keep
  the revision stable otherwise (status.R6). Tests:
  `TestStatusShowsTheMachine`, `TestStatusTellsSharedNamesApart`,
  `TestStatusShowsEffectiveSettings`, `TestDormantRosterAndOpenTasks`,
  `TestStatusWaitingWorkOutsideWindow`.
- status.R4: An executor's tasks are those of its context; a session's are
  those of the peer contexts assigned to it. A task has `taskId`, the A2A
  `state`, `reason` for input-required, `accepted`, `title` (task.R63, else
  the brief's first non-blank line, cut to 80 characters), `createdAt`,
  `updatedAt`, `activity` (its latest timeline line, 240 bytes, one line),
  optional `plan` summary (R24), and `waiting` while a submitted task waits
  for its workspace (task.R70) or
  a working one for its executor's background work, then with `background`
  (task.R81). Shown, in each context not closed (every context with
  `closed`): every open task, every completed task not accepted, and the 5
  latest other tasks (open and delivered ones do not use up those five);
  open and delivered first, then newest first; at most 500, the rest, of any
  state, counted in `notCovered`. `approvals` lists the requests awaiting a
  decision (at most 100): `approvalId`, `taskId`, `agent`, `tool` (the tool
  call's kind), `summary` (its title), `detail` (host.R39), `escalated`,
  `options` (`optionId`, `name`, `kind`), `createdAt`; `approval decide`
  answers one. `questions` lists the executor questions awaiting an answer
  (at most 100): `questionId`, `taskId`, `agent`, `mode`, `summary` (the
  message), `url`, `escalated`, `createdAt`; `question answer` answers one.
  `attention` counts, only in contexts not closed whatever `closed` says,
  approvals and questions that wait, tasks with no report, uncertain tasks
  and completed tasks not accepted. Tests: `TestStatusShowsTheMachine`,
  `TestStatusReadsStayBounded`, `TestDelegateTitle`,
  `TestWakeKeepsTaskWorking`, `TestApprovalAndQueuedMessageAcrossTurns`,
  `TestInputHoldInTheSnapshot`.
- status.R5: The API carries A2A states, never display words.
  `display.TaskState(state, reason, accepted)` holds the decision's table
  (submitted queued; working; input-required pending · approval /
  question / no report / uncertain; completed delivered, or signed when accepted;
  failed; canceled; rejected); the CLI table uses it. Tests:
  `TestTaskStateTable`, `TestNounVerbCommands`.

- status.R9: Each snapshot first records as removed the kept workspaces
  whose directory and branch no longer exist (task.R64): one more ledger
  read, and file reads (worktree.R9) only for kept workspaces whose
  directory is gone; one it cannot judge (a moved repository, a removed
  source checkout) stays kept and shown. A recorded one is no longer shown;
  the change moves the mark. Tests: `TestStatusRecordsVanishedWorkspaces`,
  `TestStatusKeepsWorkspacesItCannotJudge`.

- status.R23: A session with end evidence stays in its existing workspace
  and roster order as `stopped` for less than 24 hours after its persisted
  release, and after that while it holds a live task (R42). It keeps its
  name and the roster.R45 reason. It is not live,
  idle or dormant. Expiry hides the row on the next snapshot; registration
  shows it live again at once. A long status read rebuilds for expiry by
  the existing five-second rebuild (R6). Tests:
  `TestNativeEndEvidenceEndsTheSession`, `TestStoppedSessionHistoryAndSend`.

- status.R24: Each task has an optional plan summary: counts, omitted rows,
  textCut bytes, semantic revision, availability and at most eight entry
  statuses, with one bounded current-step label. Full entries belong to task reads. Tests:
  `TestLatestPlanProjection`, `TestPlanHumanViewsOnly`.
- status.R25: The ledger mark includes monotonic semantic plan revisions.
  The snapshot revision includes each task's plan summary, so even a label
  change wakes an open human view. Identical snapshots do not move either
  revision. Test: `TestPlanHumanViewsOnly`.
- status.R26: Plan summaries are task-scoped and follow existing human
  status access, including paired-machine snapshots. Never sum different
  tasks, attribute a plan to a queued task or enter the model notice stream.
  Rows use this summary (menubar.R98, rc.R156). Tests:
  `TestPlanHumanViewsOnly`, `TestLatestPlanProjection`.

- status.R27: `StatusWorkspace.lobby` marks an observed local directory
  outside git and explicit workspace records, but for a swarm's directory
  in its caller's project (status.R38). Current local checkout evidence
  determines both placement and repository kind; registration's saved key
  cannot keep a newly initialized Git project in Lobby. Git and explicit
  workspaces override a plugin's no-project naming hint. Classification uses
  this machine's observations, never the viewing client's filesystem, and
  changes no durable roster identity or input route.
  Tests: `TestStatusListPlacement`, `TestStatusGitInChatRoot`,
  `TestStatusGitInitAfterRegistration`.
- status.R28: A task plan summary includes `current`, the first retained
  `in_progress` entry's bounded content, without reading per task. No current
  entry means no hint; omitted entries are never guessed.
  Tests: `TestPlanHumanViewsOnly`, `TestPlanCurrentHint`.
- status.R29: A changed plan moves the human view through the existing
  semantic revision. It changes no task state or notice stream; missing,
  empty and unavailable plans remain distinct.
  Tests: `TestPlanHumanViewsOnly`, `TestPlanCurrentHint`.

## Code map

- `internal/task/status.go`: the bounded reads (contexts, workspaces,
  tasks, attention) and the change mark.
- `internal/service/status.go`: the operation, its role check, the tree
  and the long poll; `promptfit.go`: the fit of bounded readers.
- `internal/cli/status.go`: `cuejack status`.
- `internal/display/display.go`: display words for task states and agent names.
