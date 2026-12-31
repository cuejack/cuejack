# Capability map

Generated from the capability table (`internal/harness/capability`) and
the integrations the plugins declare, and from dated records of runs with
the real harnesses. Do not edit. The public source does not have the
records, so the map cannot be made there (harness.R85).

It shows three of the four sources of evidence: D, what each integration
declares, T, how each capability is tested, and C, the dated records
that confirmed it. Observations at run time are not in this file.

Cells: ✓ declared and confirmed, ◐ declared in part (see the notes) and
confirmed, each with the date of the newest record that lists the cell;
? declared but no record lists it (tested, not confirmed); ✗ not
declared (the owner and the agent see the unsupported state below). Core: "core" is required of
every integration of the side and enforced; "CLI", "desktop" is the
core of an attached plugin's CLI or desktop integration,
also enforced (harness.R92). T: Tx
`TestCapabilityConformance` runs the capability's case for every integration
that declares it; Ts one harness-neutral core path, tested once with
synthetic agents; Tp only the plugin's own tests.

## Integrations

This is the one inventory of integrations (harness.R84). A ✓ rests on
a dated record that lists the cells its run showed (harness.R88).
An integration may have several records; each cell shows the newest that
lists it. Confirmed by: the records that are the newest for a cell.

| Id | Integration | Side | Version read with | Checked with | Confirmed by |
|---|---|---|---|---|---|
| `codex/cli` | Codex CLI | attached | `codex --version` | 0.169.1 | 2026-12-29, 2026-12-26, 2026-11-18, 2026-10-07 |
| `codex/desktop` | Codex Desktop | attached | — | 0.167.0-alpha.4.1 | 2026-11-17, 2026-11-13 |
| `claude/cli` | Claude Code CLI | attached | `claude --version` | 2.1.327 | 2026-12-29, 2026-11-18, 2026-10-07 |
| `claude/desktop` | Claude Code Desktop | attached | — | never | none: no record lists its cells |
| `antigravity/cli` | Antigravity CLI | attached | `agy --version` | 1.6.4 | 2026-12-30 |
| `openai/channel` | ChatGPT (remote grant, MCP events) | attached | — | — | 2026-12-12 |
| `mcp` | MCP connected agent | attached | — | — | 2026-12-25 |
| `codex/hosted` | Codex (hosted) | hosted | adapter status | harnesses.json | 2026-12-29, 2026-12-24, 2026-12-15, 2026-11-15, 2026-11-11 |
| `claude/hosted` | Claude Code (hosted) | hosted | adapter status | harnesses.json | 2026-12-29, 2026-12-27, 2026-12-26, 2026-12-23, 2026-12-15, 2026-11-19, 2026-11-15, 2026-10-23 |
| `antigravity/hosted` | Antigravity CLI (hosted) | hosted | `agy --version` | 1.5.12 | 2026-11-19 |
| `acp` | Generic ACP agent | hosted | — | — | 2026-11-19, 2026-11-15 |

## Attached side

| Capability | Core | T | `codex/cli` | `codex/desktop` | `claude/cli` | `claude/desktop` | `antigravity/cli` | `openai/channel` | `mcp` |
|---|---|---|---|---|---|---|---|---|---|
| A1 Bind | core | Ts | ✓ 2026-12-29 | ✓ 2026-11-13 | ✓ 2026-12-29 | ? | ✓ 2026-12-30 | ✓ 2026-12-12 | ✓ 2026-12-25 |
| A2 Notice delivery | core | Ts | ✓ 2026-12-29 | ? | ✓ 2026-12-29 | ? | ✓ 2026-12-30 | ✓ 2026-12-12 | ◐ 2026-12-25 |
| A3 Wake when idle | CLI, desktop | Tp | ✓ 2026-12-29 | ? | ✓ 2026-12-29 | ? | ✓ 2026-12-30 | ◐ 2026-12-12 | ✗ |
| A4 Message modes | CLI | Tx | ✓ 2026-10-07 | ✗ | ✓ 2026-10-07 | ? | ✗ | ✗ | ✗ |
| A5 Owner input | CLI, desktop | Tp | ? | ? | ? | ? | ✗ | ✗ | ✗ |
| A6 Owner stop | CLI | Tp | ? | ✗ | ? | ? | ✗ | ✗ | ✗ |
| A7 Roster status | CLI, desktop | Tp | ✓ 2026-12-26 | ? | ✓ 2026-11-18 | ? | ◐ 2026-12-30 | ✗ | ✗ |
| A8 Current step | CLI | Tp | ? | ? | ? | ? | ✗ | ✗ | ✗ |
| A9 Session listing |  | Tp | ✓ 2026-12-26 | ? | ✓ 2026-11-18 | ? | ✓ 2026-12-30 | ✗ | ✗ |
| A10 Session name |  | Tp | ✓ 2026-12-26 | ? | ? | ? | ✓ 2026-12-30 | ✗ | ✗ |
| A11 Conversation view | CLI, desktop | Tp | ? | ? | ? | ? | ✓ 2026-12-30 | ✗ | ✗ |
| A12 Prompts remote | CLI | Tp | ? | ✗ | ? | ? | ✗ | ✗ | ✗ |
| A13 Limits |  | Tp | ? | ? | ? | ? | ? | ✗ | ✗ |
| A14 Usage | CLI, desktop | Tx | ? | ✓ 2026-11-17 | ? | ? | ✗ | ✗ | ✗ |
| A15 Roles |  | Tx | ✗ | ✗ | ✓ 2026-11-18 | ? | ✗ | ✗ | ✗ |
| A16 Integrate | CLI, desktop | Tx | ✓ 2026-12-29 | ✓ 2026-11-13 | ✓ 2026-12-29 | ? | ✓ 2026-12-30 | ✗ | ✗ |
| A17 Tool names |  | Tx | ✓ 2026-11-18 | ? | ? | ? | ✗ | ✗ | ✗ |
| A18 Home |  | Tx | ? | ? | ✗ | ✗ | ✓ 2026-12-30 | ✗ | ✗ |
| A19 Surface | CLI, desktop | Tp | ? | ? | ✓ 2026-11-18 | ? | ✗ | ✗ | ? |
| A20 Step kinds |  | Tx | ? | ? | ? | ? | ✗ | ✗ | ✗ |
| A21 Owner input files |  | Tp | ? | ? | ? | ? | ✗ | ✗ | ✗ |
| A22 Last reply |  | Tp | ? | ? | ? | ? | ? | ✗ | ✗ |

Notes:

- A2, `mcp`: ◐ 2026-12-25 pull: the agent reads its notices on its next Cuejack call.
- A3, `codex/desktop`: ? one fixed doorbell turn (thread/queue/add); its outcome is unverified (codex.R24).
- A3, `openai/channel`: ◐ 2026-12-12 a dot (an always-on agent), woken by a message; no run showed an ordinary chat wake, or a wake by a task's report.
- A4, `codex/desktop`: ✗ out of reach: no shared app-server socket: messages are queued.
- A5, `codex/cli`: ? the session takes input with every timing (Inputter, TimedInputter).
- A5, `codex/desktop`: ? queue only, into the harness's own queue.
- A6, `codex/cli`: ? the session stops its running turn (Stopper).
- A7, `antigravity/cli`: ◐ 2026-12-30 a turn that waits for an approval or an answer reads as working: agy's documented read does not tell them apart.
- A8, `claude/cli`: ? the Mod's ring gives the step (Observation.Step).
- A8, `claude/desktop`: ? the Mod's ring gives the step (Observation.Step).
- A10, `codex/desktop`: ? read from the thread's private records.
- A11, `codex/cli`: ? no marks for Cuejack calls, notices or questions (harness.R26, R28).
- A11, `codex/desktop`: ? as the CLI, with a note that the session is out of reach.
- A11, `claude/desktop`: ? image marks are terminal only.
- A12, `codex/desktop`: ✗ its dialogs are not shown remotely (codex.R55).
- A12, `claude/desktop`: ? the prompt hook opens only when the session record shows waiting, which a desktop host may not write (claude.R35).
- A13, `codex/cli`: ? codexErrorInfo and streamed limit texts; no per-turn limit update.
- A13, `codex/desktop`: ? codexErrorInfo and streamed limit texts; no per-turn limit update.
- A19, `codex/cli`: ? where the session was made, read once; a session can move to another surface.
- A19, `codex/desktop`: ? where the session was made, read once; a session can move to another surface.
- A19, `claude/cli`: ✓ 2026-11-18 the Mod reports its surface at registration.
- A19, `claude/desktop`: ? the Mod reports its surface at registration.
- A19, `mcp`: ? a plugin's ClientRecognizer marks a desktop app it knows.
- A22, `codex/cli`: ? the answer of a thread on the shared app-server; one in its own process gives only that a turn ended (codex.R106).
- A22, `codex/desktop`: ? only that a turn ended: the Stop hook's input has no answer text (codex.R106).
- A22, `claude/cli`: ? the Mod's report has the ended turn's answer (Observation.Reply).
- A22, `claude/desktop`: ? the Mod's report has the ended turn's answer (Observation.Reply).
- A22, `antigravity/cli`: ? from the end of agy's transcript.

## Hosted side

| Capability | Core | T | `codex/hosted` | `claude/hosted` | `antigravity/hosted` | `acp` |
|---|---|---|---|---|---|---|
| H1 Launch | core | Tx | ✓ 2026-12-29 | ✓ 2026-12-29 | ✓ 2026-11-19 | ◐ 2026-11-19 |
| H2 Report | core | Ts | ✓ 2026-12-29 | ✓ 2026-12-29 | ✓ 2026-11-19 | ◐ 2026-11-19 |
| H3 Turns, follow-ups, idle | core | Ts | ✓ 2026-12-29 | ✓ 2026-12-29 | ✓ 2026-11-19 | ? |
| H4 Approvals | core | Ts | ? | ✓ 2026-12-29 | ✓ 2026-11-19 | ? |
| H5 Questions |  | Ts | ? | ✓ 2026-12-23 | ? | ? |
| H6 Cancel | core | Ts | ✓ 2026-11-11 | ✓ 2026-12-26 | ✓ 2026-11-19 | ✓ 2026-11-15 |
| H7 Recovery | core | Ts | ✓ 2026-11-11 | ✓ 2026-12-29 | ✓ 2026-11-19 | ✓ 2026-11-15 |
| H8 Catalog |  | Tx | ? | ✓ 2026-10-23 | ✓ 2026-11-19 | ◐ 2026-11-15 |
| H9 Model aliases |  | Tp | ✗ | ✓ 2026-12-26 | ✗ | ✗ |
| H10 Speed |  | Tx | ? | ? | ✗ | ✗ |
| H11 Steer |  | Ts | ✓ 2026-12-15 | ✓ 2026-12-15 | ? | ? |
| H12 Sleep and wake |  | Tp | ✗ | ✓ 2026-12-27 | ✗ | ✗ |
| H13 Usage |  | Tx | ✓ 2026-12-24 | ✓ 2026-12-26 | ✓ 2026-11-19 | ✗ |
| H14 Limits |  | Tp | ? | ? | ◐ 2026-11-19 | ✗ |
| H15 Leave-out |  | Tp | ✓ 2026-11-15 | ✓ 2026-11-15 | ✗ | ✗ |
| H16 Credentials | core | Ts | ? | ✓ 2026-12-26 | ? | ? |
| H17 Plans |  | Ts | ? | ? | ? | ? |
| H18 Bridge calls marked |  | Tp | ✗ | ? | ✓ 2026-11-19 | ✗ |
| H19 Session delete and sizes |  | Tp | ✓ 2026-11-11 | ✓ 2026-11-19 | ✓ 2026-11-19 | ✗ |
| H21 Back after background work |  | Ts | ✗ | ? | ? | ✗ |
| H22 Step kinds |  | Tx | ? | ? | ✗ | ✗ |
| H23 Sign-in state |  | Tp | ? | ? | ? | ✗ |

Notes:

- H1, `acp`: ◐ 2026-11-19 path, config and speed are refused.
- H2, `acp`: ◐ 2026-11-19 only with autoAllow set by hand; else each task_done waits for approval.
- H8, `acp`: ◐ 2026-11-15 what the last session offered; no marks, no default mode.
- H14, `antigravity/hosted`: ◐ 2026-11-19 limit cards only; a failed turn is not a typed limit error.
- H21, `codex/hosted`: ✗ no: background-list probe run 3 (codex-acp 2.10.0): no frame for 90 s after the command ended.
- H21, `claude/hosted`: ? the wakes probe of 2026-10-14 (testdata/wakes-probe.json): a task_notification, then a self-started turn.
- H21, `antigravity/hosted`: ? probe P3 run g (agy 1.5.15): an IsDaemon command ended 56 s after the turn; its tool_call_update came, then agy called task_done outside a turn 3 s later.

## Capabilities

| Id | Shows | Declared by | Observed at run time |
|---|---|---|---|
| A1 Bind | The session's Cuejack calls carry its identity: an originator <plugin>:<id>, or a joined handle | Binding; Channel (a grant); the MCP join mode | O10 (joined clientInfo name) |
| A2 Notice delivery | Task results, approvals and messages reach the session as notice digests; only an ack counts | Attached.Kind: push (Pusher) or pull (the session's waiter); Channel (webhook) | notice acks in the ledger |
| A3 Wake when idle | An idle session starts a turn by itself when a notice arrives | push send at idle (Pusher), the pull driver's submit at idle, Ringer (a doorbell), Channel webhook | — |
| A4 Message modes | A peer's send can steer or interrupt the running turn, else it is queued | Moder.Modes; a push Session's Turns | O8 (each steer's outcome) |
| A5 Owner input | The owner types into the session from the phone or the menu bar, with a timing (core of a desktop integration: queue) | the pull driver (PullInputModes for timings); a push Session's Inputter and TimedInputter (claim); InputQueuer (queue only) | O7 (the timings a session supports now) |
| A6 Owner stop | The owner stops the running turn remotely, as Esc in its terminal | the pull driver; a push Session's Stopper (claim) | stop outcomes in the ledger |
| A7 Roster status | The roster shows idle, working, waiting on the user or unverifiable, with end evidence | Observer | O7 (status, dormant, sighting, last active) |
| A8 Current step | The roster row shows the running tool call | Stepper; Observation.Step (claim) | — |
| A9 Session listing | Live sessions are listed, also ones that never called Cuejack | Enumerator; the pull driver registers at load | — |
| A10 Session name | The harness's own title of the session (user, auto or preview) | Namer | — |
| A11 Conversation view | The owner reads the transcript, images and file changes; Cuejack calls, notices and inputs are marked | Conversation, ConversationImages, ConversationChanges | — |
| A12 Prompts remote | The owner answers the session's approval and question dialogs from a device | PromptHook or Prompter | prompt answers in the ledger |
| A13 Limits | Rate and usage limits show on the limit cards | LimitReader; UsageReader or UsagePusher (subscription usage readings); ErrorStreamer, LimitModeler | O9 (limit readings and their source) |
| A14 Usage | The session's token rows count in cuejack usage | UsageReporter (the session token-report path; UsageHook for a hook command) | O4 (rows carry harnessVersion) |
| A15 Roles | A forked or continued session keeps its role's tasks and handle; a session that ran no turn (the empty one a continuation leaves) is not listed and ends with its process | Continuations; TurnGate (roster.R55) | — |
| A16 Integrate | cuejack integrate <name>, integrate status and setup install and read its configuration | integration.Integrator | O11 (setup read facts) |
| A17 Tool names | Reply lines name Cuejack's tools as the model sees them | ToolNamer | — |
| A18 Home | cuejack mcp takes the harness's home flag | Binding.TakesHome with HomeFlagger | — |
| A19 Surface | The row says where the session runs (terminal or desktop app): the session's integration is known | the session reports its surface at registration (claim); MadeInReader (where the session was made); for a joined client, a plugin's ClientRecognizer | the agent's surface and made-in value; O10 |
| A20 Step kinds | The folded steps of a conversation say what was done (edited 3 files, ran 2 commands) | StepKinder | — |
| A21 Owner input files | The owner's message to the session can carry pictures and files, by their paths in its text; Codex also gets the pictures as images | FileInputter | the file uses of an input in the ledger |
| A22 Last reply | The phone's Home shows a session's last answer (one line), idle or at work, and marks a reply that was not seen | Observation.Reply (claim) | — |
| H1 Launch | A profile starts a session; bad settings fail at profile create | Hosted.Check, LaunchEnv, OwnAdapter; generic: the profile's adapter command | O3 (the ACP initialize answer) |
| H2 Report | The executor reports with task_done over the bridge, without an approval for it | Hosted.BridgeTools, BridgeInSession; generic: autoAllow | — |
| H3 Turns, follow-ups, idle | Turns in one context; a turn that ends without a report is idle | ACP prompt and turn end | — |
| H4 Approvals | Permission requests reach the originator or the owner | ACP session/request_permission | approvals per session |
| H5 Questions | Executor questions and secret fields reach the originator | ACP elicitation, when the adapter sends it | — |
| H6 Cancel | cancel ends the running turn | ACP session/cancel | — |
| H7 Recovery | After an adapter or daemon restart the session is loaded, never run again | ACP session/resume or session/load (setup refuses an adapter without it) | — |
| H8 Catalog | providers lists models, efforts and modes; high-permission modes marked; a Cuejack default mode | Hosted.Seed, discovery unless Undiscovered | O1 (catalog source and time) |
| H9 Model aliases | A model alias runs the listed model it names | Hosted.ResolvesModels | — |
| H10 Speed | A fast tier per model | Hosted.Speed | — |
| H11 Steer | A message goes into the running turn | ACP _session/steering, when the adapter advertises it | O2 (steer support), O8 |
| H12 Sleep and wake | An idle executor sleeps and wakes for a cycle it started itself | Waker.AnnouncesSelfStarts, WakeReader | sleep and wake journal |
| H13 Usage | Tokens counted per turn | UsageProjector | O4 (rows carry the adapter and its version) |
| H14 Limits | Limit cards; failed turns as typed limit errors | LimitReader, UsageReader, ErrorStreamer, AgentRecognizer | O9 |
| H15 Leave-out | The owner's list of plugins and MCP servers not to load | LeavesOut | — |
| H16 Credentials | Another harness's credentials never reach the agent | Credentialed (checked at registration); the core withholds every other plugin's | — |
| H17 Plans | The plan shows in the task view | ACP plan updates | — |
| H18 Bridge calls marked | Cuejack calls show as such in the conversation, not as plain tool calls | CuejackCalls | — |
| H19 Session delete and sizes | Closed sessions are deleted; session purge shows their sizes | SessionSizer; delete by ACP session/delete or SessionDeleter | — |
| H21 Back after background work | A turn that ends while work it started still runs keeps the task working, with no idle notice, until the agent comes back and reports, a message, cancel or the adapter's exit | ComesBack (yes or no, with its evidence); yes holds by the Waker's reader, else by the tool calls the turn left open (one ACP rule); no changes nothing | wakes journal |
| H22 Step kinds | The folded steps of a conversation say what was done (edited 3 files, ran 2 commands) | StepKinder | — |
| H23 Sign-in state | Setup says when the harness's CLI says that it is not signed in; setup and a failed task name the command that signs it in | SignsIn | — |

## Unsupported states

One text per capability, reason and place (harness.R87). "not declared": the
integration lacks it; "joined": an MCP connected agent; "out of reach": the
integration declares it, but the session runs where Cuejack cannot reach
its turns.

| Id | Reason | Place | Owner sees | Agent sees |
|---|---|---|---|---|
| A3 Wake when idle | not declared | any | “Cuejack cannot wake this agent: it reads its messages when it next calls Cuejack.” | “Cuejack cannot wake you. Call notices to read your messages.” |
| A3 Wake when idle | joined | any | “Cuejack cannot wake this agent: it joined through MCP and reads its messages when it next calls Cuejack.” | “Cuejack cannot wake you. Call notices to read your messages.” |
| A4 Message modes | not declared | any | nothing | “Queued: this agent cannot take steer or interrupt messages. It gets the message when it is idle.” |
| A4 Message modes | joined | any | nothing | “Queued: this agent joined through MCP and has no turn to steer or end. It reads the message with notices.” |
| A4 Message modes | out of reach | terminal | nothing | “Queued: Cuejack cannot reach this session's running turn. The agent gets the message when the turn ends.” |
| A4 Message modes | out of reach | desktop app | nothing | “Queued: this session runs in its desktop app, where Cuejack cannot reach its running turn. The agent gets the message when the turn ends.” |
| A5 Owner input | not declared | any | “Not sent: this session's harness takes no input from Cuejack.” | nothing |
| A5 Owner input | joined | any | “This agent joined through a client that Cuejack cannot give input to.” | nothing |
| A5 Owner input | out of reach | terminal | “Cuejack can only queue a message for this session's next turn: it cannot reach the running turn.” | nothing |
| A5 Owner input | out of reach | desktop app | “This session runs in its desktop app. Cuejack can only queue a message for its next turn.” | nothing |
| A6 Owner stop | not declared | any | “Not stopped: this session's harness cannot stop a turn from Cuejack.” | nothing |
| A6 Owner stop | joined | any | “This agent joined through a client that Cuejack cannot stop.” | nothing |
| A6 Owner stop | out of reach | any | “Not stopped: Cuejack cannot stop this session's turn. Stop it where it runs.” | nothing |
| A6 Owner stop | out of reach | terminal | “Not stopped: Cuejack cannot stop this session's turn. Stop it in its terminal.” | nothing |
| A6 Owner stop | out of reach | desktop app | “Not stopped: Cuejack cannot stop a turn in this session's desktop app. Stop it in the app.” | nothing |
| A7 Roster status | not declared | any | “Unverifiable: this agent's harness does not tell Cuejack when it is idle.” | nothing |
| A7 Roster status | joined | any | “It joined through MCP. Cuejack cannot see when it is idle. It gets its messages when it reads its notices.” | nothing |
| A8 Current step | not declared | any | “No current step: this agent's harness does not report its running tool call to Cuejack.” | nothing |
| A8 Current step | out of reach | desktop app | “Step not shown: this session runs in its desktop app.” | nothing |
| A9 Session listing | not declared | any | “Only sessions that called Cuejack are listed: Cuejack cannot list this harness's other sessions.” | nothing |
| A10 Session name | not declared | any | “No session name: the harness gives Cuejack none. The roster shows the session's key.” | nothing |
| A11 Conversation view | not declared | any | “Conversation not available yet.” | nothing |
| A12 Prompts remote | not declared | any | “This session's dialogs do not show here: answer them where the session runs.” | nothing |
| A12 Prompts remote | out of reach | terminal | “Answer it in the terminal.” | nothing |
| A12 Prompts remote | out of reach | desktop app | “Answer it in the desktop app.” | nothing |
| A13 Limits | not declared | any | “No limit readings: this agent's harness reports no rate or usage limits to Cuejack.” | nothing |
| A14 Usage | not declared | any | “Not counted: this agent's harness reports no token usage to Cuejack.” | nothing |
| A15 Roles | not declared | any | “A forked or continued session starts a new role: its tasks stay with the session it came from.” | nothing |
| A16 Integrate | not declared | any | “Cuejack does not install into this client: add Cuejack to its MCP configuration by hand.” | nothing |
| A17 Tool names | not declared | any | nothing | “Reply lines name the bare tool: call the Cuejack tool of that name.” |
| A18 Home | not declared | any | “cuejack mcp takes no home for this client: it has one configuration home.” | nothing |
| A19 Surface | not declared | any | “Where this session runs is not known: its harness does not tell Cuejack.” | nothing |
| A20 Step kinds | not declared | any | “Steps say only that a tool was used.” | nothing |
| A21 Owner input files | not declared | any | “This session takes no files. Nothing was sent.” | nothing |
| A22 Last reply | not declared | any | “No last answer: this agent's harness does not give it to Cuejack. The row shows its branch.” | nothing |
| H5 Questions | not declared | any | nothing | “Call ask to put a question to your originator.” |
| H8 Catalog | not declared | any | “The catalog is what the last session offered: no high-permission marks, no Cuejack default mode.” | nothing |
| H9 Model aliases | not declared | any | “A model value the session does not list is refused before the turn.” | nothing |
| H10 Speed | not declared | any | “speed is not supported: its adapter has no speed setting” | nothing |
| H11 Steer | not declared | any | nothing | “The message waits for the next turn; one still queued at task_done is dropped with a notice.” |
| H12 Sleep and wake | not declared | any | nothing | “sleep is refused: this harness does not announce the turns it starts by itself.” |
| H13 Usage | not declared | any | “Not counted: the scope of this agent's usage is unknown (scope_unknown).” | nothing |
| H14 Limits | not declared | any | “No limit cards: a failed turn shows the agent's error, typed only when a plugin recognizes the agent.” | nothing |
| H15 Leave-out | not declared | any | “The leave-out list is refused: this harness's plugin does not apply such a list.” | nothing |
| H17 Plans | not declared | any | “No plan shows: the agent sends none.” | nothing |
| H18 Bridge calls marked | not declared | any | “Cuejack calls show as plain tool calls.” | nothing |
| H19 Session delete and sizes | not declared | any | “Closed sessions stay on disk; session purge shows them as not found.” | nothing |
| H21 Back after background work | not declared | any | “A turn that ends without a report gets the idle notice at once, also while work it started still runs.” | nothing |
| H22 Step kinds | not declared | any | “Steps say what the agent's own ACP tool kinds say.” | nothing |
| H23 Sign-in state | not declared | any | “Setup does not say when this harness is not signed in; a task that fails for it names no command.” | nothing |
