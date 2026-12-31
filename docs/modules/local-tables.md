# Local: the Tables runtime and routes

## Purpose

The daemon's part of Tables (tables.md): the Tables runtime's lifetime
(the rooms of the hosted tables at the relay, the links of the joined
tables) and the owner socket's table routes. Split from local.md. The
table listener and its settings (`tablePort`, `tableAddress`) were
deleted with the Funnel transport (decision "2026-10-28 — Tables go
through Cuejack's relay; Funnel is deleted"); the relay is the
`relayURL` setting (local.R54, table.R22).

## Rules

- local.R49: Every daemon runs the Tables runtime (the rooms of the tables
  it hosts, table.R21; the links of the tables it joined; the sweep; the
  owner's commands) for its lifetime. It listens on no port for tables.
  The owner socket serves `GET /v1/tables`, `POST /v1/tables`, `POST
  /v1/tables/preview`, `POST /v1/tables/join`, `GET /v1/tables/{ref}`
  and `POST /v1/tables/{ref}/invite|kick|close|leave|seats|unseat`
  (table.R12). Tests: `TestTablesThroughTheDaemon`, `TestTableCommands`.
- local.R50: The settings have no table field. A patch with `tablePort`
  or `tableAddress` is refused like any unknown field (400); a ledger
  that still holds them reads as before and drops them at its next
  settings write (no ledger step); `admin settings` has no `--table-port`
  or `--table-address` flag. Test: `TestTableCommands`.

## Code map

- `internal/local/server.go`: the runtime's loop (local.md owns the
  file); `Options.TableNow` gives tests the tables' clock.
- `internal/local/tables.go`: the typed calls of the table routes; the
  routes are in `api.go`.
