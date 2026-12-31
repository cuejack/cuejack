# Host

## Purpose

Own one executor session in a detached process (`cuejack __host --dir`) that
outlives the daemon. It owns the ACP adapter in its own process group, journals
the session, holds approvals open and serves the `_cuejack/*` link on `host.sock`.
It never touches the ledger; the executor driver drives it over the link.

Approvals (host.R8, R94, R39) are in host-approvals.md; steer into a
running turn (host.R22) is in host-steer.md.

## Rules

Rules for profiles, providers and settings (R12, R16, R17, R19, R20) are in host-profiles.md.
Rules for the host process, its lock, its link and its look at the adapter's processes (R1, R103, R104, R109, R112) are in host-lifetime.md.
Rules for stopping an adapter, recovery and owner resolution (R5, R13, R14, R52) are in host-stop.md.
Rules for the session's own background work, the wakes record (R33–R35), are in host-wakes.md.
Rules for the sleep of an idle adapter and the resume at the next prompt (R53–R57) are in host-sleep.md.
Rules for the bound of adapter.stderr and host.log (R77, R78) are in host-logs.md.

- host.R3: Every control (prompt, approval decision, cancel, resolve, close) carries the
  session incarnation plus the task and attempt ids. A control that does not match
  the current turn is rejected as stale and acts on nothing. Tests:
  `TestStaleControlsRejected`.
- host.R4: Prompt intent (nonce, sent text) is fsynced before the first byte
  reaches the adapter. A repeated nonce with identical content returns the
  original turn; changed content, or a reused attempt with another nonce,
  conflicts. A new nonce is refused (`unavailable`, no intent) while the
  session's cwd is missing. The prompt states the attempt id and nonce. Tests:
  `TestDuplicatePromptReturnsOriginal`, `TestPromptRefusedWithoutCwd`, `TestPromptReportAndIdle`.
- host.R6: Replay classes are code (`Steps`, `RecordClasses`). Prompt send and
  approval decision are never replayed after intent. Journal read, history load,
  report import, session setup, settings and cancel may repeat. Every record type has
  a class, and the crash matrix covers every durable type or names why not. Tests:
  `TestReplayClassTable`, `TestCrashAtEachJournalStep`.
- host.R7: Turns are serial: a prompt needs no turn running, cancelling,
  draining or uncertain.
- host.R9: Cancel journals the request, answers held approvals `cancelled` and sends
  `session/cancel`. A forced `cancelled` stop reason is not termination evidence:
  - its end is journaled as the adapter answers (no idle, so no process
    listing first); a drain window (default 5 s) then accepts late reports;
  - then the host stops the adapter (host.R13) and records `stop_evidence`;
  - a turn that does not end within the cancel timeout is recovered as in host.R5.

  The deadline starts when cancel is journaled. Writes to the adapter (prompt,
  cancel, decisions) are asynchronous and the prompt does not hold admission
  across its write, so an adapter that stops reading cannot delay the stop,
  which breaks the pipe. The next turn starts a fresh adapter and loads the session. Tests:
  `TestLateReportAfterForcedCancel`, `TestCancelWithPendingApproval`,
  `TestBlockedWriteCannotDelayCancel`.
- host.R10: `_cuejack/report` accepts only an attempt this session was prompted
  with (a missing one is rejected), including after its turn ended (`late`),
  and a summary of at most 64 KiB with bounded lists of items up to 1 KiB. The
  report is fsynced before success; a repeat returns the original. A held
  followUp is shown in place of the first report (host.R51). A turn that
  ends without a report records `idle`, the trusted idle observation; a
  cancelled turn records none. Tests: `TestPromptReportAndIdle`,
  `TestLateReportAfterForcedCancel`, `TestStaleControlsRejected`.
- host.R21: An `idle` record lists, as `background`, the adapter's processes
  outside its process group that run at the turn end and did not run before
  its prompt intent (by pid and start time): its descendants now, and those
  journaled before that still exist with the same start time (a setsid'd job
  may leave the tree). Processes in the adapter's group, or that ran before
  the turn (MCP servers, an app-server, earlier turns' jobs), are not
  counted, nor are the CLI's own helpers outside the group (harness.R141). Both lists are read outside the host lock; a failed read records
  `backgroundUnknown` and no list. `harnessError` is one line from the
  turn's RPC error (such as "API Error: 529 Overloaded"), or else from the
  turn's last output when it is an agent message without a messageId, at
  most 512 bytes, that the session's plugin knows as its adapter's own
  failure text (`ErrorStreamer`, harness.R60: for Codex exactly a
  diagnostic, or a first line with one's fixed prefix; a generic
  profile asks the plugin that recognizes its agent, or every streamer
  when none does, harness.R62); never from words in prose, and never
  under another provider. It is journaled on `turn_end` too (host.R52). It is a hint, never a limit (limits.R1), an
  observation at the turn end, not a promise; activity streamed later stays
  under that turn. Tests: `TestIdleRecordsBackgroundProcesses`,
  `TestIdleRecordsTheHarnessError`, `TestHarnessErrorOnlyFromDiagnostics`.
- host.R108: A turn the provider refused is typed `refused` on its
  `turn_end` and `idle` (a Codex content filter's turn else shows only as no
  report). One decision at the turn end (`turnOutcome`) sets both `refused`
  and the `harnessError`. ACP's `stopReason` `"refusal"` refuses under any
  adapter (claude-agent-acp 0.117.0 ends a classifier refusal so); its message
  is the `harnessError` only from a known source (the RPC error or a
  streamer's diagnostic), never other text, also when the adapter sent an
  explanation: its last message may be the agent's own; it stays in the
  activity. For an adapter that fails a refused turn's prompt with a typed RPC
  error, a session streamer reads that error (`RefusalReader`, harness.R112:
  codex-acp 2.16.0, `-32603` with `codexErrorInfo` `cyberPolicy`); the RPC
  error, its one known source, is then the `harnessError`, never the streamed
  text (a warning streams in the same framing), which stays in the activity.
  Ordinary diagnostics and RPC errors stay as host.R21. The timeline line is
  "idle: the provider refused the turn". Prose never makes a refusal: text
  without the typed error, under any stop reason, is none. Tests:
  `TestIdleRecordsTheRefusal`, `TestRefusalOnlyFromStopReasonOrTypedError`,
  `TestTimelineLines`.
- host.R15: Cancel names an attempt and its nonce. For a prompt this host never
  received it journals cancellation evidence (`prompt_cancelled`) under the same
  lock that commits prompt intents, so the cancel and that prompt cannot both
  succeed; the attempt and nonce are refused (`cancelled`) from then on, across
  restarts, and never reach the adapter. A received prompt cancels only its own
  turn; naming an earlier turn is stale (host.R3). Test:
  `TestCancelBeforeReceiptNeverSends`.

- host.R67: After `session/new`, the host names the session with the
  spec's `title` (one line, at most 120 characters) through ACP's
  `session/set_title` (stable from schema v1.37.0), only when the adapter advertises
  `agentCapabilities.sessionCapabilities.title`. The request is written
  before the settings and the first prompt, so it arrives before the first
  turn ends (codex-acp generates its title then). Setup never waits for
  the answer: a separate wait, bounded to 15 s, ends with the adapter. A
  failure or timeout is written to `host.log` once; there is no retry. A
  loaded or resumed session is not named again. The name keeps codex-acp
  from starting its title thread: an extra turn of a second, ephemeral
  Codex thread on the account (from codex-acp 2.15.0 that thread runs
  read-only with every configured MCP server disabled, the bridge
  included, and is released after its turn).
  Tests: `TestSessionTitleBeforeFirstPrompt`,
  `TestSessionTitleNoneWithoutSpecTitle`,
  `TestUnansweredTitleLeavesSetupItsBudget`,
  `TestHungTitleEndsWithTheAdapter`, `TestNoTitleRequestWithoutCapability`;
  the fake's arrival-order log keeps only valid requests:
  `TestSetTitleLogsOnlyValidParams`.
- host.R72: A failed `session/set_title` is logged in host.log by its
  class and code (redact.Cause: `rpc error -32603`, `timeout`); the
  adapter's message and data stay in the journal. Test:
  `TestTitleFailureLogKeepsNoAdapterText`.
- host.R74: A failed turn's harness error keeps the adapter's code,
  message and data (`rpc error <code>: <message> (<data>)`), because an
  adapter can put the harness's own message there (codex-acp:
  `data.message`, a usage limit). The turn's end is the one reader of an
  adapter's error data (acp.R16); it goes to the agent, not to a log.
  Tests: `TestTurnErrorTextKeepsData`,
  `TestSetupErrorTextAndDescription`.
- host.R75: A failed setup stage (`initialize`, `session/new`,
  `session/resume`, `session/load`, a profile's settings) is a typed
  error with two forms. Its text, the stage and the error's text, goes
  to a prompt's refusal (the agent reads the adapter's message, as in
  R74). Its description, the stage and redact.Cause, goes everywhere
  else: a pre-wake's answer, which the daemon logs (executor.R29), and
  a recovery's stored reason (`history load failed: …`). The journal
  keeps the adapter's answer. Tests: `TestSetupErrorTextAndDescription`,
  `TestPrewakeFailureLogKeepsNoAdapterText`.

The journal, its pages, activity records, timeline lines and transcript
entries are the journal module's (journal.R1–R3).

The link speaks newline-delimited JSON-RPC (`internal/acp` peer) on a 0600 socket
under the same-account trust model. Turn phases: `running`,
`cancelling`, `draining`, `ended`, `cancelled`, `interrupted`, `uncertain`,
`resolved`; a cancel before receipt answers `never_sent`. A
journal write failure stops the host and kills its unreaped adapter's group; the next host
recovers from the journal.

Held questions (elicitations) are in host-questions.md (host.R23–R26).
FollowUps held for a report are in host-followups.md (host.R50–R51).

Checklist observation rules (R61-R64) are in host-plans.md.
A turn end's token usage (R79) is in host-usage.md.

## Code map

`internal/host/`: `spec.go` (spec, lock, detached launch), `state.go`
(records, replay classes, replayed state), `host.go` (adapter lifecycle,
turns, approvals, cancel, recovery), `link.go` (link server and client),
`turn.go` (one turn's send and wait: prompt write, answer, steer),
`profile.go` (profiles, discovery), `provider.go` (entries, `Resolve`),
`launch.go` (hosted plugins, adapter environment; harness.md),
`settings.go` (verified settings); `procs.go` is in host-stop.md (with `internal/procrun`), `procs_darwin.go` and `procs_linux.go` in host-lifetime.md,
`wakes.go` in host-wakes.md, `sleep.go` in host-sleep.md, `logcut.go` in
host-logs.md.
