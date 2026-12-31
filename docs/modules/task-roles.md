# Task: role bindings

## Purpose

Record which native session serves a role. Every stored originator is a role
and is never rewritten; a verified
continuation, or an owner's handoff, changes only the role's binding
state. Part of the task
module (task.md).

## Rules

- task.R136: `session_roles(session, role, state, successor, bound_at)`
  holds the bindings. A session without a binding row is its own role. A
  continuation writes `retired` with its successor for the parent and
  `bound` for the child; at most one session is bound to a role. A chain A
  -> B -> C binds C to A's role. `NativeOf` is the one accessor from a
  role to its native session (the bound session, else the role's own);
  `AgentBinding` reads an entry with its native session in one snapshot.
  Tests: `TestLinkWaiterBindsTheRole`, `TestLinkWaiterChain`.
- task.R137: `LinkWaiter` commits a link in one transaction with the
  child's waiter registration: it retires the parent, binds the child to
  the parent's role and registers the waiter under the role, so the old
  waiter is `ErrSuperseded`. The role keeps its roster entry, handle and
  key; a bound session registers on that entry. No task, context, notice
  or message is rewritten. A retired parent or a role without an entry is
  `ErrConflict`. `RegisterSessionWaiter` resolves the role in its own write
  transaction: a session retired before it is `ErrRetired` and writes
  nothing. Tests: `TestLinkWaiterBindsTheRole`, `TestLinkWaiterChain`,
  `TestRegisterSessionWaiterAfterRetirement`.
- task.R138: A link happens only at the child's first registration: in
  the link's transaction the child key must have no record in the ledger
  (`HasRecord`: no originator row, no roster entry and no binding row),
  else `ErrConflict`. A session that registered, as its own role or under
  another, therefore never links later, and the ledger orders a link
  against the session's own first registration. Offer and claim serve a
  later continuation. These three tables suffice because every session key
  in an identity column has a record: work starts only through the identity
  entries (service.R135). Tests: `TestLinkWaiterOnlyAtFirstRegistration`,
  `TestCheckCallerNeedsTheFirstRegistration`,
  `TestMCPExplicitModeNeedsTheFirstRegistration`,
  `TestRoleBindingNeedsAVerifiedLink`.
- task.R139: A link moves no notice. What the parent's waiter polled and did
  not acknowledge stays pending under the role, and the child's waiter
  polls it (a duplicate showing is possible). Test:
  `TestLinkKeepsInFlightNoticesPending`.
- task.R255: `Handoff` binds on the owner's word what a verified
  continuation binds on a `continued-in` row, with the same write
  (`bindSession`, shared with `LinkWaiter`). As with a native
  continuation, From may still run. In one transaction From retires with
  its successor To, To is bound to From's role, and the role's waiter
  becomes To's (`registerWaiter`, with To's address, cwd and launcher on
  the role's entry): From's next poll or report is `ErrSuperseded` and
  its later release releases nothing. No release comes before it, so
  pending peer messages and notices stay with the role and To gets them.
  To's registration rows (`handoffRegistration`: its delivery record,
  roster entries, turns and offers) are deleted: a bound session has
  none (R137), so To's next poll under its own key is `ErrNotFound` and
  its waiter registers again under the role, on the role's entry with
  its handle and name. A bound From hands off in turn. No task, notice or
  schedule is rewritten. Tests: `TestHandoffBindsTheRole`,
  `TestHandoffLatePollFence`.
- task.R256: A handoff that may not happen is a typed `HandoffRefused`
  (`ErrConflict`) and writes nothing: `retired` (From continued in
  another session, named), `bound` (To has a binding row), `unregistered`
  (To has no `originators` row, or From's role no roster entry), `ended`
  (To's waiter is released), `same-load` (To's waiter is the role's
  waiter, one harness process that changed sessions: a late poll of From
  could not be told from To's), `busy` (a peer assignment notice of the role was handed, `handed_at`
  set, acked, superseded or not, and its task is not terminal: pending,
  running, unknown and waiting for the owner all count; named. While such
  a task is open, a late receipt can bind a turn of From's under the
  role, and its turn's end is inferred from the turns the role's session
  reports (peer.R7), which would be To's: nothing is inferred across a
  handoff. An assignment never handed is not busy: To gets it, since a
  poll of From still in flight hands nothing after the handoff commits
  (task.R240). Accepted residual: a follow-up attempt can complete the
  task while an older attempt has no recorded end. Nothing ends such an
  attempt unless its turn is bound and the role's session reports a newer
  turn, or the assignee reports on that attempt, so counting it would
  keep the role busy for good. It is not counted: after a handoff, a
  newer turn of To can end it as a newer turn of From would. Its effect
  is exactly: the attempt row (phase, `ended_at`), one `attempt.ended`
  audit event (`admin events`), and the task's version moving by one
  through the `task_version_attempt_update` trigger (task views carry
  attempts; main moves it the same way). `current` gives no task for a
  terminal task, so no state, notice or digest changes)),
  `own-records` (R257), `key-reused`. From =
  To is `ErrInvalid`, checked after the key (R257). Every accepted state of To (live, silent, From
  already ended) leaves From's late poll superseded. Tests:
  `TestHandoffRefusals`, `TestHandoffLatePollFence`,
  `TestHandoffRefusesWhileAPeerTurnRuns`,
  `TestHandoffBusyWithAHandedAssignment`,
  `TestHandoffBusyWithAnUnknownDelivery`,
  `TestHandoffOrphanAttemptIsAResidual`.
- task.R257: `session_roles` has `handoff_key` (unique) and
  `handoff_request`; a handoff records them on From's retired row in its
  transaction. `HandoffByKey` and the handoff's own transaction return the
  recorded result for the same key and request before any check of the
  sessions (From = To included: after the handoff, the refs can resolve to
  one session); the key with another request is `key-reused`. A handoff is
  refused with `own-records` when any column of one list, `handoffRefs`,
  names To's key or one of its handles: tasks (originator, route),
  contexts (originator, route, assignee), messages (originator, sender),
  peer messages (sender, recipient), schedules (route, key owner, setter,
  handle), notices, digests, owner inputs and stops (originator,
  recipient), table seats, remote contexts, forwards,
  channel subscriptions and workspaces (creator). The query is built from
  the list. `TestHandoffRefsCoverTheSchema` reads the ledger's columns and
  fails for any column that can name a session and is in no list and no
  exemption with its reason (usage is kept by native session; executor
  sessions; another machine's sessions). Tests:
  `TestHandoffRefusesTheNewSessionsWork`, `TestHandoffRefsCoverTheSchema`.
- task.R253: `ReclaimSessionWaiter` is `RegisterSessionWaiter` that
  registers only while the role's waiter is the caller's, released or
  none, checked in the registration's own transaction; else
  `ErrSuperseded`, and nothing is written. A load reclaims after a
  not-found poll, an earlier read that a newer load's registration may
  have overtaken (claude.R51). A first registration and a link are
  unconditional, as before (the newest load wins). Tests:
  `TestReclaimSessionWaiterKeepsANewerLoad`, `TestWaiterPollAndLiveness`.

## Code map

- `internal/task/roles.go`: bindings, `HasRecord`, `LinkWaiter`,
  `bindSession`, `RegisterSessionWaiter`, `ReclaimSessionWaiter`,
  `NativeOf`, `AgentBinding`.
- `internal/task/handoff.go`: `Handoff`, `HandoffByKey`, `HandoffRefused`,
  `handoffRefs`, `handoffRegistration`, `SessionsNamed`.
- `internal/task/waiters.go`: `registerWaiter`, shared by registration and
  link; `agents.go`: a bound session's registration on the role's entry;
  `internal/task/baseline.go`: `session_roles`.
