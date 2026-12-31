# Agent roster: owner forget

## Purpose

Hide an attached session that the owner judges gone, with a recorded reason.
Part of the roster module; the other rules and code map are in roster.md.

## Rules

- roster.R17: Only the owner can forget an attached session (kind `session`),
  by handle anywhere or by a unique name in the requested scope. Names include
  gone entries, so a repeat still resolves; a shared name conflicts. The reason
  is required, nonblank, at most 4096 bytes and has no NUL; for a stopped
  session only, an omitted reason is "Owner forgot this stopped session." The transaction sets
  the roster state to `gone`, marks it `forgotten` and records `forgetReason`
  and `forgotAt`. An already-forgotten entry is unchanged, including its
  reason and time. Forgetting a stopped session records the owner decision
  and hides it at once (roster.R45). A repeat on an already-forgotten
  session may omit the reason; it keeps the recorded decision. A supplied
  blank reason is refused. The owner's detail keeps the most recent forget reason and
  time across restart and revival; agent-socket views omit them. No task,
  result, route, waiter or delivery record is removed or changed by forget.
  Executors use context close; joined conversations use leave; a
  connected agent's handle is hidden instead (roster.R40). Tests:
  `TestOwnerForgetAuthorityNamesAndRevival`,
  `TestForgetSessionKeepsLedgerAndDecision`,
  `TestForgetRejectsNonSessionsAndInvalidReasons`,
  `TestAgentSocketRejectsOwnerOnlyOperations`.
- roster.R18: A forgotten native session returns under its original
  handle on the next contact after the forget: a Claude waiter
  registration, a current waiter's poll or newly accepted report (in the
  same fenced transaction), Codex's first bound MCP call per server
  process, or a cached binder's per-call era report (in the background,
  mcp.R21) whose `calledAt`, taken before binding, is strictly after
  `forgotAt`. The ledger compares it with each surface entry's own
  decision in the transaction. A pre-forget, equal or undated report can
  update diagnostics but cannot revive the session; old waiters, stale
  reports and released waiters cannot revive it either. Release replaces
  the owner marker with trusted end evidence. Contact proves existence,
  never idle or working. Listing loaded threads alone does not revive
  an owner-forgotten entry, even when the forget comes during the read;
  normal resume registration does. A return after 7 days
  refuses the inputs that waited for it first, in its transaction (inputs.R5). Tests: `TestReturnAfterSevenDaysRefusesWaitingInputs`,
  `TestForgottenWaiterReturnsOnlyOnCurrentContact`,
  `TestForgottenCodexReturnsOnNextCallWithSameBinder`,
  `TestPreForgetQueuedEraDoesNotRevive`,
  `TestForgottenContactRequiresLaterCallTime`,
  `TestForgottenContactChecksEachSurfaceDecision`,
  `TestEnumerationCannotUndoConcurrentOwnerForget`,
  `TestOwnerForgetAuthorityNamesAndRevival`.
- roster.R58: The owner's hide of attached sessions is a mark, not an end:
  `POST /v1/agents/hide` (owner only) takes 1 to 500 handles, and with `undo`
  takes the mark off. One transaction changes all or none; a repeat keeps the
  first, and an undo passes over an entry that a handoff took. It sets the forget columns ("Hidden by the owner.") and leaves the
  state, so an undo gives the former state back. It checks nothing about the
  session, because nothing depends on it: the status gives an active one with
  `hidden` (status.R14), and each screen decides at each read whether the row
  shows (menubar.R263). To agents it is an ordinary session: listed with no word
  of the hide, found, sent to and delivered to. The next contact takes the mark
  off (R18), a new registration too, and so does its end: it is then in the list
  as stopped. `agent forget` ends a hidden one as any other (R17), and an undo
  leaves that. A stopped session has no other state left to keep: its hide and
  its forget (R17) are the same record, so it is away whatever waits for it,
  until a contact. A forget without a reason (R17) is for one that is not active,
  marked or not. Tests: `TestHideSessionsKeepsTheState`,
  `TestUndoOfAHideSkipsAHandedOffEntry`,
  `TestHiddenSessionKeepsWhatComesForIt`, `TestHiddenSessionIsOrdinaryToAgents`.

## Code map

`internal/task/agents.go` owns the transition and contact revival, `internal/task/hidden.go` the hide;
`internal/service/agents.go` owns owner authority and name resolution;
`internal/task/waiters.go` keeps poll and report revival under the waiter fence.
`internal/local/api.go` and `calls.go` carry the operation;
`internal/cli/agents.go` and `internal/menubar/controller.go` are its clients.
