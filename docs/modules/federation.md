# Federation: identity, pairing and admission

## Purpose

The base of federation (decisions "Federation: declared restore and the start
gate" and "2026-11-03 — Federation over the relay only"): each
machine's identity, its keys, pairing by a one-time code, admission
before any handler, and the declared restore with its quarantine. The
transport (the federation room at the relay, the channel and its
carrier, the switch from TLS) is in federation-transport.md. Machine A
pairs with machine B and may call B; B owns its grants. Forwards, `delegate`,
receipts and references are in federation-requests.md, notices and reports in
federation-notices.md, controls and the owner's view of another machine in
federation-controls.md, two-way pairing in federation-pairing.md, remote
sessions in federation-agents.md, messages across machines in
federation-messages.md, peer tasks across machines in federation-tasks.md,
files between the machines in federation-files.md.

The start gate and the declared restore (federation.R3, R4, R62) are
federation-restore.md.

## Rules

- federation.R1: A new ledger mints, once, the machine id (`mch_` and
  128 random bits) and the history epoch (`hep_`); only a declared restore
  (R4) mints a new epoch. Each daemon start mints a runtime id (`run_`), in
  memory. `health`, the one authenticated read that gives the runtime id,
  answers the API version, machine id, epoch, runtime id and whether the
  ledger is in quarantine. Test: `TestFederationSourceAdmission`.
- federation.R2: Keys are X25519 static keys in the files of relay.R1
  (32 raw bytes, 0600 in a 0700 directory), never in the ledger. B's key
  is its Mac key, `<state>/relay/mac.key`, the key phones pin; pairing
  never rotates it. Federation makes it at its first use (an invitation
  or a pairing), when the ledger recorded none, and records its
  fingerprint (federation.R36). A recorded key that is missing,
  malformed, shared (not 0600) or another stops the daemon's start, which
  checks it before anything else can make a Mac key; never a new identity. A's key is per pairing,
  `<state>/machines/<pairing id>/key` (federation.R39). A trusts B only
  if the Noise handshake completes with B's key from the code (the pin);
  A's transport uses no proxy and follows no redirect. Tests:
  `TestFederationKeyIsNeverRemade`, `TestFederationSourceAdmission`,
  `TestFederationClientRefusesRedirects`.
- federation.R5: Invitations and `pair` on B. `cuejack machine invite
  --name NAME [--project DIR...] [--no-view]` (at most 16 projects; none
  is a view-only grant, none with `--no-view` is refused: it grants
  nothing) first has the room open at the relay (`hostedRoom.Open`, 8 s, the
  path of a device's code): when that fails there is no invitation, and the
  error says that the relay does not answer or how it refused. Then it prints a
  code once: `cjm2.`
  and base64url JSON of B's machine id, suggested name, relay URL,
  federation room id, Mac key (federation.R39), the secret (`cjs_` and 256
  random bits) and the scopes (canonical project roots, `view` on by
  default and shown on its own line). B keeps only the secret's SHA-256,
  for 10 minutes judged on B's clock. `pair` in one transaction checks
  the invitation, creates a grant of kind `machine` bound to A's machine
  id, pairing id and the fingerprint of the channel's key with the scopes,
  and marks the invitation used by them. The body's fingerprint must
  equal the channel key's and its target machine id B's. A repeat with
  the same pairing id, machine id and key returns the same grant, after
  use or expiry too, while it is not revoked. An unknown secret is 401
  without a reason; ten such within a minute make `pair` 429 for the rest
  of the minute. A correct secret gets its reason: `expired`, `revoked`,
  or `conflict` (another pairing or key used it, or the key has a grant).
  B keeps a used invitation while its grant exists, an unused one a day
  past its expiry. A back invitation (federation.R23) has no expiry and
  pairs only the machine it is bound to.
  Tests: `TestInviteNeedsTheRelay`, `TestPairOnBClock`,
  `TestFederationPairRecovery`, `TestFederationPairLimit`, `TestMachineCommands`.
- federation.R6: Pairing on A. `cuejack machine add CODE [--name NAME]`
  shows the code's machine, relay and scopes and sends nothing without
  `--yes`. An add of a code that has a pairing is a repeat: one in
  progress is tried again, any other returned as it is, before any key is
  written. An add at the same moment is a repeat too: the transaction that
  commits the pairing looks for the code before the machine and name checks, and
  the unused key is deleted (a failure is logged; the next start tries again). A new pairing
  writes a new key of the pairing (federation.R39) and the code to `<state>/machines/<pairing id>/`
  (synced, before the ledger), commits the pairing `pairing`, then calls
  `pair`. An answer commits it `active` with the grant, B's epoch (the
  accepted one) and scopes, or `failed` with the reason (`refused` for a
  401), and deletes the stored code. A machine id other than the code's
  is no answer. No answer leaves it `pairing` with the error. Before any
  call, the key file's fingerprint must be the one the pairing recorded;
  another key is refused (`conflict`), and the pairing and its code stay.
  At each start, before the owner socket serves (so never during an add),
  a credential directory without a pairing, or of a removed one, is
  deleted unused; then the pairing loop (federation.R23) calls again with
  its stored code, in the background, for each pairing still `pairing`,
  from each start and with a backoff while it gets no answer. One machine,
  one pairing: a machine id that another pairing in progress or active
  holds is refused (`conflict`, also for a pairing back, R23) with nothing
  sent, so the code stays good; the message names the pairing to remove. A
  pairing that failed, was revoked or was removed holds no machine. So a
  half-finished one ends by the other machine's refusal (an expired code) or
  by `machine remove`. A ledger that already held two keeps both, counted
  as two machines, until the owner removes one. Names are
  unique among pairings that were not removed. `machine remove` commits
  `removed`, then deletes the credential (federation.R24 revokes its
  grant too).
  Tests: `TestFederationPairRecovery`,
  `TestFederationPairChecksMachineID`, `TestMachinePairings`,
  `TestOneMachineOnePairing`, `TestAddMachineRepeatsItsCode`,
  `TestOverlappingAddsOfOneCode`, `TestRepeatedAddNeedsNoCredential`,
  `TestPairAgainAfterRemoval`,
  `TestFederationCleanupBeforeServing`,
  `TestFederationPendingPairingReplacedKey`.
- federation.R7: Admission, before any handler and on every request of
  a kept channel: the fingerprint of the key that Noise authenticated
  for the channel (federation.R36) must belong to an active `machine` grant (else 401, no reason); the source machine id
  header must be that grant's (403: a label is never authority); the
  target machine id header must be B's (409); every route but `health`
  needs B's runtime id (409); a change needs B's history epoch (409) and
  is refused in quarantine (503). A route past admission that does not
  exist is 404. Revocation (`cuejack machine revoke GRANT|NAME`, by id or
  the one active grant of that name) refuses the next request, on an open
  channel too. Later tasks check the epoch again in the transaction of
  their effect; the runtime id is not part of any receipt. Tests:
  `TestFederationSourceAdmission`,
  `TestFederationRestoreQuarantineAndLimit`,
  `TestFederationDirectGrantOnly`.
- federation.R8: Bounds of B's federation API (on the room's channels,
  federation.R38): any `Origin` is 403, bodies are at most 1 MiB, at most
  64 requests run at once (one more is 503), each holding its slot until
  its answer starts (status or first byte), so a caller that decoded an
  answer may call again at once; and only `POST pair`, `GET
  health` and the routes of federation-requests.md,
  federation-controls.md, federation-pairing.md, federation-agents.md,
  federation-messages.md and owner-sync.md exist. `Host` is not checked:
  identity is the channel's key. The server's HTTP/2 receive window is
  256 KiB per connection and per stream, half the room channel's inbound
  bound (relay.R57), so a slow read never ends a channel as overloaded.
  A stop closes at once the channels that sent no request yet
  (federation.R17). Same-account caveat: A's credential
  is a 0600 file any unsandboxed process of A's account can use with the
  grant's authority. Tests: `TestFederationSourceAdmission`,
  `TestMachineCommands`, `TestFederationStopClosesFreshConnections`,
  `TestFederationServerStopClosesFreshConnectionsWithALiveContext`,
  `TestFederationSlotFreeBeforeAnswer`,
  `TestCallBoundBelowStreamLimits`, `TestFederationServerBounds`.
- federation.R9: Owner only: `machine invite|add|list|revoke|remove|release|display-name|use-mine|dismiss`
  (`/v1/machines...` on the owner socket); the agent socket answers
  `permission_denied`. `machine list` shows this machine's id, display
  name (local.R42), epoch, Mac key fingerprint (once made) and quarantine, the grants it
  gave (name, A's machine id, scopes, last use) and the machines it
  paired with (display name, relay, state, reason, last error, direction,
  federation.R23); never a secret or key. The last error is that of the
  last failed call; the next call that reaches the machine (its health
  answers) clears it, so it never outlives a link that works again. It
  clears only the error that call read before it went, fenced by the row's
  `updated_at` with the text: an error another call records meanwhile,
  even with the same text, stays. The newest call wins: every call to the
  machine, a pairing call too, records its outcome on one path
  (machineOutcome), and a failure is recorded only when no call that
  started after it has reached the machine (the daemon keeps, in memory,
  when the newest such call started) and only while the pairing is in the
  state the call read before it went. A call that started before a success
  or a newer activation and ends after it leaves no error. `admin restore`
  works on the state directory without the daemon. Tests:
  `TestMachineCommands`, `TestAgentSocketRejectsOwnerOnlyOperations`,
  `TestFederationPairRecovery`,
  `TestMachineListClearsTheErrorAfterASuccess`,
  `TestMachineListKeepsANewerSameError`,
  `TestMachineReachedKeepsANewerError`,
  `TestLinkErrorOlderThanASuccessIsNotRecorded`,
  `TestPairErrorCannotOverwriteANewerLinkSuccess`.
- federation.R10: Room for a later entity: B's side needs only the caller's
  key, its machine id and pairing id; B never
  calls back. A grant has a kind (`app` for the remote MCP endpoint,
  `machine` now) and one credential hash, so a later kind needs no new
  model. Machine names and pairing ids are one namespace. Not here yet:
  pruning. Untested: no code.

## Code map

- `internal/federation/wire.go`: routes, headers, wire types, the code,
  key fingerprints.
- `internal/federation/client.go`: A's client, the room's dial and the
  kept transport.
- `internal/local/federation.go`: start gate, the Mac key, the room's
  keeper and listener, the server and its admission handler, `Restore`
  and `DeclareRestore`.
- `internal/service/machines.go`: owner operations, `Pair`, `Admit`, A's
  pairing and its recovery.
- `internal/task/federation.go`: identity, start count, restore marker,
  key record. `internal/task/machines.go`: invitations, pairing, machine
  grants, A's pairings. `internal/task/grants.go` (remote.md) holds the
  grant kind.
- `internal/cli/machine.go`: `machine` and `admin restore`.
