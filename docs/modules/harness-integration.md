# Harness plugins: install and configuration

## Purpose

How Cuejack puts itself into a harness's own configuration and reports on
it: `cuejack integrate <name>`, `cuejack integrate status`, the setup
read (setup.md) and `cuejack setup` (cli-setup.md). Each step is the
plugin's `Integrator` capability; the CLI names no harness (harness.R61)
and calls it through the registry. Part of the harness module
(harness.md). Decision: the decision log, "2026-11-14 — Harness
integration" (layer 1).

## Rules

- harness.R71: An `Integrator` (package `internal/harness/integration`)
  is a plugin that installs Cuejack into its harness's configuration. It
  describes itself (`Integration`: title and the command list's line),
  declares and runs `integrate <name>` (`Install`), reads its part of
  `integrate status` (`Status`), the setup read (`SetupRead`,
  `SetupUses`) and what its install leaves to the owner (`Setup.Left`). The
  composition root gives each step an `Env`: the state directory and
  agent socket, output, Cuejack's tool names, a daemon client, the
  process-group runner and the version read. Neither the package nor an
  integrator imports the service (the service's internal tests import the
  plugins): the setup read's `SetupIntegration` and `Fact` are defined in
  the package and an attached session's `Registration` in package
  harness, and the service names them by alias. Lists that name
  harnesses one by one (the integrate commands, `integrate status`, the
  setup read) keep the order of plugins.go (`Registry.Plugins`). Test:
  `TestIntegrationConformance`.
- harness.R72: One conformance table names every registered plugin:
  whether it is an integrator and the home flag `cuejack mcp` takes for it
  (harness.R77); a new plugin fails until it has a row. Each integrator has
  a title and a summary, declares `--command`, `--remove`,
  `--preapprove`, `--no-preapprove` and `--dry-run`, refuses `--dry-run` with `--remove`
  before it reads or writes anything, has its `integrate <name>` command,
  and its status flags share one flag set with the others'. Tests:
  `TestIntegrationConformance` (the table and the flags), and
  `TestCapabilityConformance` (each integrator, capability A16).
- harness.R73: A setup install (`Install` with a `Setup`) installs as the
  explicit command does, with the harness binary setup found, in the
  homes that a daemon's setup read names when it gives one (`Setup.Read`). What it
  leaves to the owner goes to `Setup.Left`, for the end of `cuejack setup` (Codex: the
  ChatGPT apps, codex.R71). A plugin that the owner disabled
  (Claude: the Mod or `cuejack-notices`) is named and nothing is changed there;
  the explicit command enables it. Tests: `TestSetupKeepsTheOwnersChoices`,
  `TestConnectWorksOnWhatTheDaemonUses`, `TestSetupLooksUpAppsUntilOneIsRecorded`,
  `TestSetupInstallsAndRepeatsAsACheck`.
- harness.R134: One rule for pre-approval (`Preapproval.Of`), for `setup` and
  `integrate`: `--preapprove` turns it on, `--no-preapprove` off; without a flag
  an installed integration keeps on or off, over an update too, and a first
  install is on. The installed choice is read where integrate wrote it: Codex's
  managed block, in the same edit that replaces it; Claude's `config.js` in the
  marketplace directory, else the loaded plugin's, in the inspection that plans
  the install. A Codex block is on only when each approval mode in it is
  `approve` (one for the server; in a block from before that, one for each
  tool); any other value counts as off, and a run without a flag then
  writes the block without approvals. One that cannot be read is not off: nothing changes, and the
  error names both commands. The texts state the default, not what each tool
  does. Tests: `TestSetupKeepsTheOwnersChoices`,
  `TestUnknownPreapprovalChangesNothing`, `TestUpdateKeepsThePreapprovalSetting`,
  `TestIntegrateCodex`.
- harness.R74: `integrate status` prints each integration's `Report` rows
  as a table of its own, in order; with `--json` each report's value is
  the member named by the plugin. `--client` takes a plugin's name. Tests:
  `TestIntegrateCodex`, `TestIntegrateStatusAcceptsALinkedBinary`.
- harness.R75: The setup read is each integrator's `SetupRead`, in the
  daemon's environment and for its binary, and the macOS folder check
  reads its `SetupUses`; a read never fails, an unreadable integration
  says so in its state and facts (setup.R3). Tests:
  `TestSetupIntegrations`, `TestIntegrationConfigIsAFolderUse`,
  `TestIntegrateStatusAcceptsALinkedBinary`.
- harness.R76: An install of a setup puts in `Setup.Left` what it cannot do for the owner,
  only where a fact shows it is missing (cli.R61).
  Test: `TestSetupInstallsAndRepeatsAsACheck`.
- harness.R77: A binding that takes a home (`TakesHome`, harness.R6) is a
  `HomeFlagger`: it names the `cuejack mcp` flag that gives the home, the
  variable read without the flag ("" when the harness has none), the flag's usage and the home's name in
  errors. The flag is the wire of the harness's own configuration entry.
  A home flag given with another `--client` is refused. Tests:
  `TestIntegrationConformance`, `TestMCPHomeFlag`.
- harness.R140: A path of this binary that is kept (the service's unit, a
  harness's configuration, a client's, the executor bridge in a session's
  spec) is `Self`: `os.Executable`, and inside a keg of Homebrew
  (`PREFIX/Cellar/NAME/VERSION/...`) the path through `PREFIX/opt/NAME` when it
  leads to the same file or the keg is gone. Linux resolves the links of a
  process's path, and the next `brew upgrade` deletes the keg; a session that
  slept over it wakes with the new version's bridge. A link that leads to
  another program is not checked (accepted 2026-12-25). An update of an integration keeps the written command when it is
  the same binary, but never a path inside a keg (`Kept`). Tests:
  `TestSelfOutlivesAKeg`, `TestWakeAfterAKegIsGone`.

## Code map

`internal/harness/integration/integration.go`: `Integrator`, `Env`,
`Report`, `Daemon`, `All` and `Get`, and the lines every integration
prints (pre-approval, a dry run's plan, the skill's state);
`internal/harness/integration/setup.go`: `SetupIntegration`, `Fact`.
`internal/harness/integration/self.go`: `Self`.
`internal/harness/registration.go`: `Registration`, `Digest`.
`internal/harness/bind_home.go`: `HomeFlag`. The plugins' parts:
`internal/harness/codex/integrate.go`, `integrate_status.go`
(codex-integrate.md), `internal/harness/claude/integrate.go`
(claude-code-install.md), `internal/harness/antigravity/integrate.go`
(antigravity-attached.md). The CLI: `internal/cli/integrate.go`,
`setup.go`, `firstrun.go`, `host.go`.
