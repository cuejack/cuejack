# Agent roster

## Purpose

Know this machine's agents under stable handles, from trusted observations
only. An agent is a native session (Claude session or Codex thread), a hosted
ACP executor, or a joined conversation
(kind `joined`; `internal/service/joined.go`, `internal/mcp/joined.go`). The ledger keeps
identities in `agents`; the service reads observations from harness plugins.
The MCP `agents` tool and CLI `agent list|show|forget` expose them.
Harness-specific code stays in plugins.
Names, their sources and shared names (R6, R10, R16) are in
roster-names.md.

## Rules

Rules for join and leave (R11, R12, R13) are in roster-join.md.
Owner forget and contact revival (R17, R18) are in roster-forget.md.
Hidden connected agents (R40, R41, R42, R43, R44) are in roster-hidden.md.
A session's launcher (R19) is in roster-launcher.md.
Loads (R33, R34) are in roster-loads.md.
Table teammates (R38, R39) are in roster-tables.md.
Status and delivery (R5, R15, R37, R45) are in roster-status.md.
Nicknames and the shown name (R49, R50, R51, R52) are in roster-nicknames.md.

- roster.R1: An entry has a handle (primary key), kind, harness, surface,
  native key (Claude session id, Codex thread id, executor context id),
  repository, cwd, name, state (`active`, `left`, `gone`) and the last
  observation; (harness, surface, native key) is unique. Handles are
  `<harness>-<surface>-<6 hex>` for sessions and `<profile>-<6 hex>` for
  executors, minted at random and never reused. The same native key keeps its
  handle across a Mod reload, a resume, a daemon restart and a Codex
  reconnect; a new native key (`/clear`, a fork) gets a new handle and
  inherits nothing (`claim` stays the only transfer). A registration revives
  a gone session (a resume). Test: `TestAgentIdentityAcrossClearResumeAndRestart`.
- roster.R2: A Claude session registers with its waiter (`POST /v1/waiters`,
  the Mod's `cwd` and `surface`, default `cli`). A Codex thread registers
  when its load binds (R33), else at its first tool call (`service.RegisterAgent`,
  once per MCP server, with its CODEX_HOME address). Listings enumerate
  threads on the shared app-server of known homes and of open loads' homes.
  Discovery knows all durable identities, including hidden rows and those
  beyond the roster limit. Its registration transaction inserts new
  identities, and brings back a session that is on the list and still ended
  (R45) as read before the list (its incarnation). Such a session lives by
  that list alone, at one address, until a waiter registers: it comes back
  only to the address it has (at another home it stays stopped), its waiter
  is cleared and its release stays as the mark, and it ends again when its
  harness says that it is not loaded. A harness that does not answer ends
  nothing. Other entries and an owner's forget stay unchanged (R18). For push plugins, listing fills
  empty delivery addresses after reading all homes; existing addresses stay
  intact. Multiple homes for one thread are ambiguous and register nothing
  (codex.R2). An executor registers when its context opens, in that
  transaction, with the profile's harness and session's cwd; its own Codex
  never registers as a session. Tests: `TestEnumerationRegistersNewThreadAddress`,
  `TestRosterScopeFollowsRepository`, `TestRosterEnumeratesHostedSessions`,
  `TestExecutorOnTheRoster`, `TestCodexThreadJoinsTheRoster`,
  `TestStoppedEnumerationExpiry`, `TestEnumerationFindsEndedIdentity`,
  `TestASilentResumedThreadIsItself`.
- roster.R4: The repository key is the git common dir of the cwd
  (`worktree.Repository`): a main checkout, its linked worktrees and Cuejack's
  context worktrees share it; outside git it is the realpath. It is computed
  once, when an entry gets its cwd (registration, delegation, or the first
  observation that names the cwd of a session registered without one), never
  per listing. A listing places such sessions before it filters by
  repository, within the request's read budget, so a session registered
  while its app-server did not answer still joins its repository. The
  view's field and the scope are `repository`; "workspace" names a
  worktree record (task.R60), and the old scope name is refused. Tests:
  `TestRepositoryKey`, `TestRosterScopeFollowsRepository`,
  `TestUnplacedSessionJoinsItsRepository`.
- roster.R7: `agents` (agent) takes `scope`: `repository` (default: the
  caller's own entry's key, or the key of `cwd`, keyed once for the call; without either it is
  `invalid_argument` naming both remedies), `machine`, or `all`, which
  adds the sessions of paired machines that share them (federation.R25).
  Gone agents are left out unless
  `gone`, except the 24-hour stopped window (R45). A listing reads at most 500 entries and its `notCovered` names what
  it could not see: paired machines' sessions (in the other scopes), a cut, a session that could not join, a home it could not list (in its place
  as a path, harness.R56, with typed reasons such as codex.R93). Live reads are bounded to 3 s. Agent-socket views omit the
  native key (service.R13); the owner's carry it. `you` marks the caller.
  Test: `TestRosterScopeFollowsRepository`.
- roster.R8: `agents` with `agent`, and `agent show`, read one agent by
  handle (anywhere) or name (in the scope): its view, its open tasks (an
  executor's in its context, a session's as role holder or as the peer
  they are assigned to, under any of its handles) and activity.
  The caller sees the ids of the tasks it holds and only counts by state
  for the rest, since a task id is a claim capability (service.R18); the
  owner sees every id. Activity is an executor's last 20 timeline lines
  (`journal`; a line of a task the caller does not hold has no id), or a
  session's current or last turn from its plugin: prompt (1 KiB), steps
  (10, one line each), last text (4 KiB), control characters removed. A
  live pull session is asked first, bound to the waiter generation read:
  only that waiter's next poll returns at once with `report`, and the
  read waits up to 2 s for its report, stops when the waiter is replaced
  or released, and returns the latest record read, never its first
  snapshot. A request is for every read that waits: no read withdraws it, a
  newer ask extends it, and the poll takes it, or its time passes
  (`TestAReadLeavesTheOthersAsk`). It lives in memory only. The
  owner's views also carry the session's MCP era (`mcp`, daemon memory
  only, mcp.R21). An executor's view has `workspaceName`,
  `workspaceTitle` (its display name, when it has one) and
  `workspacePath` (task.R60); `repository` is the roster key
  (R4), which `agent show` prints. Tests: `TestAgentShowScopesTaskIDs`,
  `TestAgentActivityHidesOthersTaskIDs`,
  `TestRosterStatusFromTrustedObservations`,
  `TestAgentShowAsksTheSessionToReport`, `TestAgentShowStopsAtANewWaiter`,
  `TestWorkspaceSharedByReviewer`.
- roster.R9: The MCP tool `agents` returns one compact line per agent
  (handle, name when it differs with its `nameSource` and, when another
  listed agent shares it, the short id, status, reason, kind, harness, profile, cwd,
  you, lastActive as an age, step, R20) with `scope` and `notCovered`; with `agent` (a handle or a name) it returns that agent's full view (R8), and `gone` with it is `invalid_argument`. The CLI
  `agent list` uses `--cwd`, by default the current directory, for the
  repository scope, and prints daemon text as safe single lines. Tests:
  `TestCodexThreadJoinsTheRoster`, `TestNounVerbCommands`.
- roster.R53: A roster read (`agents`, one agent, a registration's view)
  reads the contexts of its executors in one query (`StatusContexts`),
  for the high-permission mark (discovery.R6) as the status reads it.
  Before, each executor's view read its whole context (six statements:
  its session, workspace, the workspace's open turn and other contexts):
  the menu bar reads up to 500 entries every 5 s, so that cost a large part of
  the daemon's CPU. Test:
  `TestOriginFollowsNestedDelegation`.
- roster.R54: Where a session was made (A19). A registration that does
  not give a surface (a Codex thread: its first call, enumeration, a
  load's bind) finds the session under any surface and creates a new one
  as `cli`. A `harness.MadeInReader` plugin's roster read then records the
  harness's raw value (`made_in`, at most 128 bytes, one line) and the
  surface it maps to, once (`SetMadeIn`): only while none is recorded,
  only a surface the plugin declares (harness.R90), and only when no other
  entry of the harness and native key holds that surface; the handle keeps
  the surface it was minted with. A recorded session is not read again.
  The read that records it returns it (a list, a show, the status: the
  entry as committed). The view gives `madeIn`; `agent show` prints it as
  "made in". It says where the session was made, not where it runs now, so
  no text names a place from it (harness.R90). Tests:
  `TestMadeInMovesTheSurfaceOnce`, `TestMadeInKeepsTheIdentityUnique`,
   `TestRosterRecordsWhereASessionWasMade`.
- roster.R57: An originator can have an entry per surface of its session.
  Its current agent is the entry registered last (`currentAgentSQL`, the one
  place that picks it), by `agents.registered`: a registration that makes a
  session's entry or updates one gives it the next number of its originator.
  No clock and no row id orders them, and a name, a place, a contact or an
  end is no registration. A reader that must reach the session takes the last
  active entry: the originator's handle in a prompt and for an ask
  (messages.R12), a peer steer's sender (messages.R18), a schedule's reply handle.
  One that names or reads it takes any state: an assigned notice's sender, a
  digest (service.R215), a harness session id (task.R244), a handoff, a usage
  series' repository (task.R178), and a registration without its surface
  (R54) or on a role that has no entry for its surface. Ledger step 123 gave
  the entries of each session the order of their last update; a wrong order
  from a clock that went back stays until the next registration. Tests:
  `TestCurrentAgentAfterTheClockWentBack`, `TestCurrentAgentPlan`,
  `TestRegistrationStep`, `TestDigestNamesTheCurrentHandle`,
  `TestHandoffAnswerNamesTheCurrentEntry`.

## Code map

- `internal/task/agents.go`: the table's records, registration, waiter-fenced reports, reads and executor status.
- `internal/service/agents.go`: scopes, enumeration, status from observations, names, views, register and observe operations.
- `internal/cli/agents.go`: `agent list`, `agent show` and owner-only `agent forget`.
- `internal/service/joined.go`: join, the per-call handle check and leave; `internal/mcp/joined.go`: the `join` and `leave` tools and the client mapping.
