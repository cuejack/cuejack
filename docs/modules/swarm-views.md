# Swarm: the owner's views

## Purpose

What the owner's ends read of a swarm: the roster of a parent with each member's state, step and wait, for the owner status's
swarm row (status.R44) and the session view. The ledger, the request and the
publication are on swarm.md; the members' side on swarm-members.md; the end on swarm-end.md.

## Rules

- swarm.R24: A swarm's roster for the owner (`SwarmRoster`) has
  `finalizer` (the finalizer's name), `ending` (the swarm's work ended:
  the finalizer's newest task ended or a cancel was asked, and the parent
  is not terminal yet: it waits for its members to stop, swarm.R17),
  `report` (the publication carries the finalizer's report; a failed
  swarm without it has none), `working` (members whose executor's status
  is working), `needs` (members whose wait is `owner`) and `members` in
  roster order. A member (`SwarmMember`) has `name`, `role` (the role's
  first non-blank line, cut as a title is, 80 characters), `finalizer`,
  `contextId`, `handle` (its executor), `provider`, `profile`, its newest
  task's `taskId`, `state`, `reason` and `updatedAt`, its executor's
  `harness`, `status` and current `step` (the executor's own, outside the
  status revision), and `wait`: `owner` when push.R1 selects its task (an
  approval or question of its task that the owner needs, or its owner
  resolution), else `unknown` when it waits and the read has no current
  evidence of whom for, else `caller` when an approval or question of its
  task waits that the caller decides, else none. In the status the
  `owner` wait is the needs selection itself: the status is built first
  (its placed task rows, its approval and question pages, status.R4's
  bounds), its needs selection is walked once (`Status.OwnerNeeds`, the
  walk attention.Needs reads, with push.R1's predicates
  `StatusApproval.NeedsOwner`, `StatusQuestion.NeedsOwner` and
  `StatusTask.Unresolved`), and a member is `owner` only when that walk has an
  item for its task, so an owner wait always has its record in the same
  status. It is `caller` only when an approval or question of its task in
  that status is not the owner's; else `unknown` when it waits (a member
  whose executor is not in the status, so its task is not placed, or
  whose request is past the page). A member's state, reason and
  `updatedAt` are its placed task row; a member not placed keeps the
  swarm read's. A member whose executor is not in the snapshot has no
  harness, status or step. Tests:
  `TestStatusSwarmRowAndSessionRoster`, `TestPresentationCarriesSwarms`,
  `TestSwarmWaitsUseCurrentEvidence`, `TestSwarmWaitsFromTheSnapshotRows`,
  `TestSwarmOwnerWaitHasItsNeed`.
- swarm.R25: The session view (service.R218) gives each open task of a
  role that is a swarm parent its `swarm` roster (swarm.R24). It has no needs
  list, so it decides each member's wait from its own requests. The members' executors are
  read from the ledger (an executor is never observed live), and the
  members' pending requests by their task ids, so the read writes
  nothing. It decides a member's approval with the status's function
  (`agentAnswers`) on the evidence it reads now: owner-only, delivery held
  (the settings) or the window ended (its end read, never kept) make it
  the owner's; a resolution is the owner's; a member waiting on a request
  the read did not find (past 1,024 together) is `unknown`. It observes no session, since an observation may write, so
  an approval that only the caller's liveness could decide is `unknown`;
  the daemon keeps no decision of an earlier read. A failed read fails
  the view. Tests: `TestStatusSwarmRowAndSessionRoster`,
  `TestSwarmWaitsUseCurrentEvidence`, `TestSwarmRosterWithoutEvidence`.
- swarm.R26: One read gives the swarms of any number of tasks
  (`SwarmViews`, one read-only transaction): each parent's members in
  order with their newest tasks and executors, its publication, its
  originator and `Ending`; a task that is no swarm parent has no entry.
  The membership read is the one of a single parent (`swarmOf`), given a
  list. Test: `TestSwarmViewsReadManyParents`.
- swarm.R27: The owner's read of one task has `page` (`PageFacts`): the
  waits of the task and of a parent's members, by task (`TaskWait`: `for`,
  `reason`, the request's `id` and `line`), their last activity (the newest
  timed line, else the last change), and a parent's roster, the session
  view's (swarm.R25), so an approval that only the caller's liveness could
  decide is `unknown`. Work of unknown end is the owner's (task.R148). An agent's read has none. Tests:
  `TestTaskWaitsByOneRequest`, `TestReportedTaskWaitsForOneEverywhere`,
  `TestStatusSwarmRowAndSessionRoster`, `TestHomeNeedsYouAgreesWithFollowUp`.

## Code map

- `internal/task/swarm_views.go`: SwarmViews and DoneSince (status.R46);
  `internal/task/swarm.go` (swarmsOf, swarmOf) the membership read.
- `internal/task/swarm_requests.go`: MemberRequestsOf, the pending
  requests of tasks and members by task id (the session view, a page);
  RequestRowsOf, the requests of notices by their ids (service.R232).
- `internal/service/swarm_status.go`: the roster (swarmRoster), the
  needs walk (Status.OwnerNeeds), the status's waits (statusWaits) and
  the session view's (agentAnswers, memberWaits), the status's swarm rows (statusSwarms), the done count
  (doneToday) the session view's waits and rosters (sessionWaits) and a task's page facts (pageFacts).
