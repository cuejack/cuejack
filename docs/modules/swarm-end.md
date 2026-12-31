# Swarm: the end

## Purpose

How a swarm ends and what the caller does with it: the parent's state, the
finalizer's report that ends the swarm's work, the stop evidence before the
publication, member
failures told to the finalizer, the group's cancel, the parent's
acceptance and follow-ups, the caller's text path to the finalizer, usage
as one delegation, and the public `delegate` with members. The ledger,
the request and the publication record are on swarm.md; the members'
side on swarm-members.md.

## Rules

- swarm.R16: One path moves a parent (settleSwarm): before each ledger
  transaction commits, settleSwarms runs it for every swarm whose parent
  or member rows the transaction wrote (the wake triggers' record of each
  written row's context), so a report, a turn end, stop evidence, an
  uncertain verdict, an owner resolution, an unsent prompt, an answer
  and a cancel all re-evaluate it in their own transaction. While the
  swarm is open the parent is submitted until a member's turn is
  created, then working, and input-required while a member's approval
  (reason `approval`) or else question (`question`) waits on it
  (swarm.R15). Else, once a member's turn was created, it is stalled when no member work runs or waits to run (memberBusy: no
  member task submitted or working, no member attempt pending, running,
  cancelling, draining or uncertain, no member session's own cycle, no
  queued message to a member task, no member approval or question
  unanswered, also one escalated to the owner, which the caller's
  filters leave out) and the finalizer has not reported (the swarm is
  open): input-required with reason `no-report` and one `idle` notice on
  the parent, no attempt, whose detail says the finalizer NAME has not
  reported. Its fact is the parent's version read in the transaction
  that enters the stall, so a repeat adds none and each later entry
  (after a member's new turn or its own cycle) adds its own. The
  caller's message to the parent (queued to the finalizer, swarm.R21),
  a member's new turn or own cycle ends the stall: the parent works and
  the notice is superseded; so does the swarm's end (cancel or the
  finalizer's report), before its outcome. An ending parent is
  working. It is completed or failed only through its publication,
  canceled only on its cancel (swarm.R19). Tests:
  `TestSwarmParentStates`, `TestSwarmStalledWaitsOnTheCaller`,
  `TestSwarmStallAgainAfterOwnCycle`, `TestSwarmEscalatedRequestIsNoStall`,
  `TestSwarmStallEndsWithTheSwarm`.
- swarm.R17: The finalizer's newest task ending (its `task_done`, or any
  other end) or the parent's cancel request ends the swarm's work: the
  swarm takes no message to a member (swarm.R14) or to the parent
  (swarm.R21), and every member task that has not ended, a waiting one
  too, gets a cancel
  request with the parent as requester (its own fence; cancelTask: a
  task with no running turn ends at once). The outcome commits only when
  no member task is open, no member attempt is pending, running,
  cancelling, draining or uncertain, and no member session runs its own
  background cycle: the stop evidence of every member, the finalizer's
  own turn end after its report included, and the host's confirmed end of
  a cycle whatever its task's state. Such a cycle also holds the swarm's
  workspace: a workspaceIdle task there waits for it. An uncertain
  member waits for the owner's resolution; nothing re-runs.
  Then, in one transaction with its event and one notice (swarm.R6): the
  finalizer's report if its newest task has one (completed or failed as
  the report says), also when the parent's cancel came first, as for any
  task whose report arrives before its stop evidence; else canceled for
  a canceled parent (swarm.R19); else failed with what is known (the
  finalizer's end and each member's state) and no result. No member
  replaces the finalizer. A member's own report stays its own. Tests:
  `TestSwarmFinalizerReportEndsTheSwarm`,
  `TestSwarmFinalizerAndMemberReportBothOrders`,
  `TestSwarmFinalizerReportAndCancelBothOrders`,
  `TestSwarmMemberUncertainThenOwnerResolution`,
  `TestSwarmFinalizerFailureFailsTheParent`,
  `TestSwarmBackgroundCycleHoldsTheEnd`.
- swarm.R18: While the swarm is open, a member other than the finalizer
  whose task ends failed or canceled, or whose turn records a provider
  limit, is told to the finalizer once per fact: a message from Cuejack
  to the finalizer's task (request key `swarm:ended:TASK` or
  `swarm:limit:ATTEMPT` in the parent's namespace), steered or queued as
  a refusal is. A limit is told at the import of its turn end, per
  attempt, never read back from the provider's limit row (which keeps
  the newest attempt's only). The finalizer decides; the parent does not
  change and the caller gets no notice. Tests:
  `TestSwarmMemberFailureTellsTheFinalizer`,
  `TestSwarmEachMemberLimitIsTold`.
- swarm.R19: `cancel` of the parent, by the caller or the owner (also
  fenced, also with close), records the parent's cancel request and ends
  the swarm (swarm.R17) in the same transaction: a swarm none of whose
  members started ends canceled at once. The parent ends with one
  outcome: the finalizer's report if it came before the finalizer's stop
  evidence, else canceled with one canceled notice (notifyCanceled). A
  repeat returns the canceled parent; a cancel after another outcome is a
  conflict. Tests: `TestSwarmFinalizerReportAndCancelBothOrders`,
  `TestSwarmCancelBeforeAnyStart`, `TestDelegateSwarm`.
- swarm.R20: `accept` of the parent takes its publication's report once
  (the publication's `accepted_at`, one `result.accepted` event on the
  parent; a repeat says it was accepted) and closes the members'
  contexts. A delegation that references the parent reads its
  publication as the reference's report (publicReport) and accepts it
  once in its own transaction, as a follow-up does. A swarm's own
  references go with each member's first brief, read with the parent's
  holder (swarmReferences). The branch
  views count and read a parent's verdict and findings from its
  publication (publicReportOn), in the caller's scope; a member's report
  is no round of its own. Closing the parent's
  context (after it ended) closes the members' contexts too. A swarm
  parent's context still takes no new task (swarm.R1). Tests:
  `TestSwarmAcceptAndFollowUp`, `TestSwarmParentCloseClosesMembers`,
  `TestSwarmReferencesReachEveryMember`,
  `TestSwarmBranchReportsReadThePublication`,
  `TestDelegateSwarmFieldsThroughTheHandler`.
- swarm.R21: The finalizer is the swarm's one text path to the caller.
  The caller's `send` to the parent goes to the finalizer's newest
  task as its own originator's message (the parent's state is checked
  first: ended or ending is ErrTaskEnded, a cancel request
  ErrCancelRequested); the answer and an exact repeat, also after the
  end, name the parent. A request that names a member's task is not
  found for the caller, also as a replay of a message it sent to the
  parent. The receipt names no member task or attempt: the ledger lookup
  that finds the finalizer marks it the parent's (no other read decides
  it), and its delivery note comes from typed state alone (swarmReceipt):
  the message's state and steer (an unknown steer is unconfirmed and not
  sent again) and the host's answer to the hold (held before the running
  turn's report, else the next turn; not held and why; unconfirmed), on
  the first answer and on a repeat. The caller's view of the parent's report names no attempt;
  the owner's does. The finalizer's `ask` goes to the caller's roster
  handle and shows on the parent: its ask task is the parent, its sender
  context and task are the parent's (senderContext), and it is open until
  the caller's message to the parent. A member's ask stays refused
  (swarm.R12). Tests: `TestSwarmCallerAndFinalizerTalk`,
  `TestSwarmMessageThroughTheService`, `TestSwarmCallerSeesNoMemberIDs`,
  `TestSwarmReceiptReadFailure`, `TestSwarmUnknownSteerReceipt`,
  `TestSwarmHeldFollowUpReceipt`.
- swarm.R22: `delegate` with `members` (MCP; CLI `task delegate
  --members JSON --finalizer NAME`) starts a swarm: after the checks of
  swarm.R8 and R10, each member's configuration resolves as a new
  context's (profile, provider, options, the origin's mode check), then
  the one workspace: an existing one (`workspace`) or a new worktree
  (`worktree` true, `base` or `branch`), else none and every member works
  in cwd. The answer is the parent (id, key, state) with its roster
  (name, role, handle, provider or profile, the finalizer). The MCP
  schema lists `members` as a list of objects the service decodes
  strictly, and `finalizer`. The CLI keeps whether each flag was given:
  an empty `--members` or `--finalizer` is refused before any call.
  Tests: `TestDelegateSwarm`, `TestDelegateTakesMembers`,
  `TestNounVerbCommands`, `TestSwarmFlagsKeepPresence`.
- swarm.R23: Usage counts a swarm as one delegation: the delegated work
  counts the parent and no member task. Each member turn counts once,
  under the parent: a task usage read of the parent and a holder's read
  of the caller include its members' turns, and a holder's read names
  each by the parent and no attempt (usageIDs), so a grouping by task
  has one parent group; the owner's read keeps the member's task and
  attempt. Test:
  `TestSwarmUsageIsOneDelegation`.

## Code map

- `internal/task/swarm_end.go`: settleSwarms and settleSwarm, the
  parent's state (swarmState, memberBusy, leaveStall), the finalizer's
  messages (tellFinalizer),
  the message inbox (swarmInbox), the acceptance (acceptPublication,
  closeMembers) and the reference's report (publicReport).
- `internal/task/store.go` (inTx) runs settleSwarms before each commit;
  `lifecycle.go` (cancelTask, AcceptTask, acceptFollowedUp,
  closeContext), `messages.go` (message, messageBefore), `siblings.go`
  (the finalizer's ask), `asks.go` (openAskSQL), `peers.go`
  (senderContext), `usage_delegation.go` and `usage_reads.go`
  (usageScope) carry the rules above.
- `internal/service/swarm.go` (delegateSwarm) resolves and records a new
  swarm; `internal/mcp/originator.go` and `internal/cli/tasks.go` offer
  it; `internal/executor/driver.go` (swarmText) tells the finalizer.
