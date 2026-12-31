# Codex plugin: names, places and gaps of roster threads

## Purpose

What the roster says about a Codex thread besides its state: its name, where
it was made and where it runs now, and its last reply; and which homes have no
shared app-server, with the typed reason (a gap) that an entry or a feature is
not there. Part of the codex module; the thread's load and state are in
codex-roster.md, the module's purpose and code map in codex.md.

## Rules

- codex.R39: The name of a thread with a live load comes from the shared
  app-server's `thread/read` when one answers (codex.R9), else from
  Cuejack's private app-server of the thread's CODEX_HOME (codex.R58):
  in the background, at most once per 10 minutes
  per thread, `name` (auto) else `preview`. Until a read ends nothing is
  recorded. Nothing waits: one read runs at a time, and a thread whose
  read finds the slot taken is skipped, not queued; its next observation
  tries again. A read needs a guard (`Target.Current`, harness.R16): the
  open that holds the session under the roster snapshot's waiter and
  incarnation. It fails closed: no guard (the open closed after the
  snapshot, a daemon restart before any relay returns, a reopen replaced
  the registration) starts no read, and a guard that no longer holds when
  the read would start drops it before any app-server starts. The cache holds at most 256 threads in any burst (at most one
  entry reads, so one that does not always makes room). A thread without a
  live load is never read this way. Tests:
  `TestNamesWithoutASharedAppServer`,
  `TestTheNameGuardNeedsTheSnapshotsOpen`.
- codex.R102: Where a thread was made (`MadeIn`, harness.R90): its stored
  `originator`, read with the name. `Codex Desktop` is the desktop surface;
  `codex-tui` and any other value are the CLI, with the raw value kept so a
  wrong mapping shows; no originator (a thread from before Codex recorded
  it) records nothing. The request's `thread/read` on the shared app-server
  gives it; without one, the name's private read of codex.R39 does, with
  its guard and bounds: no load and no extra process, and it works while
  another app-server holds the thread. Tests:
  `TestMadeInFromTheStoredOriginator`.
- codex.R106: The last reply (A22, status.R50): an idle thread on the shared
  app-server gives the newest `agentMessage` of its newest turn, which the
  `thread/turns/list` of its observation already carries, with the turn's
  id (two turns can end in one second); no further call. While
  it works it keeps the one that a status read saw last (status.R50); a turn that
  started and ended with no status read between is not seen. A thread in its own process gives only that a turn
  ended, from its Stop hook: the hook's entry gives us no answer text. Test: `TestObserveReply`.
- codex.R103: Where a Codex thread runs now (the TUI or the Codex app) has
  no evidence: its originator says where it was made, and a thread moves
  between the two. So Codex text names no place: the conversation's queue
  note and after-interrupt detail (codex.R59) say "where it runs", and a
  prompt that no device may answer says `harness.WhereItRuns`
  (harness.R91). Tests: `TestConversationOfAnEmbeddedThread`,
  `TestApprovalPrompts`.
- codex.R46: A CODEX_HOME without a shared app-server (no control socket)
  is no gap in the roster only when its managed entry is current for the
  daemon that reads it. One function, `Judge`, decides "current" for the
  roster, `integrate status` and the setup read: the entry this daemon
  writes (its binary and state directory, harness.R8), with pre-approval
  on or off (the owner's choice) and the token hook group wanted, not wanted
  or either. `integrate status` and the setup read pass the token hook group's
  exact form by the version rule of codex.R89 (the codex on PATH, read
  once per run). The roster passes either: its question is whether the entry
  is one this daemon's integrate writes, so it reads no Codex version and
  starts no process. The token hook's fit to the installed Codex is reported
  by `integrate status`, not judged by the roster. Then the MCP child reports to this
  daemon, every hook handler is the current one, and each thread shows
  through its load (R36). A path that names the same binary (a link to
  it, or its target) is current (codex.R4); another binary is not.
  `Enumerate` then lists nothing and returns no error, so the home is not
  in `notCovered` (status, agent list, menu bar, RC). Not listed then: a
  Codex session there that has made no hook or Cuejack tool call yet, or
  that started before its entry was current. Every other home stays a gap
  (R93). Tests: `TestEnumerateWithoutASharedAppServer`,
  `TestCodexHomeWithHooksIsNotAGap`,
  `TestTheRosterJudgesAnIntegratedHomeAsIntegrateStatusDoes`,
  `TestTheRosterJudgmentStartsNoProcess`.
- codex.R93: A gap is a `*Gap` with the typed reasons that hold and only
  those: `noAppServer` with one of `noEntry`, `entryNotCurrent` (with the
  parts that differ), `foreignEntry`, `configUnreadable` or
  `daemonUnknown`; or `appServerUnreachable` alone (a control socket whose
  app-server does not answer, also with a current entry). Its text names
  each reason in plain words, as `integrate status` names the entry, and
  advises `cuejack integrate codex` only for `noEntry` and
  `entryNotCurrent`, saying what is listed after it (each session that
  starts there afterwards, from its first hook or Cuejack tool call). For
  `foreignEntry` it says to remove that server first. For `noAppServer` it
  says that Codex then runs each session in its own process and that the
  owner can start a shared one (`codex app-server daemon start`). The
  text, with its quoted error, is bounded where it is shown: the roster
  fits each line by its encoded size (status.R16). A partial listing
  says how many loaded threads were not read. `Short` is the reason for a
  list (harness.R56): the entry's reason, or "the shared Codex app-server
  did not answer". Tests: `TestEnumerateWithoutASharedAppServer`,
  `TestCodexHomeWithHooksIsNotAGap`.

## Code map

- `internal/harness/codex/names.go`: names without a shared app-server.
- `internal/harness/codex/current.go`: `Judge`, `Expect` and the typed
  `Gap` (R46, R93).
