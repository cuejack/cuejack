# Relay: the Cloudflare relay

## Purpose

The relay service (decision "2026-10-19 — Relay design"). `relay/` is a
Cloudflare Worker and its Durable Objects (one per room, one per Mac ingress,
one per client address)
that speak the relay service protocol of the local relay
(`internal/relay/devrelay`, relay.R10): a host and a player
cannot tell them apart. It is TypeScript, outside the Go packages;
its tools are development tools (decision "2026-10-19 — The Cloudflare
relay's development tools"). Nothing in the repository deploys it; the
deploy guide is `relay/README.md`. Part of the relay module.

The rooms' admission and limits are in relay-rooms.md, the ingress's in
relay-ingress.md.

## Rules

- relay.R31: Admission in the Worker, before any Durable Object is looked
  up: a room's path (relay.R61), then the ingress's paths (relay.R71,
  relay.R72); any other path is 404 `unknown path`. Nothing is registered at
  the relay, and it has no secret and no configuration. Tests
  (relay/test/rooms.test.ts): "serves rooms and the ingress only",
  "refuses with a status and a reason".
- relay.R35: Forwarding, as relay.R10. A frame is one binary message of at
  most 65,536 bytes: a text message closes the socket with 1003, a larger
  one with 1009, a frame shorter than the 18-byte header or of another
  version with 1008. A player's first frame must be a client hello whose
  channel id is not bound on the host socket; it binds the player socket,
  and every later frame must be data of that id, else 1008. The host's
  hello, reject and data frames go to the player socket bound to their id;
  with none, and for any other kind, they are dropped. The host's `end`
  closes that player socket (1000). A bound player socket that ends, for
  any reason, sends `end` once to its host socket while that is live.
  Tests: "routes frames by channel id", "checks every frame", "refuses the
  host's bad frames".
- relay.R36: Hibernation. Sockets are accepted with `acceptWebSocket`
  only, and all routing state is in their tags (`mac`, `of:<host socket
  id>`) and attachments (role, host socket id, live, bound channel id,
  done, frame budget): at most a few dozen bytes per socket. `Room` has no
  fields, so an object woken from hibernation routes as before. Test:
  "routes after hibernation" (`evictDurableObject`).
- relay.R37: Cost guards (research "Cost guards"). A `Room` opens no
  outbound connection, makes no fetch, retries nothing and stores no key;
  each event forwards at most the one frame it got and returns (its age
  alarm and its call to `Address` are relay.R66, the ingress's relay.R77).
  The classes are SQLite-backed only because Workers Free requires it.
  Observability is off and the relay logs nothing. A bad secret stops in the
  Worker (relay.R61). Workers Free quota exhaustion makes Cloudflare
  refuse requests; no relay code buys more. The main module exports only
  the handler and the classes (workerd refuses other exports). Tests:
  "forwards between the host and its players, and closes them when the host
  leaves" (no field, no stored key), "exports only the handler and the object
  classes".
- relay.R38: The send backlog (decision "2026-10-19 — Relay send
  backlog"). A Worker cannot hold a frame back for a slow reader as
  devrelay does (relay.R10): `send` queues it in the runtime and
  returns, and the relay keeps no byte count of its own and no credit
  protocol. What bounds the backlog is each socket's frame budget
  (relay.R63), the channel's limits (at most 4 calls open, one unacked event
  per stream, messages of at most 1 MiB, rc.R56, rc.R59), the end of a
  stranger's channel at the host's reject, and the Durable Object's memory
  limit, whose reset drops the room's sockets (fail closed, no billing). A
  stranger or a paired device can only deny relay service (Durable Objects
  may share an isolate's 128 MB and the account's Free quota). Test (a
  behaviour, not a bound): `TestCloudflareWorkerSlowReader`, a player's 151
  full-size frames queued while the host reads nothing, then drained.
- relay.R39: Conformance. A room's keeper (`connector.KeepRoom`) and a
  synthetic device run against
  `wrangler dev` on a free loopback port, with HOME and the persistence
  directory in temporary state: handshake, request,
  a 512 KiB answer in full-size frames, a busy third channel, a slot that
  a device's end frees, an unknown key, and replacement by another host
  socket and the keeper's redial. Raw TCP peers check the
  cap with sockets that never answer Close (relay.R62) and the backlog
  toward a host that does not read (relay.R38). It needs no network
  (checked under a macOS sandbox that denies all but loopback). It skips
  unless `CUEJACK_RELAY_WORKER_DIR` names `relay/`, which `make
  relay-test` sets. Tests: `TestCloudflareWorker`,
  `TestCloudflareWorkerClosingCap`, `TestCloudflareWorkerSlowReader`.
- relay.R40: Nothing runs against Cloudflare from the repository. `make
  relay-test` (type check, the Worker tests, the `TestCloudflareWorker`
  tests) uses
  only local runtimes; deployment, login and the account's plan check are
  the owner's steps in `relay/README.md`. Untested (a process rule).

## Code map

- `relay/src/index.ts`: the Worker (relay.R31) and the `Room` Durable Object
  (relay.R35 to relay.R37).
- `relay/src/protocol.ts`: the frame header, the `end` frame and the limits.
- `relay/wrangler.jsonc`: the Worker's configuration (bindings, SQLite
  class migrations `v1` to `v3`; `v4` deletes the class of the registered
  routes; observability off, no preview URLs).
- `relay/test/rooms.test.ts`: the Worker tests in the Workers runtime.
- `internal/relay/connector/cloudflare_test.go`: relay.R39.
