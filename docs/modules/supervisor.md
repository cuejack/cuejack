# Supervisor

## Purpose

Run the daemon as a user service of the operating system, so it starts at
login and comes back after a crash: a launchd user agent on macOS, a systemd
`--user` unit on Linux. `cuejack service install | uninstall | start | stop |
restart | status` (cli.R38) is the owner's interface. The package writes the
unit and drives `launchctl` or `systemctl`, found on PATH. It never reads or
changes the ledger; it only creates the state directory for the log. What
happens at a start (R11, R12, R13, R20) is in supervisor-start.md.

## Rules

- supervisor.R1: The unit runs `<binary> --state-dir <state> daemon serve`
  with absolute paths and appends stdout and stderr to `<state>/daemon.log`.
  It sets only HOME, the installing shell's PATH and `CUEJACK_SERVICE=1`;
  nothing secret is in it, and it is written with mode 0600. The daemon
  takes on the owner's full environment at start (R11). A value with a line
  break is refused. Tests: `TestLaunchdUnit`, `TestSystemdUnit`.
- supervisor.R2: macOS: the label is `dev.cuejack.daemon`, the file
  `~/Library/LaunchAgents/dev.cuejack.daemon.plist`, the domain
  `gui/<uid>` (a login session; launchctl's error is shown as it is
  elsewhere). `RunAtLoad`, `KeepAlive` true (any exit restarts the daemon;
  `bootout` is the deliberate stop), `ThrottleInterval` 10,
  `ExitTimeOut` 30 (SIGTERM, then SIGKILL). `ProcessType` is Interactive:
  the daemon runs the work that the owner asked for, like a terminal; a job
  without it, and every agent that it starts, runs at a lower priority. systemd sets none by default.
  Stop, start and status never create or delete units. Only a missing file is absence: any other error
  reading the unit folder (permission, I/O) fails the command before any
  manager command. Tests: `TestLaunchdUnit`, `TestUnreadableUnitFolder`.
- supervisor.R3: Linux: `cuejack.service` in `$XDG_CONFIG_HOME/systemd/user`
  (default `~/.config/systemd/user`), `Restart=on-failure`, `RestartSec=10`,
  `TimeoutStopSec=30`, `WantedBy=default.target`, and `KillMode=process`:
  the default kills the whole control group, which holds the session hosts
  although they call setsid. Without a systemd user session a command fails
  with systemctl's error and names `cuejack daemon serve` instead. Arguments are quoted, `%` escaped, and `$`
  escaped in `ExecStart`, the one setting that expands it.
  Without lingering (`loginctl enable-linger`) the user manager ends after the
  last logout, and with it the service and every session host, which is in its
  control group: `KillMode` protects them only while it runs. `service status`
  and the end of `setup` say so in one line when `loginctl` reports linger off.
  Tests: `TestSystemdUnit`, `TestSystemdLifecycle`, `TestServiceStatusText`;
  the line of `setup` in cli.R53's test, on Linux.
- supervisor.R4: Install writes the unit atomically (atomicfile.R1; a
  committed write that is not durable is a change it applies,
  atomicfile.R2;
  mode 0600) only when its content differs, and makes the service run it. A
  current unit whose service runs is left alone. launchd: a new unit is
  enabled (a disabled label stays disabled across bootout) and bootstrapped;
  a changed loaded one is booted out first, since launchd never rereads a
  loaded plist. systemd: `daemon-reload` after a write, `enable`, then
  `start`, or `restart` when the old unit ran. A failing command fails with
  its output; only `launchctl print` exit 113 means "not loaded", any other
  failure (no GUI session) is an error. When a manager step fails after a
  write, the previous unit is put back (a new one removed), so a retry sees
  the change and redoes the whole step; the file's content is never taken
  as proof that the manager applied it. Tests: `TestLaunchdLifecycle`,
  `TestSystemdLifecycle`, `TestLaunchdFailureIsReported`,
  `TestFailedInstallRestoresTheUnit`,
  `TestInstallAppliesANotDurableUnit`, `TestServiceCommands`.
- supervisor.R5: Stop is `bootout` (waiting until launchd no longer has the
  service) or `systemctl --user stop`; it lasts until `start` or the next
  login. Start is `bootstrap` (`kickstart` when loaded) or `start`. Restart
  sends the daemon SIGTERM: launchd `kill SIGTERM`, then `KeepAlive`
  relaunches it (`kickstart -k` documents no signal), or `systemctl --user
  restart`. The daemon exits 0 on SIGTERM. Session hosts are outside the
  service's kill scope (their own session; `KillMode=process`), outlive the
  restart and reconnect (local.R25). Start, stop and restart need the unit.
  Tests: `TestLaunchdLifecycle`, `TestSystemdLifecycle`,
  `TestServiceCommands`.
- supervisor.R6: Uninstall stops the service, then removes the unit
  (`disable --now`, remove, `daemon-reload` on Linux); a failure to stop or
  remove is reported. Without a unit it does nothing. It never touches the
  state directory. Tests: `TestLaunchdLifecycle`,
  `TestSystemdLifecycle`, `TestServiceCommands`.
- supervisor.R7: `install` and `start` refuse while a daemon answers on the
  state directory's socket and the service runs none: a daemon started by
  hand holds the daemon lock, and the service's would fail beside it. A
  daemon run by our job for this state directory is the service's. The
  lock itself is not probed: a probe could make a daemon that is starting
  fail. Only a missing socket or a refused connection counts as no daemon
  (`local.NoDaemon`). A timeout (local.ErrSlow) refuses with the same words
  and says the daemon is slow to answer; any other failure refuses with a
  fixed text that says the state is not known. Tests: `TestServiceCommands`,
  `TestRefuseUnmanagedSlowDaemon`, `TestRefuseUnmanagedUnknownState`.
- supervisor.R8: Status shows the manager and label, the unit path, whether
  the unit is current (it runs this binary for this state directory; a PATH
  from another shell is reported apart, not as outdated), the binary and
  state directory, loaded or not, the pid, the last exit, and the daemon's
  health with its environment line (R11); `--env-names` adds the names.
  Tests: `TestCurrent`, `TestServiceCommands`, `TestServiceStatusText`.
- supervisor.R9: Tests never reach the real launchd or systemd: `testenv`
  stubs `launchctl` and `systemctl` to fail loudly (testenv.R1), and the
  tests put recording stubs first on PATH with a temporary HOME
  (`testenv.StubServiceManagers`) and assert on the unit and the commands.
  `loginctl` is stubbed the same way. Tests: `TestLaunchdLifecycle`,
  `TestServiceCommands`.
- supervisor.R10: One service per user. `install` refuses to replace a unit
  that runs another binary or state directory, or one it cannot read,
  naming the current binary and state directory, unless `--replace` (that
  daemon stops). It checks the unit before any service manager command.
  The unmanaged-daemon check (R7) counts the service's daemon only when
  its unit is for this state directory. Tests: `TestLaunchdLifecycle`,
  `TestServiceCommands`.

- supervisor.R16: Bundled macOS installs also install
  `dev.cuejack.menubar`, running the bundled binary with `menubar`.
  RunAtLoad is true, KeepAlive is SuccessfulExit=false: Quit exits 0 and
  stays quit. LimitLoadToSessionType is Aqua; this GUI setting does not
  apply to the daemon job. It logs to menubar.log and does not resolve a daemon shell
  environment. Its plist write/manager failure restores its own previous
  file; failure is explicit if the daemon install already succeeded, and
  retry completes the pair. Its status and uninstall are independent.
  Tests: `TestMenuBarUnitAndIndependentJob`, `TestMenuBarInstallRollback`,
  `TestMenuBarUnitPreservesEscapedPaths`.
  The menu job passes --wait-for-instance: it waits only for an explicit
  install handoff, before AppKit starts; ordinary duplicates exit successfully.
  Reinstall kickstarts a loaded job with no PID after Quit; no -k kill.
  Test: `TestMenuBarReinstallStartsPreviouslyQuitJob`.
- supervisor.R17: An app binary or CLI symlink resolves to the bundled
  binary; make app beside make build can supply it. Unbundled legacy units
  remain usable until explicit install --replace moves them. No automatic
  service changes occur during build or status.
  Test: `TestBundleBinaryCompatibility`.
- supervisor.R18: Under the service, `daemon serve` writes its stdout
  and stderr (daemon.log) through `Stamped`: each line starts with the
  UTC time of its first part (`2006-01-02T15:04:05.000Z`). The daemon's own lines have no time. A daemon
  run in a terminal writes plain lines. Test: `TestStampedLines`.
- supervisor.R19: The menu bar that runs is the job's. One opened by hand (without
  --wait-for-instance), before it takes the lock (menubar.R8), starts the installed
  launchd job of its own program and state directory and ends, so an install's
  restart reaches the menu bar. It ends only when launchctl shows that job
  loaded with this program and state and the same process at two looks, 1 s
  apart: a refused start, a disabled job, another program or a job that ends at
  once leaves the hand-opened one as the menu bar. A job that ran at the first look and
  not at the second was at its end (macOS's Quit & Reopen) and is started once more. A job not loaded yet (the app
  opened early in a login) is loaded, not enabled. The whole look, its
  waits too, has 5 s; then the menu bar runs by itself. It is no proof of later: a job that
  ends after both looks leaves no menu bar until the next opening. Test:
  `TestRunMenuBarIsTheRunningJob` (launchctl is a stub).

## Code map

- `internal/supervisor/supervisor.go`: `Unit`, `Manager`, the platform-neutral operations, atomic write, `Current`.
- `internal/supervisor/launchd.go`: the plist and the launchctl sequences.
- `internal/supervisor/menubar.go`: bundled binary selection and independent menu bar job.
- `internal/supervisor/systemd.go`: the unit and the systemctl sequences.
- `internal/supervisor/stamp.go`: the time stamp of each daemon.log line.
- `internal/cli/follow.go`: `follow`, for the daemon and the menu bar.
- `internal/cli/service.go`: the `service` commands, the unmanaged-daemon check, the status view.
- `internal/testenv/service.go`: the recording stubs.
