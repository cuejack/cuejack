# Claude Code plugin: conversation

## Purpose

The conversation of a Claude Code session for a paired device
(rc-conversation.md): the Go plugin reads
the session's JSONL transcript from its end, never the whole file
(`harness.Conversation`, harness.R10). Part of the Claude plugin; its
purpose, other rules and code map are in claude-code.md.

## Rules

- claude.R46: Compaction summaries. A main-chain `user` row with
  `isCompactSummary: true` gives exactly one user item through the notice
  path: both its text and notice are "Conversation compacted". Its
  timestamp and row id stay; none of its content, tools or images is
  shown or available through detail reads. This flag is checked before
  content and `isMeta`; sidechain and other row types stay excluded.
  Summary wording never classifies a row. `isVisibleInTranscriptOnly`
  alone does not classify one: no separate row kind is established.
  Tests: `TestTranscriptCompactionFlags`, `TestTranscriptCompactionReads`.

- claude.R45: Open conversation hints (harness.R32). The daemon's `New`
  plugin translates the Mod's successfully stored turn and tool reports
  into hints for that session's open readers. Its turn evidence and tool
  sequence are the revision, so repeated tools past the ring's limit still
  differ; title changes, shortened content and identical heartbeat reports
  give none. A Mod without the tool sequence still gives turn hints;
  its tool items use timer repair. The
  zero plugin watches none. No additional transcript watcher or Mod
  report loop is added. Reads still use complete transcript rows and the
  current waiter's trusted turn state, with the 2 s timer as repair. No
  partial text is sent: a future Mod change could relay chunks observed
  in its `turn.step` stream; the existing report path carries its bounded
  turn and tool ring. Test: `TestConversationModReportsWakeReaders`;
  `TestChannelConversationWakesOnPluginSignal`.

- claude.R27: The transcript. The Mod's waiter registration carries the
  session's transcript as its address, `{"transcriptPath": ...}`, from
  `transcript_path` of `classic.SessionStart` and
  `classic.UserPromptSubmit`, only when its file name is the session id,
  and registers again when the path changes. `CheckAddress` takes only
  an absolute clean path; a refused address is left out and the waiter
  still registers. A read opens the path only as
  `<config dir>/projects/<dir>/<session id>.jsonl` of the config dir
  integrate installed into (config.js under the state dir; none known is
  unavailable): one directory below `projects`, the target's own session
  id, both real directories, the canonical path under the canonical
  config dir (which may be a link), opened without following links or
  blocking (a FIFO never holds the open) and read only as a regular file.
  A directory that a same-user process swaps after the check is not defended.
  Anything else is "Conversation not available: …" and nothing is read.
  Items come from main-chain `user` and `assistant` rows. Compact
  summaries give only a notice (claude.R46). Other `isMeta` rows give
  nothing unless they are a peer's message (claude.R40) or an owner
  input that the Mod appended; an `attachment` row gives an item only as
  claude.R85 says. `isSidechain`
  and other row types such as `summary`, `system` and `queue-operation`
  give nothing. Content gives text, thinking, tools (`tool_use` and
  server and MCP uses; summary by claude.R136; closed by the newer `tool_result` with their
  `tool_use_id`, failed on `is_error`), images (claude.R44), and
  "[image]" and "[document]" for the rest; at most 64 per row. An item's id is `r<row start>.<block>`, and its order
  is that place. A read counts every byte against one 4 MiB budget and
  buffers at most 1 MiB of a row; a longer row whose start the read
  finds is shrunk (claude.R44); one that carries over from an earlier
  read, or that does not shrink to 1 MiB, is a note "A row of at least N
  MiB is not shown.", keyed by its end (`o<end>`), exact once its start
  is found, which then replaces it. A page never splits a row
  or passes the item limit, and its cursor is below the one given. When
  the budget ends inside a row of at most 1 MiB, the page ends at that
  row's end and the next read reads it whole; a page with no complete row
  yet reads one row past the budget, up to 1 MiB, once per page. Only a
  row over 1 MiB carries over, as the cursor's discard state with its
  size lower bound (`b<inode>.<offset>.<seen>`). Calls and results are
  matched back and forward within the budget, so a tool shows alike on
  both pages; a result whose call is beyond it is a tool with "call not
  shown" under its own id. The tail starts after the last newline; a
  last line without one is taken by the live read once it ends. The live
  read (`l<inode>.<offset>.<skip>`, on hints and every 2 s while a device holds it)
  reads the complete rows from its offset, finds a result's call back
  within the budget and gives the tool whole under the call's id; another
  inode, a file shorter than the cursor, over 4 MiB of new bytes or more
  new items than a page give a fresh tail (`Reset`). `Item` reads the row
  at the id's start (it must follow a newline) and, for a call, its result
  forward within the budget. The turn is the Mod's report under its
  current waiter (claude.R13): its turn id and running; none after a
  reload. Waiting on the user is never set; an owner input waits for idle
  (claude.R24). Tests: `TestTranscriptPathIsChecked`,
  `TestTranscriptRowsAndTools`, `TestTranscriptTornLastLine`,
  `TestTranscriptNewEpoch`, `TestTranscriptOversizedRows`,
  `TestTranscriptRowSplitByTheBudget`, `TestTranscriptSkippedRowsAdvance`,
  `TestTranscriptCallBeyondTheBudget`, `TestTranscriptPageLimit`,
  `TestTranscriptCallSearchKeepsTheBudget`, `TestTranscriptFIFORefused`;
  plugin test "registration".

- claude.R40: Claude Code's notices (harness.R26). A main-chain user row
  whose `origin.kind` is `task-notification` gives its `<summary>` (else
  "Task notification"); one whose kind is `peer` (a subagent's hand-back
  or another session's message, which Claude Code keeps as an `isMeta`
  row, read only for this) gives "Message from <origin.name>" (else
  "Message from another session"). Any other origin (`human`, a plugin,
  none) gives no notice, whatever its text; other `isMeta` rows give
  nothing. One exception reads text, because Claude Code keeps no other record
  of it: its interrupt marker, a user row with no origin whose whole content
  (a string or one text block) is exactly "[Request interrupted by user]" or
  "[Request interrupted by user for tool use]", gives "Interrupted" and keeps
  its text. The marker with other text, or a row with an origin, stays the
  user's. Tests: `TestHarnessNotices`, `TestInterruptMarkerIsANotice`.

- claude.R43: Questions (harness.R28, R29). A call of the built-in
  `AskUserQuestion`, by that exact name, carries its input's questions;
  its result row's `toolUseResult.answers` (question text to answer) gives
  each answer as recorded (a multi-select's labels joined by ", ", or
  the text typed; labels and text may hold commas, so it is never
  split), read only from a row with one `tool_result`; that row's
  `timestamp` is `AnsweredAt`. A rejected call (`is_error`) or one
  without a result has no answers. Every tool's
  name `mcp__<server>__<tool>` shows as `<server> · <tool>`. Test:
  `TestQuestionCalls`.

- claude.R44: Images (harness.R30). An `image` block with a base64
  source of an `image/*` type is an image of its row's first user or
  agent text (an item of its own when the row has none); one inside a
  `tool_result`'s content is an image of that tool. Its ref is
  `i<row start>.<block>` or `i<row start>.<block>.<part>`, its size read
  from its first 12 KiB. Other images and documents stay "[image]" and
  "[document]". `Image` reads the row at the ref's start again (it must
  follow a newline and end within the budget), parses it as a page does,
  and decodes only the image the parse gives under that ref; a hidden
  row (sidechain, meta) gives none. A row over 1 MiB whose start is
  found is read again forward and shrunk: each JSON string over 16 KiB
  (only quotes and escapes are read) becomes a marker of its place in the
  file, so the row parses as one of at most 1 MiB; an image's bytes are
  read from that place, and a long text shows "[N MiB not shown]". The
  second read is not counted against the budget, so it at most doubles
  a read. Tests: `TestTranscriptImages`,
  `TestTranscriptImageInALongRow`, `TestTranscriptImageRefsAreScoped`,
  `TestTranscriptOversizedRows`.

- claude.R85: An owner input (harness.R47, inputs.R16). A user row is
  one only when its `origin` is kind `plugin`, name `cuejack` (Claude
  Code's own record that Cuejack's Mod gave the row) and its text
  starts with the marker line (inputs.R17). The item then carries the
  device and the line's id as `Input`, and its text has no marker line;
  a row written before the id has no id. Both delivery paths record
  that origin (probed, Claude Code 2.1.322): `$.prompt.submit`
  with `asUser` (After turn, Stop and send) writes a plain row with
  `asUser`; `$.session.append` (Now, claude.R56) writes an `isMeta` row
  with one text block and no `asUser`, and since 2.1.358 or before an
  `attachment` row of type `plugin_note` in its place: `plugin` names who
  appended it, `content` holds the texts, `rowUuid` is the appended row's id.
  Both are items. A `plugin_note` of `cuejack` that holds a digest (a
  steered message or report) is that digest's item (harness.R20). One whose
  `uuid` is not its `rowUuid` is no item: a copy is not the message's place;
  a compaction and a fork wrote none (2.1.358). A typed or
  pasted copy of the line has no such origin: it is the user's text,
  whole. Another plugin's row, and the Mod's other appended rows
  (previews, steered digests: their text starts with Cuejack's own
  words, never the marker line), are no owner input. Such an
  `isMeta` row and a preview's `plugin_note` stay no item. An owner input is never a digest,
  whatever its text ends with. The Mod is unchanged: the id is in the
  text that the daemon gives it. Tests: `TestTranscriptOwnerInputId`,
  `TestTranscriptSteeredRows`.
- claude.R136: A step's words. A call's summary is its main input: command,
  path, pattern, url, query, .... A call that gives both `command` and a
  `description` with a visible character shows the description, by the two
  fields and not by the tool's name (`commandWords`, for an executor's calls
  too, harness.R143). It is the agent's own claim: the opened step shows the
  command (service.R242), and a permission prompt shows the command
  (claude.R36). Tests: `TestStepShowsTheDescriptionAPromptTheCommand`,
  `TestApprovalOfADescribedCommand`.
- claude.R133: Edits (harness.R135). One record on both sides: a transcript row's
  `toolUseResult`, and the `tool_response` of the PostToolUse hook that
  claude-agent-acp sends with an executor's call. Exact: an Edit or a Write by its
  `structuredPatch` (every place of a `replace_all`, and what the user changed
  before accepting), a Write without a patch by its texts before and after, a
  NotebookEdit by its cell's source before and after. Not known: an Edit without a
  patch, a Write over a file whose old text Claude Code left out, different texts too
  long to compare (about 1400 lines each), a staged change, and a text that a shrunk row left
  out (claude.R44). The adapter's diffs made from the input are not read: a Write
  there looks like a new file. The result's text stays the output: Claude Code adds
  notes to it. Tests: `TestTranscriptEdits`, `TestTranscriptEditOfAShrunkRow`,
  `TestHostedEdits`.

## Code map

- `internal/harness/claude/conversation_changes.go`: Mod report hints (claude.R45).
- `internal/harness/claude/images.go`: image blocks, refs and `Image`
  (claude.R44); shrinking is in `internal/harness/jsonl` (harness.R147).

- `internal/harness/claude/transcript.go`: the path check. The
  reads within one budget are `internal/harness/jsonl`.
- `internal/harness/claude/conversation.go`: the address, rows to items,
  cursors, `Tail`, `Before`, `After` and `Item`.
- `internal/harness/claude/notice.go`: Claude Code's notices by their
  origin (claude.R40).
- `internal/harness/claude/cuejack.go` (`ownerInputOf`, `appendedInput`,
  `noteBlocks`): what the Mod gave, by the row's own record (claude.R85).
- `internal/harness/claude/questions.go`: question calls and readable
  tool names (claude.R43).
- `integrations/claude-code/plugin/hooks/logic.js` (`registration`) and
  `register.js` (the loop's registration): the transcript in the waiter
  registration.
