# CLI: the leave-out list

## Purpose

`cuejack admin settings` edits and shows the owner's leave-out list
(harness-leave-out.md). Part of the cli module (cli.md).

## Rules

- cli.R123: `--hosted-leave-out HARNESS=plugin:ID|mcp:NAME` adds an entry
  and `--hosted-keep` with the same form takes one off (both repeatable);
  another form fails before the daemon is asked. Test:
  `TestHelpAndInvalidArguments`.
- cli.R124: The command edits the list it read at the settings revision it
  patches, so a concurrent change conflicts; adding an entry that is there
  is no change; keeping one that is not there fails; a provider whose
  plugin takes no list is refused by the daemon (service.R194). A stored
  list this build cannot read is never rewritten. Test:
  `TestNounVerbCommands`.
- cli.R125: After a change the command says on stderr that the list applies
  at each executor session's next adapter start (a new session or a wake)
  and that a running adapter keeps its list. Test: `TestNounVerbCommands`.
- cli.R126: `admin settings` shows one row per harness with a list, `leave
  out HARNESS`, its entries as "plugin ID" and "MCP server NAME"; no row
  for an empty list. Tests: `TestNounVerbCommands`, `TestLeaveOutRows`.

- cli.R128: `admin settings` also shows, per harness, one row `not applied
  HARNESS` with each entry an open session's last start did not apply and
  its reason (service.R206), such as "MCP server ghost: the harness
  cannot leave out one server. Turn it off in its config". Test: `TestLeaveOutRows`.

## Code map

`internal/cli/leaveout.go`; the flags and rows are wired in
`adminSettings` (admin.go).
