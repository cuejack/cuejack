# Harness turn usage

## Purpose

The one interface behind which the harnesses differ in how they report the
tokens an executor turn spent. A plugin states which values of its adapter's
prompt result may be kept
(the projection), turns kept values into the one neutral record
(`TurnUsage`), and declares what its adapter can report. Host, journal,
executor, ledger and service use only this interface: they name no harness
and read no adapter field name. Token usage is apart from the quota
windows of usage.md.

## Rules

- harness.R48: `UsageProjector` is an optional capability of a hosted
  plugin, with three parts.
  - `UsageProjection`: an id and 1 to 64 paths into the prompt result,
    each `number` or `string`, at most 6 segments deep. A segment is an
    object key; `*` stands for every index of an array and never matches a
    key. A path is a leaf (no path is a prefix of another). The host
    refuses a spec whose projection breaks these bounds.
  - `UsageReports`: the declaration, as data: the token kinds a turn's
    rows give; whether the adapter names a model per row; what the rows
    hold beyond the main loop's own calls (`includes`: `subagents`,
    `side_calls`; empty for the main loop or root thread only); whether a
    result without a model row can be read from a count without a model;
    and the spend that no turn end holds (`notCounted`: `after_turn`,
    `child_threads`). A read says "not given" and "not counted" from it,
    never 0.
  - `DecodeTurnUsage(envelope, kept values)`: the decoder, selected by
    the envelope's adapter name and projection id together. Each shape
    names the adapters (by the name the adapter gives at `initialize`)
    whose result has that shape; the declaration lists the current pair.
    Values under a known projection from an adapter the shape does not
    name are not read (`adapter_mismatch`); an unknown projection is
    `unknown_projection`. Nothing is guessed from matching paths. It
    returns no error.
  - The adapter's version is not part of a pair. The projection id names
    the shape: an adapter update that keeps the shape keeps the id, so
    its turns stay readable; an update that changes the shape must get a
    new shape entry, and its recorded fixture fails the conformance table
    until it has one. The version is stored with each turn for audit.
  A plugin gives all three from one table (`UsageShapes`, one
  `UsageShape` per adapter shape, the last one current), so a projection
  and its decoder cannot drift: a new adapter shape adds an entry with a
  new id, and the earlier entries read journals written under them. A
  harness without the capability gets the `not_captured` state through the
  same path (executor.R43).
  Tests: `TestUsageShapeProjection`, `TestSpecRefusesBadProjection`,
  `TestUsageDeclaration`, `TestDecoderNeedsItsAdapter`,
  `TestTurnUsageOfAnotherAdapterIsUnreadable`.
- harness.R49: `TurnUsage` is the neutral record: at most 16 token rows.
  The core of a row is its tokens, its model and its use (how the tokens
  were consumed); a row has the tokens and one of the other two at least.
  - `use` is a name of a closed vocabulary that this package owns
    (`ValidUse`): `turn`, an executor turn's own work as its prompt
    result counts it, the one use of an executor row; the names of
    reported items (harness.R51). A later source adds its name here.
  - The model has its origin: `adapter`, `turn_end` (the model the host
    stated, only for a count without a model) or `unknown`. `unknown` is
    the one form of "the model was not captured": the model is empty then
    and only then. A per-model row whose name is missing, empty, not a
    string or over the string slot's bound keeps its tokens under its use
    with the model `unknown`.
  - Five kinds: input (without cache), output, cache read, cache write,
    reasoning (part of output). Each kind has a state: `reported` with a
    number, `not_given` (the source never gives it) or `unreadable` (not
    kept, not a whole number, negative). Only `reported` holds a number; 0
    is a number.
  - One source per turn: the per-model rows when the adapter sent one,
    else the single count (`source` `model_usage` or `usage`). A shape
    may give the single count a model slot (a usage object that carries
    its model as one string beside its counts); the row is then the
    adapter's model.
  - Values kept under an older projection are read by that projection's
    shape. A kind it did not keep is `unreadable`; a projection that no
    shape knows gives a record without a decoder.
  - `TurnUsage.Check` is the record's one validation, used by the import
    and by the ledger's write (task.R171): a record that passes it is one
    the ledger stores, so no decoded turn stops an import. It needs 1 to
    16 rows, no two with the same model and use; a model, a use or both
    per row (a row with neither is `unattributed`, harness.R51; an
    executor turn keeps no remainder and is unreadable then); the model form above; a number, 0 or more, only on a reported
    kind; and one reported kind. It returns the reason
    (`unknown_projection`, `adapter_mismatch`, `no_decoder`, `no_rows`,
    `too_many_rows`, `repeated_row`, `invalid_row`, `no_number`,
    `unattributed`); the turn
    is then unreadable as a whole, with that reason.
  - `partial` (`subagents`, or `nested_calls` for a reported item,
    harness.R55) and `caveat` (`zero_or_missing`) come from the
    shape's declared facts, not from the numbers' size.
  Every implementation runs the same conformance table
  (`usagetest.Run`): a normal result, a kind the source does not give,
  zeros, an unreadable kind, an unknown shape, an older projection, no
  usage, the model fallback, a recognized adapter, a mismatched adapter,
  and a model that was not captured (missing, empty, wrong type, over
  the bound). Its inputs are the plugin's fixture files
  (`testdata/usage/`: `normal.json`, `no-usage.json`, and `fallback.json`
  only with a declared fallback), each one prompt result as the adapter
  sent it in the live probe: key names, value types and numbers, no text
  of a session. The other cases are made in the table from the recorded
  normal result by one rule for all harnesses, so no payload is invented
  per harness. A recorded shape that an adapter update changed fails
  this table.
  Tests: `TestKindCoverage`, `TestOlderProjection`, `TestOneSourcePerTurn`,
  `TestTurnUsageUsable`, `TestTurnUsageCheck`, `TestFlatModelSlot`,
  `TestCapabilityConformance` (every plugin with a projector, harness.R86).
- harness.R57: `UsageDeclaration.Recorded` is the declaration's stored
  form, `DeclaredUsage`: what a reader needs to read a stored number
  honestly, and nothing a harness must explain. It has the names of
  `NotCounted` and `Includes`, the uses that `ModelUnknown` names (not
  its sentences) and `AsObserved`; no projection, adapter or kind (a row
  holds its own states). Each list is sorted, has no repeat and is never
  nil, so equal declarations are one value. `Valid` bounds a form: at
  most 16 names a list, each 1 to 32 bytes of `[a-z0-9_]` from a letter.
  The ledger stores a valid form with the rows captured under it
  (task.R192) and keeps a name of a later vocabulary.
  Test: `TestDeclaredUsage`.
- harness.R63: Every hosted session has a token usage reader
  (`TurnUsageReader`): the provider's plugin when it is a
  `UsageProjector`, else `StandardUsage`, the reader of ACP's standard
  `usage` (harness.R64). A plugin's projector wins for its harness, so
  Claude and Codex turns are read as before. The daemon puts the reader's
  projection in each host's spec (host.R79) and the import decodes and
  records the reader's declaration (executor.R43): a turn of a session
  of a profile without a provider, or of a provider without a projector,
  shows that its adapter sent the standard `usage`, uncounted
  (harness.R64). `no_decoder` is then only a stored reason of an earlier
  import. Tests: `TestTurnUsageReaderChoice`,
  `TestGenericProfileDoor`, `TestUsageStates`.
- harness.R64: `StandardUsage` (projection `acp-usage.1`) reads the
  `usage` of a prompt result, ACP's unstable "End-Turn Token Usage", and
  counts none of it. Evidence of scope: the ACP schema
  (`schema/v1/schema.unstable.json`, `Usage`; the draft schema docs, the
  same text) calls the object "token usage information for a prompt
  turn" and the result field "token usage for this turn", but its fields
  "total input tokens across all turns", "total output tokens across all
  turns" and `totalTokens` "sum of all token types across session"; the
  RFD (`docs/rfds/end-turn-token-usage.mdx`, open question 1) keeps
  "per-turn vs cumulative" open. So the scope is not known, and a session
  total counted at each turn counts tokens again (for example 330 counted for
  220 spent). The rule:
  - A result with a whole count at a required member (`inputTokens`,
    `outputTokens`, `totalTokens`, the kept paths) is
    `unreadable` with reason `scope_unknown` (`ReasonScopeUnknown`):
    reported, scope not known. It has no rows, so no sum adds it and no
    read shows it as 0; the read counts such turns apart (usage.R60).
  - A result with a usage but no count is `no_number`; no usage is
    `absent` (host.R79).
  - The scope is never guessed from values that grow: a turn's own
    counts can grow too.
  - The declaration gives no kind, no model per row and no `notCounted`.
  - It names no adapter. A plugin that knows its adapter's scope reads it
    with its own projector, which wins (harness.R63); so does a later
    rule when the ACP contract states a scope.
  Antigravity CLI 1.5.8 sends this `usage` (fixture
  `testdata/acp-usage/normal.json`); its scope across turns was not
  observed: the probe recorded one result per session, and a second
  prompt during a turn ended the first with its usage "so far". Tests:
  `TestStandardUsage`, `TestGenericUsageScopeUnknown`,
  `TestUsageStates`, `TestGenericProfileDoor`.
- harness.R58: Both conformance tables (`usagetest.Run`,
  `ReporterCases`) check each plugin's declaration through
  `usagetest.Declared`: its stored form is valid and every name is in a
  vocabulary of this package (`NotCounted*`, `Includes*`, `Use*`). A
  plugin cannot store words that only its harness has; a new name is
  added to the vocabulary first. Tests: `TestDeclarationsAreKnown`,
  `TestDeclaredUsage`.
- harness.R104: A source whose usage names no model (a shape with `Flat`
  and no `Model` or `FlatModel` path) keeps no model slot: every turn is
  its fallback, one row under the envelope's model (`turn_end`). The
  conformance table then runs its fallback case on the recorded
  `normal.json` and refuses a `fallback.json`, and its case of a model
  that was not captured has nothing to change. Test:
  `TestCapabilityConformance` (antigravity H13).

- harness.R109: The account notice. A hosted plugin whose adapter tells
  the client its account's subscription tier unasked, in an extension
  notification of its own, is a `TierReader`. The host offers it every
  extension notification of its adapter (host.R102) and names none; the
  plugin answers whether it was its notice and the tier, "" when the
  notice names none. It decodes only the tier, bounded, never another
  detail of the account. Claude's is claude.R117; Codex's tier comes
  with its usage reading (usage.R78). Test: `TestHelloShowsTheTier`.

## Code map

`internal/harness/turn_usage.go`: the interface, the projection and its
walk (`Keep`), the neutral record, `UsageShape` and its table decoder.
`internal/harness/usage_declared.go`: the stored form of a declaration.
`internal/harness/acp_usage.go`: `TurnUsageReader` and `StandardUsage`
(harness.R63, harness.R64).
`internal/harness/tier.go`: `TierReader` (harness.R109).
`internal/harness/usagetest/conformance.go`: the conformance table, for
tests only. The implementations are claude-code-turn-usage.md and
codex-turn-usage.md; the host's use is host-usage.md, the import's
executor.R43, the ledger's task-usage.md.
