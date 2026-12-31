# Codex plugin: failure text

## Purpose

Keep what Codex prints or sends back out of Cuejack's logs and stored
statuses. A Codex app-server can print a config line or an auth answer (an
`mcp_servers.*.env` token), and its errors and close reasons are its own
text. Cuejack's errors about Codex name the call, the step and a code
(exit status, JSON-RPC code, WebSocket close code), never that text. The same rule shape as
federation.R61 and redact.R3. Part of the codex module; its purpose,
other rules and code map are in codex.md.

## Rules

- codex.R80: A private stdio app-server (the doorbell's, codex.R58; the
  thread delete's, host.R45) writes its stderr nowhere. When its output
  ends before it answers, the call fails with `the codex app-server
  exited before it answered (<exit status>)`: the status the process
  ended with (`exit status 3`, `signal: killed`), read after it is
  reaped. The doorbell's status words keep that text (originator.R22).
  Test: `TestStdioExitKeepsNoOutput`.
- codex.R81: A failed `thread/delete` is `Codex thread/delete failed
  (<code>)`. Codex's message is read only to find `thread not found`
  (NoSuchThread); the cleanup record (host.R73) and the daemon's log
  never get it. Test: `TestCodexDeleteOutcomes`.
- codex.R82: A call that fails below JSON-RPC (the connect, a write or
  a read, on the control socket or a stdio server) is `Codex <method>:
  the <step> failed: <class>`: a WebSocket close by its code (`closed
  (code 1008)`), else redact.Cause (a timeout, a cancel, a network
  operation). The cause stays in the error's chain for errors.Is;
  a close reason or a header value the app-server sent is never in the
  text. A JSON-RPC error keeps its own form (`callError`: method and
  code, not the message). Test: `TestTransportErrorKeepsNoCloseReason`.
- codex.R83: A successful answer's values are the app-server's text too.
  Ready names a thread's status and active flags in Cuejack's words (an
  approval, an answer to a question, a system error, not loaded) and an
  unknown one as `an unknown wait` or `an unknown status`, never quoted;
  a turn/steer answer for another turn names no turn id. Ready's idle,
  busy and refusal decisions are unchanged. Test:
  `TestReadyKeepsNoStatusText` (the stored originator status and the
  daemon's log).

## Code map

- `internal/harness/codex/client.go`: `transportError`, `describe`.
- `internal/harness/codex/doorbell.go`: `stdioServer`, `exitedError`.
- `internal/harness/codex/delete.go`: `DeleteSession`.
- `internal/harness/codex/plugin.go`: `flagWords`, `statusWords`.
