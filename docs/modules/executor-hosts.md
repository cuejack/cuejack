# Executor driver: hosts view

## Purpose

The driver's in-memory view of the executor hosts, for the owner's
runtime health (service.R132): which sessions' hosts answered, and which
host directories exist. It holds no work of its own and changes nothing
in the ledger. Part of the executor module; its purpose, other rules and
code map are in executor.md.

## Rules

- executor.R35: `Hosts.Linked` counts the sessions whose host answered
  `hello` with the ledger's incarnation at the driver's last step. A
  failed dial, a failed `hello`, an incarnation mismatch, and the end of
  the session's loop (the session closed, or the driver stopped) remove
  it. `Directories` lists the directories under `<state>/hosts`, none
  when it is missing. `Serving` connects to a session's link socket with
  a 200 ms bound and closes at once; it never takes the host's lock,
  which could refuse a host that starts at that moment (host.Running
  does). Test: `TestRuntimeHealthFollowsHosts`.

## Code map

`internal/executor/hosts.go`; the driver records links in `step` and
`drive` (`driver.go`). The daemon makes one view in `daemonLoops`
(`internal/local/loops.go`) and gives it to the driver and the service.
