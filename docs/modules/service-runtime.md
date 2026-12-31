# Service: runtime health and profiles

## Purpose

Let the owner check that the daemon does not leak memory, descriptors or
executor hosts: a cheap read of the daemon process's runtime health, and
a runtime/pprof profile on request. Both are owner only and read-only;
neither runs background work. Part of the service module.

## Rules

- service.R132: `Runtime` is owner only (PermissionDenied on the agent
  socket). It answers the process's start (`started`, `uptimeSeconds`),
  `goroutines`, `heapInUse` (bytes in in-use heap spans), `heapFromOS`
  (heap bytes held from the OS, less those returned), `totalFromOS` (all
  runtime bytes held from the OS, less heap bytes returned), `gcCycles`
  and `openFiles` (the entries of `/dev/fd` less the listing's own; -1
  when the platform does not list them). With an executor it adds
  `hosts`: `linked` (the driver's view, executor.R35), `openSessions`
  (ledger sessions open or closing), `directories` (host directories on
  disk), `closed` (directories of closed sessions, which a kept session
  keeps, executor.R23), `unknown` (directories of no ledger session) and
  `servingClosed` (directories without an open session whose host
  accepts a connection on its link). `machines` and `devices` are the
  channels' in-memory record and `window` the calls a machine's
  percentiles cover (federation.R67, R68, rc.R226). A machine's `route`
  is `relay` or `direct` with `host`, its latency fields are the window
  of that route kind, and `other` is the other kind's window when it has
  calls (federation.R71). `mismatches` holds one plain line
  for each disagreement: "N host directories without a session in the
  ledger", "N hosts serve without an open session", and "N hosts linked,
  but the ledger has M open". A closed session's kept directory is not a
  mismatch. It lists the directories before it reads the ledger: only
  the driver makes a host directory, for a session row it read, and a
  session's state only moves forward, so a session that starts during
  the read counts as open, never as closed. The read costs one memory statistics read, two directory
  lists, one ledger read, one session read and one link connect for
  each directory without an open session. Tests:
  `TestRuntimeHealthComparesHostsWithLedger`,
  `TestRuntimeHealthSessionStartingDuringTheRead`,
  `TestRuntimeHealthFollowsHosts`.
- service.R240: `portsTaken`, in the runtime health and in the owner's status
  (not on another machine's view): the saved ports that another program has now
  (local.R91), each with its `setting` (`remoteMCPPort` or `ownerWebPort`) and
  `port`. `service status` and `admin settings` say in words what does not serve
  and what to do; the menu bar's Settings has it as a thing to fix
  (menubar.R133). Tests: `TestRemoteListener`, `TestOwnerWebListener`,
  `TestServiceStatusText`.
- service.R133: `RuntimeProfile` is owner only and writes one
  runtime/pprof profile in its gzipped protobuf form (for `go tool
  pprof`): `cpu` for `seconds` (absent is 30, 1 to 120), or a `heap` or
  `goroutine` snapshot, which takes no seconds. Another kind, seconds
  out of range, or seconds with a snapshot are InvalidArgument. One
  profile runs at a time in the process: a second one while one runs is
  Conflict, as is a CPU profile while another CPU profile of the process
  runs. A CPU profile stops when its caller goes and answers the
  caller's error, not a partial profile. There is no net/http/pprof
  listener. Test: `TestRuntimeProfile`.

## Code map

`internal/service/runtime.go` holds both operations, the `Hosts`
interface the executor's view meets, and the process-wide single-profile
flag. The routes are local.R64; the CLI is cli.R78 and local.R64.
