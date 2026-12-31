# Service: roles and native sessions

## Purpose

Two directions, each with one mechanism: session -> role only where a caller's
identity enters the daemon, and
role -> native session only through `nativeOf`. Consumers of provenance
resolve nothing. Part of the service module (service.md).

## Rules

- service.R122: Role -> native session has one accessor, the ledger's
  `NativeOf` (task.R136); the service's `nativeOf` adds the plugin. The
  roster, prompts, inputs, stops, hooks, loads, the owner's originator list
  (`native`), the push dispatcher and the owner's agent view
  (`nativeKey`) use it. A conversation source takes the native session and
  the address from one snapshot per read; a live read whose role is now
  served by another session answers that session's fresh tail. A failed
  read gives no plugin, so the caller refuses or skips. No production code
  splits an originator on ":" (harness.R39). Tests:
  `TestRoleBindingFollowsContinuation`, `TestRoleBindingOpenViewFollows`.
- service.R123: A caller's session key resolves to its role only where
  its identity enters the daemon: `ResolveCaller` at the MCP call entry
  after a binder named the caller (`op`), in a binder's liveness read, in
  the MCP turn hook and in `OpenPrompt` (which returns the role to the
  prompt hook); a waiter's registration resolves in the ledger's
  registration or link. A bound session acts as its role; a retired one is
  `permission_denied` with the pointer to the session that serves its role; a session with no binding row is its own role. It applies only to
  plugins that verify continuations. Every other request names the role
  as it is: the Mod's view and plumbing take the role it registered under
  (claude.R77), and the owner names a target role. Tests:
  `TestRoleBindingFollowsContinuation`, `TestRoleBindingRetiredRegistrationRace`,
  `TestMCPCallEntryResolves`, `TestContinuedRefusalMatchesTheMod`.
- service.R124: A link happens only at a session's first registration.
  While its plugin implements `harness.Continuations` and the session key
  has no record in the ledger (task.R138), `RegisterWaiter` asks the
  plugin for the session's parent (`ContinuedFrom`, from the waiter's
  address or cwd, claude.R75); a found parent is linked in the ledger's
  transaction (task.R137), and the waiter registers under the parent's
  role before any roster write of the session. No parent, a refused link
  or any later registration leaves the session its own role; offer and
  claim serve that case. Tests: `TestRoleBindingNeedsAVerifiedLink`,
  `TestRoleBindingFollowsContinuation`.
- service.R125: The roster target is the role: `RegisterAgent` registers the
  native session `nativeOf` gives under the caller's role. A sender, a
  federation `From` and a forward name the role's handle and role. The
  owner's agent view carries the role as `originator`; the menu bar keys a
  session's liveness by it. Test: `TestRoleBindingFollowsContinuation`.
- service.R135: One identity-entry rule for an originator a caller names
  as it is (`CheckCaller`), shared by both sockets' request entry
  (`checkedEntry`, local.R66: each request that can write, every name an
  `originator` or schedule `route` key gives in its query or body) and
  the MCP explicit mode (`Checked`, at each call). A
  harness session key (the prefix of an attached plugin) is accepted only
  when it has a delivery record (an `originators` row, deleted only by
  a handoff, which binds the key: task.R255);
  else it is `invalid_argument`: the key "can be used only after that
  session registered", or, for a bound session, names the role it serves.
  A plugin's own binding is not checked: the routes that resolve a session
  key themselves (registration, a prompt hook's open, the MCP relay) and a
  harness binder's calls. Reads (GET) create nothing and are not checked.
  Other originators are unchanged. So no work exists under a key before
  its first registration, and a key accepted here is never linked
  (task.R138): an explicit call cannot resolve before a link and commit
  after it. Tests: `TestCheckCallerNeedsTheFirstRegistration`,
  `TestEntryRefusesAnUnregisteredSessionKey`,
  `TestMCPExplicitModeNeedsTheFirstRegistration`,
  `TestScheduleCommandsThroughTheDaemon`.
- service.R211: `CheckCaller` refuses a roster handle named as an
  originator (`invalid_argument`), unless it is that entry's own
  originator or a value the ledger already knows as an originator
  (`task.KnownOriginator`: a delivery record, a roster entry's
  originator, a task's originator or route, a message's, a schedule's
  route or key owner), whose work an exact retry must still reach. The
  other side: `mintHandle` never mints a handle that is a known
  originator, checked in the insert's transaction. The refusal names the
  originator the entry records (a plugin session's role,
  `joined:<handle>` for a joined session): "is a handle, not an
  originator. Its originator is ...: give that"; an entry without one
  (an executor) gets the first sentence only. Work stored under a bare
  handle would reach no session: no notice, and the session's reads say
  not found. A value that is neither known nor a handle when
  checked can still be minted before its request commits (24 random
  bits; accepted). Tests:
  `TestScheduleOfAJoinedSessionNeedsItsOriginator`,
  `TestLegacyHandleScheduleWarnsUntilClaim` (joined, plugin and executor
  handles), `TestEntryRefusesAHandleAsTheOriginator`,
  `TestHandleNeverEqualsKnownOriginator`; a known originator that equals
  a handle: service.R212's test.
- service.R244: `Caller` (`GET /v1/caller`) answers which session a CLI
  command's shell belongs to: the session key resolves as at every identity
  entry (`ResolveCaller`) to its role, with the roster entry's handle and
  name, or to the refusal of a retired session. A session whose waiter was
  released or whose roster entry ended is a `conflict`: a shell can outlive its
  session. A session without a delivery record gives an empty answer. Test:
  `TestCallerIsTheSessionOfAShell`.
- service.R226: `Handoff` (owner socket only; `POST /v1/sessions/handoff`)
  continues a session in a new one on the owner's word (task.R255); the
  old session may still run. The request has a key (1 to 256 bytes): an
  exact repeat (same key, From and To as given) returns the recorded
  answer before any name or handle is resolved, since they resolve
  otherwise after the handoff (task.R257); a resolution that fails reads
  the key again, since a concurrent exact repeat may have committed
  between the lookup and the resolution. To is a handle (the session
  that serves its role now) or a native session id of an attached plugin
  the ledger knows; From is a handle, such an id, or a recorded name
  found by a direct lookup over every session entry other than To's own
  (`SessionsNamed`, at most 10 listed): more than one match is
  `conflict` with the handles. Both must be sessions of one plugin that
  implements `harness.Continuations` (only those resolve a session to
  its role, R123); else `invalid_argument`. The answer gives the harness,
  both native ids, the role, the role's handle and its name now, and the
  key. Each refusal (task.R256) is a plain sentence with the next step.
  Tests: `TestHandoffMovesTheRole`, `TestHandoffRepeatBeforeResolving`,
  `TestHandoffConcurrentExactRepeat`,
  `TestHandoffNameChecksEveryEntry`, `TestHandoffNeedsBindingHarness`.
## Code map

- `internal/service/roles.go`: `nativeOf`, `ResolveCaller`, `CheckCaller`, `Caller`, `retired`, `linkWaiter`.
- `internal/service/handoff.go`: `Handoff`, its resolution of From and To.
- `internal/local/entry.go`: the sockets' `checkedEntry`; `internal/mcp/binder.go`: `Checked`.
- `internal/mcp/originator.go` (`op`): the MCP call entry; `internal/mcp/relay.go`:
  the binder's liveness read; `internal/mcp/hook.go`: the turn hook.
- `internal/service/conversation_sources.go`: `sourceTarget`, `sourceLive`;
  `internal/delivery/dispatch.go`: the push target; `internal/harness/codex/integrate_status.go`:
  `threadReady` uses the daemon's `native`.
- `internal/service/originators.go`: `RegisterWaiter`, `Liveness`;
  `prompts.go`: `OpenPrompt`; `agents.go`: `RegisterAgent`.
