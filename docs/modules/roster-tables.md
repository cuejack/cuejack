# Agent roster: table teammates

## Purpose

How the roster names and shows the seated sessions of other owners at a
table (tables-messages.md). Part of the roster module; its purpose,
other rules and code map are in roster.md.

## Rules

- roster.R38: A table teammate's handle is qualified: the session's
  handle on its owner's Cuejack, `#`, and the first 8 hex digits of the
  table's id (`claude-cli-1a2b3c#4d5e6f70`). A local handle has no `#`
  and a paired machine's session has `@` (federation.R26), so the three
  never collide. `send`, `agents(agent)` and replies take it as written;
  it is never resolved by name, and two tables that share those 8 digits
  make it a conflict. A teammate is never put on this machine's roster.
  Tests: `TestTableMessagesBothWays`, `TestTablesThroughTheDaemon`.
- roster.R39: A seat's card carries the text of the roster's recorded
  name (roster.R16, R52; one line of at most 80 bytes), and each Cuejack
  shows the name it makes from it (roster.R51, with its table limits);
  the harness and
  presence from a live observation (roster.R5): `working` or `idle`;
  `offline` for a session that ended or whose state Cuejack cannot see
  now, and for every seat of a Cuejack that is not connected. The agents
  list shows a teammate with kind `table`, its presence as status, its
  person and its table, and no cwd, task or activity. Tests:
  `TestSeatsAndDirectory`, `TestTablesThroughTheDaemon`.

## Code map

`internal/table/seats.go` (qualified handles, teammates, cards);
`internal/service/tablesends.go` (`Describe`, the agents view).
