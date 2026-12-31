# Codex plugin: shell environment

## Purpose

What Codex's shell commands get of the environment. Codex runs each
shell command, and writes each shell snapshot, with the variables its
`[shell_environment_policy]` admits. Its default admits all of them
(`ignore_default_excludes = true`; codex-rs
`config/src/shell_environment_policy.rs`), and a snapshot keeps every
admitted export (`shell-command/src/shell_snapshot_render.rs`). Part of the
codex module; its purpose, other rules and code map are in codex.md.

## Rules

- codex.R72: The Codex plugin declares as its credential variables
  (harness.R42) `OPENAI_API_KEY`, `CODEX_API_KEY` and `CODEX_ACCESS_TOKEN`
  (its login, codex-rs `login/src/auth/manager.rs`) and, for Amazon
  Bedrock, `AWS_BEARER_TOKEN_BEDROCK`, `AWS_ACCESS_KEY_ID`,
  `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN`
  (`model-provider/src/amazon_bedrock/auth.rs` and the AWS SDK's
  environment credentials). Claude declares the AWS names too, so they
  stay Codex's own. A provider's `env_key` the owner configures is not
  known in advance and is not declared. Test: `TestPluginCredentials`.
- codex.R73: `integrate codex` (and setup) adds the credential variables
  of the other plugins (harness.R43) to the top-level
  `[shell_environment_policy] exclude` of the config it manages, outside
  the managed block. A name that an existing pattern already matches
  (Codex's case-insensitive `*` and `?` wildcards) is not added; other
  entries and bytes stay. It writes the table, the key, a dotted key or the
  items as the file's shape needs. It does not edit a policy that uses
  `filters` (Codex refuses `exclude` beside it), an inline or array
  policy, or an `exclude` that is not one array of one-line strings: then
  the MCP entry still installs, and the output says the exclusion was not
  changed and how to add it by hand. `--remove` keeps the exclusions and
  says so, as with the app settings (codex.R70). Tests: `TestExcludeEnv`,
  `TestWildMatch`, `TestInstallExcludesEnv`, `TestIntegrateCodex`.
- codex.R74: The output, the text and JSON dry run and `integrate status`
  (row `shell env`) give the same detail: the variables added or still
  missing, an unchanged policy with its manual step, and any conflict
  (codex.R76). JSON gives it as `shellEnv` (`state` current, excluded,
  missing, overridden, unverified, unchanged or kept; `names`;
  `overridden`; `detail`). New Codex sessions load the setting; running
  ones need a restart. Tests: `TestIntegrateCodex`, `TestIntegrateDryRun`,
  `TestInstallExcludesEnv`, `TestIntegrateShellEnvConflicts`.
- codex.R75: The app-servers the Codex plugin starts itself (the private
  stdio server for thread reads, queue input and wakes, each time it is
  started again; the CheckApps fallback) get Codex's launch environment
  (harness.R44) with their CODEX_HOME: no
  credential of another harness, Codex's own kept. Test:
  `TestOwnAppServersGetTheLaunchEnv` (the spawned process records only
  whether each name is set).
- codex.R76: Codex applies `[shell_environment_policy] set` after
  `exclude` (codex-rs `protocol/src/shell_environment.rs`), so a foreign
  credential that `set` names reaches every shell command whatever
  `exclude` holds. Integrate reads the names `set` defines (its table,
  dotted keys or inline table), never their values, and never edits it.
  A foreign name there makes the state `overridden`: every output names
  it as a conflict and says to remove it, and none says the commands do
  not get the credentials. A `set` it cannot read makes the state
  `unverified`, with no such claim either. Tests: `TestSetOverrides`,
  `TestIntegrateShellEnvConflicts`.

## Code map

`internal/harness/codex/shellenv.go`: the exclusion edit
(`excludeEnv`, `MissingExcludes`, `ExcludeHelp`), the pattern match and
the set check (`Overrides`); `private.go` and `apps.go` start the
app-servers (codex.R75);
`internal/harness/codex/integrate.go` (`shellEnv`) reports it.
