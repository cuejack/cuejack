# Federation: remote sessions

## Purpose

Remote agents: `agents` lists and reads the sessions of
paired machines as it does this machine's, under qualified handles, and a
handle or name resolves over every machine. Here this machine (A) paired
with machine b (B), whose grant to A has the `view` scope. Identity and
admission are in federation.md; the owner's view of B, whose snapshot
the listing reads, in federation-controls.md (federation.R22).

## Rules

- federation.R25: Remote sessions in `agents`. A remote session is
  `<its handle>@<machine name>` (`machine` set); pairing names and
  handles have no `@`, so qualified handles are unique. `agents(scope:
  all)` lists, after this machine's agents, the sessions (attached and
  joined, never executors) of every active pairing whose grant has
  `view`, with no root filter, at most 500 (a cut is named in
  `notCovered`), from that machine's last view snapshot (status.R3
  lines): handle, name with `nameSource` (the qualified handle when it
  has none), status, `why`, kind, harness, surface, cwd and
  `lastActive`, each one bounded line. A handle that is not one token of
  at most 128 bytes without `@` is left out. A view unreachable or older
  than 30 s shows its sessions `unverifiable`: "Machine b is unreachable
  since T. It may still run." (T: the first failed read, else the last
  answer). A row marked `holding` (kept only for its live task,
  status.R42) is left out, so it resolves nothing either (R26). A
  machine with `view` and no snapshot yet is named in
  `notCovered`. The `repository` and `machine` scopes add "N sessions on
  paired machines; scope all lists them." when N is not 0. A machine
  without `view` is not listed or counted; a remote MCP grant's
  conversation (remote.md) sees no other machine. In quarantine
  (federation.R4) this machine's agents see no remote session: the
  listing has none and says why in `notCovered`, a qualified handle is
  `unavailable`, and nothing resolves or is read; the owner's views go on.
  Tests: `TestRemoteAgentsStale`, `TestLinkAgentsNeedTheScope`,
  `TestFederationRemoteAgents`, `TestRemoteSessionsInQuarantine`,
  `TestFederationQuarantineHidesRemoteSessions`,
  `TestRemoteHoldingRowIsNoTarget`.
- federation.R26: Resolution (`agents(agent)`, and the `to` of `send`
  and `delegate`, messages.R2) covers this machine's agents (as each call
  reads them: `agent` by handle anywhere or by name in its scope, `to`
  among those that have not ended) and every session R25 would list, also
  past the cut of 500. A qualified handle is a one-token handle without
  `@`, then `@` and a pairing name, split at the last `@`
  (`qualifiedHandle`, wherever a string is classified); any other string
  with `@` ("API @ v2") is a local handle or name. NAME@MACHINE names the
  session of that machine with the unique name (one with spaces, once no
  session has the whole string as its name); a name that two of its
  sessions have is a `conflict` that lists both. What has the form of a handle
  (`task.IsHandle`) is a handle only, here and on a paired machine: a gone
  one never reaches an agent that has it as its name. An unknown machine or
  session is `not_found`, which says that a handle can change and a name
  works too, or, for the form of a handle, that it is read as a handle only
  and to take the current one from `agents`; a
  machine without `view` `permission_denied` "Machine b does not share
  its sessions.", one with no snapshot yet `unavailable`. A bare handle
  or name that matches exactly one agent anywhere resolves to it; none is
  `not_found`; more is `conflict` listing each handle with its cwd, a
  remote one qualified with its machine ("h@b (machine b, cwd /x)"), so a
  local name never shadows a remote one. `send` to a remote session
  crosses machines (federation.R29); `delegate` to one gives it a peer
  task (federation.R32).
  Tests: `TestResolveAcrossMachines`, `TestLinkAgentsNeedTheScope`,
  `TestResolveBeyondTheListingCap`, `TestLocalNameWithAt`,
  `TestFederationRemoteAgents`.
- federation.R27: Reading a remote session. B's `GET agent?handle=`,
  behind admission (federation.R7) and allowed in quarantine (a read),
  needs the grant's `view` (else `permission_denied`); an executor or an
  unknown handle is `not_found`. B reads it as roster.R8 with the link as
  the caller, so task ids show only for the tasks that link holds, within
  2.5 s from the route's entry, its ledger reads included (a pull
  session's report wait 1 s, live reads by 2.2 s). The detail is bounded
  (`boundAgent`) on B before it answers and again on A after it reads: at
  most 20 activity lines (prompt, the newest steps, text) and 20 open
  tasks with ids (the rest counted by state), each line one line of at
  most 256 bytes, no journal lines or workspace. B refuses an answer
  above 64 KiB (`unavailable`) and A's client does not decode one. A
  reads within 3 s (health included), qualifies the handle and sets
  `reachable: true`; a refusal of `view` or of the handle is answered as
  such, and any other failure gives the snapshot line with `reachable:
  false`. A checks its authority (this machine outside quarantine, the
  pairing active with view and the same machine id) before the read and
  again after it, before any answer; a pairing removed or revoked during
  the read is `permission_denied` and gives neither the detail nor the
  line.
  Tests: `TestRemoteAgentReadBounded`,
  `TestLinkAgentsNeedTheScope`, `TestFederationRemoteAgents`,
  `TestLinkAgentDeadlineFromEntry`, `TestFederationRemoteReadAfterRemove`.
  The healthy remote-session fixture runs a synthetic Mod that answers
  report requests, so successful reads do not first consume the report
  timeout.

## Code map

- `internal/service/sessions.go`: the remote listing, `resolve` and
  `choose`, A's live read and B's `LinkAgent`, `boundAgent`.
- `internal/service/agents.go` (`Agents`, `Agent`) and
  `internal/service/peers.go` (`recipient`) call them;
  `internal/service/views.go` holds the snapshots (`snaps`).
- `internal/federation/wire.go`, `client.go`: the route and its bounds;
  `internal/local/federation.go` routes it.
