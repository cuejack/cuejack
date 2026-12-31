# Task ledger

## Purpose

Persist the A2A-shaped ledger in SQLite (task.R23):
contexts with their shared workspaces and adjustments, tasks, attempts and generations,
results, messages with the `whenBusy` queue, executor sessions, approvals, the
per-originator notice stream, timeline lines and events. The ledger owns state
transitions and never talks to a host; the executor driver feeds it host
journal records and reads back what to send.

Task states are A2A TaskState names (below); attempts, generations,
receipts and acceptance are Cuejack extensions.

| Fact | Exposed state |
|---|---|
| no turn sent yet, profile disabled | `submitted` |
| a turn pending or running | `working` (`cancelRequested` while cancelling) |
| an approval awaits review | `input-required`, `approval` |
| a question awaits an answer (task-questions.md) | `input-required`, `question` |
| turn ended (idle), interrupted or resolved, no report | `input-required`, `no-report` |
| turn uncertain | `input-required`, `owner-resolution` |
| report `succeeded` / `failed` | `completed` / `failed` |
| cancel confirmed | `canceled` |
| a peer assignee declined | `rejected` |

An attempt is one prompt to the executor session: the brief, or a message.
A generation is an execution epoch; only a host-confirmed owner resolution
starts one, and an explicit message its first attempt.

Rules for connections, close and indexed reads (R23, R151, R154, R199,
R223) are in task-store.md.

## Rules

Rules for results and the notice stream (R33, R34, R41, R58, R248) and a
role's handed notices (R244) are in task-notices.md; the session view's reads
(R243, R246, R250, R251, R252) are in task-notice-reads.md.
Rules for approvals, cancel and owner resolution (R35, R36, R37, R38, R40) are in task-controls.md.
Rules for originators, digests and waiters (R44, R45, R46, R47, R48, R53, R55, R54) are in task-delivery.md;
what a digest holds and shows (R80, R106, R239-R242) is in task-digests.md.
Rules for workspaces (R49, R60, R64, R75, R76) are in task-workspaces.md.
Rules for the timeline and settings (R50, R51, R52, R57, R70, R71, R72, R74) are in task-contexts.md.
Rules for the executor's own background work (R81 to R85) are in
task-background.md.
R89 (a report and its turn) is in task-turns.md.
Rules for opening a ledger and the ledger floor (R26, R163, R164, R166,
R168) are in task-floor.md.

- task.R27: CHECK constraints admit only A2A states, give `input-required` exactly
  one reason and no other state a reason, and foreign keys bind every task,
  attempt, result, message, approval, notice and event to its parent. Test:
  `TestSchemaConstraints`.
- task.R28: `Delegate` is idempotent per originator and request key: the same
  content returns the original task, changed content conflicts. Without
  `contextId` it opens a context and its executor session; with one, the context
  must be the originator's (else not found) and open (else conflict), and a
  given provider, profile or cwd must match it (else invalid, each one
  named: task.R262); given
  options adjust it (task.R71). A new
  context names a provider or a profile and records the requested options and
  its configuration snapshot. References name the originator's tasks.
  Tests: `TestDelegateIsIdempotent`,
  `TestDelegateOptionsAreRequestContent`.
- task.R29: Retry and rework after a terminal task are new tasks in its context
  with `referenceTaskIds`; a repeat returns the same new task. The old task keeps
  its state and result; a terminal task takes no message. Test: `TestRetryIsANewTaskInTheContext`.
- task.R30: A message goes to a non-terminal task without a cancel request that
  is not waiting for owner resolution (else conflict). `steer` (default) goes
  into the task's own running turn, else queues (messages.R16, R17). Before
  the task starts or while its session has an unsettled turn, `followUp`
  queues durably, `reject` fails (`ErrBusy`), `interrupt` queues and ends the
  task's own running turn (messages.R11); a task's first turn takes those sent before it
  (messages.R19). Once the turn ends the task's queued messages
  go in its next attempt (task.R31); a task that ends drops its queued ones
  (task.R59); a key's repeat returns it. Tests: `TestMessagesQueueAcrossTurns`,
  `TestFindMessageMatchesCommittedRequests`.
- task.R31: Sessions are serial. `NextAttempt` returns a pending attempt
  again with its original nonce (never once its task asked to cancel;
  task.R40), and otherwise commits a new attempt only when every earlier
  turn of the session has settled (`ended`, `cancelled`, `interrupted`,
  `resolved` or `unsent`) and settings allow the profile: queued
  messages first, then the oldest submitted task. A steer in flight is
  not queued for this (messages.R17). One attempt carries queued
  messages of one task (the oldest interrupt's, else the oldest's),
  oldest first, each labelled with its sender, within 512 KiB of text (at
  least one): interrupts are chosen first, then the others in order up to
  the first that does not fit; the rest wait for the next attempt. Each
  is `sent` with that attempt's id, once; the attempt names the first
  (`messageId`). A report alone does not settle a turn. A
  disabled profile keeps its tasks `submitted`. The same transaction
  records the executor task name (roster.R16); a pending resend keeps it.
  Tests: `TestDisabledProfileKeepsTasksSubmitted`, `TestMessagesQueueAcrossTurns`,
  `TestUncertainNeedsOwnerResolution`,
  `TestInterruptMessageRunsInTheNextTurn`,
  `TestQueuedNoteFollowsThePendingTurn`.
- task.R32: `Import` applies a host journal page in one transaction, moving the
  session's cursor from the stored value to the page end; a stale cursor
  conflicts, so a page applies once. Records for turns this ledger never
  started are skipped, but a turn end's usage is recorded (task.R171);
  session-level names (roster.R16) need no attempt. Repeated
  facts (approval, report, notice) add nothing. Tests:
  `TestImportIsExactlyOnce`, `TestApprovalRoundTrip`, `TestLateReportAfterIdle`.
- task.R42: A `Delegate` or `Message` with `Recent` set (a request that came
  without a caller's key) first looks for an identical request of the same
  originator created within that window: for a task the same profile, provider,
  options, cwd, brief, `contextId` and references (its request digest, which
  omits empty new fields; `Existing` reads it without writing); for a message the same task,
  text and `whenBusy` (omitted is `steer`), among the messages that
  originator wrote (`byOriginator`: not a sibling's, not a refusal from
  Cuejack, though both carry the holder as originator). A match is returned with its own
  key as deduplicated, never merged. `FindMessage` uses the same match as
  `Message`, without a write, before live delivery observation; the write
  transaction repeats it. A reused key with another task, text or mode
  is `ErrKeyReused`. The window reads committed `created_at`
  (across restarts) after a strict cutoff; the match is the newest by
  arrival (sequence; a workspace's rowid), never by time. The query
  filters every row by its own originator, content and time, so a later
  row stamped earlier (the clock went back) hides no earlier match. Each
  search names its own index (for workspaces a partial one beside the
  unique key index): equality on its filter and a range on `created_at`,
  so it reads the window's rows, also with statistics. The same holds for
  a peer message (`sentBefore`) and a keyless workspace. A caller's key
  matches only itself. Tests: `TestKeylessRepeatWithinWindow`,
  `TestFindMessageMatchesCommittedRequests`,
  `TestPeerMessageRetrySurvivesNameFailure`,
  `TestKeylessRepeatAfterTheClockWentBack`,
  `TestKeylessWindowCutoffAndTies`,
  `TestKeylessWindowSearchesUseTheirIndexes`,
  `TestKeylessMessageFindsOnlyTheOriginatorsOwn`.
- task.R225: `Delegate` and `Existing` return a typed `DelegateOutcome`
  that says what the transaction that decided saw: created, found by key,
  found as a recent identical keyless request, or found by a machine's
  receipt. Only the recent match is deduplicated (R42); every found
  outcome is a repeat, also one that lost the race to commit, and its
  caller answers as a repeat (service.R207). Tests:
  `TestDelegateOutcomeSaysWhatHappened`,
  `TestKeyedRepeatThatLosesCommitRace`.
- task.R43: Lists read one row past a page to see if more follow.
  `TaskFilter.Open` keeps tasks not ended or with an unaccepted report. Test (service):
  `TestListsPageWithCursors`.
- task.R56: A host condition (executor.R10) keeps its first time and, in the
  same transaction, never lands on a closed session. One helper ends it on
  every path; start and end are one event each. Test: `TestHostUnreachableCondition`.
- task.R59: Every transition to an ended state (`finish`: a report, an
  unsent attempt, a cancel, a resolved cancel, a peer's decline) marks the
  task's queued messages `dropped` (a steer in flight waits for its host's
  answer, messages.R17) and tells each sender in the same
  transaction, once per message: the originator's own message gets a
  `dropped` notice on the task, naming the message, the task and its end,
  with the first 2 KiB of the text and the next action (messages.R20); a sibling executor's message gets a
  `sibling` notice, with the same facts, on that executor's newest task
  (its originator's route); a refusal from Cuejack its executor did not
  read (messages.R12) gets a `sibling` notice on the task with the
  refusal's text. `undeliverable` is not
  used: it carries a peer message, not a task message. Tests:
  `TestEveryEndDropsQueuedMessagesAndTellsTheSender`,
  `TestSiblingSendBindsAtImport`, `TestTaskEndWithASteerInFlight`.
- task.R63: A task may have a title, given by its delegation (new
  context, follow-up or peer task): one line of at most `MaxTitle` (160)
  characters without control characters (`CheckTitle`), room for a
  descriptive line; stored trimmed and never cut, `""` without one. A
  refusal states the length given and the limit; the `delegate` tool's
  `title` states the limit. Names (agent, schedule, routine) keep 80
  (`CheckLabel`). It is part of the request's digest, omitted when empty,
  so a repeat with another title conflicts and older digests stay the
  same. A paired machine from before 2026-11-12 refuses a title over 80
  at once: the delegating caller gets that refusal and no task is made
  there (federation forwards are sent once). Test: `TestDelegateTitle`.
- task.R195: A surface with less room shortens a title for display only:
  the CLI's table columns (`cuejack status`, workspaces) to 80
  characters, the last an ellipsis; the agent's task name to 128
  (roster.R16); a push to 128. Test: `TestTableColumnsCutLongTitles`.
- task.R196: A status reader with a byte bound, the federation view and
  the phone's status, gets every copy of a task title cut to 80
  characters, the last an ellipsis (`ShortTitles`, on a copy), so its
  worst case stays that of 80-character titles. The copies: the task's
  title, a chain link's, a workspace's (from its delegation's title) and
  an executor's recorded name of source `task`, which `NextAttempt` sets
  from the title (up to 128); names of other sources stay whole; the owner status and
  the phone's task screen carry them whole. What still does not fit is cut by status.R35. Tests:
  `TestBoundedReadersCutEveryTitleCopy` (tasks with
  their first attempts; each of the four copies cut, no run of more than
  80 title characters anywhere in the view, the view no larger than with
  80-character titles).
- task.R103: The transaction that ends a task (`finish`: a terminal
  report, a cancel, an administrative end) also ends the schedules that
  target it, and a task's `claim` moves them to the claimer with their
  pending notices, so no schedule fires at an ended task or for a holder
  that gave it up (schedule.R14). Tests: `TestTaskEndEndsSchedule`,
  `TestTaskClaimMovesSchedule`.

- task.R200: A session's controls name only that session's attempts: an
  interrupt of another session's running turn, or a cancel of another
  session's task whose turn ended idle, is no cancel for it and does not
  hide its own. Test: `TestControlsNameOnlyTheSessionsAttempts`.

Reads page by sequence, 100 a page. Originators are not principals (mcp.R6).

Latest reported plan rules (R113-R119) are in task-plans.md.

## Code map

`internal/task/read.go` supplies the task-view read interface and snapshot
transaction; its query implementations are shared with live reads.

`types.go` (records, errors), `schema.go` and `baseline.go` (task-floor.md), `store.go`
(delegation, reads), `lifecycle.go` (state changes; `CloseIfSettled` is task.R77 in task-contexts.md), `messages.go`,
`notices.go`, `approvals.go`, `sessions.go` (next attempt, journal import,
launch), `settings.go`, `routing.go` (claim), `waiters.go`, `digests.go`,
`workspaces.go`, `adjust.go`, `activity.go` (timeline, transcript).
