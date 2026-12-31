# Claude Code: turn controls

## Purpose

How the Mod acts on a running main turn of its session: a peer's steer or
interrupt message, the owner's input and the owner's stop, and when a row
may be appended into the turn at all. Part of the claude module
(claude-code.md); the notice previews it also appends are claude.R5.

## Rules

- claude.R14: A poll's `control` (messages.R14) is one steer or interrupt
  message bound to a turn id. The Mod acts only while that turn is the main
  loop's running turn of the polled session, checked synchronously (no
  session end, the registered id, the running turn id) on entry and again
  right before each action. A steer waits for a safe point (claude.R32),
  appends the digest text, claimed like a submitted digest, and acknowledges
  it only if the turn and session are still bound after the append;
  otherwise, or when the append fails or a plugin above refuses it (`{ deny
  }`), it reports `stale` (the claim keeps a queued delivery from showing it
  twice). An interrupt reports `sending` to `POST /v1/waiters/delivery`,
  calls `$.turn.abort` only when the daemon answers `recorded`, then reports
  `ended`, or `stale` when the abort is refused (claude.R127). An abort
  with an unknown outcome is not reported: the message stays `sending`
  (messages.R14), and after 2 s the next poll hands it over again for the
  same turn, which the Mod aborts again or, once it no longer runs,
  reports `stale`. A load that saw no main turn start or end yet (a reload
  between two tries) does not know which turn runs: it aborts the turn of
  an interrupt already `sending` all the same, since Claude Code refuses
  an id that is not the running turn's. A first try and a steer still need
  a turn that this load saw start. Any other turn, or a turn that ends
  before a safe point, is `stale`, so the daemon queues the message. An
  `ended` interrupt shows alone at idle like a digest. Reports carry the
  load's waiter; a conflict stops the loop. Plugin tests "delivery modes"
  (`claude plugin test`).

- claude.R130: Files of an owner input (harness.R116) go by their paths in the
  text, pictures too: the Mod's `$.prompt.submit` takes text only (Claude
  Code 2.1.357). Test: `TestPulledInputShowsItsFiles`.
- claude.R24: Legacy and queue owner input (inputs.md; selected controls
  are R55-R57). The Mod polls with `inputs: true`. A poll's queued `input`
  goes before any notice, and only at idle (no turn and no
  compaction runs, so no permission dialog or question waits) for the
  registered session. While a turn runs it waits without blocking the loop:
  the poll's controls, previews and reports go on (claude.R5, R14), the
  loop looks again every 0.5 s, and a digest that reached idle gives way to
  it. At idle the Mod reports `sending` to `POST /v1/waiters/input` and
  submits only when the daemon recorded it; a claimed input whose turn
  started meanwhile is kept and submitted at the next idle (a reload loses
  it: it stays `unknown`). The submit, in the same continuation as its last
  identity and idle check, is `$.prompt.submit({ text, asUser: true })`: the
  model reads the text as the user's words, the transcript names the
  plugin, and the text's first line names the device (inputs.R6). A result
  is `delivered`; a `drop` is `refused` with its text (after a person's Stop: claude.R142); a session that ended
  or changed before the submit is `refused`; a submit that throws stays
  `unknown` and is never submitted again. After a reload the Mod knows no
  running turn until the next turn event, so a submit can meet a running
  turn: Claude Code holds a plugin's prompt until idle (it answers no
  dialog), and `delivered` then means taken into its queue. `asUser` needs
  Claude Code 2.1.290 or later; an earlier one is not checked. Plugin tests
  "owner inputs", "delivery modes" (an owner input waiting for idle keeps a
  peer interrupt working).
- claude.R28: Owner stop (inputs.R8). The Mod polls with `stops: true`.
  Every poll handles a `stop` in its answer before its caller goes on (the
  main wait, the heartbeats of a preview, a steer or an idle wait, the
  re-reads before a preview or a delivery), so it goes before an input or a
  notice and never waits for idle or a compaction. The Mod acts only while
  the stop's turn is the main loop's running turn of the registered
  session, with claude.R14's synchronous checks (the load's epoch, the
  registered id, no session end, the ring's turn id and the running set) on
  entry and right before the abort; otherwise it reports `refused` "The
  turn moved on.". After a load the rebuilt ring has no turn id
  (claude.R13) and no turn was seen start, so a stop is refused ("not known
  yet") until a main-loop turn starts. It reports `sending` to `POST
  /v1/waiters/stop`, calls `$.turn.abort({ turnId })` only when the daemon
  answers `recorded`, then reports `ended`. A refused abort
  (claude.R127) is `refused`; an unknown one is not reported, so the stop
  stays `unknown` and is never tried again. Only the model turn ends: a running
  Bash command can continue, and the page says so. Plugin tests "owner
  stops", "notice previews" (a stop at a heartbeat or a re-read).

- claude.R32: Append safe point. The Mod appends into a running main turn (a
  claude.R5 preview, a claude.R14 steer) only at a safe point of that turn:
  it runs alone (no compaction other than precompute beside it); a local
  tool of the turn runs (from its `tool.call` hook's start to the end of its
  `next`); and no model request of the turn streams (its `turn.step` stream
  is closed; a tool can start while the response that asked for it still
  streams). An append while a server tool (advisor, web search, web fetch,
  code execution) streams splits one assistant message in the transcript,
  and the API then refuses every later request of the session. Each tool or
  step mark names its main turn and the session (the load's epoch); a tool
  that starts with no known main turn, a subagent's tool or step, and a mark
  of another turn or session do not count. A turn's end clears its marks, a
  session end (/clear, resume, a switch) clears all of them at once, and a
  hook's own end removes only its own mark. A Mod loaded during a tool sees
  no safe point until the next tool. The check is synchronous, right before
  `$.session.append`. A preview waits for a safe point after its window;
  one lost during the re-read waits for the next round, and a turn without
  one previews nothing (idle delivers, as the preview says). An explicit
  control in a heartbeat of that wait ends it at once and goes to its own
  route (claude.R14, messages.R14); the notices stay unseen. A steer waits
  for a safe point of its turn while the turn is bound, with the preview's
  heartbeat; a tool that ends or a compaction that begins during its claim
  reads undoes its fresh claims and sends it back to wait, and a turn that
  ends first makes it `stale` (queue, messages.R13). Plugin tests "notice
  previews" (streaming, no tool, a tool outside a turn, /clear with an old
  tool or stream, a turn's end, parallel tools, subagents, a lost re-read,
  a peer interrupt during the wait, idle delivery without a safe point),
  "delivery modes" (a steer waits for a local tool of its turn, again after
  a tool ends or a compaction begins during its claim reads; one whose turn
  ends first is stale).
- claude.R83: A steer row that `session.append` does not keep is
  logged in the debug log as `a plugin refused it` (a `deny`; its text
  is that plugin's own) or as the failure's class (`failureStatus`),
  never the deny text or the error's message. Test: `a refused steer is
  not acknowledged and waits as queue` (mod.test.ts).
- claude.R84: Every debug-log line of the Mod that reports a failure
  carries `failureStatus`: the daemon's refusal by its HTTP status and a
  known reason, or the class of a Claude Code failure; never an error's
  message, which can quote a request or a peer's answer. Test: `a
  refused report is logged and sent again with the status only`
  (mod.test.ts).
- claude.R127: One helper, `abortTurn`, ends a turn for a peer interrupt
  (R14), an owner stop (R28) and stop-and-send (R57). It answers `ended`,
  `refused` or `unknown`, and only it reads Claude Code's text. `refused` is
  the rejection for a turn that is not the running one ("is not the running
  turn", "no turn is running": in Claude Code 2.1.355 the plugin types only
  promise that it names both ids, and give no code). Any other failure, a
  plugin's `{ deny }` included, says nothing about the turn: `unknown`,
  logged with claude.R84's status. Plugin tests "delivery modes" (an
  interrupt or an owner interrupt that Claude Code refuses for its turn id;
  an unknown abort outcome: tried again, stale once its turn ended, an owner
  interrupt never sent), "owner stops".
- claude.R111: The Mod records each notice its preview append (claude.R5)
  carried, by notice id with the session id and the time, when the append
  returned without a deny (also after a lost answer: the row may be kept,
  and the note is conditional). It records only for the session epoch
  that appended, checked after the last await: a reply that returns after
  the session ended, even when the same id resumed, records nothing. It
  keeps the newest 100 in memory and clears them at session end; a reload
  forgets them. Every poll of the session gives its records as
  `previewed` (left out when empty); the daemon names them in the digest
  inside its fit (originator.R26), so the idle and the steer digest carry
  the same note, and the Mod submits the text as it comes. The digest is
  still delivered and acknowledged as before (claude.R5). Codex has no
  preview. Tests: plugin tests "notice previews" (a later digest names the
  notices an early preview carried; a refused preview row is not named; a
  late append reply records no mark after same-id end and resume; a
  record is cleared at same-id end and resume; the record is bounded).

## Code map

`integrations/claude-code/plugin/hooks/register.js`: `control`, `stop`,
`input`, `abortTurn`, `safePoint`, `safeIn`, `preview`'s record of what it carried, and
the `turn.step` and `tool.call` hooks; `hooks/logic.js`: `notePreviewed`, `previewMarks`;
`tests/mod.test.ts` runs under `claude plugin test` in `make check`.

## Owner timing controls

- claude.R55: The Mod reports `timedInputs: true` and polls with it. Its
  live capability is queue, steer and interrupt; older or silent Mods
  advertise queue only. `statusOnly` keeps the capability when it trims a
  report. Test: `TestOwnerInputTimingsNeedTheCurrentMod`.
- claude.R56: Now appends the owner's marker and user-role text through
  the supported `session.append` API, at a safe point of the named main
  turn. It claims first and checks session, epoch, turn and safe point
  again after the claim. It reports delivered or a proven deny; a throw
  remains unknown. It sends no notice and acknowledges no peer digest.
- claude.R57: Stop-and-send claims one input, aborts the named running
  main turn, then retains that claimed input until quiet and submits it
  once with `asUser: true`. A different running turn, also one that the
  abort is refused for (claude.R127), is refused; an abort with an unknown
  outcome leaves the input unknown, and it is never sent. A reload
  after the claim leaves it unknown. Claimed inputs are kept separately,
  so a retained queue prompt does not block a later control or get lost
  behind Stop and send. Every poll dispatches timed controls before returning,
  including preview, peer-steer and idle-wait heartbeats and re-reads. After
  an input acts it re-reads pending work; a peer notice is not consumed by
  that action. The poll captures the session epoch before its request and
  checks it before dispatch, so an old answer cannot target a resumed
  same-id session. Idle timings all use the existing user submit. Plugin
  tests: timed owner input and timed owner stop; notice previews cover all
  three nested waits, preserved peer work and a lost abort answer.
