# Host: session cleanup

## Purpose

Delete an executor's harness session after its context closes, once its
adapter is gone, and say what became of it. Part of the host module;
its other rules and code map are in host.md. Decision: "Executor sessions
are deleted when their context closes" (2026-10-21). The ledger's records are
task.R99-R100, the driver's part executor.R22-R23, the owner's purge
service.R55.
A harness's files are removed only by a delete: the harness's own (ACP
`session/delete`, or the plugin's through the harness's API), or, for a
harness with none, the plugin's confined removal of the files of a
session the host created (`harness.SessionFiles`, harness.R19, R100-R102).

## Rules

- host.R43: The close control (`_cuejack/close`, `CloseParams`) carries
  `deleteSession`. No provider's delete runs while the session's adapter runs:
  Claude Code writes its exit metadata (`last-prompt`, `ai-title`, a cost
  summary) into the transcript when it stops, so a delete before that
  leaves a transcript behind. Every close journals `closed`, journals
  `session_kept` with `KeptNotAsked`, `KeptNoSession` (no harness session
  was created), or the pending `KeptDeferred` when asked, stops the
  adapter as before and returns. The ledger's `closed` (the close reply,
  or an import of the `closed` record) can come before the host's stop
  ended (a signal's stop that the close joined, or a lost reply); this
  is accepted (2026-11-22): nothing destructive acts on it,
  since `retireHost` (`host.Running`, `importFile`), workspace `cleanup`
  (`host.Running`) and the delete-only host wait for the host lock, and
  the delete also for `priorAdapterGone`. The driver's background queue then
  deletes a pending session through the delete-only host (R45,
  executor.R23), only once `priorAdapterGone` proves no adapter process or
  recorded descendant of the session remains (the check of host.R1; else
  `KeptAdapterLives`), and journals the final outcome:
  `session_deleted {sessionId, note}` or `session_kept {sessionId, reason,
  error}`. A provider whose plugin has a delete of its own
  (`harness.SessionDeleter`, harness.R19: Codex's API, or a removal of
the session's files) runs it with the
  session's checked launch and adapter environment, bounded at
  `DeleteMillis` (default 30 s, the harness's start included). Any other
  provider is deleted through ACP `session/delete {sessionId}` of a fresh
  adapter that has not loaded the session, when its initialize answer
  advertised `sessionCapabilities.delete` (`acp.DeleteSupported`), bounded
  at `DeleteMillis` (default 10 s; ending the wait sends nothing, acp.R4).
  `session_deleted` means the harness removed the session or said it holds
  none (`note`, such as Codex's "thread not found"); nothing that only
  archives is recorded deleted. Reasons: `KeptNotAsked`, `KeptNoSession`,
  `KeptDeferred` (pending: the driver deletes it after the close,
  executor.R23), `KeptNotSupported`, `KeptError` and
  `KeptHarnessError` (with the error, 512 bytes at most), `KeptTimeout`,
  `KeptNoStart`, `KeptAdapterLives`, `KeptStopped` (an owner's purge its
  caller left), `KeptInterrupted` (an automatic try the daemon's stop
  ended; pending). Both records follow
  `closed`, so a crash between them leaves a closed session that a purge
  (R45) lists. Tests: `TestCloseDefersTheDelete` (a fake adapter that
  writes the session's file at exit, as Claude Code does),
  `TestCloseWithoutAnAdapterDefersTheDelete`,
  `TestCloseDeletesTheHarnessSession`, `TestKeptWhenTheAdapterCannotDelete`,
  `TestCodexDeletesThroughItsAppServer`, `TestCodexDeleteOutcomes`.
- host.R44: A profile's `keepSession` (owner profiles.json; nil when
  absent) chooses for the contexts it starts: true keeps, false deletes.
  It is part of the snapshot. The call's choice goes over it and it goes
  over the owner's setting (service.R54). Test:
  `TestKeepSessionResolution`.
- host.R45: The delete-only host (`__host --dir DIR --delete`, `RunDelete`)
  serves a purge and the driver's background deletes. It takes the
  ownership lock (a running host refuses it), replays the journal and
  refuses a session that is not closed; a session already deleted returns
  at once. Before it starts or journals anything it checks that no adapter
  process or recorded descendant of the session remains
  (`priorAdapterGone`, with a reused group id read as host.R1 says); while
  one runs it refuses with the error and the evidence stays as journaled.
  With `--confirm-stopped` (`DeleteOptions.ConfirmStopped`, a purge's
  `confirmStopped`) it first journals the owner's settlement of the
  recorded descendants whose start cannot be compared (host.R66).
  Then it journals `host_started` and deletes by R43's path: the provider's
  delete, or a fresh adapter started from the spec's profile and the host's
  environment, in the host directory, never the spec's cwd, then
  `adapter_ready`, ACP `session/delete` without `session/load`
  (`KeptNoStart` when the adapter does not start or initialize). It stops
  and reaps what it started, waits for the adapter's exit record and
  journals `host_stopped`. With `--auto` (the driver's automatic try) its
  records carry `auto: true`. SIGTERM (the purge's caller left, or the
  daemon stops) ends it early: the delete in flight ends as `KeptStopped`,
  or `KeptInterrupted` for an automatic try, and it still stops and reaps
  what it started. `Inspect` reads a journal no host holds (up to a torn
  line) and gives the session id, closed, deleted, the number of cleanup
  records and the file's state (R85). A record's `Waits` says whether its outcome leaves the
  delete due for an automatic try, and `AutoTry` whether it ends one
  (executor.R45 maps them to the ledger's state). `SessionBytes` asks the
  provider's plugin (`harness.SessionSizer`, read-only, with the
  profile's launch, harness.R103) for the size of
  each session's harness files: Claude's `<config>/projects/*/<id>.jsonl`
  with its `<id>/` directory, Codex's rollouts under `sessions/` and
  `archived_sessions/` whose name ends with the id, `.jsonl` or
  `.jsonl.zst`. Tests: `TestCloseWithoutAnAdapterDefersTheDelete`,
  `TestDeleteOnlyHostRefusesAndKeeps`,
  `TestDeleteOnlyHostWaitsForTheEarlierAdapter`,
  `TestPurgeThroughTheDeleteOnlyHost`,
  `TestCanceledPurgeStopsItsAdapter`, `TestSessionBytes`,
  `TestAutomaticDeleteStoppedKeepsTheFiles`.
- host.R73: A kept session's `error` names the adapter's failed answer
  by its class and code (redact.Cause, after the reason `session/delete
  failed`: `rpc error -32603`; `initialize: timeout`, redact.Op); never
  the adapter's message or data.
  The provider path keeps the plugin's text (codex.R81). The cleanup
  detail in the ledger and the daemon's log get that text. Tests:
  `TestDeleteFailureRecordKeepsNoAdapterText`,
  `TestKeptWhenTheAdapterCannotDelete`.
- host.R85: A read of a journal no host holds says how the file ends as
  it reads now (`ScanJournal`, `JournalState`): `complete` (at a whole
  record), `missing`, `empty`, or `cut` (a torn or corrupt line ends the
  records read); an unreadable file is an error. It is a property of the
  file, not of the history: a shorter valid file also ends cleanly.
  `Inspect` and `FactsOf` give the file's facts (session id, closed,
  deleted, the state). Whether the file continues what the ledger
  imported is executor.R46's check; no absence is taken from the file
  alone (task.R202). Tests: `TestCleanupRetireEvidence`,
  `TestShortValidJournalReplacementKeepsHistory`.

## Code map

`internal/host/cleanup.go` holds `adapterDelete` (ACP) and
`harnessDelete` (provider), both of the delete-only host only,
`priorAdapterGone` (also ensureAdapter's check), `RunDelete` (R45),
`Inspect`, `FactsOf`, `SessionCleanup.Waits` and `AutoTry`, and `SessionBytes`; `link.go`'s `close` journals the pending
record. `internal/harness/sizes.go` holds the `SessionSizer` and
`SessionDeleter` capabilities; `internal/harness/claude/sizes.go`,
`internal/harness/codex/sizes.go` and `internal/harness/codex/delete.go`
implement them. The fake agent (`internal/acp/acptest`) serves
`session/delete` as `FAKE_ACP_DELETE` selects (unset: not advertised;
`1`, `error`, `hang`) and, with `FAKE_ACP_EXIT_WRITE=1`, writes each
session's file again at exit as Claude Code does; `internal/harness/codex/codextest` is a scripted
stdio Codex app-server for thread/delete (`FAKE_CODEX_DELETE`).

What a delete removes is the harness's: claude-agent-acp 0.94.0 calls the
Claude SDK's `deleteSession`, which removes the first non-empty
`<id>.jsonl` and its `<id>/` directory. Codex's `thread/delete`
(codex-rs app-server-protocol common.rs:575, stable; thread_delete.rs,
thread-store delete_thread.rs) removes the thread's rollouts, live or
archived (also one codex-acp's `session/delete` archived: codex-acp 2.2.2
sends `thread/archive` to a client without the JetBrains AIR session
index), its history, name entries and state rows, and its spawned
subtree; an unknown thread is "thread not found".
