# Remote Control: the app's side of the channel

## Purpose

How the app's channel (CuejackKit `Channel`) sends calls: "not sent"
versus "no answer", the time budgets, the one repeat of a keyed write,
the fast check of a half-open channel and the background grace. Part of
the rc module's native channel; its purpose, other rules and code map
are in rc-channel.md.

## Rules

A send on a half-open channel fails often, and must not be labeled as maybe
recorded when it was never sent. These rules are the kit's; the Mac keeps
rc.R62.

- rc.R78: Not sent versus no answer. A call never written to a channel
  (no route, a failed connect, a closed connection, no channel within
  its wait) is `unsent`, shown "Not sent" with Try again (a decision,
  answer, cancel or prompt answer: "Not sent: <why>", press again); it
  recorded nothing, but an outbox keeps the message's key, as an earlier
  send of it may have been recorded. Only a call written and then not answered
  (its channel ended, its deadline) is `noAnswer`, "may have been
  recorded". Tests: `bothRoutesRefuseIsUnsent`,
  `deadlineAfterTheWriteIsNoAnswer`, `noRoute`, `macWithoutTheChannel`.
- rc.R79: Budgets. A read has 15 s in all and one connect. A write
  (decide, answer, prompt.answer, cancel, input, stop) has 40 s in all,
  of which up to 20 s may go to waiting for a channel before its first
  write, failed connects tried again with backoff meanwhile; the screen
  shows "Sending…" (or "Stopping…") all that time. Tests:
  `writeWaitsForAChannel`, `bothRoutesRefuseIsUnsent`.
- rc.R80: One repeat. A keyed write (agent.input, agent.stop) whose
  channel ended with it open is written once more, with the same key,
  on the next channel within its budget; the Mac's dedupe answers it
  (inputs.R1, R7), never a second execution. Unkeyed calls, including
  the content-fenced writes, are never written again. A second loss is
  `noAnswer`. Tests: `keyedWriteRepeatsOnce`,
  `unkeyedCallIsNotRepeated`, `RelayInteropTests`,
  `ConnectionsModel.failures`, `RelayInteropTests.relayOnly` (a cut
  after the write: one input, deduplicated).
- rc.R81: Fast path. A call without a reply for `replyCheck` (8 s)
  pings once; no pong within `check` (3 s) ends the channel as dead, so
  the next need connects at once with the handshake race over every
  route of the mode, and a keyed write goes on it (rc.R80). A pong keeps
  the channel and the call waits on: a slow Mac is not a dead channel.
  Every wait for a pong (this one, the checks of rc.R362 and rc.R411, the
  regular pings) starts again with each frame from the Mac, up to an end
  (rc.R423).
  The ping waits at most the call's remaining budget; a check cut short
  by the deadline ends only the call (no answer), never the channel.
  This replaces waiting up to 40 s for two missed pongs. Tests:
  `halfOpenChannelIsFoundByTheCall`, `slowMacKeepsTheChannel`,
  `checkNearTheDeadlineKeepsTheBudget`.
- rc.R423: Two limits of a wait for a pong. A pong comes after what the Mac wrote
  before it: on a slow link, just after a move, a view of some hundred KB can
  take longer than the 3 s of a check. So the first limit is quiet: N without a
  frame from the Mac. The second is the whole wait: three times N from the ping
  (`ChannelLiveness.most`: 9 s for a check, 15 s for a regular ping), so a Mac
  that answers calls and never a ping is found. A call's own deadline still ends
  its wait. A frame counts when it is whole: one of 64 KiB needs about 170 kbit/s
  to come within 3 s. Tests:
  `PathMoveTests.whatComesBeforeThePongKeepsTheChannel`,
  `answersWithoutAPongEndTheChannel`.
- rc.R82: Background grace. The app keeps its live channels for 22 s in the
  background, so a quick return needs no handshake (the return's ping checks
  it, rc.R61); then it cuts them (rc.R409). That is a little before iOS usually
  ends the time (25.5 s after the pause in the simulator). Streams do not
  connect in the background. Tests: `BackgroundTimeTests` (app model),
  `backgroundCloses`, `AppChannelTests.statusAndConversationOverTheChannel`.
- rc.R409: One grace, one cut. The app has one phase for all its scenes
  (`PhoneState`: front, background, ended) and the one wait. It asks iOS for
  time at the pause and gives it back at the return or at the cut, which comes
  after the 22 s, when iOS ends the time, or at once when it gives none.
  - Every socket of the app, a pairing's too, opens through `PhoneState`. The
    phase `ended` closes them all before it returns, and refuses a new one: no
    actor has to get its turn, so a late dial, handshake or message has a dead
    socket. The Mac sees a lost socket, no close message.
  - A socket connects at its first send, after it is registered. After the cut
    no route, fallback or due wait begins, and the race stops.
  - A channel is unfit for a new call from the cut on, before its socket's
    error comes: a call after the return goes on a new channel. A call queued
    before the cut is "no answer" (rc.R78).
  - An end names its own grace; a late one of an older grace does nothing.
  - A call open at the cut fails as on a lost socket; a keyed one goes on at
    the return (rc.R80). A cut is no failure of its route. A pairing whose
    handshake was open is "not sent", and its code stays good.
  - In the background only calls in flight, the liveness ping and the owner's
    writes run. A read that starts there (a page's retry) is "not sent" and
    reads at the return; Diagnostics stops its refresh.
  Whether a phone's iOS gives the same time is for a real one to show. Tests:
  `BackgroundTimeTests.everyOrderEndsInTheNewestPhase`,
  `iOSEndsOrRefusesTheTime`; `BackgroundTests` (kit): `theCutStopsTheRace`,
  `noFallbackAfterTheEnd`, `noDueWaitDialsAfterTheEnd`,
  `aSocketConnectsOnlyAfterItIsRegistered`,
  `aCallRightAfterTheReturnHasANewChannel`.
- rc.R360: A reply that arrived is the call's answer, even when the
  channel ends before the call's waiter takes it. The Mac may answer and
  then close at once (a refused pairing, rc.R63, closes with 0 after its
  refusal); the channel's end keeps each reply already received, by
  channel number and call id, until its waiter takes it, and reaches as
  "no answer" only the calls without one. So a pairing refused for
  another version is shown as that refusal and frees its code (rc.R359),
  not as a channel error. Tests: `replyBeforeTheEndIsTheAnswer`,
  `versionRefusalBeforeTheCloseFreesTheCode`.

Accepted window (no further defense): a call queued on a socket that
died before sending it is labeled "no answer", though nothing left the
phone; the label only errs toward caution, and Try again reuses the key.

## Code map

- the phone app's Channel.swift: the app's
  channel (rc.R78-R82, rc.R360, rc.R423) and its read-only incarnation observations
  (rc-conversation.md rc.R125); `OwnerClient.swift`: the budgets;
  `Tests/CuejackKitTests/SendResilienceTests.swift`.
