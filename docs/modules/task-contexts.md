# Task ledger: contexts

## Purpose

The ledger's context state: the timeline, adjustments and the configuration an adapter offers and applies. Workspaces are in task-workspaces.md. Part of the task module; its purpose, other rules and code map are in task.md.

A follow-up's acceptances (task.R147-R149) are in task-contexts-followups.md.

## Rules

- task.R50: An imported record's timeline line is appended to its attempt
  with the journal time, entry (at most 64 KiB) and approval; 200
  lines are kept per attempt. Entry reads stop at a byte budget, naming the
  decider; line reads add tool and part fields (service.R21).
  What later goes with age or the shared budget is service.R80 and R204. Tests: `TestTimelineBounds`,
  `TestWatchSnapshotAndDeltas`, `TestWatchFullTranscript`,
  `TestLedgerWriteBudget`.
- task.R86: A conversation reads the kept timeline per attempt
  (`ConversationAttempts` newest first below a sequence,
  `ConversationAttemptsAfter`, `AttemptLines`): at most 200 lines per
  attempt, each entry without a tool's input and output, with the
  approval's state and decision now; `ToolEntries` reads the full entries
  of one call only. Nothing is written. Tests: `TestConversationPaging`,
  `TestConversationAccessAndDetail`.
- task.R51: `Adjust` merges values into the context's override and advances
  its revision; the values since the last applied revision are pending, and
  only those go to the session. `AdjustAnswered` records an answer once per
  revision. Applied: last applied revision, good override. Failed: answered,
  not applied, with the error; `NextAttempt` starts no turn while the latest
  revision failed (`AdjustBlocked`); the next `Adjust` replaces it from the good
  override. `SettingsInEffect` records what is in effect and unconfirmed;
  given an applied revision it answers it; the revision's unrequested
  changes come from its journal record on import (executor.R11, task.R72).
  Tests: `TestAdjustRevisions`, `TestAdjustRefusedAtApplyTime`, `TestAdjustSideEffects`.
- task.R52: The configuration an adapter offers (`configOptions`, `modes`) is
  imported onto the session from any record with it (setup, setting answers);
  a missing member keeps the previous value. Tests:
  `TestAdjustAppliedBeforeNextTurn`, `TestAdjustEffortWithModelIsCheckedByHost`.
- task.R57: The first `settings_applied` imported for a session is its
  context's launch: targets, settings in effect, unverified ones, and side
  effects (changed from `before` without being targeted). A failed setup
  records `error` and `unmet` until a setup succeeds; a success is final.
  `config_at` records when a session's offer was imported. Test:
  `TestLaunchRecordedFromTheSession`.

- task.R70: A task may start once its workspace is idle (`start`
  `workspaceIdle`; default `now`). It needs an existing workspace (a new
  context that joins one, or a continued context with one); else
  invalid, as with `to`. The context's next task, while it is
  `submitted` without an attempt or a cancel request, gets no attempt
  while an earlier waiting task of the workspace still waits, a task it
  names in `referenceTaskIds` in another context of the workspace has
  neither ended nor a report of its current attempt (a no-report idle
  does not start it; tasks of other workspaces never hold it; an open
  task it does not reference adds no wait for its report, service.R228), or any
  attempt of any session of a context in the workspace has not settled
  (pending, running, waiting on an approval, uncertain) or its task is
  held by background work (task.R84). Only ledger evidence counts; sessions Cuejack does not run are not counted. The check
  and the new attempt are one transaction, so such tasks start one at a
  time, in order. Only the first turn is held; later message turns are
  not. A task that cannot start (disabled profile, failed
  adjustment) holds those behind it, and the reason names it. The reason
  (`Task.Waiting`, on task views, task lines and the status snapshot)
  is derived at each read, so the wait survives restarts; a cancel is
  that of a submitted task (task.R36). Step 26 adds `tasks.start`; it is
  in the request digest when not `now`.
  Tests: `TestWorkspaceIdleStartsInOrder`,
  `TestWorkspaceIdleCancelAndRestart`, `TestWorkspaceIdleApprovalHolds`,
  `TestWorkspaceIdleNeedsAWorkspace`, `TestWorkspaceIdleGateBoundaries`,
  `TestWorkspaceIdleWaitsForAReferencedReport`,
  `TestBackgroundHoldsTheWorkspace`, `TestWakeFollowsCommittedChanges`.
- task.R71: A continuation keeps its context's settings (host.R17). In
  the delegation's transaction, named options that differ from the
  current targets adjust the context (task.R51); after a failed
  revision, all named values form a new one; a repeat adjusts nothing
  more. A task's call (`tasks.options`) never changes. Each attempt's
  `settings` come only from the host journal, with the override of the
  revision its turn applied and the adapter and harness versions of that
  time (a later upgrade does not change them); a lost prompt reply loses
  none, and a turn without journaled settings has no record, never one
  made from the context. Controls are never replayed. An attempt from before
  the records has none. A turn whose revision has no override is marked
  `adjustUnknown`, and its values' source is `unknown`. A task view shows
  `requested`, `ran` (its latest accepted turn) and `context` (now, never
  as the task's history), each value with its source: `call`, `adjust`,
  `context`, `profile`, `owner setting`, `Cuejack default`, `harness
  default` (only when the session reported it) or `unknown`
  (service.R152). Tests: `TestToolFeedbackList`,
  `TestContinuationKeepsAdjustedOptions`,
  `TestContinuationAfterAFailedAdjustment`,
  `TestContinuationLimitsAndIdempotency`,
  `TestDelegateOptionsAreRequestContent`,
  `TestLostPromptReplyKeepsTurnSettings`,
  `TestTurnRecordsTheRevisionItApplied`,
  `TestTurnHistoryStaysApartFromTheContext`,
  `TestTurnFromBeforeTheUpgradeSaysItsSourceIsUnknown`,
  `TestContextOptionsTrackTheLatestReport`,
  `TestProviderDelegateRequestedThenEffective`,
  `TestSpeedAdjustAndRestore`, `TestTaskViewShowsOptionsOnce`.
- task.R72: The speed tier rides the same records (host.R27): `speed` in
  options and adjustments, digested only when given, so earlier digests
  stay. A continuation still sends a named `normal`. No ledger step: the records
  are JSON.
  - Cleared speed: a first setup that cleared the speed for the model
    records it on the launch (`cleared`), and the targets a continuation
    compares with carry it. An applied revision that cleared it writes it
    into its override (`speedCleared`, its `adjust_revisions` row), into
    the good override when it is the latest revision, and into the
    current one unless a newer revision names a speed, so a later
    continuation that names the speed again gets it. The journal record
    and the reply write the same, so it survives a lost reply. Its source
    is `model change: the model does not offer that speed`.
  - Side effects of an adjustment come only from its imported
    `settings_adjusted` record (the `before` settings, its request and
    what it left in effect; the speed is never a cause), which lands
    before the prompt intent of the turn it was applied for; the prompt
    reply writes none. A repeated import writes the same; a revision older
    than the last answered one writes nothing, and a record without
    `before` writes none.
  - Settings now: each imported settings record (setup, restore,
    adjustment, harness change) sets the context's effective and
    unverified settings, so the latest one stands also when a prompt reply
    is lost. A harness change stays as `byHarness` until settings are
    applied again; a turn that ran with it records it (source `changed by
    the harness`), and each turn keeps what it ran with.
  Tests: `TestModelChangeClearsSpeed`, `TestHarnessDropsFast`,
  `TestLostReplyKeepsClearedSpeed`,
  `TestNewerSettingsSupersedeAHarnessChange`,
  `TestImportedAdjustmentKeepsSideEffects`,
  `TestReplyNeverWritesSideEffects`, `TestAdjustSideEffects`,
  `TestSpeedAdjustAndRestore`, `TestExplicitSpeedWinsOverOwnerConfig`,
  `TestDiscoveryReadsSpeedsPerModel`,
  `TestReplyCarriesCurrentSettingsOnly`.
- task.R74: A turn keeps the name its session gave the model then
  (`modelName`, "Opus 5.5" for the alias `opus`), so an alias that later
  means another model does not rename it. The executor reads it from each
  settings record's `configOptions` (the `model` category's choice for the
  value in effect, `acp.ConfigOption.ChoiceName`); a record without options
  keeps the session's earlier name while the model is unchanged, else has
  none. It rides `sessions.turn_settings` onto the attempt's `settings` with
  the rest (task.R71) and shows as `options.ran.modelName` and an attempt's
  `settings.modelName`; a turn from before has none. No ledger step: the
  records are JSON. Tests: `TestTurnKeepsTheModelNameOfItsTime`,
  `TestContinuationKeepsAdjustedOptions`.

- task.R77: `CloseIfSettled` closes a context as `CloseContext` does only
  when no task in it waits or has a report not accepted. A task waits
  (`taskWaits`) when it has not ended or a question or approval waits for
  the originator or the owner (`ownerWaits`, also after its report was
  accepted: the owner can still answer). `ContextTasks` classifies by the
  same predicate, and `ContextTasks.Closable` is the one rule that views
  offer a close by (service.R140, R214). Otherwise it changes nothing, not even a
  peer context's tasks, and returns the open tasks' ids (at most 10, in
  order). The check and the close are one transaction. Another originator's
  context is `ErrNotFound`; a closed context is returned as it is, before
  any scan. A task in it that another originator holds (a partial claim,
  task.R44) is `ErrConflict`: the automatic close never closes under it.
  `Accept` says whether the result was accepted already. Tests:
  `TestCloseIfSettled`, `TestCloseIfSettledKeepsAPeerContext`,
  `TestAcceptCloseKeepsAnotherOriginatorsContext`,
  `TestAcceptReportsAlreadyClosedContext`,
  `TestCloseOfferKeepsAnOwnerQuestion`, `TestAcceptTasksWithClose`.

- task.R78: Removed (2026-12-29): a message carries no next-turn settings.
  Ledger step 128 drops `message_settings`; the messages stay. Test:
  `TestMessageSettingsStep`.

## Code map

`internal/task/adjust.go`, `internal/task/activity.go`; task.R147-R149 in `internal/task/lifecycle.go` (`acceptFollowedUp`) and `internal/task/store.go` (`delegateTx`) (task.md).
