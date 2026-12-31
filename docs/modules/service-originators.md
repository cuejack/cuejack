# Service: notices and originators

## Purpose

The service operations for notices, originator records, pull waiters and push digests. Part of the service module; its purpose, other rules and code map are in service.md.

## Rules

- service.R12: `notices` may wait up to one minute, re-reading committed notices
  after commits, at most every 250 ms (task.R266); reading never acknowledges, and acknowledging the previous batch
  happens once, in the first read. Cancellation is `unavailable`, never an empty
  digest. `providers` starts no session: per provider, availability (a stat,
  cli.R24), `owner` defaults and limits, the `defaultMode`, and the catalog (`adapter`, else
  `seed`, discovery.R4; plus the last session's models, R12) with high-permission marks, `probedAt`, `stale` and `refreshing`, starting a due
  refresh without waiting; then profiles with what they pre-fill (never
  limits) and `resolvedMode` (discovery.R7). Tests:
  `TestNoticesServerWait`, `TestNoticesWaitSocketDeadlinesAndShutdown`.

- service.R18: `claim` (agent) takes over the originator role of the named
  tasks and their contexts for the caller (task.R44): notices, reads, accept,
  cancel, message, approvals and follow-up delegation. It is a capability by
  task id within one grant: a task held under a remote grant moves only to
  that grant's callers, and local callers' tasks only to local callers
  (remote.R6); any other is `not_found`. An unknown task is `not_found`. `ack` accepts `refs` carrying a
  routing version beside plain `ids`, and a stale version is a `conflict` that
  says the task was claimed. Notice views carry `routeVersion`. Test:
  `TestClaimAndRegistration`.
- service.R19: `register` (agent) records the caller's delivery address. Its
  originator must belong to a registered plugin, whose `CheckAddress`
  validates the address; otherwise it is `invalid_argument`, and pull reads
  still work. The agent view omits the binding. `originators` (owner only)
  lists every record with its status and open digests, optionally for one
  plugin. Settings validate plugin names against the registry. Tests:
  `TestClaimAndRegistration`, `TestOwnerOnlyOperationsRejectAgents`.
- service.R23: Waiter operations (agent) need an originator of a pull plugin.
  `RegisterWaiter` makes the caller's waiter current; with `reclaim` it
  does so only while the session's waiter is the caller's, released or
  none, else `conflict` (task.R253); `Poll` records it seen
  and returns the eligible pending notices as one digest with its deterministic id and
  the harness-neutral text (originator.R8), waiting up to a minute. It never
  acknowledges, holds with a `held` reason under the plugin's
  disabled delivery, and fails at once with `conflict` when a newer waiter
  registered or `not_found` when the session released it. `ReleaseWaiter`
  ends liveness. `Liveness` says whether the session is live and why not.
  A poll returns at once with `report` when an agent read asked for the
  session's activity (roster.R8), or with `input` when the poll says
  `inputs: true` and an owner input waits (inputs.R4). `Offers` needs the current waiter and
  returns only task ids, states and reasons (task.R54). The owner's `originators` listing shows each waiter's
  liveness. Test: `TestWaiterPollAndLiveness`.

- service.R245: A poll whose plugin says `refused` (its harness takes no
  prompt now, claude.R140) gets no digest and no message that waits, and nothing is
  claimed. It answers with the count of pending notices, without those of accepted results, when that differs
  from the plugin's `waiting`, else at its deadline. Controls for the running
  turn, stops and inputs still go. Test: `TestARefusedPollCountsTheNotices`.
- service.R208: A waiting `Poll` steps on its originator's ledger wake
  (`task.OriginatorWake`, task.R227), not on a fixed tick: it subscribes
  before it checks its waiter, so a replaced one learns it at once,
  and reads again (its waiter, then settings, input, stop, control, notices) only after a wake or its deadline. What it reads while it finds nothing takes no write lock
  (task.R229). Before, each waiter read all of it every 250 ms, with a
  write transaction for the notices and one for the settings: most of a
  fixture daemon's CPU with 10 waiters. Tests: `TestPollStepsOnWakes`,
  `TestWaitingPollTakesNoWriteLock`, `TestWaitingPollReadsOnlyOnWakes` (it
  counts the reads against the wakes, so a fixed tick fails it).
- service.R209: Nothing stands beside a poll's wake: every write of the daemon
  publishes its keys at once (task.R265), and no other process writes
  (task.R228). Test: `TestPollStepsOnWakes`.
- service.R210: An agent read that asks a pull session for a report
  (roster.R8) wakes that session's poll (`task.Store.Signal`): the
  request is held in memory, so no ledger wake carries it. Test:
  `TestPollStepsOnWakes` (a report request).

- service.R24: `release digest` (owner only) withdraws a push digest that
  is still sending because its receipt never showed, on the owner's reason:
  the confirmation that the session never received it (task.R55). It
  answers the digest id, its originator and how many notices it carried; a
  delivered or closed digest is `conflict`. If it did land, the session sees
  it twice (codex.R3). Test:
  `TestOwnerOnlyOperationsRejectAgents`.

- service.R215: `Digest` (`GET /v1/digests/{id}`, `cuejack inbox
  digest`) reads one digest by its id: the owner any digest; an agent
  names its session key (`?originator=`; none is `invalid_argument`), an
  identity entry: `ResolveCaller` resolves it to the role the session
  serves (a linked session's parent role; a retired session is refused),
  and the agent reads only that role's digests, another's being
  `not_found` (the companion's notice rows, claude.R121; test
  `TestDigestReadResolvesTheCallersRole`). It reads the
  last line of its pushed
  text, as typed data from the ledger, never from the text: a push digest,
  or a pull poll's, which `Poll` records as handed (task.R240; only those
  handed after its step). The answer gives the digest
  (id, phase, detail, created time, originator and the handle of its
  current agent, roster.R57) and its notices in the digest's order
  (`DigestEntries`, task.R239). Each item is the notice view that
  `notices` gives (`wireNotice`) and, for a task of this ledger (the
  notice's own task relation, `LocalTaskID`, never its `machine`), the
  task's title, state, profile, executor and created time and, on a
  result or update item only (task.R33), the report of the notice's own
  attempt, not the task's current one: branch, commit
  count, findings (id, severity, location and scenario on one line),
  created and accepted time. The tasks are read in one snapshot. The
  background processes at a report are the notice's `detail` text: the
  ledger keeps no count. Tests: `TestDigestReadResult`,
  `TestDigestReadReviewFindings`, `TestDigestReadMessage`,
  `TestDigestReadMixedChangesNothing`,
  `TestDigestReadNoticesOwnAttempt`, `TestDigestReadTaskProvenance`,
  `TestDigestReadAfterPullPoll`,
  `TestDigestReadAfterPushOfTheSameIDReleased`,
  `TestCanceledTaskLateReportKeepsTheIdleItemAndOffersNoAccept`,
  `TestDigestReadBySocket`. `phase` is the push send's state or
  `handed`; `handedAt` is when a pull read got the text, whatever the
  phase.
- service.R232: A digest item also has, typed, `harness` (the provider of the
  context that did the work, for a task of another machine the one its machine
  told; "" unknown) and `finalizer` (a swarm's finalizer; a swarm's own result
  has its finalizer's two; one that ended without a report has its
  publication's outcome, `failed`), and for an approval, a question or an
  uncertain notice of this machine `request`: `wait` while nothing is decided;
  `choice`, the recorded answer, and `by`, who made it (`agent` or `owner`;
  none when the ledger names neither, as for the host's policy); and `end`,
  how it ended (`answered`, `completed` outside Cuejack, `canceled`,
  `withdrawn`, `lost`, `closed` with the executor's session, `refused`,
  `resolved`), "" while its host has not said. A request that ended otherwise
  than by its recorded answer has no `choice`. Whether an answer reached the
  executor is not said: nobody knows it, and the end notice has its own words.
  Accepted: a harness option whose id is the text `cancelled` reads as
  `canceled`, as the ledger keeps both in one field. `wait` is `owner`,
  `caller` or `unknown` by the needs selection (push.R1), decided in one place
  for a digest, a task list and a swarm's members (`approvalWait`,
  `questionWait`, `taskWait`). As the session view's rosters (swarm.R25), it
  observes no session (that reads the harness's own records and can release an
  ended session) and keeps no window end, so an approval whose answer
  only the caller's liveness decides is `unknown`. Uncertain work waits for the owner
  until its end is known, also after its report (`endUnknown`, service.R137,
  read with the notice's task). The settings are read once
  and only for an approval that needs them; settings that cannot be read leave
  that wait `unknown` and the digest whole. The requests are read without
  their bodies, in one statement for each kind (`RequestRowsOf`); one that
  was not read is `unknown`. The session view's notices
  have the same `request` by the same function (`digestItems`, service.R218). A row of a task list has the same `wait`, for the task as the
  caller knows it: a swarm's parent waits for what its members wait for, the
  owner first. It has too the oldest `request` that has this wait (`kind`
  `approval`, `question` or `uncertain`; the `id` that reads it, none for
  uncertain work; `createdAt`), and in `requestsMore` how many others are open
  (`publicNeeds`). They are asked in one statement over every open request of
  the listed tasks and their members, from the tasks to their requests by
  index, so other tasks' requests cost nothing (`task.PublicNeedsOf`: one row
  for each way they can stand, so no bound cuts any). A request whose session
  closes or is closed is no need, as nobody can answer it any more. When it
  cannot be read, the wait is `unknown`: on the caller's plain list of a task
  whose state says that it waits, with `asking` (service.R16) of every row.
  Another machine's task has the request its last confirmed detail names, of
  an approval and a question the older by two known times, its wait `unknown`.
  Accepted: after the clock steps back, a parent's wait can be `unknown` for
  up to three minutes (the oldest request by its time is judged). Tests:
  `TestDigestReadApprovalRequest`,
  `TestDigestReadQuestionAndUncertainRequest`, `TestDigestReadRequestEnd`,
  `TestSessionViewUncertainNoticeAfterALateReport`,
  `TestTasksWaitOverEveryRequest`, `TestTasksShowOneRequest`,
  `TestTasksAskingListsSignedRequests`,
  `TestTasksAskingLeavesOutUnanswerableRequests`, `TestRemoteNeedIsTheOlder`,
  `TestTasksSayRemoteLinesAreCut`, `TestDigestReadWithoutSettings`,
  `TestDigestReadHarnessAndFinalizer`, `TestStatusSwarmRowAndSessionRoster`,
  `TestSwarmFinalizerFailureFailsTheParent`.
- service.R216: The answer, as the route writes it (`EncodeJSON`, with
  its final newline), is at most 64 KiB. One cut (`cutItem`) bounds every
  string an item holds, in any member, slice or map, to 2000 runes, and
  the item's `cut` names each cut member by its JSON name (`summary`,
  `branch`, `scenario`, ...; `message` for any member of the peer
  message); a report gives at most 20 findings and counts the rest
  (`findingsOmitted`, cut `findings`). The oldest items are left out
  first and `omitted` counts them. When the newest alone is too large,
  its findings go, then its strings are cut tighter (500, 100, 20, 0
  runes); the notice's id, kind, task id, outcome and verdict stay whole.
  A `dropped` notice's message is its `text`; the agent's `notices` read leaves
  it out, as its `detail` has the first 2 KiB.
  Tests: `TestDigestReadCut`, `TestDigestReadOneLargeItemFits`, `TestDigestReadDroppedMessage`.
- service.R217: An unknown id is `not_found`, an empty one `invalid_argument`.
  Every item takes one classification path: its notice
  read failed (`unreadable`, its id kept) or found nothing (`gone`); its
  task or peer message is gone (`gone`) or its task read failed
  (`unreadable`); else `visible`. One item's failure loses no other.
  `itemsDeleted` counts the notices the ledger deleted with their table
  after the digest was made (task.R241): the text showed them, the read
  cannot; it is not the size cut (`omitted`). The
  read writes nothing: no acknowledgement, no delivery mark, no wake.
  Tests: `TestDigestReadNotFound`, `TestDigestReadGoneTask`,
  `TestDigestReadFailedPayloadKeepsTheOthers`,
  `TestDigestReadMixedChangesNothing`, `TestDigestReadBySocket`,
  `TestDigestReadCountsDeletedTableItems`.

- service.R101: Poll is automatic delivery, including its early-preview
  path: a steer or interrupt alone (NextControl), else the pending queue
  notices (`ReadNotices` with `QueueOnly`, cut by Fit). Plugin
  enablement still holds. Test: `TestExecutorTellGoesOnEveryRoute`.
- service.R102: The notices operation is explicit, with its existing
  delivered and ack rules. Test: `TestNoticesServerWait`.
- service.R103: Removed (task.R152): a send has no routine flag.
- service.R104: Automatic hook handoffs, push discovery and doorbell
  discovery use the same ledger selection (task.R152); no plugin
  classifies prose or sender identity. Tests:
  `TestExecutorTellGoesOnEveryRoute`, `TestNotificationNewestBeyondPage`.
- service.R105: Sending or unknown digests keep membership and receipt
  fences, and a stale receipt cannot acknowledge a claimed notice. Test:
  `TestNotificationClaimDuringUnknownDigest`.
- service.R238: `POST /v1/calls` (`NameCall`) keeps in memory which session
  makes an MCP tool call, until 4,096 newer calls came: a call can wait
  long for a permission, so no clock ends one. The first call that takes the
  pair ends it (`TakeCallSession`, mcp.R6). A second, different session is a
  `conflict` and voids the id. Each member comes once, the session as a whole
  key. A pair lost in a daemon restart refuses the call. Residual: two live
  sessions with the same id; the API makes the ids at random. Tests:
  `TestCallSessionsAreBounded`, `TestCallSessionRequestIsExact`.
- service.R243: `Asked` (agent) says whether the user may wait for an answer from the
  originator's running turn: `asked` of the newest report of the session's current waiter, while
  that report says `working`. Only a
  harness whose hooks know who started a turn sends it (Claude Code,
  claude.R137). No report, or one without the field, is no evidence: false. It
  serves the answer of `no_reply_needed` alone (mcp.R132). Test: `TestNoReplyNeeded`.

## Code map

`internal/service/calls.go` (R238), `internal/service/notices.go`, `internal/service/originators.go`,
`internal/service/digestview.go` (the digest read, R215-R217).
