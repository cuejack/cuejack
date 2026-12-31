# Claude Code: role binding

## Purpose

Keep a Claude Code orchestration with its conversation when Claude Code
continues it in a new session id (`←` agent view, `/bg`). The Go plugin
finds the parent of a new session by a reverse lookup of the parent's
marker; the Mod uses the role the daemon answers, stops a continued
parent from taking notices, and treats a continuation as no end. Part of the
claude module (claude-code.md); the ledger is in task-roles.md, the service in
service-roles.md.

## Rules

- claude.R74: The Go reader (`lastRow`) and the Mod's `continuedOf`
  classify a transcript end the same way, from its last 256 KiB, by one
  table that both tests read (`tests/fixtures/end-cases.js`): rows of
  another session (a sessionId that is not this session's) are skipped,
  metadata rows are neutral, a last user or assistant row is ordinary,
  and a last continued-in row is continued only when it names this
  session and a valid successor (a plain session id other than its own);
  any other continued-in row (no, empty or null sessionId, an invalid,
  missing or non-string successor) is unknown, as is a tail with no own
  conversation row. Go reads a row's kind and identity from its raw
  fields first, so a payload of the wrong type never makes a known row
  neutral; a sessionId is foreign when it is any truthy value other than
  this session's id, as in JavaScript. Tests: `TestEndClassificationTable`, `TestClaudeContinuedFrom`;
  plugin test "the end classification table matches the Go reader".
- claude.R75: The plugin implements `harness.Continuations`.
  `ContinuedFrom` reads the child's project directory: the directory of
  its transcript when known, else the one Claude Code names from its cwd
  (every character other than a letter or digit becomes "-"); the Mod's
  first registration can come before the SessionStart hooks give the
  path. The directory is checked before it is read: one directory below
  the installed config's projects folder, no symlink (`projectDir`, also
  used by `openTranscript`); one with more than 10000 entries is not
  looked through (no link). It takes the 32 most recently changed transcripts with a plain
  session id, changed in the last 10 minutes, and opens each through
  `openTranscript` under the installed config directory (regular file, no
  symlink). A transcript is the parent when its end classifies as
  continued naming the child (R74; rows the parent writes after `/bg`, as
  cost-state, last-prompt and file-history-snapshot, are neutral). The
  match must be unique; none, two or an unknown config directory is no
  parent. No retry: in the probe the parent's marker was written 1.2-4 s
  before the successor registered. No core package parses
  Claude rows. Tests: `TestClaudeContinuedFrom`,
  `TestClaudeContinuedFromConfinement`, `TestClaudeContinuedFromProjectDirectory`.
- claude.R76: The Mod registers once with its session key, its cwd and
  its transcript path when known; the answer names the role, and every
  later request of the load names it. A session that serves another role
  asks for no claim offers. After a `←` the parent keeps polling; one
  continuation gate (`continuedHere`) reads the session's tail as the last
  await before each delivery and control action (digest submit, owner
  input, preview, steer or interrupt, offer) and in the poll loop. When
  the tail says the conversation continued, the action does not write: it
  gives back what it claimed (a digest's claims, a claimed input is
  refused, a control is stale), and the load settles once: held owner
  inputs are refused, a read-only poll lists its claimed notices, claims
  the transcript proves shown are acknowledged, an unproven assigned
  notice is reported unknown (peer.R5), and other claims are dropped, so
  their notices stay pending for the role. It takes no notice and
  releases nothing. A later user row in the parent lifts this; a
  `conflict` stops the load for good. Plugin tests: "role binding"
  (agent-view fork, marker after the first registration, wrong link,
  chain, agent-view parent, stale parent waiter, marker at an owner input,
  a digest or a preview).
- claude.R77: The binder checks the liveness of the waiter that serves the
  session and binds the call to the session key; the permission prompt
  hook names its session key in `Open` and the role it answers in `Wait`
  and `Close`; the daemon resolves both (service.R123). The Mod's view,
  reads, presses and delivery requests name the role its registration
  answered. A session that continued in another one is refused: its tool
  calls and prompts fail with the pointer to the session that serves the
  role, and its Mod, refused at registration (`permission_denied`
  starting with the shared refusal text), shows that it continued in
  another session and stops. Tests: `TestBindingBindsTheSession`,
  `TestPromptHookPrintsTheChoice`, `TestContinuedRefusalMatchesTheMod`;
  plugin test "a resumed retired session is refused and stops".
- claude.R78: A continuation is not an end, and an end that cannot be
  classified releases nothing. The Go plugin and the Mod classify an
  ending transcript the same way: ordinary (its last own conversation row
  in the bounded tail is a user or assistant row), continued (a
  continued-in row), or unknown (no own conversation row, a malformed
  marker, a missing or unreadable transcript, an unknown path). At
  `session.end` the Mod releases its waiter only on ordinary; continued
  settles claims as in R76. The daemon's observation takes a gone process
  as end evidence only on ordinary. The role's pending records wait for
  the continuing session or the waiter's expiry. Tests:
  `TestClaudeOnlyOrdinaryEndIsEndEvidence`,
  `TestEndClassificationTable`,
  `TestEndEvidenceReleasesOnlyTheObservedRegistration`,
  `TestProcessGoneIsTheSightedProcessAlone`; plugin tests "session end
  after …", "a session end with …", "a session end whose transcript
  cannot be read", and "a session end without an ordinary transcript
  releases nothing" (a path outside the projects folder, a
  symlinked project, an end held across a same-id resume, an end before
  or overtaking the first turn).
- claude.R114: Removed before merge (2026-11-18). It ended a session that "never started" from its missing
  transcript, in Go and in the Mod; four timing and path cases ended
  live or turned sessions. A session that ran no turn now ends when its
  sighted process is gone (claude.R116, roster.R56); the Mod's end
  handling is claude.R78's.

## Code map

- `internal/harness/claude/continuation.go`: `ContinuedFrom`, `lastRow`
  (the bounded tail classification) and `classifyEnd` for the observation.
- `internal/harness/claude/bind.go`, `prompthook.go`: the binder and the
  prompt hook as identity entries.
- `integrations/claude-code/plugin/hooks/register.js` (`roleOf`,
  `continuedHere`, `settleAway`, `endedIn`) and `logic.js`
  (`continuedOf`, `CONTINUED_REFUSAL`);
  `tests/continuation.test.ts`.
