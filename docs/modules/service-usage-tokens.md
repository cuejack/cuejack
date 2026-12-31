# Service usage tokens

## Purpose

The service's operations on reported token usage: the spool's `Applier`. It
decodes a session's items through the session's own plugin (harness.R50) and
records them with the ledger's one operation (task.R180). Token items
reach the ledger only through the spool (decision "2026-11-12 — A joined session hands its token items to the spool; the Mod is not a sender"). Part of
`internal/service`.

## Rules

- service.R153: `recordTokens` takes one spool report's `tokens` body
  `{session, integration, harnessVersion, projection, home?, items[], cut}` and
  the report's waiter. Before the ledger: the session belongs to a
  `UsageReporter` plugin; a waiter is given exactly when the plugin's
  kind is `Pull` (harness.R50); at most 16 items; `cut` not negative; the
  body at most 16 KiB. Each other fault is `invalid_argument` for the
  whole report. Then each item: a forwarded item over 1 KiB, or one the
  projection's bound cuts, is counted in `cut` with no numbers (result
  `refused`, reason `cut`). Both sizes are the wire's, from one function
  (`wireSize`): `EncodeJSON` (compact, no HTML escaping, as the hook
  command writes a file), without its closing newline. The item bound is
  on the forwarded item, not on the kept values: those have the
  projection's own bounds (64 values, 128 bytes a string; harness.R48);
  the plugin's projection keeps its values and its decoder reads them; an
  item without an identity is counted in `unkeyed` (reason `no_key`); the
  rest go to `RecordUsageItems` in one transaction, under the role the
  session's binding serves. The result has one entry per item in the
  order sent (`recorded`, `repeat` or `refused`, with the stored state
  and reason) and the report's refusal ("" when its series took it). A
  report the series did not take gives its reason to the cut and unkeyed
  items as well. The agent socket has no entry for token items: the
  HTTP `tokens` part of the usage route was removed on 2026-11-12 with
  that decision. Tests: `TestTokensReportRecorded`,
  `TestTokensReportChecks`, `TestTokensBoundIsTheWire`.
- service.R154: The spool's `Applier`. `ApplySpoolReport` reads one JSON
  document of the form `{waiter?, tokens}` (no unknown field, nothing
  after it) and records it through service.R153 with the file's name
  (task.R180, R184). A body of another form, or one the checks refuse,
  is counted `invalid`; a session of no reporting plugin
  `not_a_reporter`; each once per name, never retried. For a young file
  (usage.R19) a report refused only because its session or load is not
  registered yet changes nothing and answers "wait". `ApplySpoolLoss`
  checks that a flag's session belongs to a reporting plugin (else
  `not_a_reporter`) and sets the loss state (task.R183). `CountSpool`
  counts what the pass refused, once per settled name, before the pass
  removes it. Only a ledger error is returned, and the entry then stays.
  Core drains with no harness name.
  Tests: `TestSpoolDrainRecords`, `TestSpoolCrashCommitted`,
  `TestSpoolTwoDrains`, `TestSpoolFlagOutcomes`, `TestSpoolLossSticky`,
  `TestSpoolWaitsForRegistration`.
- service.R161: `recordTokens` gives the ledger, with each report, what
  the session's plugin declares at that time (`ReportDeclares`, in its
  stored form, harness.R57); the ledger stores it by value with each new
  item (task.R192). The usage read takes what was not counted from those
  stored values only (usage.R22), so a later plugin does not describe
  earlier items again. Test: `TestUsageStoredDeclaration`.
- service.R162: A report is recorded only for a session with a joined
  registration (task.R180): a waiter, a roster entry of a session or a
  binding to a role. A delivery address alone is not one. A report for
  any other session is refused whole, after the wait of usage.R19,
  stores no item and no number, and is counted once as `not_registered`.
  An executor's turn makes no joined registration; a relayed executor
  with nested delegation writes a delivery address only.
  Test: `TestUsageNoDoubleCount`.
- service.R163: removed 2026-11-13: the table
  `usage_executor_sessions`, `RegisterExecutorOriginator` and the refusal
  `executor_session`, built on 2026-11-13 and never merged. A list of
  executor sessions that is filled at one optional registration has
  holes (every session from before it, every executor that never
  registered), and it was a second, weaker copy of service.R165.
- service.R164: The read sorts the refused reports by what their reason
  proves (usage.R23). `not_registered` and `not_a_reporter` say that the
  report named a session whose usage this source does not count: scope
  `outside`, listed by reason, no gap. Every other reason, also one this
  daemon does not know, is a gap of the counted scope (`invalid`: the
  session is not known; `retired`: a joined session that continued). The
  list is closed, in one function (`refusedOutside`).
  Test: `TestUsageOutsideRefusalsKeepCoverage`.
- service.R165: An executor's usage is in its turn rows only, by one
  mechanism: the executor marker. The host gives every executor's
  harness `CUEJACK_ROLE=executor` in its environment (host.R16); the
  harness's hooks and its MCP child inherit it; under it the usage hook
  command publishes nothing, for every client and event (cli.R96), and
  the Claude Mod is inert (claude.R2). So no report of an executor's
  session reaches the spool, and the ledger keeps no list of executor
  sessions. Residual, stated and not closed in the ledger: if a harness
  ran a Cuejack usage hook for an executor's root session without the
  marker, and that session also had a joined registration (service.R162;
  for example a roster entry from an enumeration of a shared app-server),
  its usage would be counted in both sources. No path to that is known
  today: the marker is in the environment the host gives the harness,
  and Codex runs its configured hooks with the app-server's own
  environment, not the shell policy's. The marker is load-bearing: by
  default an executor's Codex uses the daemon's Codex home, whose
  trusted hook group does run for it (only a profile with its own home
  has none). It is verified live as an acceptance step (a real executor
  turn of each harness: no spool file, no refusal, no series for its
  session), not by the ledger. A child's hook that runs without the marker for
  a session with no joined registration is refused by service.R162. Tests:
  `TestExecutorMarkerPublishesNothing`, `TestNestedExecutorUsageCountsOnce`,
  `TestUsageNoDoubleCount`.
- service.R155: removed 2026-11-12 (decision "2026-11-12 — A joined session hands its token items to the spool; the Mod is not a sender"): `ReportUsage` takes
  the quota part only again (usage.R6).
- service.R160: removed 2026-11-12 (the same decision): the `lostAny`
  body field, never merged. A loss with no session is the spool's flag
  `lost-any` (usage.R18).

## Code map

`internal/service/usage_tokens.go`: the body types,
`recordTokens` and the `Applier` methods. `ReportUsage` and the quota
part, `reportQuota`, are in `usage.go`.
