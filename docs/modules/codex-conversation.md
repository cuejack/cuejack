# Codex plugin: conversation

## Purpose

The conversation of a Codex thread for a paired device
(rc-conversation.md): its stored items, read through the shared
app-server of its CODEX_HOME, else Cuejack's private one (codex.R58),
whoever runs the thread (`harness.Conversation`, harness.R10), and the
owner's input to a thread out of Cuejack's reach (codex.R60). Part
of the codex module; its purpose, other rules and code map are in
codex.md.

## Rules

- codex.R18: Each read dials the thread's shared app-server and closes
  the connection when it returns; without one that answers it leases
  Cuejack's private app-server (codex.R58) and gives it back. `thread/read`
  never asks for turns (`notLoaded` is codex.R59; `active` with active
  flags is waiting on the user). The newest turn of a loaded thread
  (`thread/turns/list`) gives its id and whether it is `inProgress`.
  `thread/items/list` (descending) gives the tail (at most 100 items),
  an older page by the app-server's opaque cursor (`b<order>.<cursor>`),
  and a live read (20 items) after a live cursor (`l<order>.<id>`) that
  names the newest item shown: the items newer than it are new; when it
  is not among them, the read is a fresh tail (`Reset`). Orders count
  down from the tail's newest for older pages and up for live items. An
  item shows once it completed; a running turn shows from the turn
  state. A thread whose store cannot list items (-32601,
  "thread/items/list is not supported yet") is "Conversation not
  available for this thread.", with no `itemsView: full` fallback. An
  item's id is its turn id and item id. Map: `userMessage` to user
  (`clientId` kept, images as codex.R57), `agentMessage` and `plan` to
  agent, `reasoning` summary to thinking, `contextCompaction` and review
  mode to notes, every other variant (`commandExecution`, `fileChange`,
  `mcpToolCall`, `webSearch`, …) to a tool (status, error from the
  status, exit code, error or success). `Item` reads its turn (up to 5
  pages of 100) for its input (command and cwd, paths, arguments) and
  output (aggregated output and exit code, diffs, result or error). The
  live read is due every 2 s while the conversation is open, for both
  shared and embedded threads, also while idle or before any turn. A
  short turn can start and end between reads; plugin hints wake the
  conversation stream (codex.R61). No conversation is
  read when no device has it open (rc.R15).
  Tests: `TestConversationReadsStoredItems`,
  `TestConversationPagesOlderItems`, `TestConversationLiveUpsertsAndGaps`,
  `TestConversationUnavailableThreads`,
  `TestIdleConversationReadsAShortTurnsReply`.

- codex.R61: Open conversation hints (harness.R32). The daemon's `New`
  plugin watches successfully stored load reports of UserPromptSubmit,
  Stop, PermissionRequest and Interrupt (also SessionStart): its state,
  turn, state-start time, hook event and per-load hook sequence form the
  revision. Another hook in the same state still wakes a read; a retry or
  identical report does not. While a live read is open it also holds
  an initialized connection to the known shared app-server and drains its
  notifications. Matching `threadId` on thread/status/changed,
  thread/closed, turn/started, turn/completed, item/started and
  item/completed gives a hint; other threads, requests and partial deltas
  give none. It calls no thread/resume and starts no private reader for
  the watch, so viewing a stopped or embedded thread never loads it.
  Broadcast status changes are available for existing loaded threads;
  item and turn notifications depend on the server's subscription.
  A failed watch leaves reports and the 2 s repair path in use. Stop
  cancels the connection and waits for its reader to exit. The zero
  plugin watches none. No partial text is sent: a future subscribed
  shared connection could use item/agentMessage/delta; an embedded
  Codex's hooks expose boundaries, not its in-flight text. Tests:
  `TestConversationNotificationsWakeOnlyTheirThread`,
  `TestConversationHookReportsWakeReaders`,
  `TestRepeatedConversationHooksWakeReaders`,
  `TestIdleConversationReadsAShortTurnsReply`.

- codex.R56: Names and questions (harness.R28, R29). An `mcpToolCall`
  is named `<server> · <tool>`. No item carries questions: Codex
  keeps `request_user_input` only as a server request
  (`item/tool/requestUserInput`) and stores no thread item for it
  (codex-rs `thread_history.rs` and the handler, read 2026-10-29), so a
  tool of that name stays a step. Test: `TestConversationToolNames`.

- codex.R57: Images (harness.R30). An item's images: a `userMessage`'s
  `image` with a `data:image/…;base64,` URL and its `localImage` paths,
  an `imageView`'s path, an `imageGeneration`'s inline result (else its
  `savedPath`), the `image` parts of an `mcpToolCall` result and the
  `inputImage` data URLs of a `dynamicToolCall`. A remote URL or a file
  id stays "[image]". The ref is the item's id and the image's index.
  A path's size and type come from its first 12 KiB; a path that is gone
  or no image keeps its place without them. `Image` finds the item again
  (as `Item` does) and reads only that item's image: a path is opened
  without blocking and read only as a regular file of at most 32 MiB
  whose bytes are an image. `imageView` is named "view image" with its
  path, `imageGeneration` "generate image" with its revised prompt; an
  MCP result's output leaves the images' data out. Test:
  `TestConversationImages`.

- codex.R84: An owner input (harness.R47). A `userMessage` is one only
  on Codex's own record: its `clientId` is an owner input's id
  (`inp_` and 32 hex digits), which only Cuejack gives
  (`clientUserMessageId` of `Input`, `InputAt`, `QueueInput`), and its
  text starts with the marker line; a line that names an id names that
  one. The item then carries the device and that id as `Input`, and its
  text has no marker line. A message with the line and another client's
  id, or none (typed or pasted), and an input id on other text, are the
  user's text, whole. Messages that Cuejack gave since the feature
  began (2026-10-13) have that client id. Test:
  `TestOwnerInputEvidence`.
- codex.R59: A thread no app-server has loaded (`notLoaded`: it runs in
  its own codex process, codex.R8, or not at all) has a conversation: its
  stored items, read as codex.R18 without loading it, and `Queue`
  (harness.R31) with the owner words "This Codex runs in its own process
  (cmux, Codex app). Messages wait until it is idle; stop it in the
  terminal." and "Queued · runs when Codex is idle", and, only while the
  newest turn ended interrupted (`interrupted` with an end time), the
  detail "After an interrupted turn, Codex waits for the next prompt
  typed in its terminal." It never waits on its user here. Its newest turn: ended when it has an end time
  (`completedAt`); else, when its load's report (codex.R37) names that
  turn, running while working or waiting and ended when idle; else
  unknown, so the page has no turn (no working line, no stop), and the
  live read is due as for a running turn. Codex reports such a turn as
  `interrupted` without an end time while it runs, so the status alone
  is never read as running or interrupted (probe
  `codex-embedded-read-send`, section 3). Tests:
  `TestConversationOfAnEmbeddedThread`,
  `TestConversationOfAThreadTheSharedServerHasNotLoaded`,
  `TestQueueDetailOnlyAfterAnInterruptedTurn`.
- codex.R60: Owner input to a thread out of reach (harness.R31,
  inputs.R3): `Open` without a control socket and `Ready` of a
  `notLoaded` thread fail with an error that wraps `ErrOutOfReach` (the
  agent-facing diagnostic stays its text); `QueueInput` adds one
  `thread/queue/add` with the input id as `clientUserMessageId` and one
  text item, through the shared app-server when one answers, else the
  private one. Codex runs it as a user turn when the thread is idle,
  after a running turn ends, and not after an interrupted turn until the
  next typed prompt ends a turn; its `userMessage` keeps the id as
  `clientId`, which settles the app's bubble (rc.R16). A refused add is a
  rejection, no server to add through sends nothing (a rejection), and an
  answer without a queued submission id leaves it unknown. There is no
  stop: `turn/interrupt` from another process cannot reach the thread.
  Test: `TestOwnerInputQueuesIntoAnEmbeddedThread`.

- codex.R107: Edits (harness.R135), of a `fileChange` whose status is `completed`
  and that has no error; a status that is missing or not known is not shown as
  completed. A hunk's head without its ranges makes the call not known. A thread's item is
  exact: the whole text of a file added or deleted, and the unified diff of one
  updated or moved, with its old path above it. An executor's call has codex-acp's
  diffs, one old and one new text for each hunk: the count is the shortest diff of
  the two, without line numbers. Its `locations` name every file, and a call whose
  diffs are not of the same files is not known: codex-acp leaves out a diff over 1
  MiB or one it cannot parse. A move lists two files with one diff, which looks the
  same, so an executor's call with a move is not known. An edit made by a shell
  command is a command, no edit. Tests: `TestFileChangeEdits`,
  `TestFileChangeStatus`, `TestFileChangeError`, `TestHostedEdits`.

## Code map

- `internal/harness/codex/conversation_changes.go`: report and shared notification hints (codex.R61).
- `internal/harness/codex/images.go`: images, refs and `Image` (codex.R57).

- `internal/harness/codex/conversation.go`: `Tail`, `Before`, `After`,
  `Item`, items to the neutral items, the embedded state (codex.R59).
- `internal/harness/codex/plugin.go`: `QueueInput` (codex.R60).
