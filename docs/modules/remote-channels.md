# Remote: channels that wake connected agents

## Purpose

Wake for connected agents: a connected agent's platform can
wake the agent's conversation when notices arrive for its handle, with
the same notice digest a local Claude or Codex session receives. The
wake is MCP Events by webhook, a standard the core serves (events.md,
since 2026-12-18): its methods, signatures and `terminated` envelope are
`internal/events`, one webhook shared by the remote endpoint and the
pusher, which the composition root builds. A platform is an integration,
as a harness is (owner rule, 2026-10-29): the **channel**
(`harness.Channel`) is a plugin that adds only its platform's own
capability keys beside the core's (ChatGPT's draft key, openai.md); only
`internal/cli/plugins.go` names one. The core keeps subscriptions,
coalesces, retries, bounds and records pushes. A subscription made from
owner settings is a later step: the ledger and pusher here already take
one per handle, whoever makes it.

## Rules

- remote.R28: The webhook on the endpoint (mcp.R72). On the remote
  endpoint (remote.md) the core's webhook (events.R8, R12) serves
  `events/subscribe` and `events/unsubscribe` through an `events.Host`
  bound to the caller's grant: `CheckHandle` (an active handle of that
  grant), `Subscription`, `Subscribe` and `Unsubscribe`, each scoped to
  the grant. A host error is a JSON-RPC error the webhook returns as it
  is: what the caller can correct is -32602 with the service's text. A
  refused handle is one typed refusal instead (`events.Refused`, the
  service's text, said as -32024), from `CheckHandle` and from
  `Subscribe`'s fenced write alike (the handle can leave between the
  two); a refusal the service says as `permission_denied` (another route
  of events, events.R7) is one too. The ledger types it where it refuses (`task.HandleRefusal`, from
  the fence and BindJoined) and the service carries it
  (`Error.HandleRefused`, in process only); any other refusal, such as a
  target over its 8 KiB, keeps its own code ("The subscription is not
  valid."). Channel plugins add capability keys only, never replacing
  the core's. Tests: `TestRemoteEvents`,
  `TestChannelHandleRefusalIsTyped`, `TestSubscribeRefusalCauses`.
- remote.R29: Subscriptions (`channel_subscriptions`). One per joined
  handle: id (the webhook's), grant, originator, the webhook's target
  record (JSON, at most 8 KiB, opaque to the ledger; it may hold a signing
  secret, kept as runtime state), expiry, last push. Stored only under the
  handle's fence (service.R77); a repeat with the same id refreshes the
  target and expiry; another id for the handle replaces it and ends the
  old one (remote.R30); an id of another grant's subscription is
  `not_found`. A subscribed handle's delivery address is
  `{"channel":"<id>"}`, which makes it a push target (remote.R31). Tests:
  `TestRemoteEvents`, `TestChannelPushesAtOnceAndRetries`.
- remote.R30: Ending. Unsubscribe is idempotent and touches only the
  caller's grant's subscription. A subscription ends when another id replaces it for its handle, and with its handle:
  when it leaves, and when its grant is revoked (its handles leave in the
  revocation's transaction, remote.R7), when it is terminated and its
  subscriber told (events.R11); an expired one ends when the
  pusher or a poll next looks at it, and that end is committed. A push's answer
  never ends it. Ending clears the
  address and drops the handle's open and withdrawn digests, so their
  notices are pending again: pull reads them, and a later subscription
  pushes them under the same digest id. Tests: `TestRemoteEvents`,
  `TestChannelGivesUp`, `TestExpiredSubscriptionEnds`,
  `TestResubscribePushesTheSameDigest`.
- remote.R31: Pushing. With a webhook given (events.md), the dispatcher
  (delivery.md) runs the channels' pusher for `joined:` originators that
  have a delivery address; every other joined handle gets no step and
  reads by pull, as before. A push session is always idle. Each pending
  notice goes at once (task.R152): no window holds it, and a later notice
  goes in its own digest. The subscription's `last_push_at` records a
  received push for the owner's view (the last wake). The digest is the
  dispatcher's (`BeginDigest`, `Fit`: the same text and bounds as every
  push, originator.R5, R13). Tests: `TestChannelPushesAtOnceAndRetries`,
  `TestRemoteEvents`.
- remote.R32: The outbox. The ledger is its only truth; the outbox keeps
  only the timers of its pushes, keyed by subscription and digest, so a
  push for an ended subscription never stands for a later one's push of
  the same digest. `Send` adds a push once per key. Before every attempt
  the outbox reads the ledger: the digest must be open with a notice to
  deliver (one whose notices were acknowledged, by pull, is closed), and
  the handle's active subscription must be the one the push was made for
  (an expired one is ended); otherwise the push is dropped, with no POST.
  A push is also bound to the digest row's incarnation (its sequence)
  that it read when it was made: a digest made again under the same id
  (after the handle subscribed again, or its subscription was replaced
  by another id, which ends the old one as an unsubscribe does) is
  another push, and the old push's attempt, delivery and withdraw change
  nothing of it. It then
  calls the webhook's `Push` with that subscription. Only success
  is the receipt: the outbox marks the digest delivered, so pull no
  longer returns its notices, and records the push. A known answer
  (success or refusal) is recorded even while the daemon stops, within
  5 s of its own; only an unknown outcome is left for the next daemon. A failure that may
  pass is tried again under the same digest id after 10 s, doubling, at
  most 8 attempts and 1 h after the digest. A refusal
  (`harness.ErrRejected`), or a push that is out of attempts, gives up
  with the log line "cuejack channels: digest D to subscription S gave
  up after N attempts: WHY" and withdraws the digest
  (`WithdrawDigest`): it is closed without delivery, for good. Its
  notices stay for pull, and they go into no later digest
  (originator.R3) until the subscription ends (remote.R30). While a push
  runs, the receipt is unknown. After a restart, an open digest within
  the horizon is pushed again under its id with a new attempt budget;
  an older one is withdrawn. Tests: `TestChannelPushesAtOnceAndRetries`,
  `TestChannelGivesUp`, `TestRetryAfterExpiryIsNotSent`,
  `TestPullBeforeRetryDropsThePush`, `TestResubscribePushesTheSameDigest`,
  `TestRefusalSurvivesARestart`, `TestLateRefusalLeavesTheNewDigest`,
  `TestRefusalAtShutdownIsRecorded`, `TestLateRefusalAfterReplacement`.
- remote.R33: Outbound checks. A plugin's requests to an address that a
  caller named go through `safehttp`, the checks of the client metadata
  fetch (remote.R15): https only, no redirect, an ASCII host, no literal
  address that is not public and no name local by form; through an
  environment proxy, which resolves the name; without one, each
  connection's address is checked when it is made. They go from the Mac
  directly, never through the relay. Tests: `TestRefusesLocalTargets`,
  `TestSafeFetchProxy`.

- remote.R34: A channel method's handle check (`ChannelHost.CheckHandle`,
  as an `events/subscribe` and its renewals call it) binds as a call does
  but is not the conversation's contact: it does not show a hidden handle
  again (roster.R41), so a platform's renewal does not undo the owner's
  remove. An active subscription keeps a handle from hiding by itself
  (roster.R42); a hidden handle's subscription is untouched until the
  handle ends (roster.R43). Test: `TestRemoveConnectedAgent` (service).

- remote.R35: Removed (task.R152): the 30-second window is deleted with
  the routine class it held.
- remote.R36: A new digest may coexist with a prior digest
  awaiting receipt. Never resend or rewrite that prior content to change
  its content. Subscription, digest-incarnation and stale-answer fences
  remain. Tests: `TestLateRefusalLeavesTheNewDigest`,
  `TestNotificationClaimDuringUnknownDigest`, `TestChannelNewPushBesideUnknownDigest`.
- remote.R37: Removed (task.R152): no channel notice waits for another.

## Code map

- `internal/harness/channels.go`: the capability (`Channel`: capability
  keys); the registry lists channels (`Registry.Channels`).
- `internal/mcp/channels.go`: the plugins' capabilities on the remote
  endpoint, and the webhook's host bound to a grant.
- `internal/service/channels.go`: subscribe, read and unsubscribe
  (service.R77).
- `internal/task/channels.go`: the table, the fence, ending and the
  address; `undeliverable` (peers.go) ends an ended handle's subscription.
- `internal/delivery/channels.go`: the pusher, its outbox and the
  terminated envelopes; `dispatch.go` runs it.
- `internal/safehttp/safehttp.go`: the outbound checks.
