# Task: harness session choice and retirement

## Purpose

The ledger's record of whether a context keeps its executor's harness
session when it closes, what became of it, and when the closed session's
host directory was retired. Part of the task module; its code is in
`internal/task/sessions.go`, `store.go` and `settings.go` (task.md's code
map). The host's part is host.R43-R45, the driver's executor.R22-R23
and R45-R46.

## Rules

- task.R99: `contexts.keep_session` is 0 or 1, NULL for a context from
  before the choice (it keeps its session, executor.R42) and for a peer
  context; `sessions.cleanup` is `''` (not recorded yet), `pending`,
  `deleted` or `kept` (task.R197), with `cleanup_detail` and
  `retired_at`. A new executor context records its resolved choice
  (`Snapshot.KeepSession`) in the delegation's transaction; the call's
  own `keepSession` is part of the request digest when given, so a repeat
  that changes it conflicts. A later change of the owner's setting
  (`Settings.KeepExecutorSessions`, default false) does not change it.
  `Controls.DeleteSession` asks a closing host to delete only for a
  recorded false. An `ObsCleanup` import sets the state and detail as
  task.R197 says; a deleted session stays deleted. A context's and a task's
  `HarnessSession` is the choice and the outcome (nil when neither was
  recorded). A session whose host never ran gets the terminal outcome
  kept when nothing was recorded: in the close's transaction for a
  session without an incarnation (no host was ever launched), with
  `NoHarnessSession` ("no harness session was created", the text of
  host.KeptNoSession); in the driver's `MarkNeverStarted` for a closing
  session without a host spec, with `NoHostSpec` ("the host spec was
  missing at close; Cuejack deleted nothing"): a missing file proves
  nothing of the harness session (task.R202). Neither writes
  `harness_seen`. Tests: `TestCleanupImportAndCloseControl`,
  `TestKeepSessionResolution`, `TestNeverStartedCloseIsNotPending`,
  `TestCloseDeletesTheHarnessSession`.
- task.R197: The cleanup state is a value, and only the ledger moves it:
  the import of the host's typed record (executor.R45) and a close
  without a host (task.R99). `cleanup_detail` is display text that
  nothing compares. `cleanup_tries` counts the automatic tries that ended
  (`Observation.AutoTry`). A pending outcome once `AutoDeleteTries` (2)
  tries ended is kept. `Outcome` is the one reader: deleted, kept, or
  pending for `pending` and for nothing recorded yet; the views use it
  (service.R59) and the driver waits exactly on `pending` (executor.R23).
  CHECKs refuse a retired session that is not closed, an open session
  with a cleanup, an unknown state and a negative count. Tests:
  `TestCleanupStateTransitions`,
  `TestCleanupChecksRefuseImpossibleRows`, `TestCleanupReadersAgree`,
  `TestCleanupModel`, `TestCleanupJournalImportCrash`,
  `TestCleanupReplayAcrossRestart`, `TestClosedHarnessSessionLines`,
  `TestDeferredCloseIsPending`, `TestRestartAfterAFailedAutomaticTry`.
- task.R198: A session whose first records an older Cuejack imported can
  have an unknown try count (`cleanup_tries` NULL) and an unknown
  `harness_seen` (NULL): what those imports saw was never stored, and
  task.R201 fills them. Its detail "no harness session was created" proves
  nothing: an old driver wrote it also after it had imported a created
  session. Two CHECKs and the trigger of task.R202 refuse an impossible state.
  Tests: `TestSchemaConstraints`, `TestCleanupChecksRefuseImpossibleRows`,
  `TestHarnessSeenFromImports`, `TestOldNoSessionDetailKeepsPositiveHistory`.
- task.R201: Unknown history. What the ledger does not know
  of a session's imported history, an unknown try count or `harness_seen`,
  is filled from the journal's records up to the ledger's cursor through
  `ReconcileCleanup`, only when executor.R46's evidence says the journal
  continues that history. The count: from no state, each cleanup record as
  an import takes it (task.R197), so a row that waited for its retry is
  pending with its true count and one whose tries were used up is kept;
  with no cleanup record the state stays and the count is 0. The call is
  fenced by the cursor (`ErrConflict` when it moved) and never changes a
  known value. An import while the count is unknown sets the state and
  keeps the count unknown. While it is unknown no automatic try runs, and
  the owner's listing shows the session with why. Tests:
  `TestReconcileCleanup`, `TestConcurrentCleanupReconcile`,
  `TestCleanupReconcileInvalidRollsBack`,
  `TestCleanupUpgradePreservesRetry`, `TestCleanupUpgradeKeepsTheBudget`,
  `TestCleanupUpgradeWithoutTheJournal`, `TestCleanupReadersAgree`,
  `TestUnknownTryCountIsVisible`.
- task.R202: The ledger, not the journal file, holds what Cuejack observed
  of the harness session (`harness_seen`). It moves only
  forward in knowledge, and the ledger enforces it: one store function
  (`harnessFact`) writes it, from an imported observation, never from a
  value. A session record (created or loaded), or a cleanup record that
  names the session, sets `created`, also over an unknown history; the
  closed record sets `none` only after imports that saw every record
  before it and no session record (`''`): a host only creates a session
  before close. `ReconcileCleanup` replays the imported history through
  the same function and only for an unknown. Nothing else writes it: a
  missing spec, directory or journal is never `none`, and
  `MarkNeverStarted` and the owner's close leave it. A trigger refuses any
  move back: `created` never changes, `none` never returns to `''`, a known
  value never becomes unknown. Retirement removes a kept session's
  directory only when the ledger says `none` (executor.R23); the file is
  never read for that absence. Writers: the import, the
  reconcile, the owner's close, `MarkClosed`, `MarkNeverStarted`, the
  migration. Tests: `TestHarnessSeenFromImports`,
  `TestCreatedSurvivesEveryWriter`,
  `TestMissingSpecKeepsPositiveHistory`,
  `TestShortValidJournalReplacementKeepsHistory`,
  `TestCleanupRetireEvidence`, `TestHostDirectoryGoesOnlyAfterImport`,
  `TestNeverStartedCloseIsNotPending`,
  `TestOldNoSessionDetailKeepsPositiveHistory`.
- task.R100: `Unretired` lists the closed sessions without `retired_at`;
  `Retire` sets it. `PurgeCandidates` lists the retired closed executor
  sessions whose outcome is not deleted and whose context recorded
  false; the caller confirms each from its host journal. Tests:
  `TestHostDirectoryGoesOnlyAfterImport`,
  `TestCloseDeletesTheHarnessSession`.

## States

| State | Set by | View (`Outcome`) | Driver |
| --- | --- | --- | --- |
| `''` | a new session | pending (no outcome yet) | no try |
| `pending` | the close's deferral; a daemon stop during an automatic try; an automatic try that ended without a delete, while fewer than 2 ended | pending | tries again |
| `kept` | a kept record (an owner's try, not asked, no harness session); a pending outcome after 2 ended tries; a close without a host | kept: detail | none; the owner's purge |
| `deleted` | a deleted record | deleted | none; final |

`''` takes the state of the first record. `pending` takes the state of
each next record, until 2 ended tries turn pending into `kept`. `kept`
changes only by the owner's purge, to `deleted` or `kept`. `deleted`
never changes. The count beside the state is known, or unknown (task.R198)
until the journal gives it (task.R201): the driver tries only a
`pending` session with a known count. `harness_seen` (task.R202) goes
from `''` to `created` or `none` by the imports; from unknown only by a
session record (`created`) or task.R201.

## Code map

The columns are in baseline.go;
`CleanupPending`, `AutoDeleteTries` and `Outcome` are in types.go;
`ReconcileCleanup`, `CleanupReview` and the `harness_seen` writes are in
sessions.go; `Session.KeepSession`, `Cleanup`,
`CleanupDetail`, `Retired`, `ObsCleanup` (`importCleanup`), `Unretired`, `Retire` and
`PurgeCandidates`, `MarkNeverStarted` (sessions.go); `closeContext`
(lifecycle.go); `harnessSessionOf` and the context insert
(store.go); `KeepExecutorSessions` (settings.go).
