# Agent roster: loads

## Purpose

The daemon's side of a load (harness.R16): the MCP child of a Loader
harness (Codex) is its session's driver. The load shows the session at
launch, before it knows the session, binds to it at its first call, keeps
its waiter live and ends with the child. Part of the roster module; its
purpose, other rules and code map are in roster.md. The relay side is
mcp.R62; the Codex binder's is codex-roster.md.

## Rules

- roster.R33: A load opens when its relay connection starts serving
  (mcp.R62), in daemon memory only, under the relay instance id. Until
  bound, the owner's status shows it as its own row: a session of the
  harness, handle `<harness>-load-<6 hex>` (nothing resolves it), the
  plugin's name and text (Codex: "Codex session" for a new and a resumed one alike, "Codex
  has not told Cuejack which conversation this is, so it cannot receive
  messages yet. Say one word in it, and Cuejack shows its name."; the text is for the status API and CLI,
  surfaces show no tag or text for it), unverifiable without "It may still
  run.", marked `unbound`, placed by the child's cwd (roster.R4), its
  launcher from the host process (roster.R19), last seen when it opened,
  with no action on any surface (menubar.R42). A load whose host process
  listed its own sessions in the same read has no such row: each session
  has its own (`ListsLoad`, codex.R108). It is no roster entry:
  `agents`, `agent list` and every resolution leave it out. `BindLoad`
  registers the session's waiter under the load id in the roster
  transaction (task.R53), with the cwd given, else the child's; a load
  binds one session, another originator is `conflict`. A resumed thread
  keeps its recorded handle and human name when it binds; before that
  first turn its new load keeps the unbound row above. The parent's
  launch argv is no thread identity: `/new` and `/resume` can change the
  thread without changing argv. While the load
  lasts the daemon records a poll every 30 s; a newer registration (a
  resume elsewhere) ends the hold. `ReportLoad` records state in
  daemon-clock order (also across a restart) in the background, a newer
  report replacing one not sent; before the bind or after the end it is
  dropped. A successfully stored report also notifies the plugin's open
  conversation readers (service.R90); a refused report does not.
  `CloseLoad` with release (the child ended, or the link broke
  while it runs) releases the session until it registers again
  (roster.R1); the relay's reconnect binds it again. Without release
  (the daemon stops) the waiter stays and goes silent unless the relay
  returns. A load under a recorded waiter's id (a reconnect, also to a
  restarted daemon) binds that session again (task.R95). The status's
  change mark covers loads. Tests:
  `TestLoadShowsBeforeItsThreadAndBindsAtFirstCall`,
  `TestTheCodexRelayIsTheThreadsLoad`,
  `TestOnlyASessionsChildHoldsALoad`,
  `TestResumedCodexLoadKeepsItsHandleAndHumanName`,
  `TestAResumedCodexLoadIsACodexSession`.
- roster.R35: Every operation on a load goes through the open its relay
  connection owns (`*service.Load`), never the reused instance id.
  `OpenLoad` returns the open; a reopen of the same id ends the older
  open first. An ended or replaced open binds, reports and releases
  nothing. One lock per relay instance id covers `OpenLoad`, `BindLoad`
  and `CloseLoad`, so they run one at a time, also consecutive reopens:
  the latest open takes any registration a predecessor made, a bind
  after its open ended registers nothing, and no registration is left
  without an open. Lock order: the instance lock, then the map lock,
  never the reverse; reports run outside the lock. The open keeps its
  bind's registration (waiter and incarnation, task.R96) and fences its
  polls, reports, push address and release with it in their
  transactions, so a late write of a replaced or ended open changes
  nothing. A close releases only when its open is current. Tests:
  `TestCloseCannotReleaseAReopenedLoad`, `TestAReplacedOpenWritesNothing`,
  `TestConsecutiveReopensTakeTheInflightBind`,
  `TestADelayedPushAddressCannotOverwriteANewerOne`, `TestRegistrationFence`.
  The ordinary Codex tool path keeps this fence when a root bind fails
  (codex.R36; `TestARejectedCodexToolBindKeepsTheNewerAddress`).
- roster.R34: Per host process (the child's parent pid, with its start
  when known: a host's children end with it, so its pid is not reused
  while their loads are open), the
  newest open load is in front. A bound session whose load is older than
  another open load of its host, bound or not, and that is idle is
  `background` in the status: still loaded (Codex keeps a thread loaded
  after `/new`, `/clear`, `/resume` or when the desktop app leaves it,
  until its unload delay), not the one in front. A working or
  waiting session is never background, and another host's loads change
  nothing. Loads of a host that lists its own sessions take no part: it
  serves several windows (codex.R108). Background rows stay in their workspace on every surface,
  tagged "in the background" (menubar.R42), not in the Other section:
  the thread is loaded and reachable, only not in front. Tests:
  `TestOlderLoadOfAHostIsInTheBackground`, `TestPresentationLoadAndBackgroundRows`.

## Code map

`internal/service/loads.go`: the loads, their rows and the background
rule; `internal/service/status.go` (status.md) adds the rows and the flag;
the menu bar presentation tags both kinds of rows (menubar.R42).
