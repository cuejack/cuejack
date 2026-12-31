# Service: harness session choice and purge

## Purpose

How a delegation chooses whether its context keeps the executor's harness
session at close, and the owner's purge of the sessions that were kept
although deletion was asked. Part of the service module; its other rules
and code map are in service.md. The ledger's part is task.R99-R100, the
host's host.R43-R45.

## Rules

- service.R54: A new context's choice resolves at delegation: the call's
  `keepSession`, else the profile's (host.R44), else the owner's setting
  `keepExecutorSessions` (default false: delete; owner only, through
  `UpdateSettings`). `keepSession` with `contextId`, `to` or `machine` is
  refused: a context keeps the choice it was created with, and on another
  machine that machine's own settings decide (the machine that runs the
  session deletes it). The task and context views carry `harnessSession`
  (`keep`, and after close `cleanup` pending, deleted or kept with `detail`); a
  profile view carries `keepSession`. Tests: `TestKeepSessionResolution`,
  `TestKeepSessionRefusals`, `TestKeptWhenTheContextKeepsIt`.
- service.R59: `HarnessSession.Outcome` is `task.Outcome` of the recorded
  cleanup state (task.R197), the one classification every view uses (the
  MCP close lines, the CLI) and the value the driver reads: `deleted`;
  `kept` with `detail`; else `pending` while work that can still finish
  has not said: no outcome yet, or the state `pending` (a delete still
  due, also a retry after a failed automatic try). The detail is display
  text only. A session whose host never ran is kept with "no harness
  session was created" (task.R99), never pending. Tests:
  `TestClosedContextHarnessSession`, `TestDeferredCloseIsPending`,
  `TestNeverStartedCloseIsNotPending`, `TestClosedHarnessSessionLines`,
  `TestCleanupReadersAgree`, `TestOriginatorToolsOverStdio`.
- service.R55: `PurgeCandidates` (owner only) returns the purger's
  candidates (executor.R23) and per provider their count, the bytes of
  the harness files found and the number not found, and `unconfirmed`:
  every session whose cleanup the ledger does not know or whose host
  directory cannot confirm it, each with its `evidence` (executor.R46;
  never empty while the ledger holds such a session; an older client
  ignores the field); `PurgeOne` (owner
  only) purges one and returns its outcome; it carries the owner's
  `confirmStopped` (the request body of `POST
  /v1/sessions/{id}/purge`; `confirmStopped` is the owner's assertion that
  recorded processes whose start cannot be compared stopped, host.R66), and
  a session that is not a candidate or whose context keeps its session
  (also by recording no choice, executor.R42) is a conflict saying which
  (executor.R23). A daemon that drives no sessions has no purger
  (unavailable). The two owner-socket routes (`POST
  /v1/sessions/purge-candidates`, `POST /v1/sessions/{id}/purge`) extend
  their write deadline to 5 minutes, and the client waits as long. Tests:
  `TestPurgeIsOwnerOnly`, `TestPurgeListShowsUnconfirmed`, `TestPurgeThroughTheDeleteOnlyHost`,
  `TestPurgeRefusesWhatTheListWouldNotOffer`,
  `TestPurgeConfirmsUncomparableProcesses`.

## Code map

`internal/service/purge.go` holds `Purger`, `SetPurger`, `PurgeRequest`,
`PurgeList`, `PurgeCandidates` and `PurgeOne`; the resolution is in
`tasks.go`'s `Delegate`, the views in `wire.go`. `internal/local` wires
the routes (`api.go`), the client calls (`calls.go`) and the purger
(`loops.go`).
