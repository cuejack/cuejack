# Harness plugins: loads, hooks, processes and session deletion

## Purpose

Plugin capabilities that observe or end a harness's own sessions: the MCP
child's load (Loader), the session's own hooks (HookObserver), the shared
process check (CheckProcess), deleting a session (SessionDeleter, and the
confined removal of its files, SessionFiles) and a
session out of Cuejack's reach (InputQueuer). Part of the harness module
(harness.md).

## Rules

- harness.R16: A `Loader` is a binding plugin whose `cuejack mcp` child is
  its session's driver: the harness starts one child per loaded session, so
  the child's relay connection is the session's load (roster-loads.md,
  mcp.R62). The child's `LoadProcess` (its pid and start, its parent's,
  which hosts the session, and its cwd) is display and end evidence only.
  The binder gets the connection's `LoadLink` (`BindOptions.Load`): `Bind`
  binds the load to the session at its first call, one session per load, and
  `Report` records the session's state under the load's waiter in call
  order, in the background. `UnboundLoad` gives the row of a load before its
  bind. A host process that lists its own sessions can share one child
  between them (`LoadAddress`, `ListsLoad`; codex.R108): then the list, not
  the load, says which sessions there are. `Bind` also carries the session's push delivery address, which the
  daemon records under the bind's registration. A target carries `Current`
  only when an open holds the session under the snapshot's registration:
  whether it still does, for work that starts later; nil means none, and
  such work does not start (codex.R39). A Loader's sessions report like a
  pull plugin's (reports, end evidence and names fenced by the waiter,
  roster.R5), and its delivery stays what its `Kind` says. Tests:
  `TestLoadShowsBeforeItsThreadAndBindsAtFirstCall`,
  `TestTheCodexRelayIsTheThreadsLoad`.
- harness.R17: A `HookObserver` binder observes its session's own hooks
  (`HookEvent`: the event, the turn and the fields its entry passes) after
  any handoff the call made (mcp.R61); a binder without it sees none. Test:
  `TestHooksGiveTheThreadsState`.
- harness.R18: `CheckProcess` compares a pid with a start time
  (`ProcessStart`, the text of `LC_ALL=C TZ=UTC ps -o lstart=`, trimmed,
  string-equal, never parsed). On macOS it reads the kernel's process table
  in this process, for a status read checks each session's process every few
  seconds; Linux runs ps. Gone needs proof: `kill(pid, 0)` says no such
  process, or a read that succeeded gives another start (a reused pid); any
  failed check (it failed, timed out or gave nothing) is unknown. Claude's session records (claude.R29) and Codex's loads
  (codex.R38) use it. Tests: `TestObserveFromTheLoadsReport`,
  `TestFailedPSIsNoEndEvidence`, `TestProcessStartIsTheTextOfPS`.

- harness.R19: A hosted plugin may delete its harness's sessions itself
  (`SessionDeleter.DeleteSession(ctx, launch, env, id)`), with the
  session's checked launch and the adapter's environment; the host then
  uses it instead of the adapter's ACP `session/delete` (host.R43), and
  only for a session it created (its journal's `session_created` id;
  a recovery only loads that id). Codex implements it with its stable
  app-server request `thread/delete`
  through a short-lived stdio `<path> -c ... app-server` (the profile's
  binary and config, the adapter environment's CODEX_HOME and PATH; never
  the shared app-server), ended before it returns; Codex's "thread not
  found" is a success with the note `NoSuchThread`, any other error keeps
  the session. A plugin whose harness has no delete may remove the
  session's files instead, and then only through `SessionFiles.Remove`
  (R100-R102): Cuejack removes a harness's files in no other way. Tests:
  `TestCodexDeletesThroughItsAppServer`, `TestCodexDeleteOutcomes`,
  `TestSessionFilesRemoveTheSessionAndItsChildren`, `TestMain`.
- harness.R100: `SessionFiles` is a plugin's declaration of its sessions'
  files: `Root` (absolute; it may depend on the launch), `ValidID` (the
  harness's id form, such as `IsUUID`) and `Paths(id)` (paths relative to
  `Root`). `Remove(id, children)` removes the session's files and those of
  the child sessions the plugin found for it (the harness records them as
  the session's own, such as subagent conversations), each path once.
  Before it removes anything it checks all of them: every id has the
  form, every path is local to `Root` (`filepath.IsLocal`, already
  clean); one refusal removes nothing. Removal goes through `os.Root`
  opened at `Root`. `Root` is the harness's own data directory (its
  default or the owner's configuration), so it may be, or lie under, a
  symbolic link the owner chose: the harness itself reads and writes
  through that link, so the files removed there are exactly those the
  harness sees. It is resolved once, when it is opened; below it every
  path stays confined, with no link followed (R101). Tests:
  `TestSessionFilesRefusals`,
  `TestSessionFilesRemoveTheSessionAndItsChildren`,
  `TestSessionFilesUnderALinkedRoot`.
- harness.R101: Only regular files and directories are removed: a path,
  each directory on the way to it and every entry of a directory's tree
  must be one of these, never a symbolic link (inside or out of `Root`), a
  pipe or another kind; else nothing is removed. Tests:
  `TestSessionFilesRefusals`, `TestSessionFilesUnderALinkedRoot`
  (symlinked directory on the way, symlink as the path, symlink inside
  the tree, named pipe).
- harness.R102: A path that does not exist is not an error once one of
  the session's own files is there (harness.R106). An error after the
  check may leave part removed; the next try removes the rest. Test:
  `TestSessionFilesRemoveTheSessionAndItsChildren`.
- harness.R106: A delete that finds none of the session's own files
  (Root missing too) fails with `ErrNoSessionFiles` and removes nothing,
  children included, so the host records the session kept with that
  error, never deleted (the owner 2026-11-19: a delete in the wrong place
  must not look done). One that finds some removes what is there and its
  note names each path that was not there, the session's and the
  children's in order, at most 8 names and "and N more"; a path the
  plugin marks `Optional` (SQLite's `-wal`, `-shm`) is never named.
  Tests: `TestSessionFilesPartialEvidence`,
  `TestSessionFilesRemoveTheSessionAndItsChildren`,
  `TestAGYPurgeSizeMatchesKeptParent`,
  `TestAutomaticDeleteStoppedKeepsTheFiles`, `TestSessionFilesBytes`.
- harness.R103: `SessionSizer.SessionBytes(launch, getenv, ids)` gets the
  sessions' launch with their adapter environment, so a plugin's files
  root may depend on either; the purge list groups sessions by their
  recorded profile for it (executor.R56). `SessionFiles.Size(id, children)` sums
  the regular files `Remove` would remove, from the same checked paths and
  the same rule (one plan for both): a session with a refused path or
  none of its own files has no size, its children's files included, as
  `Remove` keeps them (harness.R106). Tests:
  `TestSessionFilesBytes`, `TestPurgeSizesWithEachSessionsProfile`,
  `TestAGYPurgeSizeMatchesKeptParent`.

- harness.R31: A session out of Cuejack's reach (decision "2026-10-30 —
  Read from the harness's record; control only where it allows"). A push
  plugin's `Open` or `Ready` error wraps `ErrOutOfReach` when the session
  runs where Cuejack can neither start nor stop its turns (Codex's own
  process, codex.R8); the error's text stays the plugin's full diagnostic
  for agents. Its conversation is still read from the harness's own record
  (harness.R10), with `ConversationPage.Queue`: the plugin's short owner
  words (`note`, `pending`, `detail`). A plugin whose harness queues user
  input implements `InputQueuer`: the core gives it the owner's input for
  such a session (inputs.R3), after the claim, once; nil is queued
  (`delivered`), `ErrRejected` proven not queued, anything else unknown.
  There is no stop: the core refuses one in one short line (inputs.R7).
  Tests: `TestOwnerInputToASessionOutOfReach`,
  `TestOwnerInputQueuesIntoAnEmbeddedThread`,
  `TestSessionConversationFromItsSource`.

## Code map

- `internal/harness/load.go`
- `internal/harness/process.go`
- `internal/harness/session_files.go` (`SessionFiles`, `IsUUID`)
- `internal/harness/attached.go` (`ErrOutOfReach`, `InputQueuer`), `conversation.go` (`InputQueue`)
