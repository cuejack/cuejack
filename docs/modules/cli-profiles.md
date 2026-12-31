# CLI: profile commands and help

## Purpose

`cuejack profile create|edit|remove|list`, `cuejack provider
set|remove` and the CLI's help, which lets a person or an agent learn the
commands on the spot. Part of the cli module; the
code is `internal/cli/profiles.go` (mapped with cli-setup.md, which also
holds `profile check`, cli.R39) and `internal/cli/help.go`. The rules of
a write are service.R56-R58.

## Rules

- cli.R58: `profile create NAME` and `profile edit NAME` take
  `--purpose`, `--provider`, `--model`, `--effort`, `--mode`, `--speed`,
  `--keep-session[=false]`, `--adapter` (one argument per flag), `--env
  NAME=VALUE` (with `--adapter`: the adapter is written whole; alone only
  for a provider that is its own adapter, host.R95), `--path`
  and `--config JSON`; edit also takes `--unset FIELD`. `profile remove
  NAME` removes one. They run on the owner socket, for people and agents
  alike, with no `--originator` (service.R56). Each prints what changed
  and that the daemon runs with it now (the digest): new delegations use
  it, running sessions keep their settings. Test:
  `TestProfileCommandsThroughTheDaemon`.
- cli.R59: `profile list` (owner socket) prints each profile with its
  provider, availability (also off when the owner turned it off),
  prefilled values and purpose; first, when the file as it is now does
  not load, that the daemon runs with the profiles it loaded last and
  why. `--json` gives the profiles. Test:
  `TestProfileCommandsThroughTheDaemon`.
- cli.R60: `provider set NAME` and `provider remove NAME` run on the
  owner socket: set takes `--adapter`, `--env`, `--path`, `--model`,
  `--effort`, `--speed`, `--models`, `--efforts` and `--modes`
  (comma-separated) and `--unset FIELD`. Test:
  `TestProfileCommandsThroughTheDaemon`.
- cli.R62: Help goes to stdout and exits 0, and does no other work.
  `cuejack --help`, `-h` and `help` list every noun and verb; `cuejack
  NOUN --help`, `NOUN -h`, `NOUN help` and `help NOUN` list the noun's
  verbs, each with its summary and examples; `cuejack NOUN VERB --help`,
  `-h` and `help NOUN VERB` print the summary, the usage, the examples
  and every flag of the command's own flag set (a noun without verbs, as
  `setup`, the same with `NOUN --help`); `mcp --help` and `help mcp`
  too. Every verb of profile, provider, task, session, workspace,
  adapter, setup and integrate has one or two examples in plain English,
  and each example parses with the command's flags. A flag error says
  to run the command's `--help`. The skill's Settings line has the agent give
  its user the exact `cuejack profile` command, with `cuejack profile
  --help` for the flags (mcp.R50). Tests: `TestHelpForEveryCommand`, `TestHelpExamplesParse`.
- cli.R84: The help lists a noun's verbs from the command table only. A
  noun summary says what the noun is and names none of its verbs, so the
  list cannot drift from the verbs that run. Test:
  `TestNounSummariesNameNoVerbs`.

- cli.R112: `profile create` and `profile edit` take `--auto-allow NAME`
  (repeatable): one exact tool name as the adapter sends it (host.R93);
  on edit the names replace the list, and `--unset autoAllow` removes it.
  `profile list` prints, under its table, each profile's auto-allowed
  tools ("NAME allows without asking: ...") and, for a generic profile
  after a session, what its agent offered then (host.R92: the models with
  the one in effect marked, its efforts, the modes, and the time). Test:
  `TestProfileCommandsThroughTheDaemon`.

## Code map

`profileList`, `profileWrite`, `profileRemove`, `providerSet`,
`providerRemove` and their flags in `internal/cli/profiles.go`; the
client calls in `internal/local/calls.go`. `help`, `nounHelp`,
`commandHelp` and `examples` in `internal/cli/help.go`; `flags.parse`
and `Run` (internal/cli/cli.go) turn a help request into help.
