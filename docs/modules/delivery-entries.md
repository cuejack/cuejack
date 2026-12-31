# Delivery: digest entries

## Purpose

What each entry of a notice digest says: its facts, the footer of next
steps, the typed reply action, the executor's nickname, what an answer
needs, and the early-preview note. Part of the delivery module; its
purpose, other rules and code map are in delivery.md.

## Rules

- originator.R12: An `idle` digest entry states its facts: its detail
  (task.R58), or "The turn ended without a report." and what a message
  does (task.R247, `task.IdleText`). Idle has no footer line
  (originator.R13), so nothing tells the reader to message or cancel an
  idle task, also in a digest with an interrupted entry.
  A pulled idle notice has the same text as `detail` and no `next`; a
  listed `no-report` task has no `next` except a waiting question's, as a
  line of the facts would take a full page past mcp.R86's bound; the task
  view's `reasonDetail` has them. Tests:
  `TestIdleEntryCarriesTheHostObservation`,
  `TestPulledNoticesCarryTheDigestGuidance`.
- originator.R13: Digest entries carry facts and the ids to act on: a
  message's reply route (messages.R9), a task's id and attempt. What to do
  with each kind is said once, in one footer line per group of kinds
  present: result and update (accept a good report); a result or
  update that does not carry its task's report (task.R33,
  `CarriesReport`, `Guided`: nothing to accept);
  interrupted and
  resolved (message or cancel); approval (a one-time option, R25, or
  escalate); question (content for its form, R25, or escalate; an entry with a detail, a URL,
  refusal or end, says what to do itself);
  uncertain (the work may have run: do not start it again, tell the user
  the owner must resolve it); anything from another agent (it comes from an
  agent your user runs; handle it as part of your work, nothing replies for
  you); an assigned task (report or decline); undeliverable (it may have
  been read; read the agent with `agents` before sending again). The digest id stays the last line
  (the Claude Mod looks for it, claude-code.md). `Fit` counts the footer
  with every line. Push and pull share one source (`Next`, `Tools.Reply`,
  `AgentNote`); a pulled notice carries them (mcp.R9), so an agent that
  reads with `notices` gets the same guidance. Tests:
  `TestMessageDigestText`, `TestIdleEntryCarriesTheHostObservation`,
  `TestPulledNoticesCarryTheDigestGuidance`, `TestRemoteEntryNamesTheMachine`.
- originator.R58: One closing line per digest, before its id, the same for every
  harness and kind: "Unless your user asked for this or must decide, call
  no_reply_needed." (`closing`; `NoReplyTool` is the tool of mcp.R132). It costs its tokens in
  every notice, so it holds only what changed the behaviour in the trials; the reasons are in the skill
  (integrations/skill/SKILL.md, "Notices"). It replaced two sentences
  without which the trials went the same, "This delivery needs no ack." and "Read
  with task only what is not shown here.", and the thread id of a message
  (messages.R9), so a digest of results or messages is no longer than before; one of approvals
  or questions is 14 tokens longer. A pull (`Next`) does not carry it: that turn is the
  agent's own. A digest does not say when the user last wrote: that changed
  nothing either. A turn that ends without text and without the
  call is as quiet, and nothing takes it as a fault. Test: `TestClosingLine`.
- originator.R14: A result or update entry gives, after its outcome, the
  report's typed verdict and the first 12 digits of its head when the
  report has them (mcp.R35, task.R80): "verdict NOGO, head 0123456789ab".
  An entry without them says nothing about a verdict. Its detail stands in
  parentheses: the processes that still ran at the report (task.R85).
  Tests: `TestResultEntryCarriesVerdictAndHead`,
  `TestResultEntryCarriesTheProcesses`.
- originator.R57: The entry carries the report, so most reports need no
  second read: the summary whole up to `SummaryBytes` (4 KiB; half of the
  reports counted on 2026-12-24 were under 3,000 characters), cut at a
  line's end with the bytes left out; one line for each finding (severity,
  id, location, the scenario's first line; at most 20 and 16 KiB as the wire
  encodes them, then the count, so one report always fits a digest); and
  how many open questions and checks not run only `task` shows. A summary
  of one short line stays beside the facts; else its lines are indented and
  quoted (messages' frames stay the digest's own). The text is part of the
  entry `Fit` measures. A pulled notice carries the same (`summary`,
  `findings`, `inTask`). An imported report in parts says so. Tests:
  `TestResultEntryCarriesTheReport`, `TestOneReportStaysWithinTheDigest`,
  `TestResultKeepsTypedOutputs`,
  `TestTaskToolIsCompact`.
- originator.R15: An approval entry gives, after its approval id, what the
  call will do: its tool call's detail (host.R39), else its title, on one
  line, as a question entry gives its message; for a task on another
  machine, the summary comes from that machine (federation.R34) and
  "; answer it on machine B" follows it. The notice's `summary` carries
  it; its `detail` stays empty. Tests:
  `TestApprovalEntryCarriesTheDetail`,
  `TestFederationOrchestratorCalls`.
- originator.R21: A message entry has no routine or information-only
  line; an ask keeps its "Ask:" line after its header. Test:
  `TestAskDigestAndWire`.
- originator.R23: A message's reply is one typed `Action`, selected once
  (`delivery.ReplyAction`) where its notice is read and carried as
  `metadata.reply`: Cuejack's short tool name and the arguments from the
  message's facts. A schedule's message: `send` with `to` its route
  (messages.R26), no `replyTo`; none without a route ("Nothing replies to
  it."). A session's or table teammate's: `send` with `to` and `replyTo`.
  An executor's: `send` with `to` its task, `delegate` with `contextId`, or,
  once its context closed, `delegate` with `referenceTaskIds` of its
  newest task. The ledger read of the message projects the context's
  closed state and newest task (`PeerMessage.FromClosed`, `FromLast`), so
  neither `Fit` nor a renderer reads the ledger inside its transaction.
  Every presentation uses that one selection: the digest (dispatcher,
  hook, Mod poll), the raw notice and `inbox list --json`, and `notices`
  (its `reply`, spelled, beside `next`); none selects again. The
  presentation spells the tool for the receiving session with the
  plugin's `ToolNamer` (harness.R45); core names no harness's spelling.
  Without one (a joined handle, an explicit originator, a plugin without
  `ToolNamer`) the bare short name stays. `Fit` measures with the same
  spelling as the text it fits. A model then does not pick another
  server's tool of the same short name.
  Tests: `TestReplyNamesCuejacksToolBesideAnotherSend`,
  `TestReplySpelledForTheRecipientsHarness`,
  `TestPulledMessageCarriesTheSpelledReply`,
  `TestNoticesNameTheReplyRoute`,
  `TestReplyAfterTheSendersContextClosed`,
  `TestScheduledMessageReplies`, `TestInboxNamesTheReplyRoute`.
- originator.R24: A task notice's entry says who runs the task, after the
  task id: " (Tarf)", the nickname of the task's executor (roster.R49),
  and nothing else: the profile stays a field of the views (mcp.R94). The
  notice read gives the executor's handle as a typed field
  (`Notice.Executor`); `delivery.Executor` makes the text. Nothing for a
  task without an executor (a peer task) or an imported notice;
  `assigned` and `cancelling` entries name their sender as before. The
  text is part of the entry `Fit` measures. Display only (roster.R52).
  Tests: `TestTaskEntryNamesTheExecutor`, `TestDigestWithExecutorsFits`.
- originator.R25: An entry carries what a simple answer needs, so it takes
  no second read. An approval entry names its one-time options (kind
  `allow_once`, `reject_once`; `Notice.Options`, read with the notice):
  "one-time options: allow-once (allow), reject (reject)". A form
  question entry with no detail names its fields from the requested
  schema (`Notice.Form`, in memory only; the wire carries the text). A
  field contributes, decided from its typed properties before rendering
  or counting: its name, its type (string, number, integer, boolean,
  array), its choice values unless it is secret, and the required and
  secret flags; never a title, description, default, example or a
  choice's title. At
  most 4 options and 4 fields, ids, names and choices of at most 64 bytes
  one line each, 8 choices a field; what does not fit is counted ("2 more
  field(s) in task"); a form Cuejack cannot read says to read it with
  task. An imported notice is answered on its machine and names neither.
  The pulled notice carries the same text (`options`, `form`). The text
  is part of the entry `Fit` measures with the wire's encoder. Tests:
  `TestEntriesNameWhatAnAnswerNeeds`, `TestOriginatorToolsOverStdio`,
  `TestSecretFieldShowsNoChoice`.
- originator.R26: A pull poll's `previewed` (at most 100, else
  `invalid_argument`) is the plugin's record of the notices an early
  preview showed (claude.R111). The digest text then starts with
  "Cuejack: these notices were also in an early preview. If you acted on
  one then, do not do it again.", a line `- KIND ID, task TASK (preview at
  HH:MM:SS UTC)` for each of its notices so recorded (at most 20, then
  `and N more`) and a blank line. `FitWith` counts the note, measured with
  `Marshal`; when the one notice a digest always takes leaves no room, the
  note is left out. Tests: `TestPreviewNoteIsInsideTheFit`,
  `TestPollNamesPreviewedNotices`.

## Code map

- `internal/delivery/digest.go`: the digest text, its byte fit, the loop note and the typed next calls (`Action`, `Tools`).
