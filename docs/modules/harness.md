# Harness plugins

## Purpose

The core's view of the coding-agent harnesses. Every session is an agent;
what differs per harness is how Cuejack connects to its sessions. One
plugin per harness (`internal/harness/claude`, `internal/harness/codex`)
implements the capabilities it supports, and may support only one:

- **hosted** (`harness.Hosted`): Cuejack launches and drives the session
  through its ACP adapter (host.md, host-profiles.md). The plugin gives the
  seed catalog, the check of a profile's `path` and `config`, the adapter's
  environment and generated files, how the executor bridge is attached, and
  the discovery home.
- **attached** (`harness.Attached`): the owner runs the session. The plugin
  binds its MCP calls (`Binding`, mcp-originator.md) and delivers notices to
  it (delivery.md). Push, `Moder` and `Turns` are the wake layer: optional
  per plugin and replaceable (decision "MCP is the one required interface").

The Go declarations are the source; each capability's file:
`harness.go` (Plugin), `hosted.go` (Hosted), `attached.go` (Attached,
Pusher, Session, Moder, Turns, Inputter, Stopper, ReceiptTurner, Observer,
Stepper, Enumerator, Namer, ClientRecognizer, Ringer, Withdrawer),
`bind.go` (Binding, Binder, PushChecker), `wakes.go` (Waker, WakeReader),
`conversation.go` (Conversation, CuejackCalls), `load.go` (Loader, LoadLink,
HookObserver), `sizes.go` (SessionSizer, SessionDeleter), `usage.go`
(UsageReader, UsagePusher) and `limits.go` (LimitReader, TurnLimits,
ErrorStreamer), all in `internal/harness`.

Conversations (harness.R10, R20, R26, R28-R30) are in
harness-conversation.md; change hints (`ConversationChanges`, harness.R32)
in harness-conversation-changes.md.

The package imports no other Cuejack package. The plugins import it,
`internal/task`, the embedded Claude Code plugin, and (Codex only)
`internal/delivery` for its wire encoding. So any core package's external
tests (`package x_test`) can load them; a same-package test of `delivery`
cannot import the Codex plugin. Only `internal/cli/plugins.go`
names plugins.

Owner input and stop (harness.R9, R11, R36-R38) are in
harness-owner-input.md; chat folder labels and tool names (harness.R33-R35,
R45, R46) in harness-names.md; limits, streamed failures and agent
recognition (harness.R59, R60, R62) in harness-limits.md.

## Rules

Loads, hooks, processes, session deletion (R16-R19): harness-sessions.md.
Credentials (R42-R44): harness-credentials.md. The sign-in state (R137-R139): harness-signin.md.
Capability table, integrations, map (R83-R88): harness-capabilities.md.
Executor token usage (R48-R49): harness-turn-usage.md.

- harness.R1: The registry holds plugins by name and finds each capability
  by its own lookup: `Hosted`/`HostedNames` (sorted) for providers, `For`,
  `Get`, `Names` and `Pushers` for attached plugins, `Binding` for call
  binding. A hosted-only plugin binds no originator; an attached-only one
  is no provider. It refuses a plugin with neither capability, a duplicate,
  a name that is not lowercase, an unknown kind and a push plugin that
  cannot open sessions. A provider without a hosted plugin is unknown.
  Test: `TestRegistryCapabilities`.
- harness.R113: There is one registry in a process and one way to it: the
  composition root (`internal/cli/plugins.go`) builds it, `Run` gives it to
  every command (`env.plugins`), and each user gets it as a parameter or
  when it is built: the service, the host process (`host.Run`,
  `host.RunDelete`), the profiles file, the executor driver
  (`Options.Plugins`), discovery, the MCP servers, the owner's web view and
  the menu bar. No package keeps a registry of its own, so no start-up order
  exists. A plugin never sees the registry: what it needs of the others, the
  environment of the processes it starts, it gets when it is built
  (harness.R44). Tests: `TestRegistryCapabilities`,
  `TestPluginProcessesLoseForeignCredentials`.
- harness.R2: The hosted capability holds everything that differs per
  harness for a hosted session; the host is otherwise harness-neutral
  (host.R12, R16). `Check` validates a profile's `path` and `config` and
  adds the plugin's built-in settings; `BridgeTools` names the bridge's
  tools for the host to auto-allow; `BridgeInSession` false means
  the plugin attaches the bridge itself, in `LaunchEnv` (Codex, through
  its wrapper) or in its session `_meta` (Claude, claude.R112);
  `LaunchEnv` variables override inherited ones; `HomeEnv`,
  `PrepareDiscovery`, `OwnerEnvPrefixes` and the optional `TempEnv`
  (harness.TempEnver) shape the discovery run
  (discovery.R1); `Without` names what a checked launch turns off on
  purpose, for the profile listings (host.R40). Steer support stays read from the adapter's `initialize`
  answer (harness-neutral ACP), never from a plugin. Tests:
  `TestHostedClaude`, `TestHostedCodex`, `TestProfiles`,
  `TestDiscoveryEnvIsAnAllowList`.
- harness.R3: The originator server of `cuejack mcp --client NAME` builds
  the plugin's binder from `BindOptions`: the home (only for a binding
  that `TakesHome`; Codex's, `--codex-home`), the
  server's log and the service's register, join and liveness calls
  (no join inside an executor session). A binder refuses with a
  `*BindError`, which the MCP server returns as `permission_denied`, or
  `invalid_argument` when it marks the arguments (mcp.R6). Tests:
  `TestBindingHome`, `TestBindingUsesLiveness`,
  `TestClaudeBindsLiveSessions`.
- harness.R4: Tests and smoke clear every variable a hosted plugin sets for
  its adapter (`LaunchEnvNames`) and point each plugin's `HomeEnv` at a
  temporary home. `internal/testenv` and `scripts/smoke.py` cannot import
  the plugins, so their lists are literal, and a test keeps them equal to
  the plugins'. Test: `TestTestEnvCoversHostedPlugins`.

- harness.R5: A joining MCP client (the join mode, roster.R11) is named by
  the attached plugin that recognises its clientInfo name
  (`ClientRecognizer`; the registry asks in name order): the Claude plugin
  names `claude-ai` the Claude client on the desktop surface. Any other name
  gets the core's generic naming, which knows no harness. Test:
  `TestClientIdentity`.

- harness.R6: Behind a relay (mcp-relay.md) the daemon builds a
  connection's binder from the relay's descriptor alone: `Home` is the
  descriptor's `home`, which the relay took from its configuration (Codex:
  `--codex-home`, else its own `$CODEX_HOME`), and `Getenv` is nil, so the
  daemon's environment never names a home; the executor marker drops
  `Join` (harness.R3). A descriptor with a home is refused unless its
  client's binding declares `TakesHome` (Codex yes, Claude no). Tests:
  `TestRelaysNeverCrossRoute`, `TestRelayHomeOnlyForAHomeBinding`.

- harness.R8: An `Enumerator` returns only native ids read successfully at
  its address in the request's `Pass`, including partial results. This is
  delivery-address evidence for a push plugin (originator.R9); the service
  gathers all addresses before registration, rejects ambiguity and fills
  only an empty originator address. Call registration remains authoritative.
  The service passes the reading daemon's state directory and binary
  (`harness.Daemon`, from its setup facts; empty when unknown).
  Tests: `TestEnumerationRegistersNewThreadAddress`,
  `TestEnumerationKeepsCallRegisteredAddress`,
  `TestEnumerationAmbiguousHomesRegisterNothing`.
- harness.R56: An `Enumerator` names an address's `Place`: where it lists
  sessions, as a person reads it (a Codex home's path), never the
  address's JSON. Homes the roster cannot list give one line per plugin
  and reason: "Cuejack cannot list the <plugin> sessions in <places>.
  <the plugin's reason>" (roster.R7), with its parts typed in `unlisted`
  (status.R16). An Enumerate error that is a `Gap` also gives a short
  reason (at most 80 bytes) for a list. Tests:
  `TestCodexPlaceIsThePath`, `TestCodexHomeWithHooksIsNotAGap`,
  `TestUnlistedHomeNamesItsUnknownSessions`.

- harness.R12: A plugin whose step costs reads implements `Stepper`
  (roster.R20): `Steps` reads the current steps of working sessions and
  nothing else. The service calls it only after every status read of the
  request, with what is left of the request's `Pass` budget; a missing
  step changes no status. `Observation.Step` is only for a step the
  status read already gave (Claude's ring). A step is a `harness.Step`:
  the activity line the plugin gives for that call, with the label and
  ends the service cuts the step out by (roster.R20). Test:
  `TestStepsNeverStarveAStatus`.

- harness.R14: A `Ringer` is a push plugin that can wake a session it cannot
  push into. The dispatcher calls `Ring` only while notices are pending and
  delivery is allowed, with the `Open` or `Ready` error and the sequence of
  the newest pending notice, and shows the status it returns
  (originator.R16). The plugin decides which errors it wakes for, and it
  wakes at most once for the same newest notice, also when a wake's outcome
  is unknown. Tests:
  `TestDispatcherRingsOnlyOutsideTheSharedServer`, `TestOtherCausesNeverRing`.

- harness.R15: A `Withdrawer` takes back its own queued wake of a session
  after the session's hook took the notices. The service calls it once per
  handoff, and after an agent's own ack that leaves no unsent notice
  (codex.R47), in the background after the ledger committed it, with
  the originator's registered address; the hook's answer never waits for it,
  and nothing retries it (codex.R24). At most one withdrawal runs per
  originator: a handoff while one runs asks it to withdraw once more when it
  ends (a wake may have been queued after its list), so a burst of handoffs
  makes at most two in a row and never a queue of goroutines. Each is bounded
  by 15 s. Tests: `TestHookAnswerDoesNotWaitForTheWithdrawal`,
  `TestWithdrawalsCoalesce`.

- harness.R61: Harness-specific code stays in its plugin. A production
  Go file of the repository tree (every `*.go` but tests, any platform
  or build tag, outside the named non-production subtrees: `.git`,
  `_references`, `.claude/worktrees`, `testdata`) and
  `internal/harness/<name>/` whose code names a harness (the plugin's
  name, agy's command, or a prefix that a plugin declares in
  `OwnerEnvPrefixes`) fails the gate: an identifier, a string literal without a space once its escapes
  are decoded (an import path, a key, a value compared with), or one
  value of a struct tag. Comments and prose do not count. The gate's
  allow list names each file that still may, with its reason and, unless
  it is the composition root or test data, the number of places: one more
  fails, and so does a listed file that names fewer or none. The words of
  prose are not checked: help text may name a harness as an example, and
  no exact rule tells an example from a display name. It
  guards against accidents, not against an author who hides a name: a
  string built from parts, an escape inside a struct tag's value,
  runtime input and generated code not in the tree are outside it.
  Tests: `TestNoHarnessNameInCore`, `TestHarnessNameGateSpellings`,
  `TestProductionFilesSeeEveryPlatform`.

## Code map

- `internal/harness/load.go`: the load capability and the hook observer.
- `internal/harness/process.go`: the process check.
- `internal/harness/harness.go`: `Plugin` and the registry; `internal/cli/plugins.go`: the one that is built.
- `internal/harness/hosted.go`, `env.go`, `catalog.go`: the hosted capability, the bridge and role environment, the catalog types (host-profiles.md).
- `internal/harness/attached.go`: the attached interfaces: delivery kinds, push sessions, modes and turns, roster reads (delivery.md).
- `internal/harness/bind.go`: call binding.
- `internal/harness/wakes.go`: the optional wake capability of a hosted plugin (host-wakes.md).
- `internal/harness/limits.go`: the neutral `Limit` and the optional limit and failure capabilities of a hosted plugin (limits.md); `roles_gate_test.go`: the harness-name gate.
- `internal/harness/{claude,codex}`: the plugins (claude-code.md, codex.md); `internal/harness/seedtest`: the seed check (discovery.md).
