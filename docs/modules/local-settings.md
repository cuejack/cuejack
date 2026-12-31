# Local service: settings

## Purpose

The owner's settings as the daemon serves them: the settings route and
its fields, the machine display names, and keeping the Mac awake while
the daemon runs. Part of the local module; its purpose, other rules and
code map are in local.md.

## Rules

- local.R7: `GET /v1/settings` and `PATCH /v1/settings` are the common control
  surface for the CLI and a future menu-bar app. Invalid patches fail, stale
  revisions return 409; no separate UI settings store owns orchestration policy.
  Test: `TestSettingsAPIRevision`.
- local.R40: The settings route carries `executorSleepAfter`, the
  minutes an idle executor with nothing owed keeps its adapter
  (executor.R24): absent until the owner sets it (10 minutes), 0 is off,
  at most 10080; a value outside is invalid (400) and changes nothing. A
  daemon that drives sessions gives the status the driver's sleepers
  (`Service.SetAsleep`, executor.R27). Tests: `TestExecutorSleepSetting`,
  `TestSettingsAPIRevision`.
- local.R41: `cuejack admin settings --executor-sleep-after MINUTES` sets
  it, and the settings show `executor sleep` as "after N minutes idle" or
  "off". Test: `TestNounVerbCommands`.
- local.R42: The setting `machineNames` maps a machine id (`mch_` and 32
  hex digits) to its display name, this machine's own id included: 1 to
  40 characters on one line, no control characters, no line or
  paragraph separator (U+2028, U+2029) and no space at
  either end; at most 64 entries (the error names `machine display-name
  --clear --machine MACHINE`); a patch value of "" removes one. It is
  presentation only, never an identity: pairing names, remote handles
  and command arguments do not change. Without one, this machine shows
  its host name's first label and a paired machine its pairing name.
  Only the owner reads it: the agent socket's settings answer leaves it
  out, and the settings route does not change it. Its entries live in
  the owner document (owner.R1, R2), shared with every paired Mac.
  Tests:
  `TestMachineNamesSetting`, `TestSetMachineName`,
  `TestMachineDisplayNames`.
- local.R43: `POST /v1/machines/name` (owner socket; `cuejack machine
  display-name NAME [--machine MACHINE]` or `--clear`) sets or clears one
  display name. This command has no caller revision. It reads the key
  and writes its owner version atomically (owner.R2), so a concurrent
  sync merge cannot cause a revision conflict. Settings PATCH still
  rejects a stale caller revision (local.R7). MACHINE is a pairing name, pairing id or machine id
  (several pairings of one machine id: the latest that was not removed);
  none is this machine. A name in the setting whose pairing is gone is
  still cleared by its machine id. The answer is the machine id and the
  name now shown, and whether it is the fallback. `machine list` shows
  this machine's display name and a DISPLAY NAME column. Tests:
  `TestSetMachineName`, `TestSetMachineNameDuringOwnerMerge`, `TestMachineCommands`,
  `TestAgentSocketRejectsOwnerOnlyOperations`.
- local.R44: The setting `keepAwake` is `onPower` (also when absent, the
  default) or `off`; any other value is invalid (400) and changes
  nothing. It needs no ledger step (the settings JSON). Only the owner
  reads it: the agent socket's settings answer leaves it out. `cuejack
  admin settings --keep-awake on-power|off` sets it; its help says the
  display still sleeps and a closed lid without an external display
  still sleeps; the settings show `keep awake` as "on power" or "off".
  Tests: `TestSettingsAPIRevision`, `TestKeepAwakeThroughTheDaemon`,
  `TestNounVerbCommands`.
- local.R45: With `Options.KeepAwake` (given by the composition root,
  `daemon serve`), the daemon runs the keep-awake keeper
  (`internal/awake`) as one of its loops. On macOS, while the setting is
  `onPower`, it holds one child `/usr/bin/caffeinate -s -w <daemon pid>`:
  `-s` holds a system sleep assertion only on AC power (the display
  still sleeps; a closed lid without an external display still sleeps),
  `-w` ends it with the daemon however the daemon ends. The keeper reads
  the setting at its start and every 2 s: `off` stops the child, `onPower`
  starts one, with no restart. A failed read is no setting: nothing
  starts before the first successful read (the state is `failed: cannot
  read the setting: ...` with no setting), and a later failed read keeps
  the last value read. It never holds more than one child, and
  stops it (kill, then wait) when the daemon stops. No new dependency,
  no cgo. `CUEJACK_CAFFEINATE` (`awake.CommandEnv`) replaces the path:
  internal/testenv and scripts/smoke.py point it at a failing stub, so no
  test runs the real caffeinate. Tests: `TestKeepAwakeThroughTheDaemon`,
  `TestKeepAwakeHoldsOnPowerAndFollowsTheSetting`,
  `TestKeepAwakeStartsNothingBeforeAGoodRead`.
- local.R46: A child that ends while the setting is `onPower`, or cannot
  start, is `failed: <reason>` and starts again after a backoff of 1 s
  that doubles to 1 minute (back to 1 s after a child that held a
  minute); the daemon log has `cuejack keep awake: <reason>` once per
  reason in a row, across retries, and again after the setting turns
  off or a child held a minute; a read that keeps failing while the last
  value read is off is logged once. On other systems the setting is accepted and has no
  effect: no child, state "not supported on this system". Tests:
  `TestKeepAwakeRestartsAChildThatEnds`,
  `TestKeepAwakeReportsAChildThatCannotStart`,
  `TestKeepAwakeNotSupported`, `TestKeepAwakeLogsARepeatedExitOnce`,
  `TestKeepAwakeLogsARepeatedReadFailureOnceWhileOff`,
  `TestKeepAwakeThroughTheDaemon`.
- local.R54: The relay setting. `relayURL` is the owner's one relay
  (`RelayURLValid`: `wss://` with a host, or `ws://` to a loopback host; no
  credentials, query or fragment; at most 512 bytes), a setting with a default value (decision
  "Relay default"): "" is the default, `task.DefaultRelayURL`, Cuejack's
  public relay `wss://relay.cuejack.dev` (run by the Cuejack project), and
  `Settings.Relay()` gives the value. Feature code holds no relay
  address and reads only `Relay()`: the tables' rooms and codes
  (table.R22) and the hosted rooms (relay.R119) at each use, and the cloud
  ingress when the daemon starts. So a fresh install hosts tables and pairs
  a phone with no setup. `cuejack admin
  settings` shows the row `relay` with the value, marked `(default)` when
  it is; `--relay-url URL` changes it and `--relay-url default` (or "")
  restores it. The public relay's rooms are open to any Cuejack. While this Mac hosts tables, `--relay-url` that changes the value
  is refused ("you host N tables on RELAY; close them first, or add
  --force"); with `--force` it changes, and stderr says the players'
  codes still point to the old relay. The count is a read before the
  patch, a guide for the owner, not a lock. Tests never reach the public
  relay: their TestMain points the default at a closed port, and a test
  gives its daemon or ledger a local relay as the default
  (`local.Options.DefaultRelay`, `task.Store.SetDefaultRelay`; the
  settings read carries it as `defaultRelay`), never by changing the
  package default (testenv.R10). `relayRoute` and `relayTicketGeneration`
  are gone from the settings (ledger step 124, `TestRelayRouteStep`). Tests:
  `TestRelaySettings`,
  `TestEnrollNeedsTheRelay`, `TestDefaultRelay`, `TestTableCommands`,
  `TestNounVerbCommands`, `TestTablesThroughTheDaemon`,
  `TestTableCallsAcrossOwners`.
- local.R58: The setting `activityRetentionDays` (task.R107) is absent
  (7 days), 0 (no end by age) or 1 to 3650; a value outside is invalid (400)
  and changes nothing. `cuejack admin settings --activity-retention-days
  DAYS` sets it; the settings show `keep activity` as "N days after the
  work closed" or "forever", then ", at most 100 MB of lines (oldest
  closed work first)" (the budget, task.R219; cli.R127). The daemon runs
  the retention as one of its loops (service.R80, R204) and logs each
  run that deleted lines or is over the budget, and each failure. Tests: `TestActivityRetentionRunAndViews`,
  `TestNounVerbCommands`.
- local.R59: `POST /v1/ledger/compact` (owner socket; `cuejack admin
  compact`) runs the ledger's compact (task.R109, service.R82) with a
  write deadline of 10 minutes; the client waits as long. The command
  first writes on stderr that the daemon stops all work until it ends
  and needs free disk space of about the ledger's size, then prints the
  size before and after. Test: `TestNounVerbCommands`.
- local.R79: Before it opens its sockets, the daemon compacts the ledger
  once when a compact is due (task.R220: a quarter of the file and
  64 MiB are free pages), and logs one line: the size before and after
  and the time. Until it ends the daemon serves nothing; the compact is
  bounded by `StartCompactLimit` (60 s), which interrupts it and leaves
  the ledger as it was. It never tries twice in a row. It writes the
  file `<state>/compact.started` (synced) before the compact and removes
  it after it. A start that finds the file while a compact is still due
  compacts nothing and logs why: the try of an earlier start failed, was
  stopped or passed the limit (no free disk of the ledger's size, a
  kill, a slow disk), and the same try would fail the same way at every
  start. The owner's `cuejack admin compact` (local.R59) is then the
  way. Once a start finds no compact due, the file goes. No outcome of
  this step stops the daemon. Test:
  `TestCompactAtStartOnceAndNotAgainAfterAFailure`.
- local.R64: `GET /v1/runtime` answers the runtime health
  (service.R132); `POST /v1/runtime/profile` (`{"kind","seconds"}`) a
  profile (service.R133) as JSON with its bytes in `data`, with a write
  deadline of 150 s, which the client waits as well. Both refuse the
  agent socket. `cuejack admin profile [--kind cpu|heap|goroutine]
  [--seconds N] [--out FILE]` (owner socket; kind absent is cpu) writes
  on stderr how long a CPU profile runs, saves the bytes to FILE
  (default `cuejack-KIND-YYYYMMDD-HHMMSS.pprof` in the current
  directory) only after the daemon answered, through a new temporary
  file of mode 0600 in FILE's directory that it renames to FILE: the
  file is 0600 also in place of an existing one, and never half-written.
  It prints the file and `go tool pprof FILE`; `--json` gives kind,
  seconds, file and bytes. The 150 s deadline itself is untested (a test would run a
  profile for over 75 s). Tests: `TestRuntimeRoutesAreOwnerOnly`,
  `TestAdminProfile`.

- local.R60: Settings keeps the revisioned GET/PATCH interface as Owner
  values move to the owner document (owner.R10). A merge moves the same
  settings revision, so an earlier PATCH receives 409. This Mac fields
  (originator push, power, listeners
  and ingress) remain local. The obsolete `ownerWebMachines` setting and
  `--owner-web-machines` flag are removed. Tests:
  `TestOwnerSettingsPATCH`, `TestOwnerSettingsAcrossMachines`,
  `TestSettingsAPIRevision`, `TestNounVerbCommands`.

- local.R61: Removed (task.R152): settings carry no notification mode.
- local.R62: Removed (task.R152): `cuejack admin settings` has no
  `--notifications` flag and no notifications row.
- local.R63: A settings update wakes automatic selection. It does not
  restart a service or alter a committed sending digest. Test:
  `TestSettingsUpdateWakesDelivery`.

## Code map

- `internal/task/settings.go`: the settings and their validation (task module).
- `internal/service/machinenames.go`: machine display names (local.R42, R43).
- `internal/awake/awake.go`: the keep-awake keeper (local.R45, R46); the
  daemon's loop is in `internal/local/loops.go`.
