# Local usage reports

## Purpose

The daemon's part of reported token usage: the loop that drains the usage
spool, the one sender of token items, and
the routes of the usage read.

## Rules

- local.R67: `POST /v1/agents/usage` takes the quota report only,
  `{originator, waiter, usage}` (usage.R6), unknown fields refused. Token
  items do not come by this route: its `tokens` part was removed on
  2026-11-12 (decision "2026-11-12 — A joined session hands its token items to the spool; the Mod is not a sender") and is refused as an unknown field; they
  reach the ledger through the spool (local.R68).
  Test: `TestUsageRouteTakesNoTokens`.
- local.R68: The daemon runs one usage spool loop (usage.R14) on
  `<state>/agent/usage-spool/` with the service as its `Applier`: a pass
  at its start and every 15 s, stopped with the daemon's other loops. It
  is the spool's only sender; a pass's failure is logged as
  `cuejack usage spool: ...`. Test: `TestDaemonDrainsTheSpool`.

- local.R69: `GET /v1/federation/usage` (federation.R84) reads `shape`,
  `since`, `until`, `by` and `limit` (and those of local.R74 and R76, `delegation`, and `dayOwners`, which is `true` only and only with `delegation`, usage.R58) from the query. Every parameter is
  known: another one is refused as a request for another shape (400,
  `reason: "shape"`). A `limit` that is no positive number is 400. The
  route writes the bytes that `LinkUsage` measured, and its refusals for
  the shape and the size carry their stable reason beside the error.
  Tests: `TestFederationUsageNeedsView`, `TestFederationUsageZone`,
  `TestUsageViewRoute`.
- local.R70: `GET /v1/usage` passes `machines` (a boolean) and `machine`
  to the service beside `since`, `until`, `by`, `limit` and `originator`.
  Without `machines` the answer is this machine's, in the shape that an
  earlier client reads (service.R172). The socket sets who may ask for
  more: on the agent socket `machines`, `machine` or `by=machine` is
  `invalid_argument` (service.R166).
  Tests: `TestFederationUsageBoundedWait`,
  `TestFederationUsageNeedsView`.

- local.R71: GET /v1/usage takes a boolean prices opt-in. Absent preserves the
  old token projection. (The client's annotation of a daemon without prices
  is removed: no supported daemon lacks them.) Tests:
  `TestTokenUsagePriceCompatibility`, `TestPriceLoopLifecycle`.
- local.R72: The CLI composition root supplies the price loop. ServeWithOptions
  loads the bounded cache/floor before serving, then starts the optional
  supplied loop through the existing cancel/join list. The revisioned Start
  setting is fixed for its lifetime. Synthetic servers supply fake I/O or
  omit the loop; reads never wait for a fetch. Smoke's real binary inherits a
  loopback deny proxy, not the owner's proxy configuration.
  Tests: `TestPriceLoopLifecycle`, `TestPriceCompositionRoot`.
- local.R73: The existing federation route accepts shapes 1 and 2 and writes
  precisely LinkUsage's measured bytes. Unknown parameters/shapes retain the
  explicit shape refusal. No recursive fanout or privacy change.
  Test: `TestPriceMixedRuntimes`.

- local.R74: The federation usage route also reads `zone` and passes it
  to `LinkUsage`; the refusal of a zone carries `reason: "zone"` beside
  the error (federation.R96). Test: `TestFederationUsageZone`.
- local.R75: `GET /v1/usage` passes `zone` to the service, on both
  sockets. Tests: `TestTokenUsageZone`, `TestFederationUsageZone`.

- local.R76: The federation usage route reads the day series as
  `days=true` with `daysSince` and `daysUntil`; another value of `days`,
  or a range without it, is 400.
  Test: `TestUsageViewRoute`.
- local.R77: `GET /v1/usage/view` on the owner socket gives the shaped
  usage view (usage.R39): `period`, `from`, `to`, `by`, `machine`,
  `zone` and `seq` (0 to 2^53) from the query, through `usageview.Read`
  with the service's owner read, at the daemon's time. The agent socket
  answers `permission_denied`. `Client.UsageView` is its call.
  Tests: `TestUsageViewRoute`, `TestUsageViewOnThePhoneChannel`.

## Code map

The routes are in `internal/local/api.go` and `federation.go`; the loop
is appended in `ServeWithOptions` (`internal/local/server.go`).
