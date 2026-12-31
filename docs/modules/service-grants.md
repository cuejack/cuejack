# Service: connected agents' scope

## Purpose

What a connected agent (an `app` grant, remote.R23) and the work it
starts may do (decisions "2026-10-29 — Cloud agents use Cuejack fully",
"Scope, corrected", "Risky steps, final", "Use all my Macs default"). A
grant has the owner's agent powers, as a local originator has: it talks
with the owner's sessions, delegates to any provider or profile, in any
folder. Two settings limit it, and the limit is carried with the work,
not checked at each entry: Risky steps (Ask me; Let its agents decide,
the default; Never ask) and Use all my Macs (on by default). No folder
limit: an executor reaches files outside its folder anyway, so one would
be a paper defense. Split from service.md.

## Rules

- service.R71: The origin follows the chain. Every new context records
  the scope origin it was created under: the app grant of a connected
  agent's handle; for the calls of an executor's own session (mcp.R13:
  they name its host incarnation), its own context's origin, so nested
  delegations keep it at any depth; for another machine's request, the
  level it carries (federation `Delegate.origin`: `risky` and `allMacs`),
  kept on that new context, the chain's root there, which its descendants
  name; none for the owner's own sessions and a machine's request without
  one. A grant's origin reads the grant's scope at each use, so a scope
  change applies to its whole chain; on another machine, every request of
  the chain (delegate, and each control: message,
  cancel, accept) carries the grant's level, reach and scope revision as
  resolved at send time (`Control.origin`). The level holds for that
  request unless the root holds a newer revision; it is recorded on the
  root only in the request's own transaction, after its receipt, fence and
  effect, for every control kind, so a refused request changes nothing and
  an older revision never restores an older level; the root and its
  descendants follow the narrowed scope. A request without one (an older
  sender) leaves the last level. A revoked grant stops its chain: its
  executors' delegations and messages are `permission_denied`. An executor
  session Cuejack does not know is refused. A schedule is resolved later
  by its route alone, so an executor under a connected agent's origin
  cannot make one. A claimer in a chain claims only tasks of its own
  chain, whoever holds them (one comparison of chain keys in the claim's
  transaction; `not_found` otherwise, as remote.R6); a claimer without one
  keeps the grant rule (remote.R6). Tests:
  `TestOriginFollowsNestedDelegation`, `TestNestedExecutorKeepsTheOrigin`,
  `TestCarriedOriginOnIntake`, `TestCarriedLevelFollowsTheSender`,
  `TestRemoteContextFollowsTheGrant`, `TestEveryControlCarriesTheLevel`,
  `TestStaleControlKeepsTheNewerLevel`, `TestRecordCarriedKeepsTheNewest`,
  `TestClaimStaysInItsChain`, `TestNestedClaimStaysInItsChain`,
  `TestMachineGrantUnaffected`.
- service.R72: One point admits a context's mode (`admitMode`): under
  Ask me and Let its agents decide no high-permission mode (one the
  provider's seed marks as skipping the owner's approvals); Never ask
  and no origin have no limit. It runs wherever a context's mode is set
  or changed, against the context's origin: a new context (its resolved
  mode: the call's, the profile's, the owner's default or Cuejack's), a
  continuation (the mode it names, else the context's), an adjust, a schedule's run, and another machine's request,
  which that machine admits against its own configuration now. Tests:
  `TestModeCeilingPerLevel`, `TestRemoteRequestCarriesTheLevel`.
- service.R73: One point decides who answers an executor's approval
  (`mayDecide`), from the origin of the approval's context: under Ask me
  only the owner, so an agent's pick is `permission_denied` and the
  approval escalates to the owner at once; under Let its agents decide
  and Never ask the agents of the chain pick one-time options
  (service.R28). Escalation is always allowed. Test: `TestRespondPerLevel`,
  `TestOriginFollowsNestedDelegation`, `TestCarriedOriginOnIntake`.
- service.R74: Use all my Macs. Off, the chain reaches only this Mac:
  `delegate` with `machine`, `send` or `delegate(to)` to another
  machine's session, and `send` to a task on another machine are
  `permission_denied` ("reaches only this computer"), and `agents` lists no
  other machine's session. On, a request to another machine carries the
  chain's level and reach, and is sent only to a machine that says it
  keeps them (`Providers.origins`); that machine records them with the
  new context and enforces them there. The roster: a grant's caller
  sees and reaches every agent of this Mac, other grants'
  conversations too (remote.R6). At a table a seated grant handle holds
  its call's fence on `agents` with scope `table` and on `send` to a
  qualified handle, and a revocation takes its handles off their seats
  in its transaction and tells the tables at once. Tests:
  `TestUseAllMyMacs`, `TestNestedExecutorKeepsAllMacsOff`,
  `TestRemoteRequestCarriesTheLevel`, `TestResolveAcrossMachines`,
  `TestGrantSeesThisMac`, `TestRemoteGrantIsolation`,
  `TestSeatedGrantObeysItsGrant`.
- service.R75: A new context that names no mode, whose resolved mode
  (the profile's, the owner's default or Cuejack's) is high-permission
  and not allowed by its origin, runs in the plugin seed's
  `limitedDefaultMode` instead (`Config.ResolveLimited`; Claude
  `acceptEdits`, Codex `agent`: the highest mode that still sends
  approvals). The swap comes before the owner's `modes` are checked, so
  the check sees the mode the session gets: a provider that allows the
  limited mode but not the high default runs it, and one that does not
  allow it refuses the call. Its `modeSource` is the limit of the
  connected agent's Risky steps, which the delegate result's sources
  show. A requested high-permission mode is still refused (R72), and so
  is a continuation. Tests: `TestLimitedDefaultMode`,
  `TestLimitedDefaultWithinTheOwnersModes`.

- service.R77: Channel subscriptions (remote-channels.md). `Subscribe`
  takes a connected agent's handle, a channel plugin's name, its id,
  target and expiry: agent role, a grant only (a local caller is
  `permission_denied`), an installed channel only, and in one
  transaction under the handle's fence the handle is active and the
  grant's and the grant active (else the joined handle's errors).
  `Subscription` and `Unsubscribe` see only the caller's grant's
  subscriptions; unsubscribe is idempotent. Test: `TestRemoteEvents`.
- service.R76: The owner's view of a grant (`GET /v1/grants`, RC
  `grant.list`) names how a channel wakes it: `wakes`, the label of the
  channel of a subscription of its handles that has not expired ("MCP
  events"), and `lastWakeAt`, the last push that reached one. Settings ›
  Outside agents (the app: Connected agents) shows "Wakes by LABEL · last wake AGE" or "· no wake
  yet" under its scope line (the menu bar, menubar.R58, and the app).
  Tests: `TestRemoteEvents`, `TestConnectedAgents`.

Limit: the chain is followed through the calls Cuejack
starts or relays. A process of the same OS account (an executor's shell
running `cuejack` itself) is not isolated from it; that needs the
sandbox.

## Code map

`internal/service/grantscope.go` holds the origin (`callerOrigin`,
`contextOrigin`, `WithExecutorSession`, the intake's `withOrigin`) and
the three decisions (`admitMode`, `mayDecide`, `reaches`); the
operations call them: `tasks.go` (delegate, continuation, message),
`profiles.go` (adjust), `schedules.go`, `forwards.go` (a request to
another machine), `receipts.go` (another machine's request),
`approvals.go` (decide), `peers.go` and `sessions.go` (roster reach),
`tablesends.go` (the table fence). `internal/task/grants.go` stores
origins (`ContextOrigin`, `OriginOf`, `ContextOfIncarnation`).
