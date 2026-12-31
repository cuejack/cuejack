# Peer messages: executor sends and asks

## Purpose

What an executor sends with its bridge: sends to siblings and to its
originator, their loop guard, the sends a task lists, asks, and how a
sibling in another workspace is named. Part of the messages module; its
purpose, other rules and code map are in messages.md.

## Rules

- messages.R12: An executor's bridge `send(to, text)` (mcp.R16) is
  pre-approved in Claude (`autoAllow`) and Codex like `task_done`. The
  host journals it under the last turn, once per send id, before it
  answers; it refuses text that is not 1 byte to 16 KiB of UTF-8 without
  control characters, a `to` that is not one token, and a last turn
  neither running nor idle (an idle attempt may send; the incarnation
  fence stays). The host never resolves `to`. The daemon binds the send
  at import, its linearization point, for the session and attempt the
  journal names: the sender's attempt must still govern a task that has
  not ended and has no cancel request (the host's check is only an early
  filter), else the send records a `sibling.refused` event and a
  `sibling` notice on the sending task with the text (2 KiB). A handle of a
  sibling (an open executor context its originator holds now, after any
  claim) becomes a message, naming its sender, to the newest task of that
  context that has not ended, steered where it can be (messages.R16,
  R17), else queued; the originator's own handle becomes a peer message
  (messages.R3–R8); either stays on the sending task (R24). A sibling with no such task, a cancel request or a
  wait for owner resolution, and any other `to` or other refusal (an ask
  with no originator handle, invalid text, a full queue), is refused with
  a message from Cuejack (`fromCuejack`, no sender) to the sending task,
  under the send's key: "Cuejack did not deliver your message to <to>:
  <reason>. Its text begins: <first 512 bytes>", steered where it can
  be, else queued and held before its report (messages.R22), and a
  `sibling.refused` event; the originator gets no notice for it, and the
  task's messages keep it. One the task's end drops unread becomes a
  `sibling` notice (task.R59), and so does one whose steer settles
  `unknown` (messages.R17). A send id
  binds or is refused once; a send identical (target and text) to one
  the same session made within 10 minutes by journal time stores nothing
  and counts no hop (`sibling.repeat`); import time never counts. A send
  without a valid journal time takes no part in the window: it is a new
  message (`sibling.untimed`) and the import goes on. Each attempt's
  framing lists, as of the attempt, only siblings that govern a task that
  has not ended: handle, human-given name, state (with reason), quoted
  title, "in your workspace" when it shares the reader's workspace (else
  the names of R41), at
  most 10 then "and N more", after the lead `SiblingsLead` ("Other
  executors of your originator with open tasks (for reference; their
  tasks are not yours):"; each line names its own fields), and the
  originator's handle. When the
  originator has a roster handle (an active session or joined handle, the
  peer-message targets) the framing names it also with no siblings; a CLI
  originator has none and is not named. How to send to them (the send
  tool) is said on the brief turn only; a message turn names the handles
  and leaves it to the brief turn and the `send` description (since
  2026-11-18). It
  carries nothing taken from a brief (no brief text, task name, adapter
  title, or name of an untitled workspace). A swarm member's framing and
  sends follow swarm.R11 and swarm.R12 instead.
  Tests: `TestSendIsJournaledUnderTheLastTurn`,
  `TestCrashAtEachJournalStep`, `TestIdleExecutorSends`, `TestProfiles`,
  `TestSiblingSendFromIneligibleAttemptIsRefused`,
  `TestCanceledIdleExecutorSendIsRefused`,
  `TestSiblingRetryStoresNothingNew`,
  `TestSiblingRetryAfterReconnectStoresOnce`,
  `TestSiblingWindowUsesSendTime`,
  `TestUntimedSiblingSendsAreNeverMerged`,
  `TestSiblingSendBindsAtImport`, `TestSiblingListOnlyActiveWork`,
  `TestSiblingListFraming`, `TestSiblingSendThroughTheJournal`,
  `TestSiblingLineCarriesNothingFromABrief`,
  `TestFramingNamesTheOriginatorWithoutSiblings`,
  `TestNoticesNameTheReplyRoute`, `TestWatcherSendsListedUnderTheTask`,
  `TestRefusedSendReachesTheSender`.
- messages.R15: Executor sends have the loop guard of messages.R6. All sends between two handles, in either direction, share
  one thread per pair (`threads.pair`), opened at the first send that may
  go: a sibling's followUp counts a hop on it and names the thread and hop
  in its framing, which from hop 10 carries the wrap-up note; a send to the
  originator joins the same thread as a peer message (messages.R6). No hop
  count refuses a send. Tests:
  `TestSiblingLoopGuard`, `TestSiblingMessageFramingCarriesTheLoopNote`.
- messages.R24: A send the import binds (messages.R12) is kept on the
  sending task and the attempt it bound to, immutably, by an event in the
  same transaction: `originator.sent` for a peer message to the
  originator, `sibling.sent` (as before) for a message to a sibling's
  task. Its detail starts with the message id, then ` to ` and the target
  handle. A repeat (`sibling.repeat`), a refusal and a send id seen again
  write none. The message keeps its own custody, retry and reply rules;
  the event only names the task, unlike `fromTask` (the context's newest
  open task when the notice is read). No ledger step: events exist.
  Tests: `TestSendsListedUnderTheSendingTask`,
  `TestWatcherSendsListedUnderTheTask`.
- messages.R25: `Sends` reads, for a set of tasks in one query, the
  newest 20 sends of each (oldest first) and their count, from those
  events joined by message id to the peer message or task message: the
  attempt, the target, whether it went to a sibling, the text (1024
  characters at most), its delivery state now and the bind time. Sends
  from before this rule are listed when their event exists: sibling
  sends are, earlier sends to the originator are not. Tests:
  `TestSendsListedUnderTheSendingTask`,
  `TestWatcherSendsListedUnderTheTask`.
- messages.R35: The executor bridge has no routine flag. An executor's
  `send` to its originator is a queued peer message, delivered now like
  every message (task.R152). A send to a sibling is task input, steered or
  queued as before (messages.R12). A journal receipt still means stored
  for import, not delivered. Tests: `TestExecutorAskAndTell`,
  `TestBridgeSendStoresForDelivery`.
- messages.R37: An executor's `ask` is a message to its originator, never to
  a sibling: it has no `to`. It is immediate and a steer by default, like a
  send that needs the recipient (task.R140). Its wire metadata carries
  `askTask`, its digest entry says "Ask: the executor needs an answer or an
  action from you. The ask is open until you send to its task.", and a
  pulled notice has `ask: true`. A reply is a `send` to that task.
  Tests: `TestExecutorAskAndTell`, `TestAskDigestAndWire`.
- messages.R46: With a task id in `to`, `send` accepts `replyTo` and it has
  no effect: a message to a task goes to its executor (for a swarm, to the
  finalizer), and a new one answers the open ask (R38), whatever the id is. The tool passes nothing down. A
  session's `replyTo` is checked (R5). Test:
  `TestSendGoesToATaskOrAnAgent`.
- messages.R38: An ask is open until a later message from the originator
  reached its task or the task ended (task.R144); the sender reads nothing
  about it and has no reason to repeat it. Tests: `TestOpenAskRule`,
  `TestAskDigestAndWire`.
- messages.R41: A sibling in another workspace (R12) also names where it
  works, so an executor can match a process's cwd to its agent: `workspace
  <slug>` when that workspace has a title (its slug then comes from a given
  name or title; an untitled one's slug and worktree come from its brief),
  and `directory "<path>"`, the whole absolute directory, quoted with
  every character kept or escaped, for a titled worktree or any directory
  workspace: a cwd matches it as a prefix, and first/src and second/src
  stay apart. A path over 256 bytes keeps its end after
  "…". The header line says so. Tests:
  `TestSiblingNamesItsWorkspace`, `TestSiblingDirectoryIdentifiesTheCwd`,
  `TestSiblingListFraming`.

## Code map

- `internal/task/siblings.go`: sibling sends bound at import, the siblings an attempt's framing names.
- `internal/task/sends.go`: the sends a task lists (R24, R25).
- `internal/task/peers.go`: threads, messages, send with deduplication and refusals, delivered and acked states, undeliverable on a handle's end.
