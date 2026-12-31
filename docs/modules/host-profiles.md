# Host: profiles and settings

## Purpose

The host's profiles, providers, adapter environment and verified settings. Part of the host module; its purpose, other rules and code map are in host.md.
What differs per harness comes from its hosted plugin (harness.md): the
rules below that name Claude or Codex describe the plugins in
`internal/harness/{claude,codex}/hosted.go`, which the host reaches only
through `harness.Hosted`.
The speed tier (host.R27) is in host-speed.md.

## Rules

- host.R12: Profiles are owner configuration.
  - Strict: unknown fields are rejected. The adapter command, `path` (the
    harness binary) and `worktreeRoot` are absolute, or in a file `~/…`, `./…`
    or `../…` (its directory); a bare name is refused. `path` and `config`
    (harness settings) need a provider, whose plugin checks them
    (`Hosted.Check`). `path` is required: the adapter set
    brings no harness program (adapters.R3). Claude: it becomes
    `CLAUDE_CODE_EXECUTABLE`, which the env may not set; `config` takes only
    `advisor` (host.R40). `Unavailable` names a non-executable command or
    `path`.
  - Every adapter applies the session's targets (profile settings plus applied
    adjustments, host.R17) through config options by category: mode, model,
    thought level (`session/set_mode` only without a mode option). Values are
    checked as offered first; a thought level set with a model, against the
    options the model change reports. Each `set_config_option` answer must
    report the value current, and every target must hold at the end, except a
    side effect the owner's limits allow (no limit: any). A `set_mode` mode is
    recorded `unverified`.
  - Both CLIs ask before every MCP call. The plugin names the bridge's
    tools as its adapter does (`Hosted.BridgeTools`): Claude auto-allows
    `mcp__cuejack_executor__task_done`, `__ask`, `__send` and read-only
    `__task`. Codex requests carry no tool identity,
    so its wrapper declares the bridge in full (`enabled = true`) with
    `tools.task_done`, `tools.ask`, `tools.send` and `tools.task` each set
    `approval_mode = "approve"`; socket and incarnation come
    through `env_vars`.
  - The bridge server is `cuejack_executor` in every harness, reserved in
    Codex `config`, apart from the originator server `cuejack` an owner's
    config may define; there it refuses nested delegation (host.R16).
  - Codex: an executor keeps the owner's features (plugins, remote plugins,
    apps): it is a full Codex session (decision 2026-10-09). Only discovery,
    in its temporary home, turns them off, so it contacts no remote service.
    Codex reads config at app-server startup, so the profile's `config`
    becomes sorted `-c key=value` flags in a generated
    `CODEX_PATH` wrapper that execs `path`
    (`<state>/profiles/<name>/codex-<hash>`, atomic, 0700, reused). The
    owner's Codex config is never edited; `CODEX_CONFIG` is unused.
  - Host start (`setupSession`) refuses an adapter that does not speak
    protocol 1 or support `session/load`.

  Tests: `TestProfiles`, `TestUnsupportedSettingFailsExplicitly`, `TestModelDependentThoughtLevel`,
  `TestModeWithoutReadBackIsUnverified`, `TestSettingsResetByModelChangeRefused`, `TestSetupRefusesAnAdapterWithoutRecovery`,
  `TestCodexWrapper`, `TestCodexBridgeConfig`, `TestCodexProfileUsesWrapper`, `TestProfilePathsResolve`,
  `TestHostedClaude`.
- host.R16: Every adapter environment carries `CUEJACK_ROLE=executor` exactly
  once, and the session's `CUEJACK_SESSION_INCARNATION`. Neither the
  daemon's nor the profile's environment can remove or change them. An originator MCP server started inside the session sees it and
  refuses nested delegation (mcp.R13). For Codex,
  the marker reaches MCP servers only through `env_vars`, which
  `integrate codex` writes. Claude passes its environment to MCP servers.
  Tests: `TestAdapterEnvMarksExecutors`, `TestCodexBridgeConfig`; validation:
  `originator-push`.
- host.R65: An adapter does not inherit the credential variables of other
  harnesses (harness.R43): `AdapterEnv` applies the launch environment
  (`Registry.Environ`, harness.R44) to the daemon's environment before it
  adds the profile's env, so neither the adapter
  nor anything its executor runs (shell commands, Codex shell snapshots)
  gets them. The provider's own credential variables pass, and a generic
  ACP agent gets none of the declared ones. A value the profile's adapter
  env sets passes: that is the owner's explicit choice. Discovery passes
  no credential at all (its allow-list). Tests:
  `TestAdapterEnvDropsForeignCredentials` (synthetic plugins).
- host.R17: A prompt may carry next-turn settings with a revision, applied once
  after admission and before the intent, and journaled (`settings_adjusted`:
  requested, in effect, error) before answering. Requested values must hold
  exactly; other targets too, except a side effect the owner's limits allow
  (never a target, except the effort: the efforts offered depend on the
  model, so a successful call's effort in effect, or none, is the target
  from then on, as a cleared speed is, host.R27). A failure refuses the prompt (`settings`, no intent), also on
  repeat; only a success extends the targets. Replies carry the settings in
  effect, those unverified and the last revision. A new adapter restores the
  targets, verified, without an earlier adapter's mode observation; an
  unlisted model as host.R80. Tests:
  `TestNextTurnSettingsApplied`, `TestNextTurnSettingsRefused`,
  `TestAdjustKeepsProfileConstraints`, `TestRestoreIsVerified`,
  `TestModelResolvedByTheAdapter`, `TestRestoreSetsUnverifiedModeAgain`,
  `TestCrashAtEachJournalStep`.
- host.R19: `providers` entries hold an adapter, binary (`path`), optional default
  `model`/`effort` and limits (`modes`, `models`, `efforts`): a list
  limits only when given, `modes: []` is refused, listed modes are the
  mode ceiling. An entry fills its profiles' gaps, inside its lists. Else a
  provider takes only adapter and binary from agreeing profiles. Profiles
  never restrict (an `adjust` key fails in any spelling); an entry's `mode`
  fails, naming the daemon setting. `Resolve` takes a provider, a profile
  or both; a profile is bound to its provider ("drop the profile or use
  provider X"); provider < profile < call, inside the owner's lists (else
  `OptionError`); an unset model or effort stays unset. The mode is always
  set and held exactly (discovery.R7). The snapshot holds the owner's lists
  (adjustments), `constraints`, `modeSource` and the seed's
  `highPermissionModes` (refused in the file). Renamed keys fail naming the
  new key (no alias). The providers are the hosted plugins
  (`Registry.HostedNames`). Tests: `TestProviderConfig`, `TestLaunchFromProfiles`,
  `TestOneDelegateShape`, `TestFileProfileFields`.
- host.R20: Setups journal `settings_applied` with `before`. Every setup,
  restore and adjustment holds requested categories exactly and the mode in
  the ceiling. A failed setup journals
  `error` and `unmet`, replays no state, refuses its prompt naming applied,
  unknown and unmet values; no rollback. Tests:
  `TestUnsupportedSettingFailsExplicitly`, `TestRequestedValuesHoldExactly`,
  `TestModeCeilingCheckedBeforeWork`.
- host.R40: Every Cuejack-hosted Claude session leaves the server-side
  advisor tool to Claude Code's settings by default, through a profile or
  a provider (decision 2026-10-19, amended 2026-10-31). Absent or true
  `config.advisor` adds no advisor environment variable. Only a profile's
  `config: {"advisor": false}` sets `CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1`
  in the adapter env (`LaunchEnv`, over an inherited value; discovery too).
  The owner's own sessions and settings are untouched. Any other key, a
  non-boolean value, or this variable in the profile's adapter env is
  refused. `Without` names `advisor` only with `advisor: false`:
  `provider list` (WITHOUT), the full `provider` entry (`without`) and
  `daemon serve`'s profile report show it; the compact `providers` list
  does not (mcp.R42).
  Tests: `TestHostedClaude`, `TestClaudeAdvisorOff`, `TestProfiles`,
  `TestProfilesListWhatTheyTurnOff`, `TestProvidersCompactByDefault`,
  `TestServeReportsProfiles`.

- host.R42: `UpdateProfiles` is the one revision-checked write of a
  profiles file. It holds a lock file beside it (`profiles.json.lock`)
  across the whole read-modify-write, so writers that use it run one at a
  time; the edit sees the file as read. The result must load
  (`ParseConfig`) and is written with the old mode (0600 when new) by
  `atomicfile.WriteChecked` (atomicfile.R3); a committed write that is
  not durable is reported as written, with its error (atomicfile.R2). Just before the rename the
  file is read again; if
  it is not the bytes the edit saw (a hand edit, or a writer without the
  lock), the write fails with `ErrProfilesChanged` and the newer file
  stays. Residual (a weaker guarantee for editors that do not take the
  lock): a hand save in the instant between the final check and the
  replacement is replaced; the window is between two system calls.
  `LoadConfig` records the digest of the bytes it read (setup.R7); the
  daemon's reloads are host.R47. Tests:
  `TestUpdateProfilesRefusesAChangedFile`,
  `TestUpdateProfilesSerializesWriters`,
  `TestUpdateProfilesNotDurableIsWritten`.

## Code map

- `internal/host/profile.go`, `internal/host/provider.go`, `internal/host/settings.go`: profiles, providers, settings.
- `internal/host/profilesfile.go`: the revision-checked write and the digest (host.R42).
- `internal/host/speed.go`: the speed category over the plugin's option (host.R27).
- `internal/host/launch.go`: the adapter environment.
- `internal/harness/hosted.go`, `env.go`, `catalog.go`: the hosted capability, the bridge and role environment, the catalog types.
- `internal/harness/codex/hosted.go`: the Codex wrapper, flags and discovery config (with its feature lockdown).
- `internal/harness/claude/hosted.go`: `CLAUDE_CODE_EXECUTABLE`, the advisor switch (host.R40) and the bridge's tool names.
