# antigravity: the Antigravity CLI as a hosted harness

## Purpose

The hosted plugin of the Antigravity CLI (`internal/harness/antigravity`,
provider and plugin `antigravity`, title "Antigravity CLI"; the owner
2026-11-19: the name matches plugin + surface, `antigravity/hosted`).
The CLI's command stays `agy`, and its ACP name "Antigravity ACP Server". The sessions that
the owner starts are in antigravity-attached.md. Decisions: the decision log, "2026-11-19 —
Antigravity CLI: a hosted harness plugin" and its answers of the same day. agy
is its own ACP server, so the plugin uses the core's own-adapter declarations
(harness-own-adapter.md); its capabilities are the `antigravity/hosted` column of
docs/capabilities.md, confirmed by a real acceptance run. Limit readings (rules
R13-R16) are in antigravity-limits.md; typed limit errors wait for a recorded
agy limit error.

## Rules

- antigravity.R1: A profile or providers entry of `antigravity` gives the binary as an
  optional absolute `path` and at most one config key, `geminiDir`, a
  clean absolute directory passed as `--gemini-dir`, so it means what
  agy's flag takes; agy keeps its data in `<geminiDir>/antigravity-cli`
  (antigravity.R18). Without it, sessions stay in agy's default directory. The
  plugin sets no environment variable, so no adapter env is refused. Tests: `TestCheck`, `TestMain`.
- antigravity.R2: Sessions start `PATH acp`, then `--gemini-dir DIR` when the
  launch sets it, then `--dangerously-skip-permissions` in the launch mode
  `skip-permissions` only. That mode is high-permission and the Cuejack
  default; its sessions report ACP mode `default`. The flag belongs to the process, so each start of the session passes it again. A lower
  mode starts without it; limited work gets `accept-edits`. Test:
  `TestAdapterArgs`.
- antigravity.R3: The catalog is the seed until a session reports its options
  (harness.R97; agy cannot sign in under a discovery run's temporary
  HOME). The seed has the nine models of the probe, each with the efforts agy listed
  and the effort it starts with, agy's modes `default`, `accept-edits`,
  `auto` (high-permission), `plan`, and the launch mode. It is checked
  against the plugin's own probe record, `testdata/probe-p1.json`, a transcript of the ids that agy gave (harness.R105). agy offers the models of the
  account, so the seed is advice only (discovery.R4). Tests:
  `TestCapabilityConformance` (H8), `TestAdapterArgs`.
- antigravity.R4: agy names a bridge tool `mcp_cuejack_executor_<tool>` in a
  permission request and on its tool lines. `BridgeTools` gives those
  names, so the host allows the bridge in the modes that ask, with no
  profile `autoAllow`; `CuejackCall` marks a tool line by that name only,
  never by its title. Tests: `TestBridgeNames`,
  `TestSwitchFromTheGenericProfile`.
- antigravity.R5: The one credential variable is `GEMINI_API_KEY` (agy's
  gemini-api-key sign-in, named by agy's changelog); another name is
  declared only once agy's own text names it. The Agent
  Platform sign-in's key file path, `GOOGLE_APPLICATION_CREDENTIALS`, is
  not declared: withholding it would break another harness's Google
  sign-in (as claude.R80). Being declared, the key is withheld from every
  other process, a generic profile's adapter too (harness.R43, host.R65).
  agy's own sign-in is in the macOS keychain and needs no variable, so the
  generic `agy` profile does not depend on an inherited key; a generic
  profile that runs agy with the key sets it in its adapter env, which
  its adapter gets. An edit replaces the adapter as a whole, so the edit
  gives the profile's command again with the env (`profile edit agy
  --adapter /opt/homebrew/bin/agy --adapter acp --adapter
  --dangerously-skip-permissions --env GEMINI_API_KEY=...`, the
  arguments the profile has; docs/generic-acp.md); `--env` alone is
  refused. Tests: `TestCredentials`, `TestGenericProfileSetsTheKeyItNeeds`,
  `TestSwitchFromTheGenericProfile` (the documented edit through the CLI
  and the owner daemon).
- antigravity.R6: agy has no `session/delete`. Deleting a closed session
  (host.R43) removes, through `SessionFiles.Remove` (harness.R19,
  R100-R102), its `conversations/<id>.db` with `-wal` and `-shm`,
  `brain/<id>/` and `annotations/<id>.pbtxt` under agy's directory
  (antigravity.R18); without one the delete fails. The
  id must be a UUID. agy's index, `conversation_summaries.db`, keeps its
  row for the id: the plugin never writes it. Observed: agy still
  started, listed, loaded and ran other sessions after such a removal,
  and a `session/load` of a removed id answers with an empty history
  (Cuejack never loads a closed context). Tests:
  `TestDeleteRemovesTheSessionAndItsChildren`, `TestDeleteRefusals`,
  `TestAutomaticDeleteStoppedKeepsTheFiles`.
- antigravity.R7: The delete removes the session's child conversations too
  (subagents; the owner 2026-11-19), and theirs: the rows of the index whose
  `parent_conversation_id` is the session or one of its children. The
  index is read read-only (`mode=ro`, `query_only`), only when it is a
  regular file, while agy may hold it open, under one deadline of 5
  seconds for the open and the whole lookup, within the host's context. The lookup keeps at most 256 valid child
  ids and reads at most 1024 rows; past either bound it is cut and the
  note says the rest stay. A child id that is not a UUID is not followed,
  and the note counts it. A missing index ("child conversations, if any,
  stay"), one that cannot be read and a lookup past the deadline keep
  every child, and the note says so; the session's own files are still
  removed. The note is recorded on `session_deleted`, and `session purge`
  and `task show` print it (cli.R56, cli.R57).
  Tests: `TestDeleteRemovesTheSessionAndItsChildren`,
  `TestDeleteWhenTheIndexFails`, `TestDeleteBoundsTheChildren`,
  `TestDeleteCutCountsValidChildren`, `TestDeleteIndexDeadline`.
- antigravity.R12: The host's context is checked again after the index
  lookup and before any file is removed: a delete the daemon's stop ended
  removes nothing and returns the context's error, so an automatic try
  ends `KeptInterrupted` and is tried again (host.R45); a note about what stays comes only from a delete still allowed to
  run. Test: `TestAutomaticDeleteStoppedKeepsTheFiles` (a delete-only host
  process with `--auto` and an ended context).
- antigravity.R8: `SessionBytes` sums, per session, exactly the files the
  delete would remove, through `SessionFiles.Size` with the children the
  index names (harness.R103): its own and its children's, nothing when
  the session's own files are gone (the delete keeps it, harness.R106);
  without a readable index only its own. Tests:
  `TestDeleteRemovesTheSessionAndItsChildren`,
  `TestAGYPurgeSizeMatchesKeptParent`.
- antigravity.R9: Token usage is projection `antigravity-usage.1` for the adapter
  "Antigravity ACP Server": the prompt result's `usage.inputTokens`
  (without the cache read), `outputTokens`, `cachedReadTokens`,
  `cachedWriteTokens` and `thoughtTokens` (reasoning, part of output),
  all reported; 0 is a number. The counts are per turn, summed over
  the turn's model calls. Fixtures: `testdata/usage/normal.json` (recorded) and `no-usage.json` (not recorded: the smallest
  result without `usage`; replace it with a recorded cancel). Tests:
  `TestUsageDeclaration`, `TestCapabilityConformance` (H13).
- antigravity.R10: The usage names no model: each turn is one row of use `turn`
  under the model in effect at the turn's end (`turn_end`). Not counted,
  and so shown as unknown, never 0: `child_threads` (a subagent runs in
  its own conversation; the sizes suggest that its tokens are not in
  the parent's turn) and `after_turn` (work after a wake has no prompt
  result). Test: `TestUsageDeclaration`.
- antigravity.R11: The version anchor is the `agy` command, checked with
  1.5.12 by a real acceptance record: `adapter status` compares the installed
  agy with it and shows another version unverified until a new record. The
  record's
  line lists H1-H4, H6-H8, H13, H14, H18 and H19 (harness.R88); H5,
  H11, H16 and H17 stay tested, not confirmed. Test: `TestAdapterArgs`.
- antigravity.R18: agy's directory is derived in one place, as agy
  derives it: `<geminiDir>/antigravity-cli` when the launch sets
  `geminiDir` (agy 1.5.12 kept everything there in the 2026-11-19 run;
  `agy acp --help`: `--gemini-dir` defaults to `.gemini`), else
  `$HOME/.gemini/antigravity-cli` with HOME from the adapter's
  environment. The delete and the sizes use it; the launch passes
  `geminiDir` to agy; the limit read uses agy's default (R13). The
  SQLite side files are optional (harness.R106): a delete that finds none
  of the session's other files fails ("nothing was removed") and the
  session is kept, not deleted, and a partial one names what was not
  there. Tests: `TestDeleteRefusals`,
  `TestDeleteRemovesTheSessionAndItsChildren`,
  `TestAutomaticDeleteStoppedKeepsTheFiles`.
- antigravity.R19: agy's acp-server log of a hosted session goes to the
  session's `harness.log` (`agy acp --log-file`; harness.R107,
  host.R100), not to agy's own `log/`, where each start left one file. Tests: `TestAdapterArgs`,
  `TestAdapterLogInTheHostDirectory`.
- antigravity.R20: agy reports no cache write: `cachedWriteTokens` was 0
  on every turn, also on a Claude turn that read a cache it had written,
  and agy counts the written tokens as input. The declaration names
  `cache_write_premium` not counted, so a usage read says "not counted:
  cache write premium": for a model whose provider prices cache writes
  higher (Anthropic) the premium is undercounted; for one with no write
  price (Google) the count is complete. No split is guessed. Thinking
  tokens of Claude models through agy are unverified (`thoughtTokens` 0
  at `medium`, no thought sent); for Gemini they are part of output
  (R9). Test: `TestUsageDeclaration`.

## Switching from the generic profile

A generic profile `agy` (an adapter command `agy acp`, mode `auto`,
`autoAllow`) stays loadable beside the provider `antigravity`: profiles and
providers are looked up apart (host.R99). After the deploy, `cuejack setup`
writes `providers.antigravity` with the binary. The switch is one edit:

```
cuejack profile edit agy --provider antigravity --unset adapter --unset autoAllow --unset mode
```

The profile keeps its name, model and effort, and its sessions get the
Cuejack default `skip-permissions` (the owner 2026-11-19, answer 3). An edit
that keeps the adapter command is refused and changes nothing. Open
contexts keep their snapshot (task.R28). Test:
`TestSwitchFromTheGenericProfile`.

## Code map

- `internal/harness/antigravity/plugin.go`: declarations (check, adapter
  arguments, anchor, bridge names, credentials).
- `internal/harness/antigravity/seed.json`: the catalog.
- `internal/harness/antigravity/sessions.go`: the files, the index read, delete
  and sizes.
- `internal/harness/antigravity/turn_usage.go`: the usage shape.
- `internal/harness/antigravity/usage.go`: the limit readings
  (antigravity-limits.md).
- `internal/harness/antigravity/testdata`: the conformance oracle, the probe
  record and the usage and limit fixtures.
- Registered in `internal/cli/plugins.go`; the `agy` command is stubbed on PATH by
  `internal/testenv` and `scripts/smoke.py`.
