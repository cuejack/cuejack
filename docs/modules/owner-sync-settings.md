# Owner sync: the Owner settings

## Purpose

Which Settings fields are Owner fields in the owner document, how a merge
checks their shape, what it does with an unknown key, and the conflict labels.
Part of the
owner module; its purpose, other rules and code map are in
owner-sync.md.

## Rules

- owner.R10: The Settings Owner fields are `profiles` (enablement),
  `nestedDelegation`, `keepExecutorSessions`, `executorSleepAfter`,
  `activityRetentionDays`, `defaultModes`, `hostedLeaveOut`, `relayURL`
  and `machineNames`.
  Each scalar is one key; each map is one entry per map key. Settings
  reads join the local row and the document in one transaction. PATCH
  writes Owner entries and This Mac values in that same settings
  transaction, with the existing revision check; no Owner value stays in
  the local row. Every admission and digest read uses this joined view.
  Tests: `TestOwnerSettingsRoundTrip`, `TestDisabledProfileKeepsTasksSubmitted`,
  `TestOwnerSettingsPATCH`.
- owner.R11: Merge checks a new key's shape, never this Mac's catalog:
  boolean enablement and policy flags, sleep minutes 0 to 10080,
  retention days 0 to 3650, valid provider/profile names and mode text,
  a valid relay URL, and a leave-out list as a JSON object of at most
  16 KiB (service-settings.md). Tombstones restore defaults. A policy for an
  absent local profile or provider is retained. This Mac fields never
  enter the document. Conflicts, Use mine and tombstones use the same
  mechanism as names. Tests: `TestOwnerSettingsRoundTrip`,
  `TestOwnerSettingsShapeAndLocalFields`.
- owner.R12: A merge leaves an unknown key of an incoming document out,
  without a skip: it changes no setting, and this Mac's document never
  carries it. A merge never deletes a key because the other document omits
  it. Tests: `TestOwnerUnknownKeyIsLeftOut`, `TestOwnerOmittedKeysStay`.
- owner.R13: Conflict labels name every Owner setting: "Nested
  delegation", "Keep executor sessions", "Put idle executors to sleep",
  "Keep activity of closed work", "Relay URL", "Enable profile NAME",
  "Default mode for PROVIDER", "Left out of hosted PROVIDER sessions"
  and "Name of NAME" (a skipped value names the machine id). My Macs
  uses the machine list's labels for the record and its actions. Tests:
  `TestOwnerSettingsAcrossMachines`, `TestOwnerSettingLabels`.
- owner.R27: A PATCH that sets an Owner key to the value it already
  holds (the same JSON value, whatever its spacing or member order) is
  not an edit: the key keeps its version and its conflict record, so a
  newer edit of another machine that this Mac has not seen yet still
  wins on both. A first write of a key (also of a default value), a
  removal (a tombstone, also of a removed key) and Use mine still write
  with a new version and win. A display name set without a revision
  already skipped an equal value. Numbers compare as they are written:
  a peer's `-0` or `1.0` is not equal to `0` or `1`. Cuejack writes the
  canonical form, so only a value another program wrote can differ
  this way (accepted residual). Test:
  `TestOwnerEqualSaveIsNoEdit`.

## Code map

- `internal/task/owner.go`: versions, entries, local writes, merge and
  the conflict record; `internal/task/settings.go` reads and writes
  all Owner fields through it; `owner_settings.go`'s table
  `ownerFields` holds each field's label, entry names and shape.
