# Harness: the capability table and the map

## Purpose

One list of what a harness integration gives the owner and the agents,
the integrations declared against it, and the static map generated from
both (`docs/capabilities.md`). The owner (2026-11-18): anyone sees a new
harness's capability map at once, not by reading its implementation;
even with the app closed and only the plugins open, a user can verify how
a plugin integrates. Part of the harness module (harness.md). Run-time
observations, dated confirmations and a daemon command for the map are not
built.

## Rules

- harness.R83: `internal/harness/capability` holds the only capability
  table, `Table`: each capability's id (A<n> attached, H<n> hosted),
  side, whether it is core (every integration of the side declares it;
  enforced), the core of a CLI or desktop integration (enforced,
  harness.R92), the interfaces or flags that declare it, the run-time
  observation that shows it, how it is tested (conformance, core,
  plugin) and its unsupported texts. The map, the conformance test and
  the service's unsupported texts read it. Tests:
  `TestCapabilityConformance`, `TestUsageIsTheTokenReportPath`.
- harness.R84: An integration is a plugin and one surface of its harness,
  declared, never derived from a session at run time: CLI and desktop of
  one harness are separate integrations. Every attached plugin and every
  channel is `harness.Surfaced` and declares at least one surface; none
  is filled in for it. `Integrations` gives, in the registry's order,
  each attached or channel plugin's surfaces, the MCP connected agent
  (`mcp`), then each hosted plugin's integration and the generic ACP
  agent (`acp`). `Declared` computes each capability from the plugin's
  interfaces and flags (nil plugin: the standard door). A surface's
  claims add a session-level capability (supported) or narrow one
  (partial, absent, each with a why). A bad claim, surface or evidence
  (harness.R88) or a missing core capability is an error: the generator
  and `make check` fail on it; at run time adapter status shows it
  (adapters.R12), and no command fails for it. The generated map is the one inventory of
  integrations; tests derive theirs from it (`TestIntegrationConformance`).
  Tests: `TestCapabilityConformance`, `TestDeclarationsAreRefused`,
  `TestRefusedDeclarationIsAStatusError`.
- harness.R85: `docs/capabilities.md` is generated from the integrations
  (`go run ./scripts/capmap -write`): integrations with their version
  anchors and records, per side a table of capabilities by integration
  (✓ ◐ ? ✗) with the test kind and the notes of claims, each capability's declaration and observation, and every
  unsupported text. It holds no run-time data.
  "Confirmed by" shows a record's date.
  Tests: `TestCapabilityConformance`, `TestRefusedDeclarationIsAStatusError`.
- harness.R86: `TestCapabilityConformance` (internal/cli) ranges over
  every integration and capability. A declared capability of test kind
  conformance runs its case for each integration that declares it,
  Desktop ones included, on synthetic input: A4 (modes), A14
  (`usagetest.RunReporter`), A16 (the integrator case), A17, A18, A20 and H22
  (step kinds, harness.R115), H1
  (check and launch environment), H8 (`seedtest.CheckRecord`, R105), H10, H13
  (`usagetest.Run`). A standard door that declares one runs its
  shared-path assertion (`acp` H1: path, config and speed refused; H8: no
  seed, no default mode); a door without one fails. The kits run only
  here, fed from the plugin's oracle
  `internal/harness/<name>/testdata/conformance.json`; a plugin that
  declares a capability whose case needs it and has none fails. An
  undeclared capability must have the table's text; a core one must be
  declared. The table has a case exactly for its conformance rows. The
  same test refuses a plugin without its display words (harness.R114). Test:
  `TestHookItemsPassTheTable`.
- harness.R105: H8 compares a plugin's seed with the discovery probe's
  record (`seedtest.Probe`), or, when the oracle's `catalog.probe` names
  one, with the plugin's own probe record in the same form: a plugin
  without a discovery run (R97) keeps the record of its own probe. A
  launch mode (R95) is in no adapter's list, so the mode list compares
  without it and it may be the Cuejack default; its high-permission mark
  counts. Test: `TestCapabilityConformance` (antigravity H8).
- harness.R87: An unsupported state is one text per capability, reason
  (`not declared`, `joined`, `out of reach`) and place (terminal, desktop
  app, any): every capability that is not core has a `not declared` text
  for the owner or the agent, so none shows nothing. `Unsupported` returns
  the place's text, else the reason's text for any place, and panics for
  a reason the table lacks. The service's refusals read it: owner input
  and stop of a joined agent or a harness without them, a stop out of
  reach (the place of the session's recorded surface, harness.R90), a
  joined agent's status, the missing conversation. Tests:
  `TestCapabilityConformance`, `TestOwnerInputToASessionOutOfReach`,
  `TestRosterRecordsWhereASessionWasMade`.
- harness.R88: ✓ needs positive evidence, and the record carries it
  (the owner 2026-11-19): a dated record (`YYYY-MM-DD` in its file name; a
  `.md` file directly in a folder of `RecordDirs`) has, per integration its run exercised, one line
  ``Capability map: `<integration id>` <cell> …``
  listing the cells the run showed. The map generator
  reads these lines (`ScanRecords`) and applies them to the declarations
  (`Confirm`): a declared cell takes the newest record that lists it
  (harness.R108); a declared cell no record lists is ? (tested, not
  confirmed). Refused: a line without cells, a token that is no
  capability id, a cell listed twice, an integration named twice in one
  file, a file without a date, an integration that does not exist, a
  cell of the other side or one the integration does not declare, and an
  integration with `CheckedWith` that no record lists. Go holds only the
  version anchor: `Command` and `CheckedWith`, which `adapter status`,
  `service status` and the setup read compare at run time
  (adapters.R12); nothing at run time reads a record, so the CLI's
  declarations stay independent of repository files. Hosted plugins on
  the adapter set take `checkedWith` from `harnesses.json`. Tests:
  `TestRecordLinesConfirmCells`, `TestRecordLinesRefused`,
  `TestDeclarationsAreRefused`, `TestCapabilityConformance`,
  `TestOwnAdapterIntegration`, `TestRefusedDeclarationIsAStatusError`.
- harness.R89: Usage (A14) is the session token-report path: only a
  `UsageReporter` declares it, and its case runs the reporter kit with
  the plugin's oracle. An account usage reading (`UsageReader`,
  `UsagePusher`) feeds the limit cards and declares A13. Test:
  `TestUsageIsTheTokenReportPath`.
- harness.R90: A plugin whose sessions do not report their surface at
  registration declares A19 by `harness.MadeInReader` (partial: where the
  session was made, not where it runs now): the harness's raw record of
  the client that made it and the surface it maps to (codex.R102). The
  service records it once (roster.R54) and never a surface the plugin does
  not declare. A place (terminal or desktop app) needs evidence of where
  the session runs now: the `Desktop` flag of a surface the session itself
  reported. A MadeInReader plugin's surface is none, so a stop out of
  reach of such a session, and of one whose entry or surfaces cannot be
  read, takes the A6 text for any place ("Stop it where it runs"). Tests:
  `TestRosterRecordsWhereASessionWasMade`,
  `TestMadeInFromTheStoredOriginator`, `TestOwnerInputToASessionOutOfReach`.
- harness.R91: A prompt that no device may answer names where to answer
  it only with evidence of the session's place: `harness.InTerminal` for a
  terminal session, else `harness.WhereItRuns` (a Codex thread, codex.R103).
  Test: `TestApprovalPrompts`.
- harness.R92: The core of an integration's kind is enforced, as the
  side's core: an attached plugin's CLI integration (a surface with a CLI
  command) declares every capability marked CLI, a desktop integration
  every one marked Desktop, else `Integrations` refuses it (the generator,
  `make check` and adapter status show the error, harness.R84). A channel
  and the standard doors have no kind, nor has a surface of the simple level
  (`Surface.Simple`: messages, the wake and a view, without the owner's controls); the
  side's core holds for it, and the map shows what it lacks. Since A19 comes from `MadeInReader`, every other plugin integration meets its kind's core, so the
  map's "proposed core not met" list is gone. Test:
  `TestDeclarationsAreRefused`.
- harness.R108: An integration may have several records; each cell
  shows the newest record that lists it, with that record's date, so a
  cell confirmed only by an older run reads as older (the owner 2026-11-19).
  The inventory names the records that are the newest for at least one
  cell. A new acceptance or an adapter update writes its lines; no Go
  changes (adapters.R7). Tests: `TestRecordLinesConfirmCells`,
  `TestOwnAdapterIntegration`.
- harness.R111: H21, back after background work (the owner 2026-11-24): a
  hosted plugin declares by `harness.ComesBack` whether its session starts
  work again by itself when background work it left at a turn's end ends,
  yes or no, each with the record that shows it; there is no unknown
  value. Antigravity: yes (probed), held by the open tool calls
  (host.R105); Claude: yes, held by its own Waker reader; Codex: no
  (background-list probe run 3). Only yes holds: a no keeps its evidence
  in the row and changes nothing, as declaring nothing (the generic ACP
  agent): the facts-only notice at the turn end (task.R247). The reader
  is chosen by the Waker interface, never a harness name. Test kind
  core: one neutral path, tested with synthetic plugins. Tests:
  `TestBackAfterBackgroundDeclarations`, `TestCapabilityConformance`,
  `TestOpenCallWithoutComeBackIsNoReport`,
  `TestOpenCallUndeclaredIsNoReport`, `TestOpenCallHoldsUntilTheReport`.

The integrations are listed in the generated map, `docs/capabilities.md`.
The Desktop chat that joins by MCP is its `mcp` column; Claude Code
Desktop is Claude Code inside the Claude Desktop app with the plugin and
its Mod (decision 2026-11-18).

## Code map

- `internal/harness/surfaces.go`: `CapabilityID`, claim levels,
  `Claim`, `Surface`, `Titled`, `Surfaced`.
- `internal/harness/capability/capability.go`: `Table`, `Declaration`,
  reasons, places, `Unsupported`.
- `internal/harness/capability/integrations.go`: `Integration`,
  `Integrations`, `Declared`, the claim checks.
- `internal/harness/capability/doc.go`: `Markdown`, `MapPath`.
- `internal/harness/capability/records.go`: `ScanRecords`, `Confirm`.
- `internal/harness/claude/surfaces.go`,
  `internal/harness/codex/surfaces.go`: each plugin's surfaces.
- `internal/cli/plugins.go`: `CapabilityMap`;
  `internal/cli/adapter.go`: `attachedCLIs`. `scripts/capmap`: writes or
  checks the map.
- `internal/cli/capability_conformance_test.go`: the conformance test,
  its cases and the doors' assertions; `integratorCase` is in integrate_conformance_test.go.
