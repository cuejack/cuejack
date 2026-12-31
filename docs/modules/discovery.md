# Discovery

## Purpose

Tell orchestrators what each provider offers, without spending quota: the
daemon reads each provider adapter's session configuration (models with
descriptions, the efforts each model offers, modes) with no prompt, keeps it
in the ledger with its time and the adapter and harness versions, and keeps it
fresh. Before the first read, each provider plugin's seed catalog stands in,
and the seed alone marks the high-permission modes, which tasks and views
show. The `providers` listing (service.R12) reads it. It is advice: it
never restricts a delegation, since a session's offer depends on the
owner's harness configuration, which discovery does not read (R1, R4).

## Rules

- discovery.R1: `host.DiscoverCatalog` runs the provider's adapter with
  `initialize` and `session/new`, sets each listed model in turn with
  `session/set_config_option` and reads the options again (efforts
  depend on the model). It sends no prompt. It runs in a new temporary
  home and working directory, without the profile's `config`; the plugin
  prepares the home (harness.R2; Codex gets a sign-in-free model
  provider at an address nothing listens on, so it lists its built-in
  catalog). It lists the harness's own catalog, not models only the
  owner's configuration or account adds; the listing adds those from
  the provider's last session (R12). Tests:
  `TestDiscoveryReadsTheCatalogWithoutAPrompt`; validation:
  `scripts/smoke.py`.
  - Environment: an allow-list. From the daemon only PATH, `LC_*`, LANG,
    TZ, TERM, USER, LOGNAME and SHELL; from the adapter env nothing
    owner-specific (a home, `*_HOME`, `*_CONFIG_DIR`, `XDG_*`, cloud
    prefixes, each hosted plugin's `OwnerEnvPrefixes`, or a
    name with KEY, TOKEN, SECRET, PASSWORD, AUTH, CREDENTIAL or COOKIE);
    then Cuejack's own variables (the role marker and every plugin's
    `LaunchEnvNames`); last the temporary HOME, each plugin's `HomeEnv`
    under it (CLAUDE_CONFIG_DIR, CODEX_HOME), TMPDIR, and each plugin's
    `TempEnv` at that TMPDIR (CLAUDE_CODE_TMPDIR: Claude Code writes its
    temporary files there, else under /tmp/claude-UID whatever TMPDIR
    is). Tests:
    `TestDiscoveryEnvIsAnAllowList`, `TestDiscoveryKeepsTheOwnersHome`.
  - Cancellation: ctx and a two-minute bound end the run; at the end the
    pipes are closed and the process group killed at once, so a write
    the adapter does not read cannot hold it, nor shutdown. The
    `--version` check runs in its own process group under the same
    deadline; the whole group is killed by its group id at the deadline
    and again after the reap. Output a helper outside the group still
    holds at the deadline leaves the version unknown (one line says so),
    never fatal. Residual: a helper that left the group (setsid)
    outlives the check. Tests: `TestDiscoveryDeadlineEndsABlockedWrite`,
    `TestVersionCheckCannotHang`, `TestRunGroupKillsItsGroupOnEveryEnd`.
  - Cleanup: descendants are recorded by pid and start time after each
    step and every 500 ms; at the end the group and each of them
    (identity checked) are killed, the adapter reaped, and all confirmed
    gone, a pid only by `kill(pid, 0)` ESRCH. A snapshot, check or kill
    that fails, or a process still running, makes the run an error
    ("cleanup could not be confirmed: …"), recorded for the provider
    (discovery.R2), and its catalog is not kept. The temporary directory
    is always removed. Residual: a deadline kills the group before the
    last snapshot, so a process that left the group since the previous
    snapshot is not seen and outlives the run. Tests:
    `TestDiscoveryKillsWhatTheAdapterStarted`,
    `TestUnconfirmedCleanupIsAFailure`.
- discovery.R2: The daemon (when it drives sessions) starts one refresh per
  available provider in the background at start; startup never waits. A
  listing calls `Ensure`, which starts a refresh when the catalog is missing,
  older than a day, read with another launch configuration than now, or from
  another adapter or harness binary than installed now (a fingerprint of the
  adapter command and arguments, its env, the harness binary and config, as a
  hash only, and of the binaries' paths, sizes and modification times; a
  providers entry changed while the daemon runs, host.R47, makes it stale), or
  failed; but a failure less than a minute old holds every refresh, a stale
  catalog's included, and the listing keeps the last good catalog and the
  failure. It never waits, and says `refreshing` and `stale`.
  One provider runs one refresh at a time. A failure is logged and recorded
  for that provider only (`error`, `failedAt`); the last good catalog stays.
  An unavailable or unconfigured provider is never run. Test:
  `TestRefreshScheduleAndFailures`, `TestChangedLaunchConfigurationRefreshes`.
- discovery.R3: The ledger keeps one row per provider (`provider_catalogs`):
  the last good catalog (at most 1 MiB), its time and fingerprint, and the
  last failure (at most 4 KiB) with its time. A success clears the
  failure. Test: `TestCatalogRecords`.
- discovery.R4: Every listed value keeps its source: the owner's limits are
  `owner`; the catalog is `adapter` with `probedAt`, else `seed` (R5), else
  `unknown`. The catalog is advice: stage 1 refuses no model and no speed
  because of it; only the owner's limits refuse there (host.R19). The
  session decides at stage 2 (host.R80): a value it does not offer fails
  the task before work, naming what it offers. A clean-home catalog cannot
  see the owner's harness configuration, which changes the models a
  session lists (a session can list a model by its full id and not by its
  alias). Tests: `TestCatalogIsAdvice`, `TestProvidersShowTheSeed`,
  `TestProviderOptionsValidatedInTwoStages`, `TestOriginatorToolsOverStdio`.
- discovery.R5: Each provider plugin (`harness/claude`, `harness/codex`)
  ships a seed catalog (`seed.json`, embedded): the models with the efforts
  of each, and the modes, each with a one-line STE description, taken from
  the adapters' own lists in the probe evidence. A mode that skips the
  owner's approvals carries `highPermission`: Claude `auto` and
  `bypassPermissions`, Codex `agent-full-access`. Claude Code keeps some
  checks in `bypassPermissions`. One of them, a dangerous `rm` or `rmdir`
  (for example `rm -r` on a `$(...)` path), makes no approval request from
  claude-agent-acp 0.120.1 on: the adapter denies the command and tells the
  agent to rewrite it with a safe path, or to go on and tell what it wanted
  to delete. The other checks, and an ask rule of the owner's own settings,
  still give an approval request. The seed text says so. The composition root
  passes the seeds in (`Config.Seeds`); the core names no harness. Only the
  seed marks modes: an adapter mode takes the mark of the seed mode with its
  id, and a mode the seed lacks is unmarked. A test holds each seed to the
  probe's ids and efforts, reading evidence relative to the test package's
  working directory, never from compiled source paths (`-trimpath`). Tests:
  `TestCapabilityConformance` (H8, every hosted plugin, harness.R86),
  `TestProvidersShowTheSeed`; validation: `scripts/smoke.py`.
- discovery.R6: Agents may choose any listed option, high-permission modes
  included; only the owner's optional limits restrict (host.R19). A
  delegation records the seed's high-permission modes in its snapshot. A
  task, context or executor roster entry whose mode is one of them has
  `highPermission: true`: the mode in effect from the last applied
  adjustment, else from the launch, else the resolved mode (also after a
  failed launch: the owner sees what was asked for). The options
  line starts with `HIGH-PERMISSION MODE;` (`tasks`, `watch`, MCP task
  lines); MCP `agents` lines carry the field; the CLI marks `[HIGH-PERMISSION]` in `task list|show`, `agent
  list|show` and `provider list`. A snapshot from before C3c marks nothing.
  Tests: `TestHighPermissionModeIsMarked`, `TestAgentLineCarriesHighPermission`.
- discovery.R7: Cuejack always sets a provider session's mode (the owner,
  2026-10-08); the harness's own default never applies. The mode is the
  call's, else the profile's, else the owner's default for the provider
  (`defaultModes`, set with `admin settings --default-mode
  PROVIDER=MODE` on the owner socket only; refused for an unknown
  provider, a mode the catalog does not list or one outside the owner's
  `modes`), else the plugin seed's `cuejackDefaultMode`: Claude
  `bypassPermissions`, Codex `agent-full-access` (under a connected
  agent's limit, the seed's `limitedDefaultMode`, service.R75). profiles.json has no
  default mode. A default outside the owner's `modes` refuses the call,
  naming the allowed modes and the setting. The snapshot records
  `modeSource` (call, profile, owner setting, Cuejack default); stage 2
  holds the session to the mode. The delegate result names the resolved
  mode, its source and `highPermission` at once; `providers` shows
  `defaultMode` (mode, source, mark) per provider and `resolvedMode` per
  profile (mode, source, mark: what `Config.Resolve` gives a call with
  the profile and no mode, or its refusal as `error`). A generic ACP
  profile has no default mode. Tests: `TestProviderConfig`,
  `TestLaunchFromProfiles`, `TestCuejackSetsTheDefaultMode`,
  `TestProfilesListTheResolvedMode`,
  `TestCuejackDefaultModeIsSetAndVerified`, `TestNounVerbCommands`;
  validation: `scripts/smoke.py`.
- discovery.R8: For a provider with a speed setting (host.R27), discovery
  reads each model's speed tiers after its model switch: the plugin's
  option's tiers, or `normal` alone when the model lists no option. The
  seeds carry no speeds: the probe recorded the option for the session's
  default model only, so a seed model's
  speeds are unknown (absent) until discovery reads the adapter, and an
  explicit speed for it goes on to stage 2. Test:
  `TestDiscoveryReadsSpeedsPerModel`.

- discovery.R9: A providers entry that `cuejack setup` writes names the
  adapter through the adapter store's `current` link (adapters.R2). The
  fingerprint resolves links before it reads size and time, so a set
  switch makes the provider's catalog stale and the next listing
  refreshes it. `adapter upgrade` checks a new set with `DiscoverCatalog`
  under discovery.R1's rules (cli.R52). Test:
  `TestFingerprintFollowsTheCurrentSet`.
- discovery.R10: Discovery names an adapter's failed answer by its
  stage and redact.Cause (`initialize: rpc error -32603`, `session/new:
  timeout`, `set model: …`), never the answer's message or data, nor a
  listed model's id (which can be 512 KiB). Its own failures (a profile,
  a temporary directory) keep their text. Test:
  `TestDiscoveryFailureKeepsNoAdapterText`.
- discovery.R11: A failed run's log line (`cuejack discovery <provider>:
  …`) and the failure the ledger keeps (`CatalogFailed`) are that text.
  Test: `TestDiscoveryFailureKeepsNoAdapterText`.
- discovery.R12: The `providers` listing of a discovered provider is its
  catalog (adapter, else seed) plus each model that the provider's last
  session offered and the catalog lacks (the owner, 2026-12-12): the
  configuration that harness.R97 reads (`task.Store.ProviderConfig`, the
  session configuration written last, by update order (`config_seq`; not
  `config_at`, which goes back with the clock), of any context whose
  snapshot names the provider). Each added model has `source: session` and
  `offeredAt`, that session's time; the listing's note says so
  (`SessionModelsNote`). The union is made at read time: nothing is
  written, and the catalog keeps its models, order, source and time. It
  only adds, and the added models are the ones that R97's read
  (`host.SessionCatalog`, lenient per group) takes from the configuration:
  a valid group beside a malformed one adds its models, and a
  configuration that it cannot read at all, that lists no model, or that
  is over the catalog bound (R3, 1 MiB) adds nothing. The catalog is
  advice (R4), so a model read from a partly malformed configuration costs
  nothing real: the session decides at stage 2. At most `MaxSessionModels`
  (256) models are added, in the session's order; `sessionModelsLeftOut`
  counts those beyond it. The paired machine's `providers` answer
  (`LinkProviders`) is measured whole as the server sends it (EncodeJSON,
  with its envelope); over federation `MaxBody`, it leaves out added
  models, never a catalog or seed model, with the fit of bounded answers
  (`fitSlots`, as `FitPrompts`): each provider's added models in turn, its
  session order kept, and the count left out added to that provider's
  `sessionModelsLeftOut`. A provider that keeps none of its added models
  in the paired answer has no room for any addition: it is sent as if its
  session had added none, without the session note and without a count. So
  the paired answer is within `MaxBody` whenever the answer without any
  added model is, and is never larger than that answer when no added model
  fits. The local listing keeps all its added models. A probe record that
  fails to decode is dropped whole before the seed or the additions apply.
  Efforts are known only for that session's model. The last session wins:
  a model that a later session no longer offers leaves the listing. A
  provider without discovery keeps harness.R97. `provider show` names an
  added model's time, says its efforts are unknown when they are, and how
  many were left out. Tests: `TestDiscoveredProviderAddsSessionModels`,
  `TestSessionModelsAreBounded`, `TestPairedProvidersAnswerFits`,
  `TestPairedProvidersAnswerAtTheBoundary`,
  `TestFailedCatalogDecodeKeepsNothing`,
  `TestProviderOptionsValidatedInTwoStages`,
  `TestOwnAdapterProviderEndToEnd`, `TestProviderShowsSessionModels`,
  `TestAdviceTakesTheLastConfigurationWritten`.

## Code map

- `internal/host/discover.go`: `DiscoverCatalog`; the catalog types are in `internal/harness/catalog.go`.
- `internal/discovery/discovery.go`: the refresher: start, `Ensure`, fingerprints.
- `internal/task/catalogs.go`: catalog records in the ledger.
- `internal/service/profiles.go`: the listing's catalog and the models the last session adds (R12).
- `internal/harness/{claude,codex}/seed.go`, `seed.json`: the seeds; `internal/harness/seedtest`: their check against the probe record `testdata/providers.json`.
