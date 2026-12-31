# Task ledger: owner stops

## Purpose

The ledger's record of the owner's stops of a session's turn (inputs.R7,
R8): persisted before anything acts on it, acted on at most once. Part of
the task module; its purpose, other rules and code map are in task.md.

## Rules

- task.R87: `owner_stops` holds: id, key (unique), device
  id (none for a local owner call), the recipient's handle and session
  binding, the turn id (1 to 256 bytes), the state (`recorded`,
  `unknown`, `ended`, `refused`) and its reason (at most 1 KiB). A new
  stop needs a session the user started that has not ended, checked in
  the insert's transaction (the same check as an owner input). A state
  moves only from the state named in the same `UPDATE`: the claim from
  `recorded`, `ended` from `unknown`, `refused` from `recorded` or
  `unknown`; a pull report also checks the current waiter in that
  transaction. The transaction that ends a session refuses its recorded
  stops. The next stop (`NextStop`) is the first recorded by insertion
  order (rowid), not by time or id. Test: `TestOwnerControlsGoInRecordedOrder`.

## Code map

- `internal/task/stops.go`: record with key match, the next recorded stop, claim, settle, refuse, the pull report, the end hook (called from `undeliverable`).
- `internal/task/baseline.go`: `owner_stops`.
