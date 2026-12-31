# Task: latest reported plan

## Purpose

Keep one bounded checklist observation for a hosted task. Owner: the owner;
reason: humans can read progress without waking the receiving model.
Plans are display data. They are not execution state or proof of success.

## Rules

- task.R113: A task has a nullable `latest_plan` and the monotonic
  `plan_revision` (initially 0). A task starts without a plan.
  The JSON projection, including its binding, is at most 16 KiB encoded.
  Test: `TestLatestPlanProjection`.
- task.R114: Import projects a plan in the same transaction as the host
  journal cursor. Resolve its session and host turn to an existing attempt;
  only that task's current attempt and a source sequence newer than the
  kept one can replace it. Unknown turns and old attempts cannot write it.
  A duplicate page conflicts without changing the plan. Tests:
  `TestLatestPlanProjection`, `TestLatestPlanAttemptResetAndRestart`,
  `TestLatestPlanAtomicImport`.
- task.R115: Every plan replaces the whole checklist. An empty entries
  array is an explicit empty plan; no observation leaves it unchanged.
  An invalid observation retains the previous entries and counts, marks
  them `unavailable` with a bounded diagnostic, and advances the source
  sequence. Without a previous plan it stores an unavailable observation,
  never valid 0/0 progress. A valid update clears unavailable. Tests:
  `TestLatestPlanProjection`, `TestLatestPlanAttemptResetAndRestart`.
- task.R116: A new current attempt resets latest_plan atomically. A new
  task in the same context inherits no plan. A restart keeps the projection
  and source ordering. Tests: `TestLatestPlanProjection`,
  `TestLatestPlanAttemptResetAndRestart`.
- task.R117: A terminal task keeps its last reported plan. A report never
  completes its entries. A plan never changes task state, success, idle,
  approval or attention and creates no notice, digest, model preview,
  push or doorbell. Tests: `TestLatestPlanProjection`,
  `TestLatestPlanAttemptResetAndRestart`, `TestPlanHumanViewsOnly`.
- task.R118: The projection survives the per-attempt 200-line activity
  ring. Activity retention clears the context's plans in the same deleting
  transaction, raising the semantic revisions. A later import cannot
  restore a plan after retention deleted that closed context's display
  history. Tests: `TestLatestPlanProjection`, `TestLatestPlanRetention`.
- task.R119: Semantic revision changes for a change in bounded entries,
  counts, truncation or availability, including reset and retention.
  Identical snapshots can advance their source sequence and observation
  time but do not move semantic revision. Source identity and time are
  excluded from semantic comparison. Status reads summaries in the same
  joined task query; there is no per-task plan query. Tests:
  `TestLatestPlanProjection`, `TestPlanHumanViewsOnly`.

## Data

`latestPlan` has attemptId, sessionId (the local ledger session, never the
harness's native session), hostTurn, sourceSeq, observedAt, revision,
entries (`content`, `status`, `priority`, `textCut`), total, completed,
inProgress and omitted. `unavailable` and diagnostic name invalid updates.
Counts cover the whole validated source snapshot, including omitted rows.

`plan` in status is only total, completed, inProgress, omitted, textCut
(bytes cut from kept labels), revision, up to eight statuses, one bounded current-step label, and
unavailable. Missing means no reported plan. Empty means no steps, never
success. Attached sessions and human row rendering are outside this slice.

## Code map

- `internal/task/plans.go`: transactional projection.
- `internal/plan/plan.go`: shared display types, encoded bounds and summary.
- `baseline.go`, `sessions.go`, `peer.go`, `retention.go`, `store.go`:
  schema, current-attempt reset, retention and reads.
