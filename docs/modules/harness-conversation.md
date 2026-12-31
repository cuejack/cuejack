# Harness plugins: conversations

## Purpose

Read a session's own conversation from its harness's record, for the
owner's devices, without the core knowing a harness's tool names or
formats. Part of the harness module (harness.md); change hints are
harness-conversation-changes.md, the core's reading and event lines
rc-conversation.md.

## Rules

- harness.R10: An attached plugin may read its sessions' own
  conversations (`Conversation`, optional): neutral items (user, agent,
  thinking, tool, note) oldest first, with the plugin's own opaque
  cursors, the session's turn (id, running; nil when unknown) and whether
  it waits on its user. `Tail` and `Before` read at most the query's item
  limit; `After` reads once what changed after a live cursor and gives a
  fresh tail with `Reset` for more changes, a gap or a new source; the core
  waits `Poll` between reads, or a change hint (harness.R32). `Item` reads a tool's input and output. All
  reads happen in the call under its context, so only a request a device
  holds reads a conversation (rc.R15); a plugin keeps no connection or
  timer after its live watch stops, except a reader process of its own
  that ends when idle (Codex's private app-server, codex.R58). The query carries the state dir, where
  integrate installed the plugin's files. Tests:
  `TestSessionConversationFromItsSource`,
  `TestSessionConversationReadsOnlyWhileOpen`.
- harness.R47: An owner input is typed data from the plugin, never the
  core's reading of text. A plugin sets a user item's `Input` (device,
  and the input's id when the record or the marker line of such a row
  names it) only when its harness's own record says Cuejack submitted
  the item, and then gives the item's text without the marker line
  (inputs.R17): Claude claude.R85, Codex codex.R84. The core sets
  `owner`, `device` and `inputId` from `Input` only and never parses a
  marker line. A typed or pasted copy of the line, old or new, has no
  such record: it is the user's text, shown whole, with no flag, device
  or id. Tests: `TestOwnerMarkerNeedsHarnessEvidence`,
  `TestTranscriptOwnerInputId`, `TestOwnerInputEvidence`.
- harness.R20: Cuejack's own items, so the core never knows a harness's
  tool names or formats. An attached plugin's conversation marks them
  from the harness's own record, never from text a user could type: a
  call by its actual tool name (`ConversationTool.Cuejack`, with its whole
  input and `Result`, the tool's result JSON text when the harness
  recorded one that did not fail, at most 16 KiB, else empty: Claude the
  result's text, Codex the MCP result's structured content, else its
  first text; a summary or input that names a Cuejack tool is not one),
  and a
  user item by who submitted it (`ConversationItem.Digest`). Claude: the
  originator server's `mcp__<server>__<tool>`; a row whose `origin` is
  kind plugin, name cuejack, without `asUser` (an owner input has it),
  or its `plugin_note` row (claude.R85), gives the id in its digest footer
  (`delivery.DigestIn`). Codex: an
  `mcpToolCall` of server `cuejack`; a user input whose `clientId` is a
  digest id (Send and Steer give it). A pasted or edited copy has neither
  record and stays the user's. A hosted plugin may find the bridge's calls
  in its adapter's tool lines by the tool name the adapter stored
  (`CuejackCalls`), never by a title or kind (a shell call's title is its
  command): Claude `mcp__cuejack_executor__<tool>` (claude-agent-acp sends
  the name with every call). codex-acp sends no name and gives an MCP call
  the kind of a command, so the Codex plugin finds none: those calls stay
  steps. The core builds the lines (rc.R70, rc.R71). Tests: `TestCuejackItems`, `TestCuejackCallResult` (both plugins), `TestDigestIn`,
  `TestSessionCuejackEvents`, `TestExecutorCuejackEvents`.
- harness.R26: A harness's own notifications. A user item the harness
  itself submitted (a background task ended, another session's message)
  carries `ConversationItem.Notice`, a short line, and keeps its whole
  text; the plugin sets it only from the harness's record of who
  submitted the item, never from its text, so the user's typed words stay
  the user's. The one exception is a fixed marker the harness writes
  with no other record, matched as the item's whole content (Claude's
  interrupt marker, claude.R40). Claude: claude.R40; Codex marks none. The core shows it as
  a notice item (rc.R86). Tests: `TestHarnessNotices`,
  `TestHarnessNoticeItems`.
- harness.R28: Question calls. A tool item of a call that asked the
  user questions in the terminal carries `ConversationTool.Questions`:
  each question's text and its answer exactly as the harness recorded
  it (none while it waits or when it ended unanswered), and `AnsweredAt`,
  the time of that record. The plugin finds the call by its actual tool
  name and reads the answers from the harness's own record of the
  result, never from text, and never splits or reorders an answer; a
  tool with a similar name has none. Who answered is in neither harness's record, so
  it is not given. Claude: claude.R43. Codex keeps no item for
  `request_user_input` (a server request only, codex.R56), so it marks
  none. The core sends them (rc.R105). Tests: `TestQuestionCalls`,
  `TestConversationToolNames`, `TestQuestionItems`.
- harness.R29: Readable tool names. `ConversationTool.Name` is the name
  to show, made by the plugin: an MCP tool is `<server> · <tool>`
  (Claude `mcp__chrome-devtools__take_snapshot`, Codex an `mcpToolCall`
  of that server and tool); a built-in tool keeps its name. The core and
  the app show it as given. Tests: `TestQuestionCalls`,
  `TestConversationToolNames`.
- harness.R30: Images. A conversation item carries the images that the
  session's own record keeps for it (`ConversationItem.Images`): a user's
  attached images, a tool result's, a generated image, in order, each a
  ref, its media type and its own size in pixels (0 when not known), and
  the item's text no longer names them as "[image]". A ref is the
  plugin's own and opaque to the core. A plugin that implements
  `ConversationImages` reads an image's bytes (at most 32 MiB) by
  finding the item again in that session's conversation and taking its
  image there; a ref never carries a path, so another session's ref, a
  crafted ref or a path is not found. An image the plugin cannot read
  (a remote URL, a file id) stays "[image]". Claude: claude.R44; Codex:
  codex.R57. The core scales and sends them (service.R78, rc.R111).
  Tests: `TestTranscriptImageRefsAreScoped`, `TestConversationImages`
  (both plugins).
- harness.R115: Step kinds. `ConversationTool.Step` says what a call did in a
  neutral word (`StepKind`): edit, read, run, search, look (read, listed or
  searched files: the harness does not say which), web (a web search), page
  (a web page opened), screenshot, image (made), delegate (another agent
  started), or other. The plugin gives it by the tool's actual name
  (`StepKinder`), once for both sides: an attached plugin sets it on its
  items, and the core asks for it on a hosted session's tool line, with the
  adapter's own tool kind. A tool the plugin does not know is `other`, never a
  guess; so is an ACP kind that covers two things (Codex gives `execute` for a
  command and an MCP call, and names only its unified exec; ACP's `fetch`), and
  ACP's `read` is `look`. Of MCP tools only `take_screenshot` and
  `browser_take_screenshot` are known, by the whole of the tool's own name. A
  plugin
  refines the kind by the harness's record of the call: Codex's own parse of a
  command (only reads or searches is no command run), its web
  search's open page, a sub-agent's start. `On` is what the call names: the
  files, pages or agents; empty when it does not say; a hosted line has only
  the files of its edit (harness.R135). An agent whose plugin is no `StepKinder` (agy, whose name for an MCP
  tool does not show where the tool's own name starts) or that has none gives
  its own ACP kinds. The core and the app
  know no tool names. The conformance case of A20 and H22 checks each plugin's
  table (`steps` in its oracle: attached calls for A20, hosted lines for H22) and
  that unknown names are `other`. Sent as
  rc.R438. Tests: `TestCapabilityConformance`, `TestConversationSteps` (both
  plugins), `TestExecutorConversationSteps`.
- harness.R135: What an edit changed (`Edit`): the lines added and removed, and
  each file's diff, only from the harness's own record of the result, never from
  the call's input or a file on disk. A record that misses a part gives no `Edit`:
  not known is never zero. `NewEdit` is the one check for every harness: each change
  has its path, its kind and the texts of that kind (a missing text is not an empty
  one), and each hunk has as many lines as its head says. One change that fails
  makes the whole call not known. An attached plugin sets `ConversationTool.Edit`; a
  hosted one reads it from its call's state (`EditReader`): each update replaces the
  part that it carries (locations, content, the harness's record), and the host
  journals the edit of the whole state once the call completed. The output stays as
  it came, and says how much of its start is diffs. The counts are of
  all lines. At most 64 files are named, once each, in at most 8 KiB of paths; the
  others are counted. The diffs are at most 8 KiB for one call, cut at whole lines with the
  lines left out counted. Claude: claude.R133; Codex: codex.R107. Other agents (agy)
  give none. The core counts only a completed call (service.R46, rc.R438). Tests:
  `TestDiffLines`, `TestEditNeedsWholeRecords`, `TestEditBounds`,
  `TestActivityKeepsAnEdit`, `TestConversationEditLines`.
- harness.R143: The agent's words on a command. A hosted plugin may read them from a
  call's update (`WordsReader`; Claude: claude.R136); the host journals them as one
  line beside the adapter's title, which stays as it came. Only the step's line of a
  conversation shows them, until a new input comes without words. An approval, on every surface, comes from the permission
  request alone, which has none. Tests: `TestApprovalOfADescribedCommand`,
  `TestConversationCommandSteps`, `TestConversationCommandAlone`.
- harness.R147: A record that a harness keeps as a file of JSON lines is read by
  `internal/harness/jsonl`, from its end and never whole: one budget for every byte of a read, at most
  one line of the cap in memory, a longer line shrunk with its cuts named, and a last line
  without its newline left for the next read. Claude Code's transcript and agy's use it. Tests:
  `TestTranscriptOversizedRows`, `TestTranscriptRowSplitByTheBudget`, `TestTranscriptTornLastLine`,
  `TestTranscriptFIFORefused`, `TestConversationPages`.

## Code map

- `internal/harness/edit.go`, `internal/harness/claude/edits.go`,
  `internal/harness/codex/edits.go`: what an edit changed (harness.R135).

- `internal/harness/conversation.go`: the optional conversation capability, its items and Cuejack calls (rc-conversation.md).
- `internal/harness/stepkind.go`, `internal/harness/claude/steps.go`,
  `internal/harness/codex/steps.go`: the step kinds (harness.R115).
- `internal/harness/images.go`: the images of conversation items.
- `internal/harness/claude/cuejack.go`, `internal/harness/codex/cuejack.go`: each plugin's Cuejack calls and delivered digests.
