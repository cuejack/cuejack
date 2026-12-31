# CLI: setup commands

## Purpose

The `service`, `profile check`, `adapter` and `setup` commands, and the
runtime health of `service status`. Part of the cli module; its purpose,
other rules and code map are in cli.md. The `mcp` and `integrate` commands
are in cli-integrate.md; `machine address`, `relay check`, `admin` and
`remote` in cli-machine.md.

## Rules

- cli.R38: `service install|uninstall|start|stop|restart|status` run the
  daemon as the owner's user service for this binary and `--state-dir`
  (supervisor.R1–R12); they take no `--originator` or `--owner`. `install
  --replace` replaces a service for another binary or state directory;
  `status --env-names` lists the daemon's variable names. `daemon status`
  also prints the daemon's environment line. Tests: `TestServiceCommands`,
  `TestServiceStatusText`, `TestHelpAndInvalidArguments`. The menu bar reads
  typed daemon/menu bar manager state and compares installed units using the
  same unit rules as installation; status reads never start either job. Tests:
  `TestMenuBarServiceSnapshotReadsBothJobsWithoutEffects`,
  `TestMenuBarServiceSnapshotReadErrorIsNotAbsence`.

- cli.R39: `profile check [--profiles FILE]` loads the profiles file through
  `daemon serve`'s own load path and fails with its error; a missing
  default file is reported, not an error. The service always reads
  `<state>/profiles.json`. Tests: `TestServicePreflight`;
  validation: `scripts/smoke.py`.

- cli.R52: `adapter status` prints the adapter line (adapters.R4), the
  store directory, the previous set, each CLI's binary and version, and a
  hint for each unverified CLI; `--json` gives `adapters.Status`. It is a
  cheap read: it runs only `--version`, never discovery, and stores no
  check result. `adapter upgrade` runs adapters.R3 with this build's set,
  so it checks the current set too when nothing switches. Its check is
  discovery (`host.DiscoverCatalog`, discovery.R1: temporary home, no
  prompt; it does open a session) against the set's adapter with the CLI
  found on PATH, for every harness found; each must list at least one
  mode. No harness found fails the check. It prints the set it installs,
  how it was made (installed, already installed, repaired) or
  that the current set is checked, and on failure that the current set
  stays. A failed check fails every run until its cause is repaired.
  `adapter rollback` runs adapters.R6 with the same check against the
  previous set, the CLIs found for that set's harnesses. Tests:
  `TestSetupInstallsAndRepeatsAsACheck`, `TestFailedCurrentCheckKeepsFailing`.
- cli.R110: `adapter upgrade` and `setup` (before step 1) first take the
  environment the service's daemon has: `supervisor.ApplyShellEnv`, the
  daemon's login shell resolution with its bound and merge rule. So npm,
  the CLIs found and the checks get the login shell's PATH and proxy
  settings from ssh, a script or a terminal alike; the line
  "environment: ..." names the shell and the count, no value. A failure
  keeps the command's own environment and prints a warning with the
  daemon's reason. No npm output reaches an error, which points to
  npm's own log (adapters.R10). Tests: `TestAdapterUpgradeUsesTheLoginShellEnvironment`,
  `TestAdapterUpgradeFailureHidesLoginSecret`.
- cli.R111: `cuejack version --ledger-step` prints the ledger step this
  build brings a ledger to (`task.LedgerStep`), a number alone. The build keeps
  the ledger from before a migration itself (task.R264), so
  `install-release.sh` makes no backup and touches nothing in
  `backups/`. Tests: `TestHelpAndInvalidArguments`,
  `install-release-test.sh`.
- cli.R127: The owner sees what the ledger keeps in two places.
  `cuejack service status` has one line from the daemon's runtime view
  (service.R205; JSON `runtime.ledger`): `ledger: SIZE, FREE free;
  activity: N days after the work closed, at most 100.0 MB; LINES lines
  (BYTES) kept; last deleted on DAY`. The period is `forever` at 0; the
  kept part is `kept activity not measured yet` until the daemon's first
  retention run ends, and gets `, over the limit with lines of open work
  only` when that is so; DAY is the day of the last deletion in the
  owner's local time zone (`lastCut` is a time, so a cut at 23:30 UTC is
  the next day at UTC+8); the last part is `nothing deleted yet` on a
  ledger that never lost a line. `cuejack admin settings` shows the
  period and the budget in `keep activity` (local.R58); the budget is
  not a setting. Tests: `TestLedgerLine`, `TestServiceStatusText`,
  `TestServiceCommands`, `TestNounVerbCommands`.
- cli.R53: `setup` (owner, no daemon needed to start) is idempotent; a
  repeat is the check. Steps: (1) each harness CLI (the adapter set's and
  each own-adapter provider's), `node` and `npm` on this PATH, which
  `service install` writes into the unit, with versions or `not found`;
  without node or npm, or without any harness CLI, it stops before the
  adapters and says how to continue; without a harness CLI it names the
  CLIs it looked for and advises only the adapter set's, the CLIs that
  can check the set (a provider that is its own adapter cannot). (2) The adapter upgrade of
  cli.R52 on every run where an installed CLI needs the set (with only providers
  that are their own adapter it says that no set is installed, and goes on): the build's set, installed or switched to when not
  current, checked for every harness found. (3) Providers (cli.R54). (4)
  `service install` (the menu bar job too, from the app), then the daemon
  runs the current profiles.json (setup.R7). (5) `integrate claude --claude
  <found>` and `integrate codex` for the harnesses found, which keep the owner's
  choices (harness.R73). (6) What stays for
  the owner, from the daemon's setup read (waiting up to 30 s): each
  integration's state, each macOS folder in use that is not allowed, with its
  pane; each agent that says it is not signed in, with its command (setup.R8);
  on Linux what a logout ends (supervisor.R3);
  Codex hook trust when missing (cli.R61). It names nothing that this
  install may not have, such as the phone app. Steps 1 to 3 stop the run on failure, so no entry is written
  for a harness whose check failed; 4 and 5 go on and the run fails at the
  end naming them. Tests: `TestSetupInstallsAndRepeatsAsACheck`,
  `TestSetupStopsWithoutNode`, `TestSetupNamesTheHarnessCLIsItLooksFor`,
  `TestFailedCurrentCheckKeepsFailing`.
- cli.R61: `setup` step 6 lists a reminder only when a fact shows it is
  missing, and prints nothing for one that is done (as for the macOS
  grants). Codex hook trust, with the reason: the install of this run could not record it
  (codex.R112), and no registered
  Codex thread whose address names that Codex home has
  a hook call (`hookAt`, codex.R23): Codex ran it at least once. No device reminder: a phone is a choice, and Settings offers it in a build
  with the phone app (menubar.R288). No relay reminder: the relay setting always has a value (local.R54). A read of
  the threads that fails proves nothing, so the reminder stays. Tests: `TestSetupNamesTheTrustThatCodexDidNotTake`,
  `TestSetupInstallsAndRepeatsAsACheck`.
- cli.R54: Setup writes a `providers` entry (adapter `Store.Command`,
  `path` the CLI found) only for a harness found without an entry. An
  existing entry is never changed: one that starts the same adapter and
  binary (`~/` expanded) is `current`, another is printed with what setup
  would write. Profiles and every other key stay as they are (the JSON is
  re-indented). It writes through `host.UpdateProfiles` (host.R42), and
  only when an entry is added: the lock beside the file, the result must
  load, and a file changed since the read is a conflict that keeps the
  newer file. A file that is not valid JSON, or whose root is not an
  object (`null`), stops setup without a write. Tests:
  `TestSetupInstallsAndRepeatsAsACheck`, `TestSetupProvidersOverNull`.
- cli.R55: `service status` ends with `adapters: <line>` (adapters.R4);
  JSON `adapters`. Test: `TestSetupInstallsAndRepeatsAsACheck`.
- cli.R78: When the daemon answers, `service status` then shows its
  runtime health (service.R132, owner socket, 3 s bound): `runtime: up
  D, N goroutines, heap X MB in use of Y MB from the OS (Z MB in all), N
  open files`; with an executor `hosts: N linked, N open sessions; N
  host directories, N of closed sessions (kept)`; the channels' lines
  (federation.R68, R71, rc.R226; a machine's
  route is `direct (HOST)` or `relay`, a relay with the direct hosts it
  knows, federation.R101); one `port N: <what
  to do>` for each saved port that another program has (service.R240); and one
  `mismatch: <line>` for each mismatch. JSON `runtime`. A daemon that does not give
  it (an older one) shows `runtime: not available: <error>` (JSON
  `runtimeError`). Tests: `TestServiceStatusText`, `TestServiceCommands`.

`__host --dir` runs one detached session host (internal; the daemon launches it).
- cli.R117: `setup` step 5 runs each found harness's integration as a
  setup install (harness.R73) under its `integrate <name>` flags; step 6
  prints what each install left (`Setup.Left`, harness.R76), then an agent that is too old. Test:
  `TestSetupInstallsAndRepeatsAsACheck`.
- cli.R118: The setup read's probes are the integration plugins', in
  plugins.go's order: the title, `SetupRead` and `SetupUses` of each
  (harness.R75). Test: `TestSetupIntegrations`.

- cli.R140: A slow first start. macOS checks a new program before it runs it
  the first time, which can take minutes. The step that finds the CLIs in
  `setup`, `adapter upgrade` and `adapter rollback` runs each `--version` once:
  after 10 s it says that the first start can take a few minutes and that it
  waits up to 10 minutes; past them the command starts no other CLI, stops before the adapters and
  names the CLI and the command to run. So the discovery after it meets a
  program that started before, and keeps its own bound (discovery.R1). Status
  reads keep the 10 s bound and wait for nothing. Test:
  `TestSetupWaitsForASlowFirstStart`.

- cli.R141: One setup, for the terminal and for the menu bar's first-start page.
  `findSetup` reads what is there; `env.setup` runs the steps, prints them on its
  output and tells each start, progress and end as a typed `menubar.SetupStep`, so
  nothing parses the terminal's lines. Every agent's step is `connect:HARNESS`: done
  when its providers entry is written, and with an integration when that is
  installed. For the page (`env.firstStart`) the service step leaves the menu bar's
  job out, and it runs last, only when no step failed: the installed menu bar
  replaces the process that runs the setup. The page takes the login shell's
  environment first, as cli.R110 does; without it, it says that an installed agent
  can be missing. One setup runs at a time for a state directory (`setup.lock`), over
  all its steps: a second one, from the page or a terminal, says that one runs and ends.
  No step starts after its caller has ended. What only the terminal shows (step 6, a
  profile's adapter outside the set) is not read for the page. Tests: `TestFirstStartRunsTheRealSteps`,
  `TestSetupStartsOnlyAloneAndWanted`.
- cli.R142: `setup --remove` takes out what `setup` installed: each integration
  (`integrate NAME --remove`), then the menu bar job with the first start's guide (menubar.R271) and the service. A part that
  fails, that is of another state directory or that cannot be read stays and is
  named; the others go on, and the command fails. A repeat is harmless. A harness
  that is not on this computer is found before its removal starts and is no failure;
  an error after that is one. It deletes no data and prints no command that does. It
  names what stays (the adapters, `~/.local/bin/cuejack`, the state directory), asks
  the person to look through the state directory, and names what a look found, as
  help and not as proof: the folders of worktree.R35 and the executors whose host
  runs or could not be checked. It opens no ledger. It fails while a daemon still
  holds that directory's lock, or when it cannot tell: Homebrew's zap moves the
  directory after a success (testenv.R74). Tests: `TestSetupRemove`,
  `TestSetupRemoveNamesWhatItFinds`, `TestSetupRemoveRefusesWhileADaemonRuns`.

## Code map

`internal/cli/host.go` (also the `mcp` and `daemon serve` commands of
cli-integrate.md), `internal/cli/service.go`, `internal/cli/profiles.go` (also cli-profiles.md),
`internal/cli/adapter.go` (adapter commands, CLI versions, the discovery check), `internal/cli/firststart.go` (the page's side of `setup`),
`internal/cli/firstrun.go` (`setup`, the providers write), `internal/cli/remove.go` (`setup --remove`).
`internal/cli/plugins.go` is the one place that names the harness plugins
(harness.md): the registry the daemon, the host and `mcp --client` use, and
the providers' seeds.
