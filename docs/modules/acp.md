# ACP

## Purpose

Speak the subset of the Agent Client Protocol (v1) that the ACP host uses, over a
newline-delimited JSON-RPC 2.0 peer. The same peer carries the host's `_cuejack/*`
link and the executor MCP bridge. This package owns framing and message shapes. It
owns no journal, process or retry policy.

The client is hand-written. `github.com/coder/acp-go-sdk` was evaluated and
declined: it ran requests before earlier notifications.

## Rules

- acp.R1: One reader goroutine hands every inbound frame to the caller's handler
  with its exact bytes, in wire order, **before** acting on it. Requests are not
  reordered ahead of earlier notifications. A response reaches the waiting caller
  only after the handler returned. Unsupported requests are answered only after
  the handler saw them. A request may carry a hook (`StartAt`) that the
  reader runs with its response, error or not, after the handler and
  before it reads the next frame, also when the caller stopped waiting;
  `SetConfigOption` runs its hook only with a successful answer's
  result. A hook orders the response against later frames as the wire
  does; the waiting caller wakes later and cannot. Like the handler it must
  not wait for a response. Tests: `TestSinkSeesWireOrderBeforeActing`,
  `TestUnsupportedRequestAnsweredAfterSink`, `TestAnswerHookRunsBeforeTheNextFrame`.
- acp.R2: A slow handler slows the reader and therefore the remote writer. It never
  drops a frame or closes the connection. Test: `TestSlowSinkAppliesBackpressure`.
- acp.R3: The handler runs on the reader goroutine. It may write (respond, notify,
  start a request), but must never wait for a response, which only that goroutine
  can read. A handler error stops the peer with that cause.
- acp.R4: Nothing is sent implicitly. Ending a wait's context only ends the wait:
  no `session/cancel` and no `$/cancel_request` are sent, and the response is
  still delivered to the handler and to a later wait. `Cancel` is the only way a
  turn is cancelled. Test: `TestWaitEndingSendsNothing`.
- acp.R5: Stream end, read failure, write failure, an oversized frame (16 MiB) or a
  handler error closes the peer with a `*DisconnectError` matching
  `ErrDisconnected`, and fails pending waits with it. Remote errors are
  `*RPCError`. Tests: `TestDisconnectIsTyped`, `TestOversizeFrameStopsWithTypedError`.
- acp.R6: `session/update` is classified only by its raw `sessionUpdate` string and
  keeps the update object verbatim. Unknown kinds and unknown content blocks pass
  through untouched and are never coerced into a known kind.
  `SessionTitle` reads the optional `session_info_update.title`: missing
  or null keeps the title, an empty string removes it. Tests:
  `TestSessionTitleIsSparse`,
  `TestUnknownKindsPassThroughVerbatim`.
- acp.R7: A `session/request_permission` stays open until answered by its JSON-RPC
  id, and carries its params verbatim (`Raw`) beside the decoded summary,
  including the adapter's tool name. The client never answers it on its own,
  except one that no decision could answer: without options, or with two
  options under one id, it is refused as invalid params, so no client gets
  it. An agent's `$/cancel_request` is
  surfaced as a withdrawal of that id (of a permission request or a question). Tests: `TestPermissionCarriesRequestID`,
  `TestPermissionWithARepeatedOptionIsRefused`,
  `TestFakeAgentScenarios`.
- acp.R8: Stdio MCP server entries always encode `args` and `env` as arrays. The
  client advertises no file system or terminal capability; it advertises
  form and URL elicitation (`elicitation: {form: {}, url: {}}`) at every
  `initialize`. Test:
  `TestStdioServerEncodesArrays`.
- acp.R9: Frames are written as JSON without HTML escaping, so a raw value (a
  journal record) keeps the size its sender measured (journal.R1). Test:
  `TestFramesAreNotHTMLEscaped`.

- acp.R10: Every `elicitation/create` is surfaced as a question with its
  JSON-RPC id and params verbatim, also when they do not decode (with why),
  and the client never answers it on its own; `AnswerQuestion` and
  `RefuseQuestion` answer it by its id. `elicitation/complete` is surfaced
  with its elicitation id. Tests: `TestQuestionCarriesRequestID`,
  `TestAdvertisedCapabilities`.
- acp.R11: `ParseForm` reads a requestedSchema as ACP restricts it: an
  object of string, number, integer, boolean and string-list fields, in
  written order; a nested object, an unknown type or a required name that
  is not a property is an error. A field is secret when its format is
  `password` or its `_meta` marks it (acp.R17). `Validate` checks
  an answer's keys, types, choices, lengths, item counts, bounds, the
  formats email, uri, date and date-time, required fields, and a pattern
  when RE2 compiles it; what it cannot check is named in the field's hint,
  never claimed: a pattern RE2 cannot compile, an unknown format, and
  every keyword it does not check for the field's type and place (a
  string checks enum, oneOf, lengths, pattern and format; a number its
  bounds; an array items, minItems and maxItems; items enum and anyOf), so
  `keyword anyOf` on a string, `keyword multipleOf` and `keyword
  items.uniqueItems` are kept by name, never dropped. A value is checked
  by its JSON kind first, so null is no string, number, boolean, list or
  list item. The error of one field is typed (`FieldError`: the field and
  what it takes, never a secret's value). A field keeps its schema's default
  only when it is a value the field takes; a secret field keeps none. Secret
  values are split off by redact.R1. Tests: `TestFieldErrorIsTyped`,
  `TestFormDefaults`, `TestFormRules`, `TestFormRejectsNull`, `TestUnknownKeywordsAreNamed`,
  `TestCheckedKeywordsByType`.

- acp.R13: `Update.Plan` parses only the ACP v1 complete checklist. Each
  entry requires string content, priority (low, medium, high) and status
  (pending, in_progress, completed). Missing/null entries or any invalid
  entry invalidates the whole snapshot. Test: `TestPlanV1`.
- acp.R14: Empty entries explicitly clears the checklist. Unknown metadata
  is ignored; v2 narrative plans and tool inputs are not checklists.
  The raw update remains unchanged. Test: `TestPlanV1`.
- acp.R15: A received error describes itself for a log line or a
  stored status by its code only (`Describe`, read by redact.Cause):
  `rpc error <code>`; a disconnect as `acp: peer disconnected: <cause's
  class>`. Its message and data are the adapter's text. Test:
  `TestRPCErrorKeepsNoDataInText`.
- acp.R16: `RPCError.Error` is `rpc error <code>: <message>`, never the
  data: an adapter's data has no bound and can hold a stack, a request or
  a credential. Data is read typed (a limit's kind, limits.md) and by a
  turn's end (host.R74), nothing else. Tests:
  `TestRPCErrorKeepsNoDataInText`, `TestTurnErrorTextKeepsData`.
- acp.R20: `RPCError.SessionNotFound` is ACP's typed answer for a session
  the agent does not hold: code `-32002` and exactly that id in
  `data.sessionId` (host.R110). Test: `TestSessionNotFound`.
- acp.R17: A form field is secret when any namespace of its `_meta` is an
  object whose `isSecret`, in any case (as encoding/json matched it
  before), is true; one true variant hides the value (codex-acp writes
  `_meta.codex.isSecret`;
  no namespace is a harness's alone), so every reader of a stored form
  finds its secrets without the session's plugin; a wrong mark only hides
  a value. An `isSecret` that is not a boolean refuses the field; a
  member that is not an object is no namespace. Tests:
  `TestSecretMarkInAnyNamespace`, `TestSecretNeverJournaled` (the answer
  in the host journal), `TestSecretFieldShowsNoChoice` (the notice).
- acp.R18: A free-text field that is not secret but whose name or title is
  that of a password, a key or a code (`namedSecret`: words and pairs of
  words, English and Chinese, not when the next word makes it something about
  it, as in "token limit") is `NamedSecret`. It is a guess, so it only lets a
  reader warn: the value is neither hidden nor refused. The protocol forbids a
  form that asks for one. Test: `TestNamedSecret`.
- acp.R19: A form is shown and answered in one place (`controls.go`).
  `Controls` lists a form's controls by position: a kind (text, secret,
  number, date, a list with one item on each line (LF or CRLF, spaces kept), one of, several of, yes or
  no), its label, its limits in words, and the default, only when the
  untouched control gives exactly that value back, items in order. A
  constraint that is not checked (`Unchecked`) is in the limits with its
  value, and the field has no default. Labels that look the same get the name or value
  in quotes; a lone field without a title has none. `Answer` makes the content from what the
  owner did, by position (`Input`: the text as typed, or the picks; empty is
  cleared; no input is untouched, and answers with the default shown). A
  position is read strictly: one integer, given once (`ErrInput`). A
  number goes out as typed and is compared exactly, never as a float. No pick
  is an answer of `[]` where the field takes it, and untouched only when it
  is required; else a cleared control is left out. A form that this would
  bend (a secret with choices, of a boolean or of a list; a repeated value;
  labels that stay the same) is `ErrNotShown`: it takes content by field
  names. `Answered` is a recorded answer in words, by label: a surface shows
  it and reads no content. Tests: `TestAnsweredInWords`, `TestFormControls`, `TestControlsByPosition`,
  `TestFormNotShown`, `TestInputIsStrict`.

## Code map

- `internal/acp/form.go`, `controls.go`: a form's rules, and its controls.
- `internal/acp/peer.go`: JSON-RPC peer, frames, typed errors.
- `internal/acp/types.go`: ACP v1 subset types; raw update classification;
  the steering extension (`_session/steering`, `SteeringSupported` reads
  `_meta.steering.supported` from the raw initialize answer).
- `internal/acp/client.go`: client role: inbound classification, typed calls,
  explicit cancel, permission and question answers.
- `internal/acp/form.go`: elicitation forms: parse, check, hints, secret
  fields.
- `internal/acp/acptest/ask.go`: the fake agent's question scenarios
  (`fake:ask…`, as the Claude and Codex adapters ask).
- `internal/acp/acptest/agent.go`: test-only scripted fake agent covering turns,
  permissions, cancel, forced cancel, crashes, load replay, floods, unknown kinds,
  MCP reports, a session title with large metadata (`fake:title`) and config options (optionally left unchanged; a model without
  thought levels that resets the mode; modes only through `session/set_mode`;
  a loaded model under a resolved id); steering as each adapter answers it
  (`FAKE_ACP_STEER`, `fake:steerable`); it persists sessions atomically. It
  handles no frame before its peer is published
  (`TestServeAnswersAFrameWaitingAtStart`).
