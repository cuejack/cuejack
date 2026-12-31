# CLI: machine address, relay, admin and remote commands

## Purpose

`machine address` and the addresses of `machine list`, `admin settings`,
`relay check` and the connected agents' `remote` commands. Part of the cli
module; its purpose, other rules and code map are in cli.md.

## Rules

- cli.R91: `machine address NAME [--add URL [--dial IP]] [--remove URL]` (owner
  socket; service.R149) shows the typed addresses of a paired machine,
  `(N of 8)`, one per line in the order they race, and its learned ones
  on one line (`none` when empty); with a flag it first removes, then
  adds, and says that the change applies when the next channel opens and
  a live channel keeps its route. A refusal is the service's sentence.
  `machine list` adds `NAME: addresses: typed ...; learned ...` for each
  pairing with an address. A typed entry that is not an address has
  ` (not valid)` after it in both, and `machine address` adds one line:
  it is never tried, remove it with `--remove` and its text
  (service.R149). Test: `TestMachineAddressCommand`.
- cli.R94: `--dial IP` (with `--add`, service.R156) gives the address one
  IP to connect to (federation.R77). Both lists show a pinned entry as
  `wss://name (dial IP)`. An add that replaced a pin says `Replaced the
  dial IP OLD of URL with NEW.`; one without `--dial` that removed it says
  `Removed the dial IP OLD of URL: it connects by its name now.`. Test:
  `TestMachineAddressCommand`.
- cli.R74: `relay check [URL]` checks that a relay serves Cuejack before
  the owner chooses it: one player dial, with a 10 s limit, to the room
  `/v1/table/` + 64 zeros, which no host can open, must answer HTTP 503
  `host away`. It follows no redirect: a 3xx fails with its status and
  `Location`. Any other answer, an admitted socket or no answer fails
  with what it got, and one that is no Cuejack relay names
  `relay/README.md`, not a section of it. URL is a relay URL, or absent for the relay setting
  (local.R54). It changes nothing
  and dials nothing else. The `relay` help names the deploy guide,
  `relay/README.md`. Test: `TestTableCommands`.
- cli.R77: Connected agents. `remote connections` lists the waiting
  connection requests (code, client, from, expiry) and says to compare
  the code with the browser page; `remote approve CODE` (`--all-macs`,
  `--risky ask|agents|never`, default all Macs (`--all-macs=false` for
  this computer only) and agents) and `remote
  deny CODE` answer one (remote.R18); `remote scope GRANT` changes
  `--all-macs on|off` and `--risky` and keeps what it is not given
  (remote.R23); `remote list` shows each grant's scope in a few words.
  Owner only. Test: `TestNounVerbCommands`.

## Code map

`internal/cli/relay.go` (`relay check`). `machine` is `internal/cli/machine.go` (federation.md), `admin` is `internal/cli/admin.go` (cli.md), `remote` is `internal/cli/remote.go` (remote.md).
