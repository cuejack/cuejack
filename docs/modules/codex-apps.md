# Codex plugin: ChatGPT app settings

## Purpose

How `integrate codex` finds the ChatGPT Cuejack apps and turns them off
in the local Codex config, so Codex uses the local Cuejack MCP server.
Part of the codex module; its purpose, other rules and code map are in
codex.md. The config editor is in codex-config.md.

## Rules

- codex.R68: On a Mac with local Cuejack, owner Codex sessions and Codex
  executors use the local Cuejack MCP server, never the ChatGPT Cuejack
  app. Every other ChatGPT app remains available. `integrate codex` reads
  public `mcpServerStatus/list` with `serverName="codex_apps"` and
  `detail="toolsAndAuthOnly"`, following all cursors. It groups tools by
  `_meta.connector_id` or `_meta._codex_apps.connector_id`; if both are
  present, they must agree. Each connector must have exactly one match
  for each of Cuejack's own `join`, `leave` and `delegate` tools: the tool
  name suffix after the last dot and the complete description must match.
  The composition root obtains this signature from the server's tool list.
  A Cuejack namespace alone is only a hint requiring manual review.
  All verified connector ids are disabled, including renamed apps and
  separate apps for several Macs. A verified app whose config already
  has enabled=false is reported as "already off". Inventory includes
  developer apps and can include apps disabled in config; neither
  app/list nor isAccessible is used to gate this check. No tool is called,
  and no thread is created or resumed. Private tool caches are not read.
  No app/read call is needed: each inventory tool already carries its
  connector id, name and full description. Tests:
  `TestAppIdentityUsesPublicToolSignature`,
  `TestAppInventoryIncludesDeveloperApps`, `TestAlreadyDisabledDeveloperApp`,
  `TestIntegrateDisablesOnlyVerifiedCuejackApps`.
- codex.R69: A failed, malformed, incomplete or ambiguous inventory proves
  nothing. Missing/empty tools, a toolsError, missing/invalid/conflicting
  connector metadata, unexpected/repeated servers, a repeated cursor,
  a name-only/partial signature or a repeated signature changes no app
  setting. No match also changes no app setting. The ordinary local MCP
  and skill installation can still proceed. Text and JSON report the
  discovery state; text prints the manual snippet and the metadata lookup
  instructions below. A missing or older public API uses the same manual
  path; there is no name-only or private-cache fallback. The reads use
  the selected CODEX_HOME's shared control socket, else a temporary stdio
  app-server from PATH under that home without CODEX_SQLITE_HOME. They
  run only for the owner command `integrate codex` (including
  `--dry-run`) and for a setup install without a record (codex.R71), which print "Looking up your ChatGPT apps…" on stderr
  before the lookup, keeping JSON stdout parseable. They have a 15 s
  budget within the caller's deadline: several times what an inventory of some
  hundred tools takes, for initialization and slow networks. No fixed page cap
  applies. No thread is supplied. Closing the temporary process uses the
  existing 2 s close-and-kill bound. An active stdin write also observes
  cancellation: it closes the pipe, kills only the owned process group and
  reaps the process before returning. Cleanup does not depend on the RPC
  reaching its response read. Tests: `TestAppIdentityUsesPublicToolSignature`,
  `TestAppInventoryPagination`,
  `TestIntegrateUnknownAppsChangesNoAppSettings`,
  `TestReviewerAppDiscoveryWriteDeadline`,
  `TestExplicitAppDiscoveryAllowsSlowInventory`.
- codex.R70: For verified ids, installation sets only
  `[apps.<id>] enabled = false` outside the managed MCP block. It replaces
  an existing boolean value alone, or inserts a missing key or table.
  It inserts `# cuejack: verified ChatGPT Cuejack app` immediately before
  each verified enabled definition, including an already-false one. This
  records the id through the TOML definition's path in the same transaction,
  outside the MCP block, with no separate owner state file. Existing
  comments, spacing, line endings and all other config bytes stay as
  written. Dotted and quoted keys work. Inline ancestor values, arrays,
  duplicate target definitions and non-boolean enabled values refuse the
  app edit and print the manual path. An unsafe app config is reported as
  unverified. The app edit and MCP edit share R7's atomic, symlink-aware
  snapshot transaction and first-backup rules. Repeats write nothing;
  `--dry-run` reports the plan without writing config or skill files.
  Tests: `TestAppEditPreservesOtherBytes`,
  `TestAppEditRefusesUnsafeShapesAtomically`,
  `TestAppInstallBackupRemovalAndConcurrentSave`,
  `TestAppSettingsSurviveRemovalWithoutFinalNewline`, `TestRecordedAppSettings`,
  `TestIntegrateDisablesOnlyVerifiedCuejackApps`.
- codex.R71: `integrate status` and the setup read never run app discovery. They
  read only marked enabled definitions in the owner's config: disabled
  when all are false, needs disabling when one is true, or unverified
  when absent or unsafe ("run cuejack integrate codex to check"). A plain
  unmarked false setting cannot establish Cuejack identity. The scanner
  excludes marker text inside string values. These reads describe only
  the recorded ids, not the current account catalog.
  A setup install (`cuejack setup`, the app's first-start page, Connect and
  Update: all are `Install` with a `Setup`) with no recorded app does the lookup of
  codex.R68 itself, also when the entry is current: Codex can be signed in after the
  first setup, and a session would then use the account's app, which can lead to
  another computer. It does none when Codex says that it is not signed in
  (harness.R137). Then, and when the lookup fails, `Setup.Left` has one line for the
  end of `cuejack setup`. It turns off a verified app only when the content
  that the edit is planned on, also on its retry, has no `enabled` for it
  (`Entry.AppsOff`): what the owner wrote, true or false, stays, also when it was saved
  during the lookup. It reports only the ids that the edit turned off. A form that R70
  refuses gets no app edit and the line of a failed lookup. An account without the app,
  or with the owner's own setting alone, leaves no record, so each setup looks again.
  `--remove` does not discover apps or re-enable them: it keeps all app
  settings and says so in text and JSON. This edits only the selected
  local CODEX_HOME; it does not alter the ChatGPT account, its grants, or
  Codex Cloud, where the Cuejack app remains the route to Cuejack.
  Tests: `TestIntegrateDisablesOnlyVerifiedCuejackApps`,
  `TestSetupLooksUpAppsUntilOneIsRecorded`, `TestSetupKeepsAnAppSettingSavedMeanwhile`,
  `TestSetupEditKeepsASettingSavedBeforeTheRetry`, `TestSetupAsksTheSelectedCodexHome`,
  `TestRecordedAppSettings`.

## Manual app setting

Use `mcpServerStatus/list` with
`{"serverName":"codex_apps","detail":"toolsAndAuthOnly"}`. Find each
connector id in its tools' `_meta.connector_id` or
`_meta._codex_apps.connector_id`. Within one connector, confirm the `join`,
`leave` and `delegate` tool name suffixes and full Cuejack descriptions.
In the local Codex config, add or edit:

```toml
[apps.<id>]
enabled = false
```

Replace `<id>` with the app id, never its display name. Restart running
Codex sessions after the edit. Removing the local integration keeps this
setting; re-enabling an app is an explicit owner edit.

In Codex 0.166.0 app/list omits developer apps, including Cuejack, while
`mcpServerStatus/list` returns their tools too,
  with connector ids, also for
a disabled app. All tests use synthetic servers and temporary homes.

The local official Codex source at
`89461ea6833832b0551ce24ee32205824d5c108d` defines `serverName`,
`toolsAndAuthOnly`, the tool map and `toolsError` in
`codex-rs/app-server-protocol/src/protocol/v2/mcp.rs`.
`app-server/src/request_processors/mcp_processor.rs` passes the selected
server and detail to inventory collection and returns the tool map.
codex-acp's generated `ListMcpServerStatusParams.ts` also confirms the key is
`serverName`, not `server`. Tools preserve their opaque `_meta`; it is
connector metadata on the raw tool, not a separate ToolInfo field, that establishes the app association.

`TestAppInventoryIncludesDeveloperApps` models a large
  inventory of many connectors and finds the developer app in one RPC; it
  fails if discovery
uses app/list or app/read. `TestAlreadyDisabledDeveloperApp` verifies
"already off" in text and JSON without a dry-run write.

## Code map

- `internal/harness/codex/apps.go`: app discovery and the app settings edit.
- `internal/harness/codex/config.go`: the shared snapshot transaction (codex.R7).
