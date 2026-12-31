# Harness: credential isolation

## Purpose

Keep each harness's credentials away from the other harnesses. A
credential variable that one harness signs in with must not reach a
session of another harness: that session's shell commands would get it,
and a harness that persists its environment (Codex shell snapshots under
`~/.codex/shell_snapshots`) would write it to disk. Part of the harness
module; its purpose, other rules and code map are in harness.md.

The core knows no variable names. Each plugin declares its own; the core
removes or excludes the declared names of the other plugins.

## Rules

- harness.R42: A `Credentialed` plugin lists, in `CredentialEnv`, the
  environment variables whose values its harness signs in with, for every
  provider it supports (its own login and each cloud provider), not only
  its main login: names, never values, each an upper-case variable name
  (`[A-Z_][A-Z0-9_]*`); the registry refuses any other name. A variable
  that holds a path or a file descriptor is not declared: it holds no
  secret itself. A variable two harnesses read (the AWS ones) is declared
  by both. Claude: claude.R80; Codex: codex.R72. Test:
  `TestForeignCredentials`.
- harness.R43: `Registry.ForeignCredentials(name)` is the sorted set of
  the variables every other plugin declares, minus what the named plugin
  declares itself, so a variable two harnesses share is each one's own.
  A name of no plugin (a generic ACP agent) gets every declared variable.
  Hosted sessions drop them from the inherited environment (host.R65);
  `integrate codex` excludes them from Codex's shell environment
  (codex.R73). `integrate claude` writes no exclusion: Claude Code's shell
  snapshots keep only `PATH` of the environment (claude.R80). Tests:
  `TestForeignCredentials`, `TestPluginCredentials`.
- harness.R44: The rule holds per harness process, not per hosted
  adapter. `Registry.Environ(name, base)` is the one launch environment.
  A plugin that starts processes itself never sees the registry: the
  composition root builds it with a function that gives this process's
  environment through `Registry.Environ` (`codex.New`, `antigravity.New`),
  and an integration step gets the names (`integration.Env`:
  `ForeignCredentials`, `Environ`). Every start of a harness process gets
  its environment this way: hosted adapters and the deleting adapter
  (`AdapterEnv`, host.R65), Codex's private app-servers and the
  CheckApps fallback (codex.R75), Codex's delete app-server (its
  adapter's env), agy's usage reads, `claude plugin` commands and harness
  `--version` reads in the CLI. Discovery keeps its allow-list, which passes no
  credential. `TestProcessSitesClassified` lists every production file
  that reads `os.Environ` or starts a process, with why it is not a
  harness start or how it uses the launch environment; a new site fails
  it until classified. Tests: `TestProcessSitesClassified`,
  `TestPluginCredentials`, `TestPluginProcessesLoseForeignCredentials`,
  `TestOwnAppServersGetTheLaunchEnv`.

## Limits

Only declared variables are covered. A credential in a variable no
plugin declares (a Codex provider's own `env_key` in config.toml, GitHub
tokens), a harness's own credentials, and values the owner sets in a
profile's adapter env pass as before. Workspace setup scripts are not
harness processes and get the daemon's environment. The exclusion protects the
owner's attached Codex only through the config `integrate codex`
manages; other Codex homes, profiles inside config.toml and project
configs are not edited.

## Code map

`internal/harness/credentials.go`: `Credentialed`, `ForeignCredentials`,
`Environ`, `WithoutEnv`; `internal/cli/plugins.go`: what each plugin gets.
