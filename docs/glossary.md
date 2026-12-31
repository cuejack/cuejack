# Glossary

- **Task:** persisted request for work, identified independently of execution. Its
  state uses A2A TaskState names.
- **Context:** one conversation (A2A `contextId`) served by one executor session;
  follow-up tasks join it. A peer context has no session: its tasks go to a
  live peer session (**Peer task**).
- **Swarm:** several executors on one task (swarm.md): one public parent
  task for the caller, with no session or attempt, and per **member** an
  ordinary executor task in its own context, held by the parent. The
  **finalizer** is the member whose report becomes the parent's result
  (its **publication**).
- **Attempt:** one prompt sent to the executor session for a task (its brief or a
  message), with its own nonce; not proof of execution.
- **Generation:** a task's execution epoch. Only a host-confirmed owner resolution
  of uncertain work starts a new one; its first attempt comes from a message.
  Not A2A 1.1 `Task.generation`, a counter of every change of the task; a
  wire would map that from `tasks.version`.
- **Request key:** originator-scoped idempotency key for `delegate` and `send`.
- **Object (file):** the bytes of an attached file, named by SHA-256, one
  immutable file per Mac (files.md). It grants nothing.
- **Use (file use):** one row of `file_uses` per item that carries a file
  (a brief, a message, a report, a reference): the only grant of the file,
  with its own end. Its path is the shared path.
- **Shared path (file):** `<state>/files/in/<sha256>/<name>`, the one
  read-only file that every recipient of that content and name gets
  (files.R3).
- **Part (file):** the bytes of a file that arrived so far from a paired
  Mac, `<state>/files/part/<peer>-<sha256>`; only a complete one whose
  bytes match its hash becomes the object (federation-files.md).
- **Result (report):** the executor's structured `task_done` report, or a daemon
  result when the turn never started; a declaration, not independent acceptance.
- **Typed report fields:** the optional, validated fields of a `task_done`
  report: a reviewer's `verdict` (GO or NOGO) and `findings`, the `head` it
  saw, and the checks `run` and `notRun`. A field left out is unknown, never GO.
- **Approved head:** the head of a branch's latest report with verdict GO.
  It is not the branch's head now; the branches view shows both.
- **Branches view:** `tasks` with `view: "branches"`: the orchestrator's one
  status read and resume digest, one entry per open workspace.
- **Event:** ordered durable record of a ledger transition, not a delivery receipt.
- **Relay/gateway:** future device routing and remote entry service.
- **Grant:** the owner's permission for one application or installation to call
  the remote MCP endpoint, with one bearer token; the principal its calls and
  joined handles belong to. Revocation is final.
- **Connected agent:** an `app` grant, whether its credential came from the
  OAuth consent or `cuejack remote grant` (remote.R23). Its scope is Use all
  my Macs and Risky steps (service-grants.md).
- **Channel:** a connected agent's platform as a plugin (harness.Channel)
  that wakes the agent's conversation: the agent subscribes a handle, and
  each notice digest is pushed to the subscription's target
  (remote-channels.md). The OpenAI plugin's is MCP Events (openai.md).
- **Connection request:** an agent's OAuth authorization request that waits
  for the owner; the owner answers it by its short code (remote.R18).
- **Risky steps:** a connected agent's level: Ask me (no high-permission
  mode; only the owner decides its executors' approvals), Let its agents
  decide, Never ask (service.R72, service.R73). The level follows the
  whole task chain the agent starts (service.R71).
- **Machine:** another owner daemon paired with this one (federation.md),
  identified by its **machine id** (`mch_`); a **pairing** (`pai_`) is A's
  record of one, with its own X25519 key. A **machine grant** on B binds
  the paired machine's key, machine id and pairing id. An **invitation
  code** (`cjm2.`) carries B's machine id, relay, **federation room** (the
  table room B hosts at its relay for its paired machines,
  federation-transport.md), Mac key (the **pin**) and a one-time secret.
- **Table:** a group of Cuejacks of different owners (tables.md). The
  **host** created it and holds its roster, invitations and end; every
  other member is a **player**. A **temporary** table breaks up at its end, and
  every record of it is deleted on each side.
- **Owner key:** a Cuejack's X25519 key at tables, shown as its fingerprint;
  the roster names players by it.
- **Seat:** a session its owner put at a table (`table add`); the table sees
  its A2A Agent Card (name, harness, presence) in the host's **directory**. A
  **teammate** is another owner's seat, addressed by a qualified handle
  (`HANDLE#TABLE8`). A **table message** is an A2A `SendMessage` between seats,
  online only.
- **Table code (`cjt2.`):** an invitation: the relay and the table's room, the
  host's key, a secret and an end. It is a password until it ends or the table
  breaks up.
- **Ingress:** a Mac's public HTTPS route at the relay, `/o/{id}/…`
  (relay-ingress.md): the relay forwards each request over the Mac's
  ingress socket. The Mac's key gives the id; the owner turns it on
  (`cloudIngress`).
- **Phone room:** the room at the relay that a Mac hosts for its paired
  phones (relay.R120).
- **Room:** a hosted table's meeting point at Cuejack's relay (relay-rooms.md).
  The host opens it with the room secret, derived from its owner key and the
  table id; players reach the host through it, at the owner's relay
  setting (by default the public relay). It lives while the host is connected (at most 24
  hours per socket) and goes with the table.
- **History epoch:** a ledger's history (`hep_`), minted with the ledger and
  by each declared restore; a federation change names it, so nothing of one
  history applies to another. **Runtime id** (`run_`): minted at each
  daemon start.
- **Forward:** A's durable intent of one request to another machine
  (`fwd_`), committed before it is sent and used as B's request key:
  `sending`, `unknown` (no definite answer), `committed` or `refused`.
  B's **receipt** of a key commits with the request's effect; **settle**
  returns it, or writes a refusal that a delayed original cannot pass. A
  **reference** is A's copy of a task B committed, by B's machine id and
  task id, at the last **version** B confirmed. B's **link handle**
  (`link:<grant id>`) is the originator of the machine's tasks there.
  Its notices form B's **notice stream**, numbered per grant and epoch;
  A's **cursor** is the contiguous prefix it imported, then acknowledged.
  A **control** is a forward that messages, cancels or accepts a
  referenced task, **fenced** by the attempt and generation A last
  confirmed: B applies it only while the task is still at both. A send
  or message forward is **queued** (held) while B is away; a pairing's
  **line** is its queued, sending and unknown ones in order, which one
  **drain** sends (federation-outbox.md). A
  **machine view** is A's owner view of a paired machine: its runtime id,
  reachability, status revision and freshness.
- **Owner document:** each Mac's copy of the owner's settings shared by
  every paired Mac (owner-sync.md): one entry per key with a version, a
  hybrid logical clock (wall-clock ms, logical count, machine id); a
  **tombstone** is an unset key. The **conflict record** lists the
  values this Mac had set that a merge replaced; **Use mine** writes one
  again as the newest edit.
- **Quarantine:** a declared restore's state: no federation change until the
  owner's `machine release`. The **start gate** refuses a ledger that
  counts fewer daemon starts than `<state>/ledger.start`.
- **RC (Remote Control):** the owner's access from another device through
  the **native channel** (rc-channel.md): one Noise channel per device and
  Mac, on the owner web listener or through the relay.
- **Device:** a phone the owner paired by a one-time **pairing code**; its
  **device key** (the relay key) is its identity on the native channel.
  Revocation is final. The **pairing text** (`cjp2.`) carries the code with
  the Mac's identity, key and routes for the iOS app; the menu bar and `device enroll` on a terminal draw it as a
  QR code (rc.R29, rc.R30, rc.R50).
- **Connection record:** what the phone keeps of one connection attempt and
  its channel: times, outcomes and causes, no name or address (rc.R405).
- **Push (to a phone):** an Apple push notification that the Mac sends to
  a paired device when something waits for the owner (push.md). A hint,
  never the record. Not a push session and not push delivery: those give
  notices to an agent's harness.
- **Need (owner need):** an item that waits for the owner and that no agent
  can settle: the one selection `attention.Needs` for the menu bar and the
  phone (push.R1).
- **Push token:** the APNs device token a paired device registers on a Mac
  (`push.register`), with its APNs environment; one per device.
- **Push row:** the durable record of one item for one device (`pushes`):
  queued, sent, failed, expired, settled or dropped.
- **Live Activity:** the one iOS Live Activity of a phone that shows the
  owner's delegated work on all Macs (push-activity.md, rc-activity.md):
  the Lock Screen banner and the Dynamic Island. The phone starts it; one
  Mac, the sender, updates it by push. **Update token:** the activity's
  own push token, which the phone gives that Mac (`push.activity`).
  **Activity content:** the one document the Mac builds and the views
  draw (`ActivityContent`).
- **APNs key:** the owner's Apple auth key (`.p8`) with its key id and team
  id, imported on each Mac with `cuejack admin push-key`; it signs the
  provider token.
- **Provider token:** the short-lived ES256 JWT that proves the APNs key to
  Apple; used for 50 minutes, never logged.
- **Grace (push):** the 20 s an owner need waits before it becomes a push.
- **Owner input:** the owner's text to a session the user started, entered
  there as the user's own input (inputs.md); never a peer message.
- **Step kind:** the neutral word for what a tool call does (edit, read, run,
  search, look, web, page, screenshot, image, delegate, other), which the harness's
  plugin gives by the tool's actual name (harness.R115); the phone's folded
  steps are written from it (rc.R438).
- **Open input:** an owner input that its session's conversation does
  not carry as an item yet (inputs.R15); every answer of that
  conversation lists them, and the phone's pending bubbles are that list
  (rc.R219, rc.R221).
- **Schedule:** Cuejack's own timer (schedule.md): on its cadence it
  starts a new task from a delegate template, sends a peer message to a
  roster session (a **heartbeat**), or sends a followUp to an executor
  task. A **due** is one instant of its cadence; an **occurrence** is a
  decided due, a **run** if admitted, else a skip with a reason. The
  **cursor** is the last due decided and only moves forward; the
  **grace** is how late a missed due may still run. Its **route** gets
  its runs and notices; its messages come from a **schedule sender**,
  never the owner.
- **Routine:** one task its executor does periodically
  (schedule-routines.md): a task-target schedule with routine semantics
  sends each later **run**; the brief is run 1. Between runs the task
  waits (the **routine wait**: `working`, no idle notice), it sends its
  findings to its originator, and it ends with `task_done`. A run is
  **framed final** when no later run is admissible; a cutoff with none
  makes the routine **final-pending** until one **summary** turn.

- **Originator:** the caller a task's notices go to; same-account routing metadata,
  not authentication. A task's originator role (notices, reads, control,
  follow-ups) belongs to the delegating originator until a **claim** moves it to
  the claimer, under a new routing version. Every stored originator is a
  **role**.
- **Role:** the stable originator identity of an orchestration, stored in
  every row that names a caller and never rewritten. Its id is the session
  key of its first session (`claude:<id>`). Which native session serves it
  now is its **session binding**.
- **Session binding:** which native session serves a role now. A session
  without one is its own role. A verified continuation (Claude Code's `←`
  or `/bg`: the parent's transcript ends with `continued-in`) retires the
  parent and binds the continuing session to the parent's role: it takes
  the role's waiter and serves the role's handle (task-roles.md). Only a
  session's first registration links; a session already known to the
  ledger keeps its own role. A retired session is refused Cuejack tools.
  An owner's **handoff** (`cuejack session handoff`) writes the same
  binding on the owner's word, for a new session that has no work of
  its own.
- **Sighting:** what a plugin saw of a session's own process, kept with its
  roster entry until the next waiter registration: for Claude Code, a live
  session record's pid and `procStart` (claude.R29). Only a sighted session's
  gone process or record is end evidence.
- **Waiter:** a pull originator's session-side reader, such as the Claude Code
  Mod. It registers per load (the newest wins), polls its session's notices and
  keeps the session **live** while it polls.
- **Claim offer:** the tasks a forked session may claim: held by sessions of the
  same plugin with no live waiter, still running or with unacknowledged notices;
  each offered to a fork once.
- **Wake (background):** a harness record that an executor session will be
  woken by its own background work (a background task, a pending
  ScheduleWakeup, an ended task still owed its notification); journaled by
  the host (host-wakes.md). Not a ledger wake (task-wakes.md), which steps
  the executor driver.
- **Background item:** one item of a session's background work as ACP
  shows it: on v1 a tool call still pending or in_progress at a prompt
  response (`acp.OpenCalls`, host.R105); a v2 `background` list later.
  On a harness declared to come back after it (capability H21) each is a
  wake.
- **Asleep (executor):** an idle executor with nothing owed whose host
  stopped its adapter after the owner's window (host-sleep.md,
  executor-sleep.md); the host stays, and the next prompt wakes it by
  resuming the session. Presentation only: its status stays idle. Not a
  background wake.
- **Awake reason:** why an idle executor past its sleep window stays
  awake, one of a closed set (background processes, scheduled wakes, a
  cycle, an approval or question that waits, owed work, a harness that
  does not sleep, processes not checked; host.R91, executor.R47). Shown
  on its row as `idle · awake: …`; nothing is stopped for it.
- **Pre-wake:** starting a sleeping executor's adapter, without a prompt,
  on a signal that work is near: a routine's next run in 10 s or the
  originator reading a task of its context (executor.R29, host.R59).
  With no work within 5 minutes it sleeps again.
- **Leave-out list:** the owner's global list, per harness, of plugins and
  MCP servers of the owner's own configuration that hosted executor
  sessions do not load (setting `hostedLeaveOut`); everything else stays.
  It applies at each adapter start; the executor and the originator see it
  (harness-leave-out.md).
- **Waiting task:** a `working` task whose turn ended without a report
  while its session holds a wake; it keeps the session and ends with a
  report, at no-report or at its declared deadline (task-background.md).
- **Notice:** one durable fact for an originator (result, update, idle, interrupted,
  uncertain, approval, question, canceled) with a stable id.
- **Ask:** an executor's message to its originator with its `ask` tool: it
  needs an answer or an action. Immediate, never blocking. It is **open**
  while no later originator message reached its task and the task has not
  ended (computed on read; `askedAt`, "Asked 12 min ago" on Home).
- **Tell:** an executor's `send` to its originator: information, a queue
  message delivered now like every message. There is no routine class and
  no notification mode (Quiet and All were deleted on 2026-11-05).
- **Question:** an executor's question for its user, an ACP elicitation (a form
  or a link to open), held by the host until the originator or the owner
  answers it, a cancel closes it, or the adapter withdraws or loses it.
- **Digest:** one delivery of an originator's pending notices under an id derived
  from them. A push digest is delivered only by the session's confirmed receipt
  and is never resent by itself; the owner may release one that never arrived.
  A pull poll's digest records its handoff (`handed_at`): what the text
  said, with no receipt, apart from any push send of it (task.R240).
- **Session view:** the owner read of what Cuejack runs for each agent
  session and which notices it was handed, asked by the harness's own
  session id (service.R218).
- **Delivered (notice):** in the session's context: handed by a hook or a
  confirmed push digest (which also acknowledges it), or returned by the
  session's own notices read (task.R234), or, for a `canceled` notice of
  the route's own cancel, recorded so at once (task.R258). Automatic
  routes take only notices not yet delivered.
- **Acknowledgement (ack):** explicit receipt of a notice, independent of acceptance.
- **Acceptance:** the originator's explicit judgment of a report; it does not change
  the outcome.
- **Originator tools:** the 14 MCP tools an originating agent calls
  (`cuejack mcp`): delegate, tasks, task, notices, accept, cancel,
  claim, respond, providers, usage, agents, send, report,
  no_reply_needed. **Respond** answers an
  approval or a question that waits for the agent, or escalates it.
- **Profile:** owner configuration for an executor: ACP adapter command,
  pre-filled settings, permission policy and a purpose. It never restricts.
- **Adjustment:** a context's standing next-turn override of mode, model or
  effort, applied and verified before the session's next turn. An agent
  sets it with a `delegate` in the context; the owner with
  `session adjust`.
- **Workspace:** where one or more contexts work (a worker and its
  reviewer): a git worktree with its branch, or a directory used as it is
  (`worktree: false`). Created on its own (`workspace create`) or by a
  delegation; cleaned up when the last of its contexts closes (a worktree is
  kept when it holds work the base lacks), and an empty one when its creator
  closes it. Not the roster's repository key (the repository's git common
  dir, scope `repository`).
- **Nickname:** an agent's name of a star, a planet or a moon, derived from its handle (roster.R49);
  shown before an executor's task title and alone for an agent with no
  name. Display only: it is never an address.
- **Workspace name, display name:** the name is an ASCII slug that names a
  worktree's directory and default branch `cuejack/<name>`; the display name
  (title) may be in any language and is what lists and status show.
- **Worktree:** the git worktree of a workspace.
- **Worktree setup:** the repository's script `.cuejack/worktree-setup`
  (committed, or else an ignored copy in the main checkout), which the
  daemon runs once in each worktree it creates, before the first turn
  (worktree-setup.md).
- **Timeline:** one short line per journaled step of a task (tool call, message,
  permission wait, turn end, report); `watch` shows it live.
- **Current step:** a working agent's latest tool call title, one short line
  (roster-step.md); a hint, never a status.
- **Transcript:** the timeline in full, one entry per line (message and
  thinking text, plans, tool input and output, permissions, reports), bounded;
  `watch --full` renders it. It holds whatever the executor printed.

- **Host:** detached process owning one executor session, its ACP adapter and journal.
- **Incarnation:** random identity of one executor session; every host control names it.
- **Prompt receipt (nonce):** proof that an adapter received a prompt, from finding
  the prompt's nonce in replayed history; it proves neither completion nor stop.
- **Stop evidence:** the adapter's process group being gone; a `cancelled` stop reason alone is not.
- **Interrupted turn:** receipt proven and execution stopped before the turn ended;
  partial activity is handed over. **Uncertain turn:** receipt or stop unproven;
  it blocks the session until owner resolution.
- **Owner resolution:** the owner's recorded verification that uncertain work
  stopped. The host confirms it only once the turn's execution processes are
  gone; where it could not observe them, only on the owner's explicit assertion,
  recorded as owner evidence. It unblocks the session, re-runs nothing and stops
  nothing itself.
- **Executor bridge:** `cuejack mcp --executor`, the MCP server through which an
  executor reports `task_done` and sends messages to its host, and reads
  scoped tasks through the local daemon.
- **Harness plugin:** the one plugin per harness (`internal/harness/claude`,
  `internal/harness/codex`). It implements the **hosted** capability
  (Cuejack launches the session through its ACP adapter), the **attached**
  one (the owner runs the session; Cuejack binds its MCP calls and delivers
  notices to it), or both.
- **Hosted session:** a session that Cuejack starts and drives: the executor
  session of a delegated task, launched through an ACP command and owned by
  a host. Cuejack sends its prompts and reads its turns.
- **Attached session:** a session that the owner starts in the harness's own
  terminal or app and that then joins Cuejack over MCP (with the harness's
  hooks or Mod where it has them). The owner drives it; Cuejack binds its
  calls and delivers notices to it. An integration of a harness says which
  of the two it covers; they are separate work with separate acceptance.
- **Integration (capability map):** a plugin and one surface of its
  harness (`codex/cli`, `codex/desktop`, `claude/cli`, `claude/desktop`,
  a hosted plugin), or a standard door (`acp`, `mcp`): one declared
  column of `docs/capabilities.md` (harness.R84). CLI and desktop of one
  harness are separate integrations.
- **Generic ACP agent:** a profile without a provider: any ACP agent's
  command, hosted with no harness plugin (docs/generic-acp.md). It gets
  what ACP gives every agent (turns, approvals, settings, cancel, idle)
  and nothing a plugin adds. Its token usage is recorded with scope not
  known and not counted (harness.R64).
- **Provider:** what runs an executor session: a harness through its ACP
  adapter (for example `claude`), i.e. a hosted harness plugin; `cuejack
  provider list` shows them. A delegation names a
  provider or a profile.
- **Provider entry:** the owner's optional `providers` entry for a provider:
  adapter, binary, defaults and optional limits on the values a
  delegation may request. Without one, a provider takes adapter and binary
  from its profiles, with no defaults or limits.
- **Token usage:** the tokens an executor turn spent, kept in the ledger per
  turn and model with a state for each token kind (task-usage.md). Not a
  cost, and not the provider usage windows (usage.md).
- **Unknown turn (usage):** an ended prompted turn whose token usage is not
  known: recovered, not captured, absent, unreadable or cut. A read counts
  it by reason and never as 0 (usage-reads.md).
- **Not counted (usage):** spend that no record on this machine holds: the
  names of the declarations stored with the selected records (side calls,
  nested calls, compactions, work after a turn, child threads, the
  cache write premium of a source that counts written tokens as input) and
  delegations to other machines. A read lists it, never as 0
  (usage-reads.md).
- **Arrival (limits):** how a provider usage reading came: `pushed` (the
  harness told it unasked, as Claude's Mod and turns do) or `pulled`
  (Cuejack read it, as for Codex and Antigravity); typed from the path it
  took (limits-view.md, usage.R83).
- **Fresh, old, stale (limit card):** a card's freshness (usage.R84):
  fresh for 15 minutes after its reading, for Antigravity 30, which is read
  less often; then old for a pushed reading
  (nobody pushed again, grey age) or stale for a pulled one (Cuejack's
  read failed or stopped: the read-error icon, faded). Stale cards have
  no projection.
- **Record (usage):** one stored observation of token usage: an executor
  turn or an item that a session reported. A usage read has one shape for
  both (usage-reads.md).
- **Stored declaration (usage):** what a harness's plugin declared as not
  counted when a record was captured, kept by value with the record; a later
  plugin does not describe old records again.
- **Capture start (usage):** the time from which a ledger counts every
  ended prompted turn, with usage or as unknown (`capturedSince`,
  task-usage.md).
- **Usage item (reported):** one observation of token usage that a
  session reported itself (a turn, a subagent, a compaction), with a key
  that is its identity in its series; counted once "as observed", not as
  proof of one upstream event (harness-usage-reports.md).
- **Usage series:** the reported items of one native session, keyed by
  the session they were captured in, under the role it serves; it has a
  first observation and a sticky loss state (task-usage-items.md).
- **Usage load:** a waiter registration of a session, kept in its usage
  history (newest 8); a waiter harness's items count only under one
  (task-usage-items.md).
- **Usage spool:** `<state>/agent/usage-spool/`, where a hook command
  publishes one report a file and the daemon's timer drains it; a full
  spool gets a loss flag instead (`lost-<hash>`, `lost-any`; usage-spool.md).
- **Usage projection:** the paths of an adapter's prompt result whose values
  a host may keep at a turn's end; the provider's plugin owns it
  (harness-turn-usage.md).
- **Provider limit:** a usage, rate or capacity limit a harness reported when
  it ended an executor turn, kept per provider, harness account and model
  until a model response on the same key clears it (limits.md). Not the
  owner's limits of a provider entry.
- **Limit card:** the newest reading of a group of one provider and
  account key's readings across the paired machines whose windows show
  one account (evidence windows, usage.R99-R101), with the active usage
  limits of the group's machines, in the limit cards' document
  (`limits.view`, limits-view.md). Readings without that evidence are
  separate cards, each naming its machine. "Limit reached" is an active usage limit.
- **Pace projection:** a window's average pace,
  from its start to the last reading, carried to its reset; computed only
  in Go by one rule (usage.R65, R66): green when it lasts, amber with
  "full in …" when it does not; none in the first 3 % of the window.
- **Harness account:** the harness home a profile's sessions use
  (CODEX_HOME, CLAUDE_CONFIG_DIR in its adapter env; "" for the default).
  Readings are grouped by this home, not by the login in it.
- **Catalog:** what a provider's adapter offers (models with descriptions,
  efforts and speeds, modes), read by discovery without a prompt and kept with its time.
- **Speed tier:** how fast an executor's model runs, at more usage: `normal`
  or `fast` (Codex's service tier, Claude's fast mode). Cuejack sets it in
  every provider session; `normal` unless a call, profile or adjust names one.
- **Seed catalog:** a hosted harness plugin's own catalog, shipped with Cuejack; it
  stands in before discovery reads the adapter and marks high-permission modes.
- **High-permission mode:** a mode that skips the owner's approvals (Claude
  `auto`, `bypassPermissions`; Codex `agent-full-access`). Agents may choose
  it; tasks and agents in it are marked.
- **Launch mode:** a seed mode that is a flag of the adapter process, not
  an ACP mode; its sessions report another ACP mode underneath. A context
  cannot change into or out of it (harness.R95, host.R96).
- **Own adapter:** a hosted harness whose binary is its own ACP adapter,
  outside the adapter set, with its own version anchor (harness.R94).
- **Configuration snapshot:** a new context's resolved session configuration,
  recorded at delegation. Its session starts from it, never from a later read
  of `profiles.json`.
- **Launch:** what a session reported in effect when it first applied its
  configuration, before its first turn; the source of a task's effective options.
- **Joined handle:** a roster handle (kind `joined`) that one conversation of
  a client without automatic binding (a desktop app) gets from `join` in the
  bare `cuejack mcp --originator` mode, and passes in every call. Its
  connection generation is the MCP connection that joined or last rebound it.
- **Peer message:** a message from one agent's roster handle to another's, with
  no task (`send`). It rides the recipient's notice stream and is never the
  owner's intent. **Thread:** its conversation, the A2A `contextId` of the
  messages, apart from executor contexts. **Hop:** one message in a thread; a
  repeat after a lost reply counts none.
- **Peer task:** a task assigned to a live peer session (its roster handle,
  the assignee) in a peer context, with no executor. Each attempt is one
  delivery of the brief or a follow-up; its delivery state is unsent,
  refused, delivered or unknown, and it is bound to the native turn that
  showed it.
- **Load:** one harness MCP child of a session (a Codex thread's `cuejack mcp`)
  as the daemon holds it while its relay connection lasts (harness.R16): shown
  before it knows its session, bound at the session's first call, its end the
  session's end. Not a task attempt or an executor session.
- **One-time decision words:** "Allow once" and "Reject": the names of an
  approval's `allow_once` and `reject_once` options on every owner surface
  (rc.R368, menubar.R198). "Deny" and "Approve" name a new connection's
  decision.
- **Question sheet:** the one form in which the menu bar asks the owner before
  an action: a sheet inside the popover (menubar.R253). Not an executor's form
  question, which is a card.
- **Stop task:** the owner's cancel of a task, under one name on the phone
  and the menu bar, always with a confirmation (rc.R370, menubar.R200). A
  turn's Stop is another control and asks nothing (rc.R17).
- **Warn, amber, signal (owner UI colors):** warn is a failure (a failed
  task, step or call, the verdict NOGO); amber is caution (silent, a limit
  near full); signal, the orange, is "needs you" (rc.R369, menubar.R199).
- **Paced reveal:** the phone shows text it already received over a fixed
  150 ms, never text it has not received (rc.R373).
