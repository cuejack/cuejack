# Codex usage reports

## Purpose

How a joined Codex session reports its own token usage: the Codex plugin's
`harness.UsageHook` (harness.R50-R52). Codex's `PostModelRequest` hook
gives one delta per model request, for the root thread and for a spawned
agent's thread. An async command hook runs `cuejack __usage-hook --client
codex` (cli.R96), which publishes one spool file (usage.R13); the daemon
drains it (usage.R14, R17). Facts: the live probes of 2026-11-11 (codex-cli
0.167.1), and Codex's source (`codex-rs/hooks/src/events/model_request.rs`,
`TokenUsage` in
`protocol/src/protocol.rs`, `codex-api/src/sse/responses.rs`). Part of
the codex module (codex.md).

## Rules

- codex.R87: Projection `codex-hook.1`. A forwarded item keeps `nonce`,
  `turn_id`, `agent_id`, `model`, `at` (strings) and
  `token_usage.{input_tokens, cached_input_tokens,
  cache_write_input_tokens, output_tokens, reasoning_output_tokens}`
  (numbers). Codex's `input_tokens` holds both cache counts (they are
  details inside it), so the neutral input is `input_tokens -
  cached_input_tokens - cache_write_input_tokens`: a nonzero cache write
  is subtracted once (100 / 40 / 60 / 10 gives 110 in all, not 170). A
  count is reported only when it is a whole number, 0 or more; else it is
  unreadable, never 0. When the cache counts present sum to more than
  `input_tokens`, input and both caches are unreadable; when reasoning is
  more than output, both are unreadable; the other kinds stay. No step
  adds counts: each cache is compared with what is left of the raw input
  before it is taken from it, so two large valid counts cannot overflow
  past the check, and large counts in a valid relation
  stay reported. `total_tokens` (input plus output) is not kept, so a
  total that contradicts the counts is not seen: a stated limit. The row's
  model is the event's (`unknown` when empty); its use is `subagent` when
  the item names an agent, else `turn`. The key is the nonce of the run.
  The conformance table runs on the items a run forwards for the event
  fixtures (`testdata/usage-hook`), with `Depends` written from Codex's
  field meanings in the oracle `testdata/conformance.json` (harness.R86): `input_tokens` → input; `cached_input_tokens` →
  cache_read, input; `cache_write_input_tokens` → cache_write, input;
  `output_tokens` → output; `reasoning_output_tokens` → reasoning.
  Tests: `TestCapabilityConformance`, `TestCodexRequestDecode`,
  `TestCodexRequestDecodeCacheSumOverflow`.
- codex.R88: `ReadUsageHook` reads one event as an allowlist:
  `hook_event_name` (only `PostModelRequest`), `session_id`, `turn_id`,
  `agent_id`, `model` and the five counts, each forwarded as the JSON
  number Codex wrote, or left out when it is not a number. `cwd`,
  `transcript_path`, `status`, `error`, `agent_type` and `total_tokens`
  are not forwarded (status and error are not needed: a failed request
  can still report the usage it spent); no prompt or transcript text is in an item. The report's
  session is `codex:<session_id>`, the root thread's (a spawned agent's
  event has the root's `session_id`), 1 to 128 bytes. A null
  `token_usage` is absent: nothing is published. A malformed event, two
  documents or another event publish nothing. An event over
  `harness.MaxHookInput` (64 KiB) gives a cut with no item when its
  `session_id` comes before the bound, else nothing; an item over
  `harness.MaxReportItemBytes`, as the wire encodes it, is a cut too. The
  event fixtures follow Codex's generated hook schema, pinned in
  testdata; their numbers are the probe's totals split by hand (the probe
  recorded fields and totals, not raw events).
  Tests: `TestTokenHookForwardsOnlyTheAllowlist`, `TestHookFixturesMatchSchema`.
- codex.R89: `integrate codex` reads `codex --version` of the `codex` on
  PATH (bounded). From 0.167.1 (`TokenHookMin`: 0.167.1 has the event and
  0.163.0 has not, by the event's name in each binary; releases between
  are not verified) the managed block ends with one group, after the
  shipped ones, which stay byte for byte: `[[hooks.PostModelRequest]]
  hooks = [{ type = "command", command = "'<cuejack>' --state-dir
  '<state>' __usage-hook --client codex", async = true, timeout = 5 }]`.
  A command, not an `mcp_tool`: Codex runs an `mcp_tool` handler
  synchronously, and only an async command adds no delay (probe). A
  Codex below the minimum, not on PATH or with no readable version gets
  no group (unknown is not supported), and a block that has one is
  updated to drop it. The text is fixed for a binary and a state
  directory; its trust is codex.R112. Codex ignores an unknown hook event
  (its `HookEventsToml` has no `deny_unknown_fields`), so the gate keeps
  the status true; it guards no parse.
  Tests: `TestOneHookEntry`, `TestIntegrateCodexTokenHook`,
  `TestParseVersion`,
  `TestTheRosterJudgesAnIntegratedHomeAsIntegrateStatusDoes`.
- codex.R90: `integrate status` has a `token data` line: "no token data"
  with the reason (a Codex older than the first version known to have
  the event, no version, the group not installed), or the group installed, that it gives token data only when Codex runs it, and the as-observed sentence
  (codex.R91). A Cuejack token handler outside the block (a value under
  `hooks.PostModelRequest` in config.toml that names `__usage-hook`, or a
  command in `<CODEX_HOME>/hooks.json`) is named with its place: Codex
  runs each, so each request counts more than once. A hooks.json that
  cannot be read or parsed names none (Codex loads none from it); one
  over 1 MiB is named as not checked. Project `.codex` layers are not
  checked. Tests: `TestSecondTokenHandlerIsReported`,
  `TestIntegrateCodexTokenHook`.
- codex.R91: The declaration (`ReportDeclares`): five kinds, per model,
  `side_calls` not counted (the thread-name side thread reaches no hook,
  observed), `compactions` not counted (a compaction's request adds to
  Codex's thread total but runs no `PostModelRequest` hook: the hooks
  run only from a turn's sampling loop; read in the reference clone) and
  `asObserved`: the hook has no request id, so an item is a handler run. A
  second run for one request counts twice and a run that
  dies before its file is published leaves nothing: Codex totals are not
  proved complete and are not a lower bound. Spawned agents of a joined
  session are counted, as `subagent` items of the root's series (the hook
  fires for them with `agent_id`, observed). Executor sessions report
  nothing here: the command does nothing under `CUEJACK_ROLE=executor`
  (the one protection: by default an executor's Codex uses the daemon's
  Codex home, so the trusted group runs for it, service.R165); their
  child threads stay
  `child_threads` not counted (codex.R85). The read shows the declaration
  that was stored with each item (usage.R22).
  Test: `TestReportDeclaration`.

## Code map

`internal/harness/codex/usage_reports.go`: projection, declaration,
decoder, `ReadUsageHook`, `Version` and `TokenHookMin`.
`internal/harness/codex/config.go`: the token hook group
and the handlers outside the block. The command is
`internal/cli/usagehook.go` (cli-usage.md); integrate's lines are in
`internal/harness/codex/integrate.go` and `integrate_status.go`.
