# CLI: harness session choice and purge

## Purpose

The CLI's part of session cleanup: the delegate flag, the owner setting
and `cuejack session purge`. Part of the cli module; its code is in
`internal/cli/tasks.go`, `admin.go` and `sessions.go` (cli.md's code
map). The service's part is service.R54-R55.

## Rules

- cli.R56: `task delegate --keep-session` keeps a new context's harness
  session (`--keep-session=false` deletes it; omitted, the profile and
  the owner decide). `admin settings --keep-executor-sessions true|false`
  sets the owner's default and the settings table shows `keep sessions`.
  `task show` has a `harness` row: "deleted when the context closes",
  "kept when the context closes", "deleted at close" (with ": <detail>" when the delete left something,
  such as harness files) or "kept: <reason>".
  `session close` and `task accept --close` (cli.R63) print `harness
  session` with the recorded outcome, or
  "pending: kept as the context asks" or "pending: the delete runs in the
  background" while it is pending (service.R59; it does not wait). A
  context whose host never ran shows "kept: no harness session was
  created"; `task show` shows a recorded pending delete as "pending: the
  delete runs in the background". Test: `TestClosedHarnessSessionLines`.
  The menu bar's settings list it as the toggle "Keep executor sessions".
  Test: `TestNounVerbCommands`.
- cli.R57: `session purge` (owner only) prints, per provider, the
  candidates, the harness size found and the number not found, and each
  session of the listing's `unconfirmed` with why ("<id> kept: the
  journal is missing", executor.R46); with `--dry-run` it stops there. Else it purges each candidate through the
  daemon, three at a time, and prints each kept or failed session with
  its reason, each deleted session whose cleanup has a detail with it
  ("<id> deleted: <detail>", a partial deletion), and the
  counts deleted, kept and failed.
  `--confirm-stopped` passes the owner's `confirmStopped` for each
  (service.R55, host.R66). Tests:
  `TestNounVerbCommands`, `TestPurgeLines`.

## Code map

`taskDelegate` and `harnessSession` (tasks.go), `closedHarnessSession` (sessions.go), `adminSettings`
(admin.go), `sessionPurge` (sessions.go), `optBool` (cli.go). The menu
bar's toggle is the `keep` action (internal/menubar).
