# Host models

## Purpose

How a session's model is chosen when the session's list differs from what
was asked. The session is the truth: the catalog (discovery.R4) is advice,
and the model a session lists depends on the owner's harness configuration.
Settings in general are host.R17, R20 (host-profiles.md) and R27 (host-speed.md).

## Rules

- host.R80: A model the session does not list is sent to the adapter only
  when the provider plugin declares that its adapter resolves model values
  (`harness.Hosted.ResolvesModels`; Claude yes, claude.R88; Codex no:
  codex-acp resolves no alias, and takes an unlisted id only when it equals
  the current model, as a no-op). Such a value always goes to its setter,
  also when the adapter reports it in effect: only the setter's answer
  says which listed model runs for it. The listed value that answer
  reports in effect replaces the asked one in the targets, at a first
  setup, an adjustment and a restore; the asked value stays as the
  request, so the task shows what was asked and what ran; the target
  keeps the origin of the request that asked (R83). An answer that
  reports no listed model in effect fails. A refusal by the adapter, or
  any unlisted model without the declaration, fails before work with one
  sentence (R82): `the session does not offer model "x"; it offers:
  <value> (<description or name>); ...`. Core names no harness and no
  model. This replaces the "declared equivalent" rule (same name and
  description before and after a load), which a list changed between
  configurations did not match. Tests: `TestModelResolvedByTheAdapter`,
  `TestUnlistedCurrentModelIsSet`, `TestNextTurnSettingsRefused`,
  `TestUnsupportedSettingFailsExplicitly`,
  `TestResolvedModelShowsAskedAndRan`, `TestAdjustAfterResolvedRestore`,
  `TestAdapterResolvesModels`.
- host.R81: The session's targets are the settings its last successful
  setup or revision left (host.R17), the launch's before any success;
  a refused setup or revision leaves them. A setup for a prompt whose
  pending revision is newer than the last answered one sets nothing and
  leaves every target to that revision (`deferred` on the setup record):
  the one adjustment path applies the revision with its own strictness,
  speed rules and the owner's mode ceiling, and restores each target
  mode, model and effort the revision does not name that differs from
  what the adapter has now; a restored model carries the effort target in
  the same call, compared after the model setter ran (which may move the
  effort), as a setup does. So a continuation's explicit values replace
  the context's for the session it opens, and a context whose first
  setup failed on a value the session does not offer is corrected
  without a new context; a refused revision never leaves the next one on a
  value only the refused one named. A restored effort the model in effect
  after the revision does not offer is not set unless it was requested: the
  side-effect rule decides (host.R17). Without a pending revision the setup
  applies every target as always, and fails as R80 says on an unlisted model;
  every turn then fails the same way until a follow-up names an offered value.
  Tests: `TestSetupTakesTheFollowUpModel`, `TestFailedRevisionLeavesNoTarget`,
  `TestFollowUpModelClearsInheritedSpeed`,
  `TestContextContinuesWhenItsModelIsGone`,
  `TestContinuationReplacesUnofferedSettings`,
  `TestRefusedRevisionKeepsTheContextMode`,
  `TestModelSwitchDropsTheEffortTarget`, `TestRestoredModelKeepsItsEffort`,
  `TestFailedRevisionModelNeverRuns`, `TestDeferredSetupKeepsOrigin`,
  `TestResolvedSourceSurvivesFailedModelRevision`.
- host.R82: Settings refusals are bounded. The list of offered values
  (any select category) keeps the asked value and the first listed values
  that fit 2 KiB as JSON encodes the sentence; each label is cut to 64
  bytes; a value longer than 128 bytes is left out, since a cut id cannot
  be asked for; a shorter list ends with `(N of M shown)`. Every other
  value quoted in a settings error is cut to 128 bytes, and an adapter's
  error text to 256 bytes, keeping the error as the cause. Test:
  `TestRefusalIsBounded`.
- host.R83: Each target has an origin, the request that set it: the
  launch (the session's first setup), or the adjustment revision whose
  applied values name the category. Targets and origins are one value
  (`TargetSet`, journaled as `targets` and `origins` in every setup and
  successful adjustment record), built only by `next`. A target that is
  kept, restored, left to a pending revision (R81) or resolved again (R80)
  keeps its origin; a failed revision changes none; a speed cleared for
  the model is marked `cleared`. An effort the adapter moved as a side
  effect of a successful call, which becomes the target (host.R17), has
  the adapter as its origin (`adapter`; its source is the harness
  default); one that stayed keeps its origin. A record from before origins has none:
  its targets' origins are unknown, and stay so across restores until a
  request sets the category; nothing is derived from older records.
  Tests: `TestTargetOriginsFollowTheRequest`,
  `TestAdoptedEffortIsTheHarnessChoice`,
  `TestDeferredSetupKeepsOrigin`,
  `TestOldOriginsStayUnknownUntilARequest`.

- host.R92: A generic profile (no provider) has no discovery run: no
  session starts to read a catalog. Its catalog is the configuration that
  an adapter of the profile offered last, by update order (`config_seq`),
  as the ledger keeps it per session (`configOptions` and `modes`, with
  `config_at` for display):
  `SessionCatalog` gives its modes, the mode and model in effect, its
  models, and the efforts of the model in effect only (efforts can depend
  on the model; another model's are not known, null). The profile's
  listing (`providers`, service `Profile.catalog`, source `session`,
  `probedAt` the record's time) shows it with a note; the compact MCP list
  gives `offered`, fitted to its budget, and its detail the whole catalog
  (mcp.R41, mcp.R42). Staleness rule: the values are as old as
  `probedAt`; a read never refreshes them; the next session of the
  profile that reports its options does; a profile edit does not clear
  them. They are advice: a value the session does not offer still fails
  before the turn with the valid ones (host.R80, host.R17). Tests:
  `TestGenericProfileDoor`, `TestProvidersCompactByDefault`,
  `TestCompactProvidersOfferedOfAGenericProfile`.

## Code map

- `internal/host/discover.go`: `SessionCatalog` and `offeredCatalog`
  (R92, shared with discovery); `internal/task/sessions.go`:
  `ProfileConfig`; `internal/service/profiles.go`: `sessionCatalog`.
- `internal/host/models.go`: `ResolvesModels` (the plugin's declaration),
  `TargetSet` and `next` (R83),
  `notOffered` and the bounds (R82), `listed`.
- `internal/host/settings.go` (`setSettings`): the resolution
  (`settingsCall.resolves`).
- `internal/host/host.go`: the setup's deferral (`setupSession`) and the
  target model of a revision without one (`adjustBeforeTurn`).
