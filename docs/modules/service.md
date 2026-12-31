# Service

## Purpose

Own every client-facing operation, its authority and its errors, independent of
transport. HTTP over the two local sockets carries it; the CLI and the originator
MCP server are clients of those sockets. Transports decode requests, pass the
caller's role and encode results. The service calls the ledger; it owns no
storage or process, and runs only short git probes to resolve a delegation's
worktree base (`internal/worktree`). Its loops (retention, schedules, file
sweep) run when the daemon starts them (`internal/local/loops.go`). The
executor driver is not a caller and uses the ledger directly.

## Rules

Rules for task and context views (R14, R30, R22, R25, R27, R29, R119-R121)
are in service-views.md.
Rules for notices, originators, waiters and digests (R12, R18, R19, R23, R24) are in service-originators.md.
Rules for the session view (R218-R220) are in service-session-view.md.
Rules for watch (R21, R26) are in service-watch.md.
Rules for a paired device's conversation reads (R45, R46) are in service-conversation.md.
Rules for workspaces (R20, R32, R38, R39) are in service-workspaces.md.
Rules for the delegate shape and its settings (R11, R15, R37, R136, R145,
R150-R152) are in service-delegate.md.

- service.R1: Every operation takes the caller's role, `agent` or `owner`, from the
  transport. No request field can grant a role. The owner role includes every
  agent operation; an unknown role is denied. Owner-only operations reject an
  agent with `permission_denied` before any write. Tests:
  `TestOwnerOnlyOperationsRejectAgents`, `TestAgentSocketRejectsOwnerOnlyOperations`.
- service.R3: Approval decisions record `owner` exactly when the caller has the
  owner role; there is no `human` request field. An agent must name the task's
  originator and may escalate; once escalated, only the owner decides. Test:
  `TestApprovalHumanAuthorityComesFromRole`.
- service.R4: Operations return only `*service.Error` with a stable code:
  `invalid_argument`, `not_found`, `conflict`, `permission_denied`, `unavailable`
  (cancellation or shutdown) or `internal`. Messages are per operation and
  actionable; unknown errors become `internal` without their text, so SQL, paths
  and provider output never reach callers. Name write and reread failures
  also fail the read or send, never a successful response with an older
  name (roster.R6). Agents branch on codes. Tests:
  `TestErrorCodes`, `TestRosterNameStorageErrors`.
- service.R8: Operation roles.

  | Operation | Agent | Owner |
  |---|---|---|
  | health, providers, settings read | yes | yes |
  | delegate, message, tasks, task, watch, cancel, accept | own tasks | any |
  | notices, ack | own | own (names an originator) |
  | approvals, approval, decide (option or escalate) | own tasks, not after escalation | any; decision is the human's |
  | questions, question, answer (service.R35) | own tasks, not after escalation; no URL accept | any; answer is the human's |
  | adjust, close | own contexts | any |
  | workspace create, list, show, close (service.R38, R39) | its own and its contexts' | any; force and release |
  | agents, agent (roster.R7, R8), register agent, observe, delivery report | yes | yes |
  | send (messages.R2), report and decline (peer.R6) | from its own handle | the same |
  | forget agent (roster.R17), resolve, settings change, events, originators, release digest | no | yes |

  Daemon start and `__host` are CLI-local with no socket operation.
  Executor bridge task reads use the agent task path with
  incarnation scope (R119-R121). Tests: `TestOwnerOnlyOperationsRejectAgents`,
  `TestOriginatorScoping`.
- service.R9: On the agent socket every scoped operation needs an originator and
  acts only on that originator's tasks, contexts and approvals; another's are
  `not_found`. The owner may name one or act on all. The originator is
  same-account routing metadata, not authentication. Executor bridge reads
  instead use the incarnation scope of R119-R121. Test: `TestOriginatorScoping`.
- service.R10: Requests and responses are service wire types, never ledger structs.
  `resolve` takes the generation as a pointer, so an omitted value is rejected,
  never read as zero. `delegate` and a message to a task take an optional request key and
  return the key that identifies the request (service.R15). Tests:
  `TestOriginatorScoping`, `TestDecodeErrorsNameJSONFields`.
- service.R13: Task and approval views for the agent role omit `originator`
  (they are already scoped to the caller, service.R9) and carry no harness
  thread or session id. The owner socket keeps full detail. The originator MCP tools return these views
  or compact lines cut from them (mcp.R9).
  Test: `TestAgentViewsOmitOriginatorBindings`.

- service.R16: `tasks` and `approvals` return a page of at most 100 with an
  opaque `nextCursor` when more follow, passed back as `cursor`; any other
  cursor is `invalid_argument`. By
  default `tasks` lists open tasks: not ended, ended with a report that is not
  accepted, or with a question or approval that waits for the caller (any
  state; host.R23). With `asking`, which only the Claude Code pane sets, it
  also lists a task whose signed report left a request that the owner alone
  may answer, and leaves out one that only a request kept there which nobody
  can answer any more (R232). The other machines' lines
  come on the first page, at most as many as the page, and `remoteMore` says
  that more exist. `all` lists every task, newest first (service.R141);
  `state` and `reason` narrow
  either view, and `reason` `question` or `approval` also matches such a
  request. A list or a task read names it whatever the task's state. Tests:
  `TestListsPageWithCursors`, `TestCompletedTaskShowsItsPendingQuestion`.
- service.R141: `tasks` with `all` lists newest first, so the last work
  is on the first page; the open view stays oldest first (the waiting
  queue). Its cursor is the last task's sequence, and the next page starts
  below it, so a task created between pages moves no page. Each view has
  its own cursor kind; one view refuses the other's (`invalid_argument`).
  Remote references still follow the first page (federation.R21). The CLI
  `task list --all` prints that order. Test: `TestListsPageWithCursors`.
- service.R34: Results name what the caller needs for its next step: in a
  task list, an `input-required(approval)` task's `approvalId`: its first
  pending request that is not escalated, which the caller can still decide,
  read by one ledger query over the listed tasks, so any number of other
  requests before it cannot hide it (`WaitingApprovals`; none once all are
  escalated); a
  delegated task's `workspace.usedBy`, the other open contexts that use
  it; a provider catalog that is stale, being read again or whose last read
  failed carries `note` "Values may be old; call providers again later."
  (`CatalogNote`). Tests: `TestOriginatorToolsOverStdio`,
  `TestTaskListNamesTheApprovalToDecide`, `TestWorkspaceSharedByReviewer`,
  `TestProvidersShowTheSeed`.
- service.R28: An agent's `decide` picks only a one-time option (task.R35;
  the owner, 2026-10-07); any other is refused with `permission_denied` naming it
  owner-only and suggesting escalation. An agent's approval views mark each such
  option `"ownerOnly": true`; the owner's carry the executor's options verbatim.
  Tests: `TestAgentDecisionsAreOneTimeOnly`, `TestOriginatorToolsOverStdio`.
- service.R40: `AcceptTasks` takes 1 to 100 ids. Each is accepted in order
  with `Accept`'s scope: `accepted`, `alreadyAccepted` or an
  error (`not_found` for another holder's task). Failures are independent.
  Single and batch local accepts, including repeats and partial success,
  run settled-notice withdrawal once per holder (codex.R47). Ledger identities
  name holders, also for an unscoped owner. Cleanup changes no acceptance
  result. With `close`, `CloseIfSettled` (task.R77) runs once per context in first-appearance order, for accepted or already accepted tasks
  and held terminal tasks without a report (which keep their `conflict`).
  Contexts close, list open tasks or return errors. Another holder's
  open work is `conflict` naming the owner's `cuejack session close`. Tests: `TestAcceptTasksWithClose`,
  `TestPeerTaskRetryAfterReconnect`,
  `TestAcceptCloseKeepsAnotherOriginatorsContext`,
  `TestAcceptanceWithdrawsSettledWake`,
  `TestServiceAcceptanceWithdrawsDoorbell`.

- service.R137: Whom a task waits for is one selection. `Status.TaskWaits`
  gives each task the one request that it waits by, its kind, id and line: the
  owner's before the caller's, then the oldest, also after the task's report,
  also on a paired machine's view. The owner's waits in it are exactly
  `Status.OwnerNeeds`: an approval, a question, or a turn whose end is not
  known. That last fact is `unresolved` on a status task (the ledger's
  `endUnknown`, read in the status query; `MemberRequests.Unresolved` for a
  page and a caller's list). It holds also after the report, because the owner
  can act: `Resolve` takes the turn's uncertain attempt, not the task's state
  (task.R37), and until then the session takes no other turn, a follow-up does
  not accept the report (task.R148) and the context does not close. A task given
  to another session has no host to resolve with: `close` names its context,
  whose close by the owner cancels it (`session close`), and nothing releases it
  by itself. Such a
  task is a need everywhere (Home, Need you, the counts, the Live Activity),
  but nothing alerts it (`attention.Need.Alerts`): its report was told. An
  open request that the read does not have is `unknown`, never gold. Tests:
  `TestReportedTaskWaitsForOneEverywhere`, `TestHandoffBusyWithAnUnknownDelivery`,
  `TestHomeNeedsYouAgreesWithFollowUp`, `TestHomeRowStates`,
  `TestNeedsAreTheSharedSelection`, `TestEachPushRowGoesOncePerDevice`.

- service.R44: A working task whose executor waits for its own background
  work (task.R81) carries, in the task view (`task`, `task show`), the
  branches view and the owner snapshot, `waiting` (one line: each wake's
  kind, label, since and due) and, in the task view and the snapshot,
  `background`: `since` (the oldest), `runningSince` while a cycle the
  session started runs, `wakes` (`kind`, `label`, `since`, `due`,
  `ended`) and `omitted`. A no-report view's `reasonDetail` and
  `activityAfterIdle` stay for `input-required(no-report)` only. Test:
  `TestWakeKeepsTaskWorking`.

The rules for messages to tasks (service.R17, R31, R33) are in
service-messages.md.

- service.R106: Owner status classifies Workspaces and Lobby from git
  metadata, recorded workspaces and neutral plugin capabilities. Current
  checkout evidence decides a local row's placement and repository kind,
  even after Git initialization without another registration. An explicit
  directory workspace keeps sessions at its path in Workspaces while
  retaining their separate tree identities.
  Tests: `TestStatusListPlacement`, `TestStatusGitInitAfterRegistration`.
- service.R107: A no-project label only names a directory without current
  Git or explicit-workspace evidence. It cannot clear a project's branch,
  change durable roster identity or redirect input or controls.
  Tests: `TestStatusListPlacement`, `TestStatusGitInChatRoot`.
- service.R108: List placement and current plan hints propagate through
  paired-machine status and the shared menu bar/RC presentation; no client
  guesses a remote path's meaning. Test: `TestListSections`.
- service.R109: Plan hints are bounded human display data. Their update
  neither creates a delivery nor raises attention.
  Test: `TestPlanHumanViewsOnly`.

## Code map

`internal/service/`: `service.go` (roles, authority, construction),
`errors.go` (codes), `wire.go` (wire types), `tasks.go` (delegate, message,
task reads, cancel, accept, resolve, events), `notices.go`, `approvals.go`,
`profiles.go` (providers listing, stage-1 model check, adjust, close,
settings), `workspaces.go` (service-workspaces.md), `watch.go`, `originators.go` (claim, delivery
registration, pull waiters, offers, digest release).
