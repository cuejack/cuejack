# MCP: era reports

## Purpose

How the originator server records which MCP era, protocol and client each
originator's calls use, for the owner's diagnostics. Part of the mcp module;
its purpose, other rules and code map are in mcp.md, and the originator
server in mcp-originator.md.

## Rules

- mcp.R21: The MCP era is observable. Each request's `Session` knows its era
  (legacy: the `initialize` session with the version it settled; modern:
  the request's own `_meta`) and the client's self-reported name and
  version. After each bound call the server reports `{era, protocol,
  client, calledAt}` for the originator (service.RecordMCP) in the
  background: the call never waits, reports go one at a time in call order
  with only the latest pending one per originator (at most 64 originators,
  the oldest dropped), and a failed report is dropped; the next call
  reports again. When the server returns, the report in flight is
  cancelled, pending ones are dropped and none starts after it. A report
  keeps only its call's joined binding and the call's start time, taken
  before binding. That time, never report arrival time, fences
  forgotten-session revival (roster.R18). Undated legacy reports remain
  diagnostics only. The daemon keeps, per originator, the era, protocol,
  client and time of its last report, in memory only: the latest report
  wins, and a daemon restart clears it until the next call. A joined
  caller's report holds only on its current connection, as every joined
  call (roster.R12): after a rebind the old connection's report is
  `conflict` and changes nothing. Accepted gap: an old connection's report
  that passed the fence just before a rebind can publish once, until the
  next call; it has no authority and no task effect. Only the owner's views
  carry it (`mcp` on `agent list --json` and `agent show`, an MCP column in
  `agent list`); an agent's do not. The server also writes one stderr line
  per era and client it sees (`cuejack mcp: modern era, protocol
  2026-07-28, client NAME VERSION`): the legacy handshake, and each modern
  client's first request, once per process (mcp.R116). Tests: `TestEraIsRecorded`,
  `TestPreForgetQueuedEraDoesNotRevive`,
  `TestEraFollowsTheJoinedFence`, `TestEraReporterEndsWithTheServer`,
  `TestAgentShowsTheMCPEra`.

## Code map

`internal/mcp/originator.go` (owned by mcp-originator.md): `eras` and its
reporter; `internal/mcp/server.go` (owned by mcp.md): `Session` and the
stderr line per era and client.
