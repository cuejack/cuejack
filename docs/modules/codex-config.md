# Codex plugin: config

## Purpose

The `integrate codex` config editor and the Cuejack skill it installs. Part of the codex module; its purpose, other rules and code map are in codex.md.
The ChatGPT app settings (codex.R68-R71) and the manual app setting are in
codex-apps.md.

## Rules

- codex.R4: `integrate codex` writes one marker-delimited
  `[mcp_servers.cuejack]` table that runs `cuejack --state-dir <state>
  mcp --client codex --codex-home <home>` with `env_vars =
  ["CUEJACK_ROLE", "CUEJACK_SESSION_INCARNATION"]` (an executor's server
  names its session, mcp.R13). With pre-approval on (harness.R134) the table
  also holds `default_tools_approval_mode = "approve"`, so Codex neither asks for
  the server's tools nor, under `approval_policy = "never"` with a sandbox,
  refuses them, whatever tools a later Cuejack has. Codex has the key since
  0.122.0; the block's `mcp_tool` hooks need 0.148.0. An owner's own table for a
  tool stays, in every shape TOML lets stand outside the block, and Codex gives
  its `approval_mode` precedence. The key set outside the block for this server
  defines the server there, which is refused (R6); in a configuration layer above
  this file (a project's, `-c`), Codex takes that layer's value. A project config
  that defines the server again, or an owner's table without `approval_mode`,
  inherits the default; a tool's own `approval_mode` decides it. A block with a
  table per tool, from before the key, is not current and an update replaces it.
  Turn hook groups end the block (codex.R21). The entry names the
  command as given (this binary as invoked, such as the
  `~/.local/bin/cuejack` link). An entry whose command resolves, links
  followed, to the same file (`harness.SameBinary`) is current; a path
  that does not resolve compares as written. So `integrate status` run
  through the link and the daemon's setup read run from its target agree.
  A repeat and an update through either keep the written path, in the server's
  entry and in the token hook, so no hook's text changes and its
  trust stays; only a path inside a Homebrew keg gives way (harness.R140). An entry that is not
  current lists each part that differs (`Differs`, cli.R95). A repeat with the
  current entry and app settings (R68-R70) writes nothing here. An update rewrites
  only the block, verified app settings (R70) and the shell policy's exclusions (R73).
  After either, Codex itself writes the trust in the hooks where it is missing, in its own way (codex.R112).
  `--dry-run` (`PlanInstall`) writes nothing and names that step on a line of its own. A change keeps the bytes it
  replaces as `config.toml.cuejack-backup` only when no backup exists:
  the first backup, the config from before Cuejack, is never overwritten,
  and `integrate` says it kept it. Writes are atomic, keep the file's
  mode and edit a symlinked config at its target.
  Tests: `TestInstallIsIdempotentAndRemoveRestoresBytes`, `TestFirstBackupIsKept`, `TestIntegrateCodex`,
  `TestUpdateEditsOnlyTheManagedBlock`, `TestSymlinkedConfigIsEditedInPlace`,
  `TestBlockQuotesPaths`, `TestPreapprovalInTheManagedBlock`, `TestOwnerToolShapes`,
  `TestABlockWithTablesPerToolIsReplaced`, `TestALinkedBinaryIsTheSameBinary`, `TestAnUpdateLeavesAKeg`,
  `TestIntegrateStatusAcceptsALinkedBinary`.
- codex.R5: `--remove` leaves an entry that does not name this state directory and says so. Else it deletes the block and
  the newline integrate added before it, restoring every other byte except the
  app settings and exclusions it keeps (R71, R73) and what Codex wrote for the trust (codex.R112). A file left empty is removed. Test:
  `TestInstallIsIdempotentAndRemoveRestoresBytes`,
  `TestInstallCreatesAndRemoveDeletesAMissingConfig`.
- codex.R6: The block is well-formed and every other byte, except verified app
  settings (R70) and exclusions (R73), stays exactly as it was. The scanner
  locates headers and keys with their paths across
  comments, the four string kinds, multi-line arrays, inline tables and
  dates. It is not a TOML validator: a bad escape, a duplicate key or a
  malformed scalar it can classify passes through unchanged, so an
  invalid config stays exactly as invalid, never worse. Nothing is
  written when:
  - the scanner cannot locate the definitions;
  - the cuejack server is defined outside the block (its header, or keys
    that define it, `default_tools_approval_mode` too);
  - `mcp_servers` is inline or an array;
  - the markers are damaged, a marker is inside a table (codex.R27), or a
    table of the block at a Cuejack path (under `mcp_servers.cuejack`, or
    under `hooks.<event>` for an event a block may hook) is not
    integrate's by full path and kind (the plain table
    `[mcp_servers.cuejack]` with `command`, `args`, `env_vars` and the
    pre-approval key, then the tables per tool of an older block, then `[[hooks.<event>]]` groups holding only
    `hooks`); an extra key or a changed group is refused, by install and
    `--remove` alike. Other tables in the block are not integrate's
    (codex.R27).
  The error says nothing changed and prints the block to add by hand.
  The owner's own sub-tables (`[mcp_servers.cuejack.tools.delegate]`)
  are kept and listed; `--remove` refuses while they remain, since Codex
  would then read a server with no command. The block's own tables are
  integrate's and go with it.
  Tests: `TestScannerReadsRealisticConfig`, `TestRefusalsChangeNothing`,
  `TestOwnerSubtablesAreKept`, `TestOwnerToolShapes`,
  `TestBlockHoldsOnlyIntegratesDefinitions`, `TestOwnerHookForms`.

- codex.R7: An edit commits only if config.toml is still the snapshot it was
  planned from: the same resolved path, device and inode, size, mtime, mode and
  SHA-256. The new file and the backup are staged first and checked just before
  the renames. A file that changed (Codex saving its config) is planned once
  more from its new bytes, and a second change is refused ("changed while
  integrate was editing it"; retry) with nothing written. A concurrent save is
  never overwritten, and a new backup is exactly the bytes replaced. A config
  created meanwhile is not replaced, because creation uses a no-clobber link.
  Only the final rename is unguarded, since Codex takes no lock to share. A
  config.toml symlink whose target cannot be resolved (dangling, a loop) is
  refused for install and remove, never replaced by a regular file. A non-file
  target is refused. Read the target non-blocking before checking that it is
  a regular file, so a FIFO cannot hold an integrate operation waiting for
  a writer.
  Tests: `TestConcurrentSaveIsReplanned`, `TestConfigChangingDuringEditIsRefused`,
  `TestUnresolvableSymlinkIsRefused`, `TestConfigReaderRejectsFIFO`.

- codex.R11: `integrate codex` installs the embedded
  `integrations/skill/SKILL.md` once under `$HOME/.agents/skills/cuejack`,
  independently of CODEX_HOME. Codex reads this user root directly
  (`codex-rs/ext/skills/src/host_roots.rs`); its frontmatter needs a name of
  at most 64 characters and a description of at most 1024. The marker and
  shared-use rules are in skills.R1–R3. After the config edit succeeds,
  installation records that config.toml's absolute path as a user of the
  shared copy. `--remove` releases only that home and removes the shared
  files only after the last integration releases them. A foreign shared
  directory, file or link is left alone and reported. Status shows absent,
  current, outdated or foreign. Tests: `TestSkillInstallUpdateAndRemove`,
  `TestForeignSkillIsLeftAlone`, `TestFrontmatter`, `TestIntegrateCodex`,
  `TestSharedSkillLayout`, `TestMultipleCodexHomesKeepSharedSkill`.

## Code map

`internal/harness/codex/config.go`, `internal/harness/codex/toml.go`,
`internal/harness/codex/skill.go`, `internal/harness/codex/apps.go`; the shared installer and embedded source
are mapped in skills.md.
