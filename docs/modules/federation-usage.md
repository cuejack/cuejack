# Federation: the usage read

## Purpose

The route by which a paired machine reads this machine's token usage
(usage-machines.md has the merged answer; service-usage-machines.md the
caller). Part of the federation module; admission is federation.R7.

## Rules

- federation.R84: `GET usage`, behind admission, takes `shape` (the
  version of the answer, `UsageShape`, 1), `since`, `until` (RFC 3339
  times), `by` and `limit`, and answers `{shape, answer}`: this machine's
  own usage answer for the selection (usage.R8-R24, with the owner's
  members of usage.R27 and R28). A request for another shape, or without
  one, is 400 with `reason: "shape"`.
  Tests: `TestFederationUsageCountsOnce`, `TestFederationUsageNeedsView`.
- federation.R85: The answer is at most 256 KiB (`MaxUsage`), the whole
  document as it is sent (`json.Marshal` of the document, the bytes the
  route writes). Only groups are cut, by the cut of usage.R10 and R24, and
  `groupsCut` says what stayed; an answer over the bound with no group
  left is 503 with `reason: "tooLarge"`, never sent in part. The caller
  reads at most that many bytes and treats more as too large.
  Tests: `TestLinkUsage`, `TestFederationUsageBoundedWait`.
- federation.R86: The route needs the grant's `view` scope (else 403
  `permission_denied`), as the status route does: what a pairing may view
  is one grant. It reads only and works in quarantine.
  Test: `TestFederationUsageNeedsView`.
- federation.R89: The route shows nothing that the view grant did not
  show. `by: session` is refused (`invalid_argument`): a session group's
  key is this machine's own (a joined session's is its native key, which
  the status and an agent's detail keep to the owner socket), and no
  public identity exists for every group, a forgotten session's too. The
  asking machine asks `by: machine` instead and shows one group for this
  machine's sessions (usage.R28). `by: repository` and `by: task` are
  answered: their keys are the repository keys and task ids that the
  status under the same grant shows (`repositories[].repository`, the
  tasks of a workspace), earlier ones too, and no title or text.
  federation.R90 is not used.
  Tests: `TestUsageNativeSessionPrivacy`, `TestLinkUsage`,
  `TestTokenUsageMarksText`.
- federation.R88: An answer never carries another machine's records: the
  route reads this machine's ledger and asks no machine, also when this
  machine is paired with others and its own owner's read merges them. So
  machines paired both ways, or in a chain, do not nest answers.
  Test: `TestFederationUsageCountsOnce`.

- federation.R91: UsageShape 1 remains the exact token projection. The distinct
  UsagePriceShape 2 adds amounts and compact prices per answered machine. A
  caller asks for 2 only for a priced read, else for 1.
  Tests: `TestPriceMixedRuntimes`, `TestUsagePriceBounds`.
- federation.R92: Price shape is decoded whole, through the same strict
  boundary and numeric validation as service.R175. Required/malformed price
  members do not become an old-peer fallback.
  Tests: `TestUsagePriceWireValidation`, `TestPriceMixedRuntimes`.
- federation.R93: A priced read is asked once: a refusal, an answer of
  another wire version (federation.R110), a timeout, an oversize or a
  malformed answer is never asked again in another shape. Test:
  `TestPriceMixedRuntimes`.
- federation.R94: The 256 KiB document includes price fields and metadata,
  measured with its actual {shape,answer} json.Marshal encoder. Peers still
  answer only their own ledger; holder/privacy and no-fanout rules remain.
  Tests: `TestUsagePriceBounds`, `TestPriceMixedRuntimes`.

- federation.R95: `zone` (usage.R35) is the zone this machine cuts days
  in for the asking machine. With it the answer has the same `zone`.
  Without it days are UTC dates and the answer has no `zone`. Shapes 1
  and 2 keep their numbers: the member comes only with the parameter.
  Tests: `TestUsageZoneTwoMachines`, `TestFederationUsageZone`.
- federation.R96: A zone that this machine cannot use (text that is no
  zone, a name its zone data does not hold) is 400 with `reason:
  "zone"`. It never cuts in another zone instead.
  Test: `TestFederationUsageZone`.
- federation.R98: `days=true` asks for the day series (usage.R38) of
  `daysSince` to `daysUntil` (RFC 3339 times, absent: open) beside the
  groups of `by`, in `zone`. The answer has `days`.
  Tests: `TestUsageDaySeriesMachines`, `TestUsageViewRoute`.
- federation.R99: The series is in the one document and its bound
  (federation.R85): at most 200 days, then the list that takes more
  bytes is halved, measured as the document is sent; `days.groupsCut`
  says that the newest stayed and, as `from`, the first day kept
  (usage.R38), in the measured document. Tests:
  `TestUsageDaySeriesBounds`, `TestActualBoundSparseMachineCutView`.

The delegated work's parameter `delegation=true` and its checks are
service.R192 (service-usage-delegation.md).

- federation.R102: `GET readings`, behind admission, takes only `shape`
  (`ReadingsShape`, 2, the one shape) and answers `{shape, answer}`:
  this machine's own
  provider readings and active usage limits (`service.Readings`,
  usage.R67, limits.R5). Another parameter or shape is 400 with `reason:
  "shape"`. The owner's read (usage.R63) calls it on each viewable paired
  machine at once, within the usage read's 8 s. Tests:
  `TestLinkReadings`, `TestLimitsViewRoute`, `TestReadingsKeepGroups`.
- federation.R103: The answer is at most 64 KiB (`MaxReadings`), the
  whole document as it is sent (`json.Marshal`). The oldest readings are
  cut until it fits and `cut` counts them; with no reading left and still
  over the bound it is 503 with `reason: "tooLarge"`. The caller reads at
  most that many bytes and treats more as too large. Test:
  `TestReadingsBound`.
- federation.R104: The route needs the grant's `view` scope (else 403),
  as the usage route does. It reads only this machine's table and ledger
  and asks no machine. It is a status read with usage (usage.R2, R69).
  Test: `TestLinkReadings`.
- federation.R105: The caller reads an answer whole or not at all: one
  document, this build's form (no unknown, absent or null member), the
  shape asked for, within the bounds of usage.R67, with times that parse. Anything
  else makes the machine `unreadable` and no part is used. Test:
  `TestReadPeerReadingsIsStrict`.
- federation.R110: No compatibility with older builds (the owner,
  2026-11-21), and one wire version that says which builds differ.
  Paired machines and the phone app are updated together, so no code serves a
  paired Mac, the iPhone app, the CLI or the menu bar of an older build, or an
  older wire shape. What stays: the ledger steps (a ledger upgrades step by
  step), what a persisted file of this install needs to load, and one refusal
  when builds differ. `wire.Version` (internal/wire) is raised when a shape
  that crosses one of these boundaries changes so that the other build would
  misread it: a member removed, renamed or required, or one added where the
  reader is strict (federation answers). Each boundary carries it and checks
  it before it reads any document: between Macs the header `Cuejack-Api` on
  every request and answer (federation.API; a machine refuses a request of
  another version with 426 before it reads it, and a caller reads no answer of
  another version: `VersionError`); to the iPhone the device's confirmation
  (rc.R359); the CLI and the menu bar on the owner socket (local.R85). A
  paired machine of an older build is `not_supported`, "NAME needs a newer
  Cuejack"; one of a newer build is `newer`, "NAME runs a newer Cuejack:
  update this computer" (usage.R27). A route that one side added is compatible and
  raises no version: the other answers 404, which reads as `not_supported`
  too; so does the phone's 404 (rc.R254). Between the installs on two paired
  machines each refuses the other that way, and it recovers by itself at the
  second install: a read asks again. A forward waits, queued with nothing
  sent, while the link's health read shows the other machine on another
  version: that is decided before any byte of the send. Once a request was
  written, any answer of another version (a 426 too, complete or not, with or
  without a version) is an unknown outcome; no answer body is read for
  authority. The drain settles it by its key when the versions match, never
  sending it again (federation.R14): the other machine's receipt gives the outcome; a settle that
  finds no record of the key there is the proof that nothing ran, and the
  forward is then refused and its sender told that nothing was delivered and
  to send it again. A dial refused before any byte (host away) is still queued
  again. The first install of the version itself is the rollout exception of
  the decision. What the version does not cover, and why: the MCP relay and
  the Claude Code Mod outlive a deploy in their sessions, so the one number
  would make each raise stop every agent session on every paired machine; the
  relay keeps `RelayProtocol` for its bootstrap, and a bootstrap the daemon
  cannot read gets its 426 too (local.R84); the Mod keeps the daemon's
  tolerant reading of its reports. Executor hosts keep their records; another
  owner's Cuejack at a table is not deployed with ours.
  `TestShapesAreRecorded` fails when a shape of the documents that cross
  changes until it is recorded again, at a raised version when a reader would
  misread it. It records every struct of federation/wire.go (requests too; a
  declared one that it lacks fails) and the main answers; rc's
  `TestOpArgShapesAreRecorded` records every argument type that an owner
  channel call decodes, found in the source. The owner
  socket's request bodies and its other answers are not recorded; the test
  names them as not covered. The Swift mirror is checked by `TestMirrors`.
  Tests: `TestFederationWireVersion`,
  `TestFederationOtherVersionWriteIsUnknown`,
  `TestOutboxWaitsForTheSecondInstall`, `TestLimitsViewRoute`,
  `TestUsageMixedVersions`, `TestShapesAreRecorded`, `TestMirrors`,
  `TestFederationUsageZone`, `TestPriceMixedRuntimes`.

## Code map

`internal/federation/wire.go` (`UsagePath`, `UsageShape`, `MaxUsage`,
`UsageQuery`, `Usage`), `client.go` (`Client.Usage`);
`internal/local/federation.go` routes it (local.R69);
`internal/service/usage_machines.go` (`LinkUsage`). The readings route:
`ReadingsPath`, `ReadingsShape`, `MaxReadings`, `Client.Readings`;
`internal/service/limit_readings.go` (`LinkReadings`).
