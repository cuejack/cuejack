# CLI: mcp, integrate and the daemon line

## Purpose

The `mcp` modes and `daemon serve --profiles`, `integrate
codex|claude|mcp|status`, and the daemon line of `service status` and
`integrate status`. Part of the cli module; its purpose, other rules and
code map are in cli.md; the service, profile, adapter and setup commands
are in cli-setup.md.

## Rules

- cli.R24: `mcp` takes exactly one mode: `--executor`, `--client codex|claude`,
  `--originator ID`, or a bare `--originator` (last, or followed by a flag),
  the join mode (mcp.R6); `--codex-home` goes only with `--client codex`
  (mcp.R12); a `--client` binder comes from that harness plugin
  (harness.R3). The executor bridge gets its state directory from its host
  socket (mcp.R76), so `--state-dir` and `HOME` are resolved only for
  originator modes. `daemon serve
  --profiles FILE` runs the daemon in the foreground and validates the profiles
  before opening state; without `--profiles` it reads `<state>/profiles.json`,
  and only that default may be missing (it says delegations fail until the file
  exists). It prints where the profiles came from, and each provider and profile with its
  availability, before the ready line; a file without a profile is no fault, as a provider needs none. A profile is unavailable when its
  adapter command, or the harness binary its `path` names, is not an executable file
  (the `profiles` view uses the same check). Tests:
  `TestHelpAndInvalidArguments`, `TestServeReportsProfiles`; validation:
  `scripts/smoke.py`.
- cli.R27: `integrate codex` edits the owner's Codex config at
  `--codex-home`, else `$CODEX_HOME`, else `~/.codex` (codex.R4–R6). The
  entry runs this binary (`--command` overrides it) with this `--state-dir`
  and pre-approves Cuejack's tools by harness.R134 (codex.R4). `--remove` takes it out and keeps app settings. The Cuejack app
  identification, per-app disablement and manual path are codex.R68-R71;
  `integrate codex` runs live app discovery, and `setup` while no app is recorded;
  `integrate status` reads recorded app settings from config without discovery. `--dry-run` names config.toml, lists
  what the run would change (the entry added or updated, a pre-approval
  change on its own line, the backup saved or kept, the shared skill
  installed, updated or its use recorded, a foreign shared skill left
  alone) through the plan the edit commits, says that the install also asks Codex
  for the trust in the hooks (codex.R112), and writes nothing; it does
  not go with `--remove`. `integrate status` shows the entry (current,
  outdated, absent or foreign, with the owner's own tables), whether it
  pre-approves, and whether the app-server socket answers; with the daemon
  on the owner socket, also push delivery and the home's threads with their
  live direct-control status, last recorded dispatcher status, content-hook
  call time and unconfirmed digests (codex.R26). Installation, a hook call
  and queue acceptance prove no model consumption. Without the daemon it
  says so and still reports the file. `daemon serve` registers the Codex and
  Claude plugins; the core names no harness. Tests: `TestIntegrateCodex`, `TestIntegrateDryRun`,
  `TestSkillRootSharedByAlias`; validation: `scripts/smoke.py`,
  `originator-push`.
- cli.R95: `integrate status` names what differs when the Codex entry
  is not current, from typed parts of the block (`codex.Installed.Differs`:
  binary, state directory, Codex home, arguments, forwarded variables,
  hook events or definitions, else its text), never a list of possible causes.
  An entry is compared with pre-approval on or off as it has it.
  Tests: `TestIntegrateCodex`, `TestInspectNamesWhatDiffers`.
- cli.R48: `integrate mcp --print [--client NAME]` prints the join mode
  configuration for other stdio MCP clients (mcp.R37) and writes nothing;
  without `--print` it is an error, and an unknown `--client` names the
  known ones. The command is the stable path of this binary: the
  `~/.local/bin/cuejack` link when it leads to this binary, else this
  binary with links resolved (in Cuejack.app, the bundle path).
  `--state-dir` is in the arguments only when it is not `~/.cuejack`. All
  clients print with the note first and a header per client naming where
  it goes; one `--client` prints only its text on stdout (where it goes and
  the note on stderr); `--json` gives the list and the note. The menu bar
  computes the same configurations once when it starts (menubar.R19).
  Tests: `TestIntegrateMCPPrints`, `TestPrintedMCPConfigRunsAJoinModeClient`.
- cli.R30: `integrate claude` installs the Claude Code plugin through the
  claude binary (`--claude`, else `claude` on PATH, with this process's
  environment, so `CLAUDE_CONFIG_DIR` picks the config); `--remove` takes it
  out (claude.R7, claude.R8). The plugin's MCP server runs this binary
  (`--command` overrides it) with this `--state-dir`; an empty
  pre-approval list is off (harness.R134, claude.R11); `--dry-run` names
  Claude Code's configuration directory, lists `claude.Plan`'s steps (a
  pre-approval change on its own line) and runs only the claude reads.
  The shared-root, personal-link, plugin-ownership and configuration checks
  stay fatal. `--claude-home` and
  `--claude-config-dir` pin the children's HOME and CLAUDE_CONFIG_DIR
  (with only `--claude-home`, CLAUDE_CONFIG_DIR is removed). Each claude
  call has its own process group and a 2 minute deadline within its
  context, output included; at the deadline the group is killed and
  unread output fails the call (setup.R3). `integrate status` shows Codex
  and Claude Code, or one with `--client`; its JSON holds `codex` and
  `claude`. Tests run only a fake claude they name; any other claude is
  the failing stub (testenv.R1). Test: `TestIntegrateClaude`.
- cli.R88: The daemon line of `service status` and `integrate status`
  says why the daemon gave no answer. A timeout (local.ErrSlow, local.R26)
  says `slow to answer at <dir>; try again`, with no start hint; a missing
  socket, a refused connection or any other failure says `not reachable at
  <dir>; start it with cuejack daemon serve`. A daemon of another build
  (local.R85) answered: `running, of another build: ` and what to
  restart; none of its runtime, push or channel lines is printed. Tests: `TestDaemonLineSlowDaemon`,
  `TestDaemonLineMissingOrRefusedSocket`, `TestServiceStatusOtherBuild`.
- cli.R115: The CLI names no harness for integration: each integration
  plugin (harness.R71) gives one `integrate <name>` command, its summary
  and flags, registered in plugins.go's order before `integrate mcp` and
  `integrate status`. Tests: `TestIntegrationConformance`,
  `TestCapabilityConformance` (A16).
- cli.R116: `integrate status` declares `--client` (one plugin's name) and `--command`, and each plugin's own flags;
  it stops at the first report that fails. Tests: `TestIntegrateCodex`,
  `TestIntegrateClaude`.
- cli.R119: `mcp` declares the home flag of each binding that takes one
  (harness.R77) and fills the relay descriptor's home from it, else from
  its variable; the home must be a clean absolute path. Tests:
  `TestIntegrationConformance`, `TestMCPHomeFlag`.

## Code map

`internal/cli/integrate.go` (`integrate mcp|status` and one `integrate
<name>` per integration plugin, harness-integration.md); the Codex and
Claude Code steps are in `internal/harness/codex/integrate*.go` and
`internal/harness/claude/integrate.go`. The
`mcp` and `daemon serve` commands are in `internal/cli/host.go`, the
daemon line (`daemonLine`) in `internal/cli/service.go`; both are mapped
with cli-setup.md.
