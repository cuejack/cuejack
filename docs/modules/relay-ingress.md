# Relay: the ingress

## Purpose

The relay's way in for cloud agents (decision "2026-10-29 — Cloud agents use
Cuejack fully"). The ingress is an open service of the relay, as
table rooms are: a public HTTPS route `/o/{id}/…` that
forwards each request to one Mac's ingress socket and returns the Mac's
answer. The Mac proves its id by a secret: nothing is registered and there is no
setup per owner. The relay carries the transport only. It reads and writes
these frames in plaintext (there is no end-to-end channel), keeps nothing
beyond the rooms' address rows, and logs nothing. Both relays serve it the
same way: the Cloudflare Worker (`relay/`, the `Ingress` Durable Object)
and devrelay. The daemon side (the setting, the handler, the public URL)
is remote.R9 to remote.R11. OAuth is remote-oauth.md.

The limits and the cost (relay.R75, R77) are relay-ingress-limits.md.

## Rules

- relay.R71: Admission of the Mac's socket. `GET /v1/ingress/{id}`, where
  `{id}` is 64 lower-case hex. In order: a method other than GET is 405, a
  request without a WebSocket upgrade is 426, a request whose
  `Authorization: Bearer` value is not a 43-character base64url secret
  whose SHA-256 (hex) is the id is 401 `ingress secret refused` (constant
  time, the room host's check, relay.R61), and an address over its limits
  is 429. The socket takes one of its address's open rooms (relay.R64)
  until it stops being live. A second socket replaces the first (1008
  `replaced`), which fails the first one's requests. A socket lives at
  most 24 hours: the object's alarm (devrelay: a timer) closes it with
  1000 `socket age limit`, and the Mac opens it again. The Mac's secret is
  a room's secret (`RoomSecret`, relay.R85) of a label of its own, so the id
  never changes for a Mac key (`TestIngressID`); the public URL also has the
  relay setting's host and path, so a client needs the new one after that
  setting changes. Tests: "admits a Mac's socket only with its secret",
  "closes the Mac's socket at its age by its alarm"; `TestIngressAdmission`,
  `TestIngressSocketAge`, `TestIngressRefusedSecret`, `TestIngressFrames`.
- relay.R72: Public paths. Every method is forwarded. `/o/{id}` and
  `/o/{id}/rest` give the Mac `/` and `/rest`. The well-known forms that
  RFC 9728 and RFC 8414 build for a resource or an issuer under the
  prefix, `/.well-known/{name}/o/{id}/rest` with `{name}` one of
  `oauth-protected-resource`, `oauth-authorization-server`,
  `openid-configuration`, give `/.well-known/{name}/rest`. The query
  string follows the path. Any other path is not the ingress's. While
  the id has no live socket, a request is 503 `the computer is not
  connected`. Both relays read
  `internal/relay/testdata/ingress-paths.json`. Tests: "uses the limits,
  paths and header fields devrelay uses", "refuses with 503 while the Mac
  is away"; `TestIngressPaths`, `TestIngressMacAway`.
- relay.R73: Frames. An ingress frame is kind `KindHTTP` (0x81): the
  18-byte header, whose channel id is the request id (16 random bytes the
  relay picks per request), then one op byte and its payload: head (1,
  JSON), body (2, 1 to 65,517 bytes), end (3, empty), reset (4, empty).
  Any other op or payload size is malformed. A request is the relay's
  head `{"method", "host", "path", "headers": [[name, value]…]}`, its
  body fragments and end. Its answer is the Mac's head `{"status",
  "headers"}` (status 200 to 599), its body and end. Reset abandons the
  request from either side: the client left or a timeout passed (relay to
  Mac), or the Mac failed it (Mac to relay). On the Mac's socket a frame
  of another kind or a malformed one closes the socket (1008 `bad ingress
  frame`), a frame of no request in flight is dropped, a frame out of
  order (a body or end before the head, a second head) fails that request
  and resets it at the Mac, and the frame budget is a room host's
  (relay.R63). A reset before the head is 502 `the computer failed the
  request`; after the head the client's answer is cut. A Mac socket that
  ends fails its requests with 502 `the computer's connection ended`. Tests:
  "forwards a request and its answer", "carries bodies over one frame in
  fragments", "streams an answer while it is open", "fails a request the
  Mac resets or leaves, or does not answer in time";
  `TestIngressForwardsRequests`, `TestIngressLargeBodies`,
  `TestIngressStreams`, `TestIngressMacAway`, `TestIngressFrames`.
- relay.R74: Header fields. The Mac gets the request's fields in lower
  case and in name order, with repeats joined by ", ", as the Workers
  runtime gives them. It does not get hop-by-hop fields or those that
  `Connection` names, `host` (the head's own field), `content-length`, or
  `cookie`. It also does not get the relay's own fields: `cf-*`,
  `x-forwarded-*`, `x-real-ip`, `forwarded`, `cdn-loop`, `cuejack-*`. The
  client gets the Mac's fields without hop-by-hop fields, those that
  `Connection` names, `content-length` (the relay streams) and
  `set-cookie`. Every answer gets `Content-Security-Policy: sandbox
  allow-forms allow-scripts`. The relay's origin serves every owner's
  pages, so a page runs in an opaque origin, and no owner sets a cookie
  that another owner's Mac receives. Both relays read
  `internal/relay/testdata/ingress-headers.json`. Tests: "uses the
  limits, paths and header fields devrelay uses", "forwards a request and
  its answer"; `TestIngressHeaders`, `TestIngressForwardsRequests`.
- relay.R76: The Mac's side. `connector.RunIngress` keeps one socket to
  `/v1/ingress/{id}` with the room keeper (`KeepRoom`, relay.R85: its dials,
  backoff, single bounded writer, pings and log lines, named `ingress`). A
  refused secret or a relay that fails is tried again with the room keeper's
  backoff (relay.R85); no restart is needed. The socket carries no device channel: a frame of another
  kind is dropped. The demux never waits on a request. It keeps a
  request's head and body (at most 32 requests and 1 MiB each, else
  reset) until its end, then runs the handler with a context that ends
  on the relay's reset or the socket's end. It answers each reset of the
  relay with a reset, which frees the request's slot (relay.R75). Each `Write` goes out at once
  in fragments (an SSE stream needs no Flush), waiting for the writer's
  room until the write deadline the handler set (`SetWriteDeadline`, as
  `http.ResponseController` sets it; past it the answer fails and is
  reset). A handler that panics or
  writes a status outside 200 to 599 sends a reset. Tests:
  `TestCloudIngress`, `TestIngressForwardsRequests`, `TestIngressStreams`,
  `TestIngressCancelAndTimeouts`, `TestIngressRefusedSecret`.
- relay.R78: Conformance with the Worker. The Go connector runs against
  `wrangler dev` in temporary state, as relay.R39 does, with the scenarios
  of the devrelay tests: a request and its answer through both path
  forms, a 700 KiB echo and the body and head limits, an event stream,
  the Mac away, and the Mac leaving while a request waits. It skips
  unless `make relay-test` sets `CUEJACK_RELAY_WORKER_DIR`. Test:
  `TestCloudflareWorkerIngress`.
- relay.R79: The consent page while the Mac is away. A GET of the path
  the Mac gets as `/authorize` (the consent page, remote.R17), refused
  because the Mac's socket is away (`the computer is not connected`) or ended
  before the answer (`the computer's connection ended`), gets a small page
  instead: 503, `text/html`, `no-store`, `Retry-After: 2`, the sandbox
  policy, the line "Reconnecting to your computer…" and a 2 s meta refresh of
  the same URL. So a consent page whose reload falls in a reconnect gap
  goes on when the socket is back. Every other method, path and refusal
  keeps its plain answer. Both relays send the same page. Tests:
  "answers the consent page with a page that reloads while the Mac is
  away"; `TestIngressConsentAway`, `TestCloudflareWorkerIngress`.

## Code map

- `internal/relay/ingress.go`: `KindHTTP`, the ops, heads, `HTTPFrame`,
  `HeadFrame`, `ParseHTTP`.
- `internal/relay/devrelay/ingress.go`: devrelay's ingress, `IngressPath`,
  `ForwardRequest`, `ForwardResponse`, the limits.
- `internal/relay/connector/ingress.go`: `RunIngress`, `IngressID`, the
  requests in flight; the keeper is `KeepRoom` in `rooms.go`.
- `relay/src/index.ts`: `openHost` (shared with rooms), `ingressRequest`,
  the `Ingress` object, `Address.request`; `relay/src/protocol.ts`: paths, fields,
  frames and limits.
- `relay/test/ingress.test.ts`: the Worker's ingress tests.
- `internal/relay/connector/ingress_test.go`: the end-to-end tests
  through devrelay and `TestCloudflareWorkerIngress`.
