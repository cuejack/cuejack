# Local service: daemon loops and listeners

## Purpose

What the daemon runs for its lifetime besides the two sockets: the
background loops (executor driver, discovery, send resolver, push
dispatcher, schedule timer), the TCP listeners (remote MCP, owner web)
and the federation start gate, and the order in which they start and
stop. Part of the local module; its purpose, other rules and code map
are in local.md.

## Rules

- local.R25: The daemon runs the executor driver (`internal/executor`) for its
  lifetime and stops it before closing the ledger. With it, the daemon runs
  provider discovery (discovery.R2) in the background and waits for runs in
  flight before closing the ledger. Session hosts are separate
  detached processes and keep running across daemon restarts. Tests:
  `TestDaemonRestartMidTurnWithLiveHost` (executor); validation: `scripts/smoke.py`.
- local.R27: With harness plugins (`Options.Harnesses`, given by the
  composition root), the daemon runs the push dispatcher (originator.R2–R7) for
  its lifetime and stops it before closing the ledger. The service gets the same
  registry. Tests: `TestCodexRegistersDeliveryAddress` (mcp),
  `TestDispatcherPushesIntoCodex` (codex); validation:
  `originator-push`.
- local.R30: The daemon's background loops are one list (`daemonLoops`):
  the executor driver and discovery (local.R25), the send resolver
  (messages.R16) and the push dispatcher (local.R27). Each starts in that
  order, under its own context, before the sockets serve (discovery's
  catalogs are set on the service then), and writes its failures to the
  daemon's log as `cuejack <loop> ...: <error>` lines. After the sockets
  stop, they are cancelled in the reverse order, each waited for, before
  the ledger closes. Tests: `TestDaemonRestartMidTurnWithLiveHost`
  (executor), `TestCodexRegistersDeliveryAddress` (mcp); validation:
  `scripts/smoke.py`.
- local.R32: With `Options.Remote` (given by the composition root), the
  daemon serves the remote MCP endpoint (remote.md) on a TCP listener for
  its lifetime: at `127.0.0.1` and the owner's `remoteMCPPort`, read once
  at start (`Options.RemoteAddr` for tests, a loopback IP only). A port in
  use is local.R91's. Its requests' contexts end with
  the daemon's, so waits end; it stops with the sockets, before the loops
  and the ledger. Health names it while it serves (`remoteMCP`). Test: `TestRemoteListener`.
- local.R34: With `Options.OwnerWeb` (given by the composition root), the
  daemon serves the owner web listener (rc.md) on its own TCP listener for
  its lifetime: at `127.0.0.1` and the owner's `ownerWebPort`, read once
  at start with `ownerWebHosts`, which the handler gets
  (`Options.OwnerWebAddr` for tests, a loopback IP only). It shares no
  port or handler with the remote MCP endpoint. A port in use is
  local.R91's. Its requests' contexts end with the
  daemon's, so a channel ends (close 4, rc.R53); it stops with the sockets, before the
  loops and the ledger. Health names it while it serves (`ownerWeb`). Test:
  `TestOwnerWebListener`.
- local.R91: A saved port that another program has (`remoteMCPPort`,
  `ownerWebPort`) stops only its own listener (`savedPort`). The daemon starts,
  serves everything else, says it once in its log and tries the same port again
  every 5 s, so it comes back by itself; it never takes another port. It waits only while the setting still
  names the port: one that the owner set to 0 or changed meanwhile does not come up, and is not said
  to be taken. Until then
  health does not name it, and the owner's reads do (service.R240). Only "address already in
  use" at the start waits: another failure is an error of the start, and a later one
  goes to the log. The direct addresses stay advertised, as while a
  daemon restarts. Tests: `TestRemoteListener`, `TestOwnerWebListener`.
- local.R90: A start's work on the state directory, up to the sockets, is one
  function, `openState`: the ledger with its migrations and statements, the files, the
  start gate, the settings and the Mac key. `Rehearse` runs it on a private copy, for a
  build that wants to take over (supervisor.R13): the checks of the directory itself
  (`CheckState`, which `LockState` makes too, and `files.CheckFolders`), a consistent
  copy of the live ledger (task.R264), then the start. It reads the start file before
  the ledger, the reverse of a start's writes, so a daemon that starts meanwhile never
  makes the ledger look older. It takes no lock and leaves
  the directory as it is; a daemon goes on beside it. When the step rises, the backup of
  the trial goes into `backups/`, where the real one will, and away again. Ports are not tried: the daemon
  has them. Tests: `TestPreflightStartsOnACopy`, `TestRehearseBesideAStart`.
- local.R35: Before any socket or loop, the daemon passes the start gate
  (federation.R3) and checks a Mac key that federation recorded
  (federation.R2), before anything else can make one. It serves the
  federation API on its federation room's channels for its lifetime,
  stopped with the sockets, and keeps the room at the relay while it is
  needed (federation.R38). Each start mints the
  runtime id, deletes orphan pairing credentials before the sockets
  serve, and a background loop retries pairings in progress
  (federation.R6). Tests: `TestFederationStartGate`,
  `TestFederationCleanupBeforeServing`,
  `TestFederationKeyIsNeverRemade`, `TestFederationPairRecovery`.
- local.R38: Every daemon runs the schedule timer as one of its loops
  (service.RunSchedules with the system clock: the wall clock without its
  monotonic reading, schedule.R8), whether or not it drives executors;
  its failures go to the daemon log as `cuejack schedules: ...` lines, a
  repeated one once. Test: `TestWallJumpForwardFiresWithinInterval`.
- local.R83: Every daemon HTTP server (both sockets, the remote and owner
  web listeners, federation) writes net/http's own lines through one
  bound (`errorlog.go`): each line at most 240 bytes of valid UTF-8
  without control characters, marked "(cut)". Their text is foreign.
  Test: `TestHTTPErrorLinesAreBounded`.

## Code map

- `internal/local/server.go`: private state, lock, both sockets, the remote MCP and owner web listeners, daemon lifetime.
- `internal/local/port.go`: `savedPort`, a listener at a port of the settings (local.R91).
- `internal/local/errorlog.go`: the bounded ErrorLog of the daemon's HTTP servers.
- `internal/local/loops.go`: the daemon's background loops: executor driver, discovery, send resolver, schedule timer, push dispatcher.
