# MCP: executor ask and tell

## Purpose

The executor bridge's two message tools by intent: `ask` when the executor
needs an answer or an action from its originator,
`send` for information. Both are delivered now (task.R152). Part of
the mcp module (mcp.md).

## Rules

- mcp.R79: `ask(text)` journals through the host's own method
  `_cuejack/ask` (no `to`; host send rules otherwise, mcp.R16): a host that
  does not know it refuses the call (`message refused: ...`), so an ask is
  never stored as a plain send. It never blocks: the
  text says to continue with work that does not need the answer, to end the
  turn if it cannot, that the answer comes as task input, and to ask once.
  `send` has no such mark; its text says to use `ask` for an
  answer, that the originator gets it now (mcp.R85), and not to send
  progress, status or a copy of the final report.
  Claude and Codex pre-approve `ask` with the other bridge tools
  (`host.BridgeTools`). Tests: `TestBridgeSendStoresForDelivery`,
  `TestProfiles`, `TestSetupReadsTheOwnersSetup`.
- mcp.R80: A pulled notice of an ask has `ask: true`; its message metadata
  has `askTask` (messages.R37). Test: `TestAskDigestAndWire`.
- mcp.R81: The originator's task line carries `askedAt`, the time of the
  oldest open ask (task.R144), so a reader sees the wait without a
  message. Test: `TestAskDigestAndWire`.
- mcp.R82: `respond` shows a question whose answer is recorded and not yet
  taken by the host as `delivering` (service.R131), never `pending`.
  Test: `TestQuestionTools`.
- mcp.R83: `respond`'s `decline` says the executor gets no reason, and to
  steer it the originator accepts with a note (a note or free-text field;
  the field hints say which). `content` no longer lists value types: each
  field's hint says them. Test:
  `TestQuestionTools`.
- mcp.R84: Codex native questions (`request_user_input`) are unavailable in
  Codex Default mode, which Cuejack's Codex executors use; the call returns
  "request_user_input is unavailable in Default mode" to the model and no
  question reaches Cuejack. This is a known limit, not worked around; `ask` is
  the harness-neutral
  path for an executor that needs its originator. Claude's
  AskUserQuestion works as a native question.
- mcp.R85: The executor's tool texts say how to wait for the originator:
  `ask` says to end the turn when it cannot continue, and not to wait with
  a background sleep or loop, because Cuejack then shows the task as
  waiting for its own work; `task_done` says to keep the turn until it,
  except to wait for an answer to `ask`, and that a background job does
  not keep the turn. `send` says the originator gets it now. Its
  description and the `send` and `ask` receipts say that the receipt
  means stored and that a refused send or ask comes back as a message to
  the sending task, the originator being told when that task cannot
  receive it (messages.R12); the send's also say that a queued message
  the recipient task ends before taking gives the originator a notice
  (task.R59). Test:
  `TestBridgeSendStoresForDelivery`.
- mcp.R130: `respond` answers with what it did: the ids, `state`,
  `decision` or `action`, `escalated`, `refusal` and `outcome`; never the
  request again. A `reason` is optional in `respond` and `cancel` (and
  `--reason` of `approval decide`, `question answer`, `task cancel`): the
  record then has none, and a repeat without one is the same request
  (task.R35, R67). Evidence stays required where the
  owner states it (`admin resolve`, `admin release-digest`). Tests:
  `TestOriginatorToolsOverStdio`, `TestQuestionTools`.

## Code map

- `internal/mcp/executor.go`: `ask`, `send`, `journalSend`.
- `internal/host/link.go`: `MethodAsk`.
- `internal/mcp/originator.go`: `ask` and `askedAt` on notice and task lines; `respond`.
