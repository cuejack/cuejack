# Task ledger: a follow-up accepts what it consumes

## Purpose

Which reports a follow-up delegation accepts when it creates its task,
which tasks it never accepts, and that the acceptances commit with the
task. Part of the task module; its purpose, other rules and code map are
in task.md; the other context rules are in task-contexts.md.

## Rules

- task.R147: A follow-up accepts the reports it consumes (decision
  2026-11-03). When `Delegate` creates a task, it accepts, in order, each
  task the new task references and each other task of the context it
  continues, when the delegating originator holds that task, it is
  `completed` and its current attempt's report is not accepted yet. Each
  acceptance is the explicit accept's change (`acceptResult`): the
  result's `accepted_at` and a `result.accepted` event, here with detail
  `follow-up task <id>`; settled notices and the open-task predicate
  (R77) follow from it. The returned task's `Accepted` names them; only
  the creating call sets it, so a retry answers with the task and accepts
  nothing again. A later explicit accept answers that the report was
  accepted already. No ledger step. Tests:
  `TestFollowUpAcceptsWhatItConsumes`, `TestCloseIfSettled`.
- task.R148: Nothing else changes. A task another originator holds is
  never accepted (a reference to it is `ErrNotFound`, so the delegation
  fails; a continued context is the originator's own). A running,
  canceled, failed or unreported task stays as it is. A completed task
  that waits for the owner is not accepted either: one predicate,
  `ownerWaits` (store.go), decides it; Home's row of such a task needs the
  owner too (service.R137, menubar.R113). It holds while
  the task's work is uncertain (its current attempt, also after its report:
  R89, R90; or its owner-resolution wait), while a link or an escalated
  question of the task waits (also one that outlives its turn, R69), and while
  an approval of the task waits that no agent can decide (`noAgentDecides`,
  read also as the approval's `OwnerOnly`: escalated, or without both an
  `allow_once` and a `reject_once` option). Whether its agent is live is
  the status's observation, not the ledger's (push.R1). A question that waits
  for its caller (`questionWaits`) is no owner wait, and such a task is not
  accepted either. A new owner wait is
  added there, once. Only a delegation on this machine accepts: a
  machine's request (with a receipt) and a schedule's run (no originator
  consumed the report) accept nothing. Tests:
  `TestFollowUpLeavesOtherTasks`, `TestFollowUpSkipsUncertainWork`,
  `TestFollowUpSkipsOwnerWaits`, `TestHomeNeedsYouAgreesWithFollowUp`,
  `TestFollowUpNeverAcceptsAnotherOriginatorsTask`,
  `TestFollowUpAcceptsOnlyHeldTasks`,
  `TestFollowUpMachineRequestAcceptsNothing`.
- task.R149: The acceptances commit in the transaction that creates the
  task, with its `task.submitted` event; a creation that fails later in
  that transaction accepts nothing. Test:
  `TestFollowUpAcceptIsAtomicWithTheTask`.

## Code map

task.R147-R149 are in `internal/task/lifecycle.go` (`acceptFollowedUp`) and
`internal/task/store.go` (`delegateTx`) (task.md).
