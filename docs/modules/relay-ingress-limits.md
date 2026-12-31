# Relay: the ingress's limits and cost

## Purpose

The bounds of the ingress at both relays (requests per address and per
id, head and body sizes, slots, timeouts, lifetime, answer backlog) and
what the ingress costs on the Cloudflare account. Part of the relay
module; its purpose, other rules and code map are in relay-ingress.md
and relay.md.

## Rules

- relay.R75: Limits (`internal/relay/testdata/ingress-limits.json`, read
  by both test suites). Requests spend token buckets, full at first, so a
  burst can pass beside the refill. The Worker checks first, before the
  object, the client address's bucket (300, refilled at 300 a minute; an IPv6
  address by its /64), else 429 `too many requests from this address`. The
  object then checks, in order: the id's bucket (600, refilled at 600 a minute), else 429
  `too many requests for this computer` (both with `Retry-After: 60`); a live
  socket (relay.R72); an encoded head of at most 16 KiB, else 431
  `request header fields too large`; a stated `Content-Length` of at most
  1 MiB, else 413 `request body too large`; a free slot of the 32 per id,
  else 503 `too many requests in flight` with `Retry-After: 5`. A slot is a
  transport bound: the Mac's end or reset frees it, before the client's body
  ends, so a client that waits for the end never meets its own slot; one that
  acts on a body before its end (an SSE event) can, at the cap only, and gets
  the 503 to retry (accepted). Admission takes the slot before the body is
  read, and the request's lifetime starts there. The body
  is then read within the head timeout (120 s) from the admission, else 408
  `request body too slow`, and its 1 MiB limit holds while it is read (413). A
  read that fails (the client left) is 400 `the request body could not be
  read`. Nothing reaches the Mac before the whole body is read. A request the
  Mac never got has one way out, whatever ended it (a refusal, a timeout, a
  failed read, the socket's end): its slot is freed there. A slot stays taken
  until the Mac's last frame for the request (end or reset) or the end of its
  socket, not only until the client's side ends. The Mac's head must come
  within the head timeout after the request was sent, and its reset within the
  same time after the relay's reset. Else the Mac is stalled: the client gets
  504 `the computer did not answer in time`, the socket closes (the Worker: 1008
  with that reason) and takes with it every frame still queued, and the Mac
  opens it again. The runtime shows no count of the bytes
  the Mac has not read, so the slots are what bounds them: at most 32 requests
  of 1 MiB and a head each. In devrelay every write to the Mac for a request
  has that deadline within the request's life, kept by the
  request's handler, so an answer the Mac sends before the request was written
  does not lift it: a Mac that reads nothing holds no request
  past it, the client gets the 504, and then the socket closes, which ends the
  write. A write that fails otherwise ends the socket and the request (502). A
  reset is written apart, so the client is not kept waiting for it. A request
  lives at most 600 s from its admission; then a stream is cut and reset. The
  relay holds at most 1 MiB of an answer for a client that reads slower than
  the Mac sends; past that, the answer is cut and reset. The buckets are in
  memory (the Worker: in the `Address` and `Ingress` objects' fields, so an
  object evicted when idle starts full). A client that leaves resets its
  request at the Mac, as devrelay shows. Not verified at the Worker: under
  `wrangler dev` the object is not told that a client left, so there the
  lifetime and the backlog bound the client's side. Tests: "bounds the
  requests in flight", "bounds the requests per client address", "bounds
  the requests per ingress id", "fails a request the Mac resets or leaves, or does not
  answer in time", "holds a slot while a body is read, and refuses a
  slow one", "closes a Mac that does not take its requests", "frees the
  slots of uploads whose body read fails", "ends a request at its
  admission and lifetime"; `TestIngressLimits`,
  `TestIngressAbortedUploads`, `TestIngressPerID`,
  `TestIngressCancelAndTimeouts`, `TestIngressBacklog`,
  `TestIngressLimitsMatchTheWorker`, `TestIngressStalledUploads`,
  `TestIngressMacThatDoesNotRead`, `TestIngressResetIsAnswered`,
  `TestIngressLargeBodies`. Tests: `TestCloudflareWorkerIngress`,
  `TestIngressEarlyAnswerKeepsWriteBound`.
- relay.R77: Cost. The `Ingress` object stores nothing but its age alarm
  (one per socket open), opens no outbound socket and makes no fetch. Its
  requests in flight are in memory only. It forwards the frames of
  requests it holds, and it calls its address's `Address` once when the
  socket ends. A request costs a Worker request, an `Address` call and an
  `Ingress` call. A request in flight keeps the object awake (Durable
  Object duration), up to 600 s per request. A standing event stream
  costs about 0.125 GB-s each second, near the Free plan's daily 13,000
  GB-s if one is open all day. Other owners' ingress traffic uses the owner's
  Cloudflare account; on Workers Free a used-up quota refuses requests (fail
  closed, no billing). The deploy needs the `v3` migration (`Ingress`) and the
  owner's go (relay.R40). Test: "fails a request the Mac resets or leaves, or
  does not answer in time" (it routes after hibernation from the attachment
  alone).

## Code map

- `internal/relay/devrelay/ingress.go`: devrelay's ingress, `IngressPath`,
  `ForwardRequest`, `ForwardResponse`, the limits.
- `relay/src/index.ts`: `openHost` (shared with rooms), `ingressRequest`,
  the `Ingress` object, `Address.request`; `relay/src/protocol.ts`: paths, fields,
  frames and limits.
- `relay/test/ingress.test.ts`: the Worker's ingress tests.
- `internal/relay/connector/ingress_test.go`: the end-to-end tests
  through devrelay and `TestCloudflareWorkerIngress`.
