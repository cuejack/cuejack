# Architecture

Implemented contracts live in the module pages (`map.yml`); this page shows how
they fit together, the reliability model they share and the direction that is
not implemented.

## Local shape (implemented)

```text
originator agent ──stdio MCP──▶ cuejack mcp ─┐
human / scripts ───CLI─────────▶ cuejack ────┤ agent.sock   owner.sock ◀── owner CLI
                                              ▼
       daemon: service, ledger (SQLite), executor driver, push dispatcher
                                              │ host.sock per session (_cuejack/* JSON-RPC)
                                              ▼
       host: one detached process per executor session, durable journal
                                              │ ACP over stdio, adapter in its own process group
                                              ▼
       official ACP adapter (Node) ──▶ installed claude / codex
```

- The **service** owns every client operation and its authority; the socket a
  request arrives on sets the role ("Same-account trust" below). CLI and MCP share
  its operations and semantics.
- The **ledger** owns every state transition. The **executor driver** starts or
  reconnects hosts, relays prompts and controls, and imports host journals. A
  **host** never touches the ledger; daemon lifetime does not bound execution.
- One **context** is one conversation served by one executor session, in a
  **workspace**: an object of its own, created first or by the delegation,
  that other contexts may share (a worker and its reviewer). It is a git
  worktree created before its first session starts and cleaned up after
  the last of them closes without discarding work, or a directory used as
  it is.
- An executor reports with `task_done` through the **executor bridge**
  (`cuejack mcp --executor`) to its own host, so a report never needs the daemon.
  The bridge also reads tasks through the local agent socket within the
  executor's originator and workspace scope (service.R119-R121).
- **Originators** reach the agent socket through `cuejack mcp`. Plugins, bound
  by originator-id prefix, deliver notices: Codex by push into the thread through
  its app-server, Claude Code through its Mod's waiter. Any originator can pull
  with `notices`.
- **Profiles** are owner configuration: adapter command, settings and
  permission policy; next-turn limits are owner `providers` configuration.

## Reliability model

The executor submits a structured report; the originator decides whether it meets
the task. `completed` means a report is stored, not that the originator received
or accepted it. Progress, approvals, receipt and acceptance stay distinct facts.
Agent instructions stay short (task identity, brief, the report to send); recovery
bookkeeping belongs to the service and the host, and no model is woken merely to
copy a result.

| Step | Recovery | New model request by Cuejack |
| --- | --- | --- |
| Repeated `delegate` / `send` (same key, or identical within 10 minutes) | Return the original task or message | No |
| Attempt committed, prompt reply lost | Resend with the same nonce; the host returns the original turn | No |
| Host journal import | Re-read from the ledger cursor; a page applies once | No |
| Daemon restart with a live host | Reconnect, read the journal; never relaunch or reload | No |
| Host restart or adapter loss | Host recovery: `interrupted` (receipt found, stop proven) or `uncertain` | No |
| `uncertain` | Blocks the session until owner resolution | No |
| Owner resolution | Host-confirmed once execution is gone; the task waits for a message (or ends canceled) | No |
| Cancel before the host received the prompt | Host records it by attempt and nonce; the prompt is never sent | No |
| Push digest with no confirmed receipt | Never resent by itself; notices stay pullable; the owner may release it | No |
| Message after a wait | A new attempt, from the originator's explicit input | Yes, explicitly |
| Retry or rework after a terminal task | A new task in the same context | Yes, explicitly |

The ledger commits each attempt with its nonce and text before the daemon calls
`_cuejack/prompt`; the host fsyncs its prompt intent before the first byte reaches
the adapter. A crash between them can leave an attempt pending, which is resent
only with its original nonce. Turn ends, stop evidence, recovery verdicts and
reports are host journal facts the ledger imports, never infers. A report is
attributed by the attempt id its prompt named, so a late report lands on its own
attempt and otherwise arrives as an update.

Cancellation is a request, not an observation: a running turn stays `working`
until the host's stop evidence (a forced `cancelled` stop reason is not), and a
report that arrives first wins. Owner resolution records the owner's verification
that uncertain work stopped; it stops nothing and re-runs nothing.

The tests exercise process crashes, not power loss or disk faults, and no
exactly-once external effects are claimed. SQLite runs in WAL mode on a local
filesystem; one ledger file is not a network-shared or replicated database.

## Notices and delivery

- One durable notice stream per originator, with stable ids. Reading never
  acknowledges; ack is receipt, separate from accepting a report.
- Triggers are an explicit report and the host's trusted idle observation (an
  ACP turn ended without a report). Idle is not success. Observations are tied to
  their attempt; approval waits and unknown state are not idle; a new attempt
  supersedes unread idle notices; a report after a delivered idle notice arrives
  as an `update`, never as a second execution.
- A push delivers one digest of what is pending, up to a limit; the rest stays
  pending for the next, and a steering message goes alone. It counts only a
  confirmed receipt; a send whose receipt never shows is not repeated unless the owner
  releases it. Pending notices of an unavailable originator wait; only an
  explicit `claim` moves a task's originator role.
- Delivery never types into, clears or submits a human's draft. It uses a
  structured session input (Codex `turn/start` through the app-server; the Claude
  Mod's `prompt.submit` only while no turn runs), never terminal keystrokes.
- Executor approvals go to the orchestrating agent, which answers with the
  adapter's offered options or escalates to the owner. Failure or disconnection
  leaves a request pending, never approved.

## Integration boundaries

- **Southbound ACP.** Executors run through maintained ACP adapters in hosts.
  The host is harness-neutral; what differs per harness (the Codex flag
  wrapper, the bridge's tool names, the discovery home) comes from the
  hosted plugin. A missing optional capability is an explicit error, never a
  silent fallback.
- **Northbound A2A.** Task states use A2A TaskState names; attempts, generations,
  receipts and acceptance are Cuejack extensions. No A2A task endpoint;
  tables use a v1 subset: Agent Card and `SendMessage` (table.R14, table.R15).
- **Harness plugins.** One plugin per harness (`internal/harness/*`)
  implements the hosted capability, the attached one (call binding; push or
  pull delivery) or both, and the install and configuration steps
  (harness-integration.md). The core knows the capability interfaces, not
  harnesses; only `internal/cli/plugins.go` names plugins (gate
  harness.R61). It builds the one registry and passes it to every user
  (harness.R113). Names, logos and short model names on the owner's
  screens come from the plugins (harness.R114, R142).
- **Same-account trust.** Originator ids are routing metadata, task ids act as
  capabilities, and the agent socket confines an agent only under a sandbox.

## Not implemented

- A gateway with device identity and routing, plus an A2A task endpoint and push config (tables carry only an Agent Card and `SendMessage`). Where authoritative task records,
  queues and reconciliation live is open; define it before remote submission and
  never keep two independently authoritative task records. A gateway can be
  self-hosted; Vercel is an optional HTTP target, not a dependency; native
  execution stays on the execution device. Public remote MCP with OAuth
  consent is implemented (remote.md, remote-oauth.md, relay-ingress.md).
- Remote Control: authenticated links to selected sessions, revocable without
  ending the local session, with input ownership defined before remote writes.
  The daemon's side and the relay are done (features.md); the phone app is not
  in the beta.
- More owner clients, beside the menu bar and the Claude Code pane
  (features.md). Any such client reads the owner socket (status API, settings) and is never a
  second settings store.
- Windows support, and resuming a Claude Code background session after the
  supervisor's idle stop (no trusted signal exists).

## Deployment and repository direction

One product repository holds the daemon, CLI, protocols, MCP servers and, later,
the gateway and clients, with independent release artifacts as needed. An
owner's deployment configuration may live in a repository of its own, referencing released
artifacts; it has no Cuejack gateway yet. A host-native daemon uses the host's
CLI installations and workspaces; hosting a gateway on one of the owner's Macs would make
remote access depend on that machine.

## Prior art reviewed

Source-reading references, not runtime validation:

- [Paseo](https://github.com/getpaseo/paseo/tree/73d25317a433caa60504dd11fcee05f6c932b6cc):
  simple agent operations and structured finish notifications; its subscriptions
  are in memory, not a durable outbox.
- [Orca](https://github.com/stablyai/orca/tree/5706d144b71fa09e23caf95c4f558901a45b9843):
  durable mailbox plus a short pointer, waiting-consumer priority, coalescing and
  ambiguous-send recovery; its PTY path does not protect an unsubmitted draft.
- [Herdr](https://github.com/ogulcancelik/herdr/tree/d6b40d4edd550ccea081f089605a64314f8c8b27):
  PTY hosting and attach; semantic agent state still needs per-harness adaptation.
- [Happy](https://github.com/slopus/happy/tree/7f51be1eb905e0bbe40c0f67e9e348667e87ec69):
  explicit local/remote ownership transfer; a later reference for remote access.
- [Pi Durable](https://github.com/earendil-works/pi/blob/v1.0.0/packages/durable/README.md):
  intent before execution, replay only where declared safe, interrupted work hands
  over partial output (applied as the host's replay classes).
- [Claude Remote Control](https://code.claude.com/docs/en/remote-control):
  inspiration for later remote access to a local session.
