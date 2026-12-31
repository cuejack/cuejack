# Agent roster: join and leave

## Purpose

The join mode: `join`, the bound connection and `leave`. Part of the roster module; its purpose, other rules and code map are in roster.md.

## Rules

- roster.R11: `join(name?, cwd?, key?, handle?)` is served only in the
  join mode (mcp.R6). The MCP server, never the model, gives the client
  and surface from the initialize clientInfo (a name a plugin recognises
  is named by it, harness.R5, such as `claude-ai`; names with "desktop"
  are `desktop`, all others `generic`; the mapping is unverified) and the
  connection, the random instance id of the `cuejack mcp` relay process
  (roster.R14). The entry is kind `joined`, handle
  `<client>-<surface>-<6 hex>`, native key `<connection>/<key>` (a fresh
  key without one), originator `joined:<handle>`, which no plugin owns, so
  nothing pushes to it or observes it. With a key, join is idempotent per
  (connection, key) (a remote join: per grant and key, whatever its
  clientInfo, remote.R5): a repeat says `deduplicated`, one with another
  name or cwd is `conflict`; without one, every call makes a new handle
  (an orphan from a lost reply carries no traffic). The name is display
  only. The cwd (no `workspace` alias) is an existing directory, or else
  the client's first local root (`roots/list`, 3 s) when it declares
  roots; a desktop client with neither is `invalid_argument`, a generic
  one joins with no place and is listed at machine scope only. The result
  names the `repository` key of the directory (roster.R4). A modern call
  (mcp.R18) takes the client and surface from its `_meta` clientInfo and
  never sends `roots/list`; the same rules then place it. Tests:
  `TestModernJoinHasNoRoots`, `TestJoinedConversationsStaySeparate`,
  `TestJoinTakesTheCwdFromRoots`, `TestClientIdentity`.
- roster.R12: The connection that joined or last rebound a handle is its
  connection generation (`generation`). Every call binds by checking that
  the handle joined, has not left and that its generation is the calling
  connection. The call carries that binding to the service
  (`service.WithJoined`), and every ledger transaction of the operation
  checks it again before it writes; a long poll (`notices`, a task wait)
  checks it at every re-read. So nothing commits after a `leave` or a
  rebind, and a poll that lost the handle stops with `conflict`.
  `join(handle=)` alone (same-user trust) moves the generation
  to a new connection after a reconnect, only for a caller of the
  handle's own grant (a local caller for a local handle; remote.R5), and
  the older connection's calls are then `conflict`. A closed connection
  changes nothing: the handle stays `active`. A joined handle has no
  trusted idle signal, so while it is active its status is `unverifiable` (an
  app grant's: `connected`, roster.R5) and its delivery `pull`; `notices` with
  its handle returns what waits whatever the status. A send to it with `steer`
  or `interrupt` is stored as requested (so a retry matches, messages.R4) and delivered as `queue`;
  the receipt's `delivery` says `queue` and `deliveryNote` says why.
  Tests: `TestJoinedHandleReadsByPullAcrossReconnects`,
  `TestJoinedBindingHoldsInsideTheOperation`.
- roster.R14: Behind a relay (mcp-relay.md) the connection generation is
  the relay's instance id, which the relay keeps for its process's life,
  across daemon restarts and reconnects: a restart does not fence a live
  relay's handles. A new relay process has a new id and takes a handle
  over only with `join(handle=)`; the relay never calls join itself, so an
  older relay that reconnects does not take the handle back, and its write
  and long poll stay fenced (`conflict`). Leave stays final. The relay
  chooses its id: a same-user process can present another relay's id, as
  it can a handle; the id is routing metadata, never authority. Test:
  `TestRelayKeepsItsJoinedGenerationAcrossRestarts`.
- roster.R13: `leave(handle)` from the bound connection marks the handle
  `left` and, in the same transaction, makes the messages it did not read
  (`queued`) `undeliverable`, with one notice to each sender (messages.R8).
  Leaving again returns the handle as it is. A call with a left handle,
  including `join(handle=)`, is `conflict` saying it left and to join
  again; a send to it is refused (messages.R5); it lists as `gone` ("It
  left."). Test: `TestLeaveEndsTheHandle`.
- roster.R36: A joined handle can be a schedule's session target
  (schedule.R17): it is pull-only, so a run's message waits until its
  model calls `notices` and does not wake it. `schedule create` and `edit`
  warn of this, and the schedule views say "pull: ... it is not woken".
  Its handle, not its name, is stored. Tests: `TestCreateScheduleChecks`,
  `TestHeartbeatToJoinedClientWaitsForPull`.

## Code map

`internal/service/joined.go`.
