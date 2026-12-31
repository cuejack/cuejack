# Host: speed tier

## Purpose

How the host sets, holds and observes a session's speed tier. Part of the
host module; its purpose, other rules and code map are in host.md. The
other settings rules are in host-profiles.md.

## Rules

- host.R27: The speed tier is Cuejack's settings category `speed`
  (decision 2026-10-09). The plugin names the option (`Hosted.Speed`):
  codex-acp `fast-mode`, claude-agent-acp `fast`; `off` is `normal`, and
  `fast` (codex-acp 2.16.0's select) or `on` (Claude) is `fast`. A
  generic agent has none. Only a model that lists no speed option runs
  at `normal`. A current value without a tier (Codex `ultrafast`, which not
  every account has), or none, is `unknown` in the settings in effect, the
  observations and the journal, so a speed verified before cannot stand;
  `unknown` is never a tier, a choice or a target, and a target it meets is
  unmet, not cleared.
  - Targets: every session of a provider with a speed gets one: the
    call's (`speedSource` call), else the profile's or entry's
    (`profile`), else `normal` (`Cuejack default`). Codex `config` may not set
    `service_tier`.
  - Every setup, restore and adjustment sets the target speed after the
    model, named or not, also when the adapter reports it in effect.
  - A target the model in effect lacks is cleared to `normal` unless
    this call names it (the delegation's call at the first setup, the
    revision at an adjustment); the targets hold the cleared value
    (`cleared` on the setup and adjustment records, `settingsCleared` in
    the reply). A named speed the model lacks fails. The speed never
    causes a side effect.
  - Each adapter keeps the latest configuration it showed, in the order
    it showed it (`config_option_update`, or a successful
    `set_config_option` answer's `configOptions`; acp.R1); an error or an
    answer without them shows nothing, a read-back that differs from the
    value set is still the adapter's state, and frames of a former
    adapter are ignored. Settings committed as in effect (a setup,
    restore or adjustment record, also after a failure) are that state,
    never unapplied targets. A different speed then or later is journaled
    `settings_changed` (`by: harness`, the adapter's value, on the turn
    it came in); the settings in effect and the next turn show it
    unverified, source `changed by the harness`. The target is applied
    again only at the next adjustment or restore. An adjustment keeps
    `before` (task.R72); the reply carries only the settings now and the
    last revision answered, never a revision's own evidence.
  Tests: `TestSpeedIsSetEvenWhenInEffect`,
  `TestCommitComparesTheLatestAdapterState`,
  `TestOldAdapterAnswerIsIgnored`,
  `TestUpdateBeforeARefusedSpeedStands`, `TestFailedSetupObservesState`,
  `TestReplyCarriesCurrentSettingsOnly`, `TestSpeedIsPinnedAtSetup`,
  `TestExplicitSpeedWinsOverOwnerConfig`, `TestSpeedAdjustAndRestore`,
  `TestModelChangeClearsSpeed`, `TestSpeedRefusals`,
  `TestHarnessDropsFast`, `TestHostedCodex`, `TestHostedClaude`,
  `TestFollowUpModelClearsInheritedSpeed`, `TestUnmappedSpeedIsUnknown`.

## Code map

- `internal/host/speed.go`: the speed category over the plugin's option (host.R27).
