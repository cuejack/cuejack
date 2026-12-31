# Claude Code plugin: install

## Purpose

The `integrate claude` installer: marketplace, removal, status and pre-approval. Part of the claude module; its purpose, other rules and code map are in claude-code.md.

## Rules

- claude.R7: `integrate claude` writes the marketplace to
  `<state>/integrations/claude` with two plugins, the Mod `cuejack`
  (`plugin/`) and its companion `cuejack-notices` (`notices/`, the digest
  rows, claude.R120; its own generated `hooks/config.js` names the agent
  socket); both carry the payload's digest in their versions, so a change
  refreshes both (the embedded plugin, a generated
  `hooks/config.js` with the agent socket, the pre-approved tools
  (claude.R11) and the configuration directory it installs into,
  CLAUDE_CONFIG_DIR or `$HOME/.claude` (claude.R18), and `.mcp.json`;
  `config.js` comes with the Mod's code, so the Mod reads each member
  without a default) and
  runs only `claude plugin marketplace add … --scope user`, and for each
  plugin `claude plugin install <id> --scope user`, `claude plugin update
  <id> --scope user` or `claude plugin enable <id>`,
  each when needed, as `Plan` lists them (a dry run takes the same plan
  and changes nothing); it never edits settings.json. `.mcp.json` names
  the command as given; an installed one that names the same binary by
  another path (a link or its target, `harness.SameBinary` as codex.R4) is
  current and stays as written, over an update too, except a path inside a
  Homebrew keg (harness.R140). A repeat changes nothing. It refuses
  Claude Code below 2.1.287, an agent socket path over 100 bytes, and a
  `cuejack-local` marketplace that points elsewhere. A state
  directory it creates is private (0700), as the daemon requires. Status
  reads the directory from the installed `config.js`, so a pinned install
  reads current only when both plugins' loaded copies are; status shows
  the companion on its own line and lists the installed plugins the owner
  disabled (`disabled`, test `TestStatusListsDisabledPlugins`). The embedded plugins are every directory
  under `plugin/` and `notices/` but `tests/`, so each module that a Mod
  module imports by a relative path is in its installed copy. Tests: `TestInstallIsIdempotentAndRemoveUndoesIt`,
  `TestInstallRefusals`, `TestIntegrateClaude`,
  `TestALinkedBinaryIsTheSameBinary`, `TestAnUpdateLeavesAKeg`,
  `TestInstalledModImportsResolve`,
  `TestNoticesCompanionIsInstalledAndChecked`.
- claude.R8: `--remove` first verifies ownership: the `cuejack-local`
  marketplace, if Claude Code knows it, must point at this state's directory,
  and each installed plugin (the Mod and `cuejack-notices`, one rule) needs
  evidence that this state owns it: its loaded folder is this state's, or,
  with no folder named, the marketplace is. Otherwise it refuses, naming
  the owner or the missing evidence (unknown is not owned), before
  anything changes. Then it uninstalls both
  plugins at user scope, removes the marketplace and deletes that directory. What Claude
  Code's own CLI leaves (empty `enabledPlugins` and `extraKnownMarketplaces`
  objects, its plugin bookkeeping files and an orphan-marked cache) is Claude
  Code's. Tests: `TestInstallIsIdempotentAndRemoveUndoesIt`,
  `TestRemoveRefusesAnotherStatesInstall`, `TestRemoveNeedsEvidenceOfOwnership`.
- claude.R9: `integrate status --client claude` shows the Claude Code version
  against the minimum, whether the plugin is installed and enabled, and whether its source and
  actual loaded payload are current separately (with or without pre-approval), what it pre-approves (unknown, with the
  reason, when the loaded `config.js` cannot be read or its line does not parse:
  `preapprovalUnknown`, never an empty list; a missing file or one without the
  line, an older plugin, pre-approves nothing; test
  `TestUnreadablePreapprovalIsUnknown`), and from the daemon
  each registered session: live with its last poll, silent, or ended. Test:
  `TestIntegrateClaude`.
- claude.R11: Pre-approval (the owner, 2026-10-06). `integrate claude` lists every
  originator tool in `config.js`, or none when it is off (harness.R134). The
  Mod's `tool.check` hook asks the engine first: its verdict already holds the
  owner's settings rules, the mode and PreToolUse hooks, and comes after the
  `tool.call` rewrite (claude.R3). Only a plain `ask` (no rule, no hook, no
  organization ceiling) for a listed tool of the plugin's own server,
  `mcp__plugin_cuejack_cuejack__<tool>` by exact name, becomes `allow`; every
  other verdict, a deny above all, stands. It never touches settings.json, and
  an executor session (claude.R2) pre-approves nothing. A deny rule
  removes the tool before any check; a hook's deny and an ask rule were
  verified to win in an acceptance run. Tests:
  `TestPreapprovalIsWrittenAndRead`, `TestIntegrateClaude`; the Mod's own in
  `integrations/claude-code/plugin/tests/mod.test.ts` (`claude plugin test`).

- claude.R15: The plugin has no skill. `integrate claude` installs the
  shared copy (skills.R1–R4), records the absolute personal link path as a
  user, and links `$HOME/.claude/skills/cuejack` to the absolute
  `$HOME/.agents/skills/cuejack` path. The personal skill is `/cuejack`,
  without a second `/cuejack:cuejack` plugin skill. CLAUDE_CONFIG_DIR
  relocates the link; `--claude-home` also relocates the shared root, recorded
  in generated config.js so status reads the installed root.
  Claude never changes Codex state and transfers no Codex use receipt.
  Only a symlink with exactly that target is Cuejack's (skills.R4).
  A foreign shared path or link location refuses installation before any
  plugin update. A dangling owned link is repaired by installing the
  target. Tests: `TestInstallIsIdempotentAndRemoveUndoesIt`,
  `TestClaudeForeignSkillAndLinkRefusal`, `TestIntegrateClaude`.
  CLI regressions are mapped in cli-integrate.md.
- claude.R25: After plugin ownership verification and removal (claude.R8),
  `--remove` removes only an exactly owned personal link and releases its
  shared-use record. Other integration records retain the shared skill;
  the last removal deletes only managed files. Foreign links are left and
  reported. Status always shows the shared copy and personal link separately
  as absent, current, outdated or foreign. Tests:
  `TestClaudeSharedSkillRemovalOrders`, `TestClaudeRemoveKeepsForeignLink`,
  `TestClaudePinnedSkillRoots`, `TestIntegrateClaude`.

- claude.R52: The installed plugin manifest versions the complete generated
  payload: a deterministic digest of its sorted fixed files and generated
  configuration follows the embedded version as a semantic-version prerelease.
  A changed config or code gets a different cache key; identical bytes retain
  their version. Tests: `TestLoadedCacheRefresh`.
- claude.R53: Inspect compares source files in the owned marketplace and all
  expected plugin files in Claude Code's absolute readFromFolder independently.
  Missing/unreadable loaded files or an unknown folder are not current. Current
  requires both comparisons. Integrate status and setup report `source current`,
  `loaded current` and the loaded folder; neither claims a running load has
  reloaded those bytes. Tests: `TestLoadedCacheRefresh`, `TestIntegrateClaude`,
  `TestSetupIntegrations`.
- claude.R54: Integrate refreshes an installed stale loaded payload through
  `claude plugin update cuejack@cuejack-local --scope user`, after writing any
  changed source. It never writes Claude Code's cache itself. Install/update
  success requires a fresh Inspect of the declared loaded files and enabled
  state; a successful CLI exit with stale files is an error. A dry run only
  reads; a current repeat needs no refresh. Output says to reload or resume
  running sessions. Tests: `TestLoadedCacheRefresh`, `TestIntegrateClaude`.
- claude.R80: The Claude plugin declares as its credential variables
  (harness.R42), per provider as Claude Code 2.1.316 reads them:
  Anthropic (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`,
  `ANTHROPIC_IDENTITY_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`,
  `CLAUDE_CODE_OAUTH_REFRESH_TOKEN`, `CLAUDE_CODE_SESSION_ACCESS_TOKEN`,
  `CLAUDE_TRUSTED_DEVICE_TOKEN`, `CLAUDE_CODE_CLIENT_KEY_PASSPHRASE`);
  Bedrock and Claude on AWS (`AWS_BEARER_TOKEN_BEDROCK`,
  `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`,
  `ANTHROPIC_AWS_API_KEY`; Codex declares the AWS names too); Foundry
  (`ANTHROPIC_FOUNDRY_API_KEY`, `ANTHROPIC_FOUNDRY_AUTH_TOKEN` and the
  Azure identity secrets `AZURE_CLIENT_SECRET`,
  `AZURE_CLIENT_CERTIFICATE_PASSWORD`, `AZURE_PASSWORD`). Vertex signs in
  through a key file path (`GOOGLE_APPLICATION_CREDENTIALS`), which is not
  declared. `integrate claude`
  writes no environment exclusion: Claude Code's shell snapshots
  (`~/.claude/shell-snapshots`) hold functions, shell options, aliases and
  only `PATH` of the environment (its snapshot script). Test:
  `TestPluginCredentials`.
- claude.R103: The Claude Code plugin is an `Integrator`
  (harness-integration.md): `integrate claude` runs the owner's claude
  (`--claude`, else claude on PATH; a setup install, the one setup found)
  under this process's HOME and CLAUDE_CONFIG_DIR, or the root
  `--claude-home` and `--claude-config-dir` pin, each call in its own
  process group and bounded (two minutes). Its lines are the ones the
  command printed before the move to the plugin. Tests:
  `TestIntegrateClaude`, `TestClaudeRootIsPinned`,
  `TestClaudeChildIsBounded`, `TestClaudeChildLeavesNothingBehind`.
- claude.R104: The Claude Code report of `integrate status` is the file
  read (version, plugin current with or without pre-approval, skill and
  its link, token data) and the sessions whose Mod registered; the setup
  read is the same file read with the claude on the daemon's PATH, absent
  without one. Setup leaves nothing of it to the owner. Tests:
  `TestSetupIntegrations`, `TestSetupReportsStaleLoadedClaudePayload`,
  `TestClaudeTokenStatus`.

- claude.R134: The marketplace directory changes as a whole (`publish`): the files are
  written into `claude.next` beside it, then the two directories change places in one
  step (`renamex_np`, `renameat2`; a file system without it is an error) and the older
  one is deleted. `integrate claude`, `--remove` and the daemon's `RefreshFiles`
  (cli.R143) hold one lock for it. `RefreshFiles` keeps the choices of the directory's
  own `config.js` (pre-approval, configuration directory, skill HOME) and the command in
  `.mcp.json`, also another program than this one (`--command`); without the choices it
  fails and changes nothing. It first deletes a `claude.next` that a stop left. Claude Code 2.1.358 reads the plugins from this directory
  and needs no call: a session that starts later has the new files, an open one keeps
  what it loaded until `/reload-plugins` or a resume. Tests:
  `TestPartsFollowAnUpgrade`,
  `TestInstallIsIdempotentAndRemoveUndoesIt`.

## Code map

`internal/harness/claude/install.go`, `integrations/claude-code/embed.go`;
`internal/harness/claude/integrate.go` (the `Integrator`).
