# Executor driver: session settings

## Purpose

How the driver gives a session its settings: the host spec from the
context's configuration snapshot, its title, and the context
adjustments that go with a prompt, their refusal and their side
effects. Part of the executor module; its purpose, other rules and code
map are in executor.md.

## Rules

- executor.R9: A context adjustment newer than the last one applied goes with
  the next prompt (host.R17), carrying only the values requested since then;
  the others are the session's verified targets. Every accepted prompt records the settings the
  host reports in effect, and those unverified; a success also records the
  revision as applied. A `settings` refusal records the revision as answered
  with the error, not applied, and marks the attempt unsent, failing its task
  with the reason and with "New turns in this context wait until you call
  adjust again." (`AdjustHeld`), since the result notice may be all the
  originator reads; new turns then wait until a new adjust replaces it
  (task.R51). Tests: `TestAdjustAppliedBeforeNextTurn`, `TestAdjustRefusedAtApplyTime`,
  `TestAdjustAfterResolvedRestore`.
- executor.R44: A context whose new session no longer lists the model of
  its targets fails its turn before work with the host's sentence naming
  what the session offers (host.R80); a follow-up that names a model it
  offers runs (host.R81), and the task shows the model asked for and the
  one that ran. A failed revision's model never runs a later turn.
  Tests: `TestContextContinuesWhenItsModelIsGone`, `TestFailedRevisionModelNeverRuns`.
- executor.R11: After a prompt whose adjustment the host applied, the driver
  passes the revision and its requested values with the settings in effect;
  one ledger transaction records the settings now and answers the revision.
  The revision's side effects come only from its `settings_adjusted`
  record, imported in journal order before the turn's prompt intent
  (task.R72). A setting whose value changed from the record's `before`
  without being requested (Claude's
  effort moving with the model) is that adjustment's side
  effect: allowed when the profile does not constrain it (host.R17), and shown
  in task and context views as `adjustment.sideEffects` (human `task show`:
  `side effects` rows), such as `effort: xhigh (changed by model switch)`,
  until the next applied adjustment (task.R51). Tests:
  `TestAdjustSideEffectIsShown`, `TestAdjustKeepsProfileConstraints`,
  `TestShowAdjustmentNamesSideEffects`.
- executor.R12: A session's host spec is built from its context's
  configuration snapshot (task.R28), recorded at delegation: an owner who
  edits `profiles.json` later changes nothing for it, also across daemon
  restarts. A context without a snapshot does not start (executor.R41).
  Each `settings_applied` record is imported with its
  launch facts (task.R57); the effective options come only from it. The
  driver's timing options (drain, recovery, cancel, steer receipt and steer
  overdue, in milliseconds) go into every spec it writes, so tests shorten
  the host's windows end to end; zero keeps the host defaults. Tests:
  `TestProviderDelegateRequestedThenEffective`, `TestHostConditionClearsWhenNoWorkWaits`.
- executor.R41: A context without a configuration snapshot (an older Cuejack
  recorded it) has no profile: the driver never looks one up by name, so
  its session cannot start and its work shows the host condition "context
  … has no configuration snapshot". A host that already has its spec
  starts from the spec. Test: `TestHostConditionClearsWhenNoWorkWaits`.
- executor.R36: A new spec's `title` (host.R67) is the title of the
  context's first task that has one, else the context workspace's display
  name. Test: `TestSessionSpecCarriesTheContextTitle`.

## Code map

- `internal/executor/driver.go`: session loops and steps, host launch, import, relays, prompts and turn text.
