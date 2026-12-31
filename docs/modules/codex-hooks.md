# Codex plugin: hooks and the doorbell

## Purpose

Deliver notices into Codex threads that Cuejack cannot push into: threads that
Codex hosts outside the shared app-server of their CODEX_HOME (codex.R8). These
are cmux launches, the desktop app and launches with `-c`, `-p`, `--search` or
`--no-daemon`. Decision "2026-10-19 — Codex delivery outside the shared
app-server: a Stop hook and a queue doorbell". The content comes only through
Codex's own turn hooks. A fixed, payload-free doorbell only wakes an idle
thread. Evidence: codex 0.163.0. Part of the codex module; its purpose, other
rules and code map are in codex.md. The doorbell
and its withdrawal (codex.R24, R25, R47, R63) are in codex-doorbell.md.

## Rules

- codex.R21: `integrate codex` installs, in its managed block after the
  server's table, one `[[hooks.<event>]]` group per event in
  `HookEvents` (and, after them, the token hook group of codex.R89):
  UserPromptSubmit and Stop hand notices; SessionStart,
  Interrupt and PermissionRequest report the thread's state (codex.R37);
  PostToolUse, last, reports the turn's step (codex.R104).
  Each group holds one line: `hooks = [{ type = "mcp_tool", server =
  "cuejack", tool = "hook", timeout = 10, input = { event =
  "${hook_event_name}", turn_id = "${turn_id}" } }]` for the first two, byte
  for byte as shipped before the others, so their trust stays; added groups
  shift no key. The others pass only fields their input has (a missing one
  fails the hook): SessionStart `session_id`, `cwd`, `transcript_path`,
  `source`; Interrupt `turn_id`, `session_id` with `timeout = 3`;
  PermissionRequest and PostToolUse `turn_id`, `session_id`, `tool_name`,
  PostToolUse with `timeout = 3` (codex.R104). A Codex hook calls an MCP tool by name, also
  one `tools/list` does not show, with no approval. The trust in
  the hooks is codex.R112.
  Codex keys trust on the event, the matcher and the handler of one group
  entry, so the text changes only when it must. The doorbell text
  (codex.R24) is in no entry, so it changes no trust. Owner hooks the groups
  cannot extend are refused with no change: `hooks` as a value or an array
  of tables, a hooked event as a value or a plain table, or, after the
  block, a hooked event's sub-table. The owner's own `[[hooks.<event>]]`
  groups and `[hooks.state]` tables stay. Codex runs config-file hooks also
  under `--dangerously-bypass-hook-trust` (cmux) and adds `-c hooks` layers
  to them. Tests: `TestTheBlockHoldsTheHooksAndNoTrust`,
  `TestOwnerHookForms`, `TestIntegrateCodex`,
  `TestEnumerateWithoutASharedAppServer`.
- codex.R112: Setting Cuejack up is the owner's consent to Cuejack's hooks. So an
  install of `integrate codex`, alone or in a setup, records the trust in them as its last step, after the skill and directly before it reports, in one session with a
  stdio app-server of its own (15 s in all; never the shared one, no login needed). Nothing else reads or edits trust.
  - `hooks/list` gives each hook's key, hash and trust; `config/batchWrite` saves that hash, one edit
    `hooks.state."<key>".trusted_hash` for each hook that is not trusted; a second list must show each as trusted.
    Cuejack computes no hash. One edit for the whole table would rewrite the others' entries.
  - Ours is a hook of the user's layer, from this home's config.toml, with the event, matcher, timeout and handler of the
    block. The list leaves out an `mcp_tool`'s `input`, so config.toml must hold exactly the block, and be the same
    file with the same bytes, before and after each list. (A writer that changes and restores it in between is accepted.) A list
    with errors, a hook of ours in another form, or an untrusted one that looks like ours: nothing is trusted.
  - The output names the events that Codex lists as trusted. Codex asks nothing about an event that it does not know.
  - A hook that the owner turned off stays off. Nothing is written when all are trusted; a written trust counts as `changed`,
    which can be false when Codex wrote and died before it answered: the next run says trusted.
  - `integrate codex` names what it is about to record on stderr before it writes, the guide in "What it changes" (menubar.R274).
  - An older Codex, no answer, a refused write or no `codex` on PATH does not fail the install: its output
    says that the trust could not be recorded, and why, and what to do if Codex asks (cli.R61): what Codex trusts is then not known.
    `--dry-run` starts no app-server for this and says that the install also asks for the trust where it is missing.
  - Codex writes the file as when the owner presses Trust: CRLF becomes LF, an inline `state` becomes tables, the mode 0600.
  - A removal leaves the entries and says so. They allow nothing by themselves: Codex trusts a hook only when its definition has the
    hash of the entry at its place, else it asks. An update that adds a group moves an owner's group behind it, so Codex asks
    about that hook, and once more after a removal: a question, never a grant.
  Tests: `TestInstallTrustsExactlyTheHooksOfTheBlock`, `TestTrustIsLeftToTheOwner`, `TestTrustNamesOnlyWhatCodexLists`,
  `TestTrustIsBoundedInTime`, `TestIntegrateRecordsTheTrustOnce`, `TestAFailedSkillRecordsNoTrust`, `TestFirstStartRunsTheRealSteps` (the login shell's PATH).
- codex.R22: The content path. At a turn start (UserPromptSubmit) and at the
  end of a turn's model output (Stop), the hook asks Cuejack's MCP server for
  the bound thread's pending notices (mcp.R51). One digest, the one a push
  would carry, is handed and recorded as delivered in the same transaction
  (task.R46). Stop returns `block` with it, and Codex goes on with the turn.
  UserPromptSubmit gives it as additional context. Nothing pending gives an
  empty answer, and the turn ends as it would. The call is the handoff, as an
  acknowledged pull: nothing confirms it later, and a digest Codex drops after
  the answer (its hook timeout, a crash) is lost for push. The whole call,
  from its entry through binding and the handoff, is bounded by 5 s, under
  the 10 s hook timeout (mcp.R51). The hooks run on threads on the
  shared app-server too: a turn's end there takes the notices that would wait
  for idle. A notice that an open push digest carries is never handed.
  Steer and interrupt messages stay with the push path. Tests:
  `TestHookToolHandsTheDigestOnce`, `TestHandDigestHandsOnceAndNeverAPushedNotice`.
- codex.R23: `integrate status --client codex` shows the installed hook
  events and that `/hooks` in the Codex CLI shows each hook's trust. Installation proves no call. A registered
  thread's `hookAt` is its last content-hook call, also with no notices;
  it proves neither notice handoff nor model consumption. No timestamp
  means no recorded call. Tests:
  `TestIntegrateCodex`, `TestIntegrateStatusShowsTheLatestObservation`.
- codex.R26: `pushDelivery` keeps its string field and reports only the
  live direct-control probe. Its absence after a successful probe proves
  no notice delivery. Fallback advice describes possible content hooks
  and queued wakes; their health is unverified by that probe. Unknown
  CODEX_HOME is unverified, never a claim of total automatic failure.
  `integrate status` keeps the live direct-control `status`, `hookAt` and
  all other existing fields. Additive `dispatcherStatus` keeps the last
  stored dispatcher observation as display data, omitted when absent.
  It may predate the live probe; `updatedAt` is no status-specific time.
  Text labels each route and says when evidence is absent. A queue add
  proves acceptance only; a repeat suppressed after either an accepted
  or unknown add reports a recorded attempt, without claiming acceptance.
  A current queue read proves the wake still waits. None proves content
  handoff or model consumption. The `notices` tool remains an explicit
  read path. Tests: `TestProbeNamesWhyPushCannotReach`,
  `TestCodexRegistersDeliveryAddress`,
  `TestIntegrateStatusShowsTheLatestObservation`,
  `TestDoorbellUnknownAndRefusedAdds`,
  `TestDispatcherRingsOnlyOutsideTheSharedServer`.
- codex.R27: Inside the managed block, each table is sorted by its header
  path. One at a Cuejack path (codex.R6) is Cuejack's and judged as the
  block's text; any other table (Codex's `[hooks.state...]` trust state,
  `[tui]`, another server) is someone else's, anywhere in the block, and
  is not judged. Codex 0.163.0 writes its trust state after the last hooks
  table and its own new tables before a trailing end marker (probe
  `trust_placement`, `block_last`); Codex 0.177.1 writes the trust state
  among Cuejack's tables, before the first hook group. A current block is left
  as it is. An update writes the new block where the old one began and keeps
  the others' bytes right after it; `--remove` takes only Cuejack's tables and
  the two marker lines, and keeps a line break before the text it keeps when
  the line before the block has no newline. A marker is a whole comment line
  outside any value (marker text in a multi-line string is the owner's data).
  A begin marker inside a table, or an end marker inside one of Cuejack's
  tables, is refused with nothing changed. Known limit: the scanner does not
  validate the others' tables; one that is invalid TOML (a duplicate key, say,
  which Codex's own writer does not produce) is kept as it is, and Codex
  reports the file. Tests: `TestTablesCodexWritesInTheBlockAreKept`,
  `TestOthersTablesInTheBlockAreKept`, `TestMarkersAreCommentLines`,
  `TestRemoveKeepsALineBeforeOthersTables`.

- codex.R104: The PostToolUse hook (decision "2026-11-18 — Codex: the
  shared app-server daemon is a side path"). Codex calls
  it after each tool call of a turn, synchronously, over the session's
  running MCP connection: an `mcp_tool` handler starts no process. It
  reports state (mcp.R111): the turn runs, and its latest tool
  is the step (`report.Tool`; the observation's `Step` and the activity's
  one step line, label `tool`), cleared by a new turn or an idle state. It
  hands no notice and no steer: Codex gives no receipt that a model
  applied a hook's additional context, so content there cannot be settled. It gives at most a payload-free pointer to
  the notices pull (mcp.R115). Its group's 3 s timeout bounds how long a daemon
  that does not answer holds a tool call; a late or lost call loses only a
  step update and a pointer. Tests: `TestPostToolUseGivesTheStep`,
  `TestHookToolHandsTheDigestOnce`, `TestHookToolPointsAfterAToolCall`,
  `TestTheBlockHoldsTheHooksAndNoTrust`.
- codex.R62: Hooks use HandDigest's ledger selection (task.R152) and
  atomic handoff. Tests: `TestExecutorTellGoesOnEveryRoute`,
  `TestHandDigestHeldBySettings`.

## Code map

- `internal/harness/codex/doorbell.go`: the doorbell, its queue list and
  per-notice record, the stdio app-server client.
- `internal/harness/codex/hooktrust.go`: Codex's trust in the hooks (R112).
- `internal/harness/codex/config.go`: the hook groups and the others' tables
  in the block (with the managed block, codex-config.md).
- The hook tool is `internal/mcp/hook.go` (mcp-hooks.md); the ledger's handoff
  is `HandDigest` (task-delivery.md).
- The service's withdrawals are `withdraw` and `withdrawIfSettled`
  (`internal/service/hooks.go`); notice ack and local report acceptance call
  the second, also reports consumed by delegation.
