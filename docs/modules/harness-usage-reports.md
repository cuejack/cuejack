# Harness usage reports

## Purpose

The one interface behind which harnesses differ in how their own sessions
report token usage: a joined session's turns, subagents and compactions, which
no executor turn end
holds. The session's integration (the Claude Mod, a Codex hook command)
only forwards an observation's fields; the plugin's projection says which
values the daemon keeps and the plugin's decoder maps them into one neutral
item. Core names no harness: it reaches the plugin through the session
key's prefix. The executor side is harness-turn-usage.md.

## Rules

- harness.R50: `UsageReporter` is an optional capability of a plugin:
  `ReportProjection()` (a `UsageProjection`, harness.R48's bounds and
  walk), `ReportDeclares()` (a `UsageDeclaration`: the kinds an item gives,
  whether it names its model, the spend no item holds) and
  `DecodeUsageReport(envelope, kept values)`, which returns the item and
  whether it has an identity (`ok` false: no readable key, not stored).
  Core finds it only by `Registry.UsageReporterOf(session)`, the plugin
  the session key's prefix names. The plugin's kind is the declared
  capability that sets the transport check: a `Pull` plugin's sessions
  register waiters, so their reports carry the load that captured them
  (service.R153); any other's carry none, and the ledger checks the
  session's registration instead (task.R180). The mapping from an
  integration's fields is Go in `internal/harness/<name>`; an integration
  forwards fields only. A `UsageHook` is a reporter whose integration is
  a hook command: `ReadUsageHook` reads one event (at most
  `MaxHookInput`) into a `HookReport` (the session, one item or a cut),
  which the neutral command `__usage-hook --client NAME` publishes to the
  spool (cli.R96). A declaration's `AsObserved` says that an item is an
  integration's observation, so a total is not proved complete
  (codex.R91); `side_calls` names side calls no item holds, and
  `compactions` compaction requests that reach no item.
  Test: `TestReporterConformance`.
- harness.R51: `UsageItem` is one observation: `Key` (1 to 128 bytes),
  the observation's identity in its series; `Agent` (the subagent, ""
  for the main loop) and `Turn`, each at most 128 bytes; `At`, when it was
  observed (zero when the item does not say); and `Usage`, harness.R49's
  record. `Valid` checks the identity's bounds; `TurnUsage.Check` the
  record. The key names an observation, not an upstream event: two
  observers (two loads, two hook runs) may give two keys for one event,
  and each recorded observation counts once ("as observed"). The use
  vocabulary (`ValidUse`) is `turn`, `subagent`, `compaction` and
  `follow_up`; `follow_up` needs an explicit trusted discriminator, never
  text, timing or a missing prompt. A row with tokens and neither a model
  nor a use fails the check with `unattributed` (when it has no other
  fault): an unattributed remainder, kept as such by the ledger
  (task.R181), never added to a total as if attributed. `ReportEnvelope`
  is what a report states beside its items: the session, the integration,
  the harness version and the projection id the sender used. Bounds:
  16 KiB a report's tokens body and 1 KiB a forwarded item, each as the
  wire encodes it (service.R153); 16 items; 64 kept values an item.
  Test: `TestReporterConformance`.
- harness.R52: Every implementation runs the same conformance table,
  `usagetest.RunReporter`, on its item fixtures (each one item as its
  integration forwards it, recorded in a live probe for a real plugin).
  For each fixture the plugin's test writes a `ReporterFixture`: `Item`,
  the item it decodes to (one token row), and `Depends`, a map from every
  count the fixture keeps (its projection path) to the token kinds that
  must not stay reported when that count is absent: the count's own kind
  and every kind computed from it. Example for a Codex request whose input
  is `input_tokens - cached_input_tokens - cache_write_input_tokens`:
  `input_tokens` → `input`; `cached_input_tokens` → `cache_read`,
  `input`; `cache_write_input_tokens` → `cache_write`, `input`. The table
  refuses a map that misses a kept count or names one the fixture does
  not keep. Cases: the decoded item equals `Item`; every row has a use of
  the vocabulary; a kind is reported exactly when declared, else not
  given; for the recorded values and for the same values all 0, leaving
  out each kept count makes exactly its dependent kinds not reported and
  leaves every other kind as it was (a reported 0 after the removal
  fails, as does a change to a kind that does not depend on the count);
  a count that is negative, a fraction or too large is never reported; an
  unknown projection and an empty item are not usable. The map is the
  decoder's mapping stated once more, by hand: the table checks the
  decoder against it, not the other way round. `usagetest.Synthetic` is a
  reporter for tests, of either kind: a `Pull` one's spool reports carry
  a waiter, a `Push` one's carry none (usage-spool.md). Both pass the
  table and drive the service and local tests, which shows that the
  interface serves both checks. A test reporter of all five kinds, with faults
  that read a missing count as 0 (alone, or with another kind made
  unreadable), fails the omission cases for each kind.
  Tests: `TestReporterConformance`,
  `TestReporterTableCatchesMissingAsZero`, `TestHookItemsPassTheTable`.

- harness.R54: `HookReport`, what one run of a hook command publishes,
  holds beside the session, the integration and the item or the cut:
  `Waiter`, the load that captured the observation, for a harness whose
  sessions register waiters ("" for one without); `HarnessVersion`, when
  the event states it; and `LostAny`, a loss with no session: the
  integration lost an observation whose session it cannot name. Such a
  report has no session, item or cut, and the command publishes the
  spool's flag `lost-any` (usage.R18). The fields are neutral: the
  command (cli.R96, cli.R97) copies them and names no harness. Both
  hook-style reporters, Codex and Claude, run the one conformance table
  on the items their `ReadUsageHook` publishes.
  Tests: `TestHookItemsPassTheTable`, `TestReporterConformance`.
- harness.R53: `UsageDeclaration.ModelUnknown` (JSON `modelUnknown`)
  says, by use (a `ValidUse` name), why a row of that use can have no
  model: plain sentences of the source's property, for a read to show
  beside those rows ("model not known for these turns"). A row with no
  model is typed already (`ModelFromUnknown`, `Model` empty); the reason
  belongs to the source, not to the row, so `TurnUsage.Check` and the
  ledger do not change. A use it does not name has no such reason.
  Test: `TestReportModelUnknown` (the Claude plugin).
- harness.R55: Nested calls. Some providers run model calls inside one
  request (a server tool with a model of its own) and report their
  tokens apart from the request's usage. Where an integration can see
  that a request used one but not its tokens, the item's `partial` is
  `PartialNestedCalls` (`nested_calls`): the item holds only part of
  the work, and the rest is unknown, never 0. The declaration names the
  class in `NotCounted` as `NotCountedNestedCalls` (`nested_calls`).
  The partial vocabulary is `subagents` and `nested_calls`;
  `TurnUsage.Check` and the ledger's CHECK (task.R190) hold the same
  names. The names are neutral: no harness or tool is named in core.
  Tests: `TestTurnUsageCheck`, `TestUsageItemNestedCalls`.

## Code map

`internal/harness/usage_reports.go`: the interface, the item, the
envelope and the bounds; the lookup sits beside `For` in `harness.go`.
`internal/harness/usagetest/reporter.go`: the conformance table and the
synthetic reporter, for tests only; fixtures in
`internal/harness/usagetest/testdata/synthetic/`.
Implementations: the Claude plugin (claude-code-usage-reports.md) and
the Codex plugin (codex-usage-reports.md), both hook-style.
