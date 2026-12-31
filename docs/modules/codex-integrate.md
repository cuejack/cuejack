# Codex plugin: integration

## Purpose

The Codex plugin's `Integrator` (harness-integration.md): what `cuejack
integrate codex`, its part of `cuejack integrate status`, the setup read
and `cuejack setup` do with the owner's Codex home. The entry, hooks,
apps and shell environment edits they run are in codex-config.md,
codex-hooks.md, codex-apps.md and codex-shell-env.md. Part of the codex module; its
purpose, other rules and code map are in codex.md.

## Rules

- codex.R94: `integrate codex` edits the Codex home given by
  `--codex-home`, else `$CODEX_HOME`, else `~/.codex`: the entry, its
  hooks and the shell exclusions, then the skill, which follows the entry, and last the trust in the hooks (codex.R112).
  It looks up the ChatGPT app catalog and disables verified Cuejack apps; a
  setup install does so only while no app is recorded (codex.R71). Its lines are the ones the command printed before
  the move to the plugin. Tests: `TestIntegrateCodex`,
  `TestSetupLooksUpAppsUntilOneIsRecorded`,
  `TestIntegrateDisablesOnlyVerifiedCuejackApps`.
- codex.R95: The Codex report of `integrate status` is the file read (entry
  judged with pre-approval on or off, hooks, token data, skill, apps, shell
  environment, app-server) and the daemon's view (push, and each thread
  of this home or without an address, checked as a delivery would). The
  setup read is the same file read for the daemon's binary and home. What
  setup leaves to the owner is the hook trust, only when its install could not record it (cli.R61). A removal leaves
  Codex's trust entries, which allow nothing by themselves, and says so (codex.R112).
  Tests: `TestIntegrateStatusShowsTheLatestObservation`,
  `TestIntegrateCodexTokenHook`, `TestSetupInstallsAndRepeatsAsACheck`.
- codex.R96: The binding's home flag (harness.R77) is `--codex-home`,
  else `$CODEX_HOME`: the flag the entry's arguments pass (codex.R4).
  Tests: `TestIntegrationConformance`, `TestCapabilityConformance` (A18).

## Code map

`internal/harness/codex/integrate.go`: `Integration`, `Install`, the
plan, the shell environment check and the token hook check.
`internal/harness/codex/integrate_status.go`: `Status`, `SetupRead`,
`SetupUses`. `internal/harness/codex/bind.go`: `HomeFlag`.
