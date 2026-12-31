# Service: the delegate shape and its settings

## Purpose

The one shape of `delegate` (R11), its refusals by cause (R231), its
request key and repeats (R15), the
model and speed an adjust or a delegate asks (R150-R152, R37), the
context's profile (R145), the reports a delegate accepts (R136) and
what it says of them (R207, R228). Roles,
errors and lists are in service.md.

## Rules

- service.R11: `delegate` has one shape. Without a context it needs a
  provider or a profile (else `invalid_argument` listing both) and an
  existing absolute cwd; it resolves the configuration (host.R19; the
  mode always set, discovery.R7) and records the snapshot; the catalog
  refuses nothing (discovery.R4). Stage-1 refusals name the
  allowed values. A reused context is compared only with its stored
  identity and snapshot. `adjust` accepts only values the owner limits
  allow (none: any) and, once the session reported its configuration,
  that it offers (else `invalid_argument`; an effort with a model is left
  to the host; a model as R150); the driver applies it before the next turn (service.R17,
  executor.R9). A message to a busy task: `steer` as messages.R16,
  `reject` is `conflict`, `interrupt` as messages.R11. `close` is refused
  while a task in the context is active or uncertain. `resolve` takes an
  optional `confirmStopped` (the owner's assertion, task.R37), records
  the request and waits up to 8 s for the host: it returns the task once
  the host confirmed, `conflict` with the host's reason when it refused
  (for example execution processes still running), or `unavailable`
  while it has not answered; the ledger never declares success first.
  Tests: `TestResolveRefusedWhileExecutionLives`,
  `TestUncertainThenOwnerResolve`, `TestOriginatorScoping`,
  `TestMalformedRequestsCannotQueueWork`, `TestCatalogIsAdvice`.
- service.R231: A refused `delegate` (a swarm's too) or `send`
  names each field that broke a rule, never a list of every rule: the
  field, its value as given where safe (task.R262; quoted when it has a
  space, a quote or a control character), what the context has and the
  next step, one sentence each; fields that do not go with the same other
  field share one sentence with their values (`branch topic/green and
  keepSession false do not go with contextId.`), and each next step is
  said once. The text is built from the typed causes (`refused`), in
  `translate` for every ledger refusal and for the service's own checks
  of fields that go only with a new context (branch, defaultBase,
  keepSession, routine), a peer task, a workspace and a swarm's call. A continuation's base that differs says, for
  example, "base merge/ip does not match this context's base main. A
  context keeps its base. To work from another base, have the executor
  rebase, or delegate a new context." A cwd that is not a directory is
  named by its value. The whole error body, as `EncodeJSON` writes it,
  fits `MaxErrorBody` (4096 bytes), the local client's read bound: values
  are cut first (1024, 256, 64, then 16 bytes, a cut marked "..."), then
  only the first 8 causes are kept (fewer if needed) and the text says
  how many more fields are not valid. The code stays `invalid_argument`;
  only a field Cuejack sets keeps a plain "The request is not valid.".
  Tests: `TestRefusalsNameEachCause`, `TestSendRefusalsSayWhatToDo`,
  `TestPeerTaskThroughTheService`, `TestToolRefusalNamesTheCause`,
  `TestNounVerbCommands`, `TestLongRefusalCrossesTheSocket`.
- service.R150: An `adjust` (or a follow-up's) model that the session's
  last reported list lacks is not refused when the provider declares that
  its adapter resolves models (`host.ResolvesModels`, host.R80): the
  session decides before the next turn, and a refusal there names what it
  offers. Otherwise such a model is refused at once with the list (R11).
  Test: `TestResolvedModelShowsAskedAndRan`.
- service.R151: The owner's lists limit the asked value, on every request
  path (delegate, follow-up, adjust), before the session sees it.
  Allowing an alias authorizes the adapter's resolution of it (host.R80);
  the resolved id is not checked against the list again. An owner who
  wants a pinned model lists its concrete id. Test:
  `TestOwnerLimitsTheAskedModel`.
- service.R152: A turn's source of a setting is the request that set its
  target (host.R83), never a comparison of asked and ran values; the
  origin decides. Launch: the launching call is `call` for the task that
  launched the context (its first) and `context` for every later task,
  also when its own call names the same value; else the snapshot's
  source. Revision: the override's `by` for the category (the task whose
  call named it is `call`, an adjust `adjust`); a merged
  pending revision keeps each category's own `by`. A cleared speed has its
  own source; no origin is `harness default`; no origins (a turn from
  before), a target with no request, or no `by` is `unknown`. Tests:
  `TestTurnSourceReadsTheRequest`,
  `TestOldOriginsStayUnknownUntilARequest`,
  `TestSameLaunchValueStaysTheContexts`,
  `TestFailedOrOverwrittenCallKeepsTheTrueSource`,
  `TestResolvedSourceSurvivesFailedModelRevision`,
  `TestAdjustAfterResolvedRestore`,
  `TestResolvedModelSourceFollowsTheRequest`.
- service.R15: A keyless `delegate` or message to a task gets a minted key. An
  identical request of the same originator within `KeylessWindow` (10 minutes,
  task.R42) returns the original, its key and `deduplicated: true`. A caller's
  key matches only itself; a new key is new work. `delegate` matches before
  stage-1 resolution (R11), so a retry outlives a changed or removed profile.
  A message matches before live peer observation, so its stored receipt
  survives name errors.
  Tests:
  `TestKeylessRequestsAreDeduplicated`, `TestRequestKeyRetry`,
  `TestRetryOutlivesProfileChange`, `TestPeerMessageRetrySurvivesNameFailure`.
- service.R37: `speed` on delegate and adjust (host.R27, task.R72). A
  generic agent, a provider without speeds or a value not a tier is refused
  with a plain error; a speed the model lacks fails the task before work
  (stage 2; the catalog refuses nothing, discovery.R4); an adjust's speed
  alone, against the session's model. Sources as service.R29 (`Cuejack default`
  when no call, profile or providers entry names one; `profile` for
  either), plus the model change that cleared it and `changed by the
  harness`. `providers` lists each provider's `speed` (tiers,
  default, or why none) and each model's `speeds` (discovery.R8). Tests:
  `TestSpeedRefusals`, `TestModelChangeClearsSpeed`.
- service.R136: A delegate referencing the caller's finished tasks or
  continuing its context accepts their completed reports (task.R147-R149).
  `accepted` lists them when nonempty; tool descriptions say so.
  Success, including exact repeats and peer delegation, runs settled-notice
  withdrawal for that caller (codex.R47). Refusal accepts nothing and starts
  no cleanup. Explicit `accept` then answers `alreadyAccepted`. Tests:
  `TestFollowUpAcceptsWhatItConsumes`,
  `TestPeerFollowUpWithdrawsSettledWake`, `TestAcceptTasksWithClose`,
  `TestAcceptanceWithdrawsSettledWake`,
  `TestBranchesViewBoundKeepsTheNewestTasks`,
  `TestBranchesViewFollowsTypedReports`.
- service.R207: A local delegate's first answer has `referenceCuts`: each
  referenced report its brief turn will not carry whole (executor.R15),
  with its size and the bytes that go, from `executor.ReferenceCuts`, the
  function that cuts the brief, over the reports the ledger holds at the
  call; and `referencesWaiting`: the referenced tasks with no report that
  have not ended, whose cut is not known and whose report can make the
  named shares smaller (as with start `workspaceIdle`). Nothing when all
  go whole. A repeat computes neither (reports may have come since;
  `accepted` is not repeated either, R136) and sets
  `referenceCutsNotRepeated`: the store's outcome (task.R225) decides it,
  in `delegateAnswer` alone, for the early lookup and for a repeat that
  lost the race to commit; only a new task gets the limit warning and its
  new workspace's detail. `ReferenceLines` says them for MCP and CLI.
  A read failure leaves them out. Tests:
  `TestDelegateNamesCutReferences`,
  `TestDelegateRepeatDoesNotRecomputeCuts`,
  `TestKeyedRepeatThatLosesCommitRace`,
  `TestReferencedReportsAreCapped`,
  `TestDelegateResultNamesCutReferences`.
- service.R228: A new local task with start `workspaceIdle` and
  `referenceTaskIds` gets `newerTask` (`taskId`, `state`) on its first
  answer when its originator holds an open task (submitted, working,
  input-required) in another context of the workspace that arrived after
  every referenced task: the usual case is a re-review delegated with the
  previous round's reference beside the worker's new fix task. The
  delegation's transaction reads the facts (`task.NewerOpen`: the newest
  such task and the newest reference, by ledger sequence); `newerTask` in
  wire.go is the one check. The delegate still succeeds (the caller may
  mean the old report); the task does not wait for that task (task.R70).
  `NewerTaskLine` says it for MCP (`newerTask`, "To review T (STATE in this
  workspace, newer than every task you reference), cancel NEW and
  delegate again with T in referenceTaskIds.") and the CLI (`--ref`). A
  repeat has none. Not covered: a re-review that arrives before the fix
  task. Tests: `TestDelegateNamesNewerOpenTask`,
  `TestDelegateResultNamesNewerTask`.
- service.R145: A context's profile is its configuration snapshot only.
  A context without one (an older Cuejack recorded it) has none, never
  the profile of its name: an adjustment and a continuation that names
  options are `unavailable` ("the context has no configuration
  snapshot"). Test: `TestContextWithoutSnapshotHasNoProfile`.

## Code map

`internal/service/tasks.go` (`Delegate`, the request key and its repeat,
the accepted reports) and `internal/service/profiles.go` (`Adjust` and
its model and speed checks), both mapped with service.md;
`internal/service/invalid.go` (`refused`: the text of each cause, R231).
