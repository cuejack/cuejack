# Supervisor: what the service does at a start

## Purpose

What happens when the service's daemon starts or its binary changes: the
owner's terminal environment, the log's rotation, the check of the binary
before an install or a restart, and an upgrade without a command. The unit and
the commands that drive it are in supervisor.md.

## Rules

- supervisor.R11: The service's daemon has the owner's terminal environment.
  At every start, when `CUEJACK_SERVICE=1` (then unset, so no child inherits
  it), it runs `$SHELL` (else the account's shell: `dscl` on macOS,
  `/etc/passwd` on Linux) as `-ilc`: a random marker, `command env -0`, and
  the marker again only when env succeeded. The account lookup and the shell
  share one 10 s deadline; each runs in its own session with no terminal,
  stdin from /dev/null and stderr discarded, and at the deadline its group
  is killed by the identity recorded right after start (a gone or changed
  target is skipped); when that identity could not be read, or the signal by
  it was not delivered (its check failed or saw a change), by the pid it was
  started with, and the error says so. Only what the reaped shell left in
  the pipe is read, so a process the rc files leave holding stdout does not
  hold it; the dump counts only with its full end marker. dscl's answer is
  read whole within the deadline, else fails. A nonzero exit, the deadline,
  a missing marker or an empty dump fails with that structured reason, never
  with the shell's output, which may hold secrets. The values are set on the
  daemon over the unit's environment, except `CUEJACK_*` (the unit's only),
  `_`, `SHLVL`, `PWD` and `OLDPWD`; hosts, adapters and every child inherit
  them (discovery.R1 still filters). A failure is not silent: the daemon
  starts with the unit environment, logs a WARNING, and `daemon status` and
  `service status` show `environment: unit only (shell resolution failed:
  <reason>)`; otherwise `environment: from <shell> at <time>, N variables`.
  Values are never printed. A `daemon serve` run by hand resolves nothing
  and keeps its terminal's environment. `service restart` picks up rc-file
  changes. Tests: `TestResolveShellEnvReadsTheDumpOnly`,
  `TestResolveShellEnvFailures`, `TestAccountLookupSharesTheDeadline`,
  `TestDeadlineSignalsByIdentity`,
  `TestDeadlineWithoutIdentityKillsByPID`,
  `TestAccountLookupReadsItsWholeOutput`,
  `TestShellFailureShowsNoOutput`, `TestMergeOrder`,
  `TestChildSeesTheResolvedEnvironment`, `TestAccountShell`,
  `TestHealthShowsTheEnvironment`, `TestServiceStatusText`.
- supervisor.R12: At start, once this daemon holds the state directory's
  lock (a daemon that is refused touches no log), when stdout is
  `<state>/daemon.log` and the file
  is over 10 MiB, the daemon shifts `daemon.log.1` and `.2` to `.2` and
  `.3` (dropping `.3`), renames the log to `daemon.log.1`, and points
  stdout (and stderr when it wrote there) at a new `daemon.log`. Only at
  start: launchd and systemd open the log before the daemon runs and append
  to it, so a rename while it runs would keep it writing into the renamed
  file. Before any rename it checks each entry with Lstat: the log must
  be a regular file this user owns that stdout writes to, and each
  backup that exists a regular file; a symlink or another kind leaves
  every name as it is. The new log is created exclusively, without
  following a link. A rotation failure is logged, never fatal, as its
  operation and a bounded class (permission, exists, missing, not empty,
  directory, symlink, not regular, owner, no space, other), never a
  path. The menu bar rotates its own `<state>/menubar.log` (its stdout
  and stderr under launchd) the same way, at its start and when a play
  line finds it over the limit (`RotatingLog`, menubar.R229): the
  process itself moves its descriptors, and a failure is written once
  until it changes. Tests: `TestRotateLogAtStart`,
  `TestRefusedDaemonDoesNotRotate`, `TestRotateMenuBarLog`,
  `TestRotateLeavesLinksAndOtherKinds`, `TestRotatingLogWhileItRuns`,
  `TestRotatingLogFailsOnceWithoutAPath`.
- supervisor.R13: `install` and `restart` first ask the binary that the service
  runs whether it can serve the unit's state directory, and refuse with its reason
  before any service manager command: a binary that cannot would exit, and the
  service would start it again and again. It loads `profiles.json` and makes its
  start on a copy (local.R90). This binary answers in-process; another, and the file
  at the path of a process that outlives an upgrade (the daemon, the menu bar), runs
  `cuejack __serves`, in at most 5 minutes. A missing profiles file passes, as at
  `daemon serve`. Only an absent unit falls back to this binary and state directory;
  a unit that cannot be read stops `restart` before any service manager command.
  Tests: `TestServicePreflight`, `TestPreflightStartsOnACopy`,
  `TestRestartChecksTheUnitsStateDir`, `TestRestartStopsAtACorruptUnit`.
- supervisor.R20: An upgrade needs no command. The daemon that the service manager
  runs looks at its unit's path (its own first argument) every 10 s. When another
  build stands there and can serve its state (R13), the daemon ends as at SIGTERM, but
  with exit code 75: a failure, so each unit, also one from before, starts that build;
  hosts go on. A file counts after two looks that find it unchanged. A missing one is
  unknown, and nothing happens, but for R21. The same version is the same build. A file that gives
  no version is asked 5 times, each pause twice the last. A build that cannot serve,
  or gives no version, is judged once until the file changes: the daemon stays and
  says so with one fixed sentence that names `cuejack service restart`, which tries
  again and shows the reason, in daemon.log, as a `mismatch` line of `service status` and in the menu bar
  (menubar.R282). The build's own words reach no log and no notice: they can hold the
  owner's text. A daemon in a terminal follows nothing. There is no setting. The unit
  itself is not written again. Tests: `TestFollow`,
  `TestDaemonFollowsItsUnitsProgram`.

- supervisor.R21: After `brew uninstall`, the service's daemon takes out what the setup
  installed. The sign is the folder that Homebrew keeps for the program through each
  upgrade: `Caskroom/cuejack`, whose link leads to the app, or the formula's in the
  Cellar. At each look of R20's rhythm with the program there, the daemon notes in memory
  whether Homebrew owns it. When it did, and the program and that folder are gone at each
  look for 2 minutes, the daemon takes out the parts of `setup --remove` (cli.R142), its own
  service last, and ends. Anything else is unknown (R20): a moved app or one in the Trash
  keeps the folder, a folder whose parent cannot be read tells nothing, and a restart knows
  nothing. A part that fails stays, and so does a plugin whose harness's program is not
  found; daemon.log names both before the service goes, without
  the reason, which can hold a CLI's words. While the service cannot be removed, it tries
  again after 2 minutes. launchd ends the daemon during its last command, so the unit's
  file goes before it, and comes back when launchd refuses; systemd starts no daemon again
  that ends without a failure, and gets no `daemon-reload`, which would lose
  `KillMode=process` and end the executors. No data goes. Limits:
  a cask is found in Homebrew's default prefixes only, a formula in each;
  a reinstall with a gap of more than 2 minutes counts as an uninstall;
  so does an app and prefix that are moved, when an empty `Caskroom` is made at the old place;
  and an app that a person put over the cask's, when it and the cask's folder both go.
  Tests: `TestUninstalled`, `TestUninstalledDuringALook`,
  `TestDaemonRemovesTheSetupAfterHomebrew`, `TestUninstallOwn`, `TestUninstallOwnSystemd`.

## Code map

- `internal/supervisor/shellenv.go`: the login-shell environment and its merge.
- `internal/cli/uninstall.go`: the look for an uninstall by Homebrew, and the removal by the daemon.
- `internal/supervisor/rotate.go`, `dup_*.go` (supervisor.md): the log rotation at start.
