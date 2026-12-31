# Task results and notices

## Purpose

How an attempt's result is committed and how the per-originator notice
stream carries results, idle and other facts to the originator. Part of the
task module (task.md). The session view's reads (R243, R246, R250, R251, R252)
are in task-notice-reads.md.

## Rules

- task.R33: An attempt has at most one result. A report for the attempt that
  governs its task (current, not terminal, no result yet) ends it `completed` or
  `failed`, superseding an unacknowledged idle or interrupted notice or
  following an acknowledged one as an `update`. A report for another attempt
  (late, or after a message moved the task on), or for the current attempt
  of a task that ended without one (canceled, rejected), is kept with an
  `update` notice and changes no state. A task that is no swarm parent
  (swarm.R6) has a report only when it is `completed` or `failed` (only a
  report ends it so), and then it is its current attempt's result (`Reported`,
  `currentReport`, `reportOf`); in every other state a result on its attempts is history: it gives no
  result, outcome, verdict or round, nothing accepts it, it holds no
  context open. A notice shows the facts of its own event: only a result
  or update carries its attempt's report, never an earlier notice of that
  attempt. A notice offers accept only when it carries the task's report
  (`CarriesReport`, read in the notice's query: its attempt is the one
  whose result is the report, locally the current attempt of a reported
  task, for an imported notice the report's attempt in its machine's
  snapshot); every other result or update is history and says there is
  nothing to accept (`delivery.Guided`, push and pull alike).
  Tests: `TestLateReportAfterIdle`, `TestReportAfterIdleCancel`,
  `TestRejectedPeerLateReportIsNotTheTasks`,
  `TestCanceledReviewLateGOIsNoRound`,
  `TestCanceledTaskLateReportKeepsTheIdleItemAndOffersNoAccept`,
  `TestOnlyTheNoticeOfTheTasksReportOffersAccept`,
  `TestImportedNoticeCarriesTheSnapshotsReport`,
  `TestDigestReadNoticesOwnAttempt`,
  `TestPulledNoticesCarryTheDigestGuidance`.
- task.R248: A terminal task's state never changes. Every write of a task's
  state carries `notEnded`; one for an ended task is `errTerminal` and rolls
  its transaction back. A later report, an acceptance and an approval
  recorded after the end are Cuejack facts on the task (results, events,
  notices), never a state change; an A2A wire could not send them as
  status updates. Tests: `TestEndedTaskStateNeverChanges`,
  `TestReportAfterIdleCancel`.
- task.R34: Notices are one durable stream per originator (`result`, `update`,
  `idle`, `interrupted`, `uncertain`, `resolved`, `approval`, `canceled`,
  `message`, `undeliverable`, `sibling`, `dropped` and the peer task kinds), one per fact with a stable id. A read never acknowledges what it returns; it may
  acknowledge the previous batch first. Ack is scoped to the originator and
  idempotent. Acceptance is a separate fact on the result, needs a report and
  never changes the outcome. Test: `TestNoticeAckAfterLostReply`.
- task.R58: An imported `idle` keeps the count of its `background` processes,
  whether the host could not list them (`backgroundUnknown`) and its
  `harnessError` on the attempt (host.R21). With any, its `idle` notice
  has the detail "The turn ended without a report.", then "Harness error:
  <line>." with one, then with processes "N background process(es) still
  run(s).", without a list "Process list unavailable: background processes
  may still run.", then what a message does (task.R247; `IdleDetail`);
  with none, no detail. Activity lines imported for an idle attempt count
  as activity after idle (`after_idle`, the latest journal time
  `after_idle_at`). The task stays `input-required(no-report)`: nothing
  infers that work resumed or ended, and no timer reads silence. A later
  report is an `update` or result as before (task.R33). Test:
  `TestIdleWithBackgroundJobAndLaterActivity`,
  `TestIdleNoticeCarriesTheHarnessError`,
  `TestIdleWithoutAProcessListSaysSo`.
- task.R247: Every idle notice states facts only, never what to do
  (the owner 2026-11-24): what Cuejack saw, then what a message
  can do, `IdleMessage`: "A text message can start a new turn. Once that
  turn's attempt is the task's current one, a report from this turn no
  longer decides the task." It is exact to the code: a
  text waits until a session
  takes it, also behind a hold until the ended turn's report;
  `NextAttempt` then makes the new attempt current, and from then the
  ended turn's report is an update (task.R33), also when the host later
  refuses the new turn; a report that comes before still settles the
  task. The wake-end texts (task.R81) end with it too. An idle notice
  without a detail is shown as "The turn ended without a report." and the
  same sentence (`IdleText`): in its digest entry, its pulled notice's
  `detail` and the task view's `reasonDetail` (service.R30). The task
  view and `agent show` show the idle event that made the current attempt
  no-report: the latest end of its wait (`attempt.wait.ended`,
  `IdleView.WaitEnded`) when one did, else the prompt end's facts. A notice stored by an earlier build keeps its text: no
  re-rendering (federation.R110). No harness declaration is stated: the host's process
  count does not say which work the processes are (the
  capability H20 that tried it was removed, harness.R110 retired). Digest
  and pulled notice: originator.R12. Tests: `TestIdleDetailStatesFacts`,
  `TestIdleMessageSentenceHolds`, `TestIdleDetailToolFailure`,
  `TestIdleEntryCarriesTheHostObservation`,
  `TestIdleWithBackgroundJobAndLaterActivity`,
  `TestOpenCallUndeclaredIsNoReport`,
  `TestOpenCallWithoutComeBackIsNoReport`,
  `TestPulledNoticesCarryTheDigestGuidance`, `TestViewsShowTheWaitEnd`.
- task.R236: An imported `idle` also keeps `toolsFailed` (host.R101) on
  the attempt (`tools_failed`). With a count, the detail adds, after any
  harness error, "Every tool call in this turn failed (N of N). The task's
  activity shows the error.", then the rest as in task.R58. No tool output
  reaches the idle evidence, the notice or `reasonDetail`: it is free text
  and may echo a secret answer; the activity, which shows
  it, is where to read it. The text is built from the count at each read
  (`IdleDetail`). No count keeps the text of task.R58; nothing else, a
  routine's wait included, reads it. Tests:
  `TestIdleNoticeSaysEveryToolCallFailed`,
  `TestIdleDoesNotCarrySecretAnswer`, `TestIdleDetailToolFailure`,
  `TestSchemaConstraints`.
- task.R41: A new attempt supersedes its task's unread `idle`, `interrupted` and
  `resolved` notices in the same transaction; a late report for an attempt that
  no longer governs its task supersedes that attempt's unread notices. Results,
  late ones included, are readable per attempt. Tests:
  `TestStaleNoticesAreSuperseded`, `TestUncertainNeedsOwnerResolution`.
- task.R102: A notice is about one subject: a task, a peer message, an
  imported task of another machine, or a schedule (kind `schedule`,
  payload `schedule`, its schedule's id and name). A schedule notice goes
  to the schedule's route at its routing version and its detail says what
  happened and what to do (schedule.R16); a schedule claim moves the
  pending ones (schedule.R15). Tests: `TestScheduleClaimRacesFire`,
  `TestEndedNotice`.

- task.R244: A digest is a notice handed to its role only on handoff
  evidence: `handed_at` (a pull read), phase `delivered` (a confirmed
  receipt) or `sent` (the push transport answered the send without an
  error, `DigestSent`). Their order is the order of the handoff,
  `COALESCE(first_sequence, sequence)`, never a time: a push that takes
  over a handed row (task.R240) is a new incarnation with a new sequence
  (the push's fence, unchanged) and carries the row's order in
  `first_sequence`; a row without one is ordered by its own sequence, the
  only value the ledger has for it. `RoleNoticesOf` reads one role in one
  read-only snapshot: those digests newest first by that order, each
  digest's members newest first, up to the caller's bound; then it counts
  the members of at most `RoleOmitScan` (200) more digests as omitted, and
  says when the role has more (a lower bound); `removed` (task.R241) is
  summed over every digest it examined. Each notice is read alone
  (task.R239) with one statement prepared at the snapshot's first member;
  when it cannot be prepared, every member keeps its id as unreadable.
  `OpenTasksOf` reads a holder's open tasks and their count in one
  statement (a window count taken before the limit), so the page and the
  count are one committed state, and reads in the same snapshot only what
  the view shows of them (task.R251). `Shown` says whether a role has
  either. `SessionRoster` reads the listed and the untried sessions and
  joined handles together in registration order, with one cut.
  `SessionsByNative` resolves a harness session id to roles through the
  ledger's own records only: a binding row of any harness's key for it
  (task.R136), else a roster session whose native key it is; each match
  carries the role's current session entry (roster.R57) and, for a retired binding, the
  session bound to the role now, read in the same snapshot (the end of a
  chain). Tests: `TestRoleNoticesNeedHandoffEvidence`,
  `TestRoleNoticesBound`,
  `TestDigestEntriesKeepIDsWhenThePayloadReadFails`,
  `TestHandoffOrderSurvivesPushTakeover`,
  `TestRoleDigestsWithoutAFirstSequence`,
  `TestSessionViewByHarnessSessionID`, `TestSessionViewPushHandoffs` (also
  a row without one), `TestOpenTasksPageAndCountAreOneState`,
  `TestSessionRosterCut`, `TestSessionsByNative`.
- task.R245: A write from a push send's outcome names the incarnation
  the send was made for (`Digest.Sequence`) and changes only that row: a
  digest id is reused after a release, and a late outcome must not mark
  the replacement. `DigestSent`, `DigestDetail` and `DigestUnconfirmed`
  match `id` and `sequence`; `ReleaseDigest` (after a refused send)
  releases only its incarnation; `WithdrawDigest` and
  `DeliverIncarnation` already did. Writes by id alone stay where the id
  is the fact: a receipt (`DeliverDigest`: the id is the hash of the
  notices at their routing versions, so a receipt of the id is a receipt
  of that content), `CloseSettledDigest` (its condition is the row's own
  members), the owner's release (the owner names the row now), a pull
  handoff (`recordHanded`) and a table deletion's count. Tests:
  `TestLateSendOutcomeKeepsToItsIncarnation`,
  `TestLateUnconfirmedKeepsToItsIncarnation`.

## Code map

- `internal/task/notices.go`
- `internal/task/role_digests.go` (task-notice-reads.md; R244); the incarnation
  fences (task.R245) are in `digests.go` and `peer.go`
