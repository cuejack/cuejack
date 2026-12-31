# Claude Code plugin: registration and headless pacing

## Purpose

How the Mod's delivery runner registers and recovers, which failure hints
it shows, and how a headless session paces its polls. Part of the Claude
Code plugin module; its purpose, other rules and code map are in
claude-code.md.

## Rules

- claude.R4: At load the Mod registers its waiter (one random id per load) for
  the session; after `/clear` it registers the new id. `session.end` releases
  the ending id only on an ordinary end (claude.R78). Each poll waits at most 20 s, below the 30 s fetch limit
  (a headless session: 0 s, claude.R98). A
  `not_found` poll registers again; a `conflict` (a newer load) makes the
  load yield (claude.R51). After three failed calls it shows the failure class and fixed hint
  (R50) under the prompt and retries with backoff of up to 30 s; a held
  delivery shows its reason. Every session but an executor's (claude.R2)
  delivers, interactive or host-driven (the SDK, stream-json): such a host
  runs a submitted turn at idle. A one-shot `-p` run cannot be told apart
  (the same `isInteractive` false) and may exit before a submitted digest
  is shown; its claims then follow the unknown and recovery rules of R5.
- claude.R49: One delivery runner starts per Mod load after the host establishes
  the start/resume identity. Its required path is identity, registration and
  poll; optional UI setup and history rebuild never delay it. Environment and
  identity failures use the same bounded backoff as fetch failures. Optional
  history rebuild is scheduled once per captured session id and epoch, after
  registration and off the required path. Re-registration in the same epoch
  does not schedule another; an end followed by a same-id resume does. History
  is installed only for that captured session and epoch, never over a newer turn.
  Tests: plugin tests `registration recovery`.
- claude.R50: After three failures the status shows a fixed class sentence.
  Host refusal hints are fixed text selected by recognized host templates: a
  login line; a policy-check line naming the login and the network when the
  host could not verify or load its policy (no verdict, often a revoked login);
  a policy line when a policy disables the request; and a fixed fallback for
  every other error. Host free text is
  never forwarded. A timeout (no complete answer in time, ETIMEDOUT) uses a
  fixed daemon-slow sentence, since the daemon runs but answers late; other
  transport errors (a missing or refused socket) use a fixed
  daemon-not-reachable sentence.
  Daemon HTTP refusals show the status; a reason is shown only from an explicit
  map of the daemon's stable codes or exact owned texts. Unknown reason text,
  malformed bodies, and arbitrary error values never enter diagnostics. No
  blacklist or free-text scrubber is used. The latest failure replaces the
  previous one; a successful poll clears it. Retry does not trigger a model
  turn or use another transport to bypass a host refusal. Tests: plugin tests
  `registration recovery` and `registration diagnostic values` (one test per
  transport class), including single-quoted, escaped-quote and lowercase-assignment values on both paths.
- claude.R51: A same-id resume after session.end registers a new incarnation
  with the load's waiter; /clear registers the new identity. Duplicate start
  events do not add a runner. A start or poll overtaken by session.end has no
  effect in a resumed session, including one with the same id. A load
  yields on a conflict (HTTP 409) from any request of its waiter: a
  registration or reclaim, any poll (the main poll, a delivery's re-read,
  an idle, preview or safe-point heartbeat, a settlement's read), claim
  offers, an ack, an unknown report, an input or stop outcome, a control,
  a usage or an activity report. One request helper sends them all, each
  with a monotonic dispatch sequence and the generation of the successful
  registration current as it is sent, and is the one place that reads a
  conflict. A conflict counts only for a request sent while this load
  holds, held or may hold the request's session id in its epoch: its
  newest registration that succeeded or got no answer (a connection
  closed or timed out: it may have committed) names them. One sent before the load registered
  that session (an early activity or usage report, a continued
  session's settling) has no registration to be superseded, so its
  conflict is a plain failed answer and the load registers next as
  usual, the newest load winning (else a second load of a running session
  yields at its first activity report and never registers). It counts only
  while the session id and epoch the request was made under are current and
  the registration it was sent under is still the current one (a reclaim keeps
  the id and epoch, and a reclaim still pending at dispatch is not yet
  current); then it sets the yield, which keeps the greatest conflict sequence
  of its session id and epoch and never moves it back. Any other conflict is a
  plain failed answer: one that arrives after the session ended changes
  nothing, so a same-id resume registers as usual. A clearing answer (a served
  or not-found poll, a registration) ends the yield only if it was sent after
  the conflict that set it. Callers only pass the conflict up (`superseded`)
  and stop. A release stays outside the helper: a stale release changes
  nothing in the daemon. The yielded load keeps its claims, registers and
  offers nothing for that session id in that epoch, and polls again only every
  5 s. The daemon's waiter fence decides the next step, with no other signal:
  a conflict while the newer load's waiter holds the session (that poll
  records nothing, so the two loads never alternate), not found once that
  waiter was released (the newer load ended: the load registers its own waiter
  again), or a served poll (this waiter still holds it: delivery goes on).
  Only the first registration of a session id in an epoch replaces any waiter.
  Every later one of that id and epoch while the load holds, held or may hold
  it is a reclaim (`reclaim: true`, task.R253): after a not-found poll (an
  earlier read), for a changed cwd or transcript (a newer load may have
  registered since the last poll), and after a registration without an answer
  (it may have committed, so a newer load that registered meanwhile must not
  be replaced). The daemon registers a reclaim only while the session's waiter
  is this load's, released or none, and else answers a conflict and the load
  stays yielded. Accepted cost: a first registration without an answer that
  did not commit, while an older load still holds the session, leaves the
  newer load yielded until the older one ends. Later start events of the same
  session id without a session end do not make a yielded load register; a
  session end and a new start (same id or /clear) do. A not-found poll
  registers again, including after daemon recovery. A newer load that ends
  without a release (its end not ordinary, claude.R78) keeps the yielded load
  waiting until a release. Tests: plugin tests `registration recovery` ("a
  load that yielded registers again once the newer load released the session,
  and reports usage again", "a yielded load never takes the session from a
  live newer load, even after another start event", "a not-found poll is an
  earlier read: a load that registered after it keeps the session", "a
  conflict at a delivery re-read yields: a changed cwd does not register over
  the newer load", "a conflict of an ended epoch changes nothing: the same id
  resumed registers as usual", "a conflict at the claim offers yields: a
  changed cwd does not register over the newer load", "a usage report conflict
  yields: a served poll sent before it does not register over the newer load",
  "an activity report conflict yields: …", "a late older conflict keeps the
  newer one: a served poll sent between them does not register over the newer
  load", "a conflict of a request sent before the load registered the session
  does not yield: the load registers and takes the session", "a registration
  whose answer was lost: a newer load that registered meanwhile keeps the
  session", "a registration again for a changed cwd does not replace a newer
  load that registered since the last poll"), `role binding` ("a stale parent
  waiter yields at the conflict: …").

- claude.R98: A headless session (`session.start` `isInteractive` false:
  `claude -p`, stream-json, the SDK) never holds a poll: each poll waits
  0 s, and a loop with no notices sleeps 1 s (an input that waits, 0.5 s).
  Claude Code 2.1.322 ends such a process only after every `$.http.fetch`
  in flight returns, and `session.end` fires after that, so a 20 s poll
  held each `-p` exit up to 20 s; a pending `$.clock.sleep` holds nothing,
  and the terminal UI's `/exit` waits for neither. The fetch takes no abort
  signal. An interactive session keeps the long poll. Tests: plugin tests
  `headless sessions` ("a headless session never holds a poll; …",
  "an interactive session keeps the long poll").
- claude.R99: Pacing changes no delivery or end: a headless session's last
  notice is submitted at idle and acked once on the proof of claude.R72,
  no fetch is in flight when the session ends, and an ordinary end
  releases the load's waiter (claude.R78). Test: plugin test "a
  headless session ends with no fetch in flight, …".

## Code map

- `integrations/claude-code/plugin/hooks/register.js`: the Mod (JavaScript Claude Code runs; not Go).
- `integrations/claude-code/plugin/hooks/logic.js`: its pure parts; `tests/mod.test.ts` and `tests/registration.test.ts` run under `claude plugin test` in `make check` (`scripts/plugin-test.sh`).
