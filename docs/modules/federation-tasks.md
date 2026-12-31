# Federation: peer tasks across machines

## Purpose

Peer tasks across machines:
`delegate(to: h@b, brief, title?)` gives a task to a session of a paired
machine, and it works like a local peer task. The delegating machine (A)
commits a forward of kind delegate with `to` instead of a profile before
it sends anything; the other machine (B) opens a peer context of the
link through the one receipt gate; delivery, report and decline happen
on B under the peer rules (peer.md); their notices come back in B's link
stream, and the controls of A's reference are those of federation-controls.md.
Identity and admission are in federation.md, the gate, settle and references in
federation-requests.md, the stream in federation-notices.md, controls in
federation-controls.md, resolution in federation-agents.md.

## Rules

- federation.R31: B's peer task. `POST delegate` with `to` (the
  session's handle on B), `from` and `fromName` (A's delegating session)
  is a peer task: it takes only the brief (1 byte to 16 KiB, peer.R1)
  and a title. Only checks of the request's own form run before the one
  receipt gate (federation.R12). Then, in the effect: the grant needs
  `view` (else `permission_denied`), no project root (no directory is involved), and the task is refused as a local `delegate(to)` to that
  session is (peer.R1: an executor, a session that ended; an unknown
  handle is `not_found`). It commits with its receipt: a peer context of
  `link:<grant>` (federation.R11) assigned to the session, which keeps
  the delegating session as `<handle>@<this machine's name for A>`
  (its pairing to A, else the grant's name; federation.R28) and its
  name. Its assigned and cancelling notices are framed "Task X (attempt Y)
  from agent h@a (name)" and carry `machine`. The receipt carries the task
  (version and detail, federation.R12). Tests: `TestLinkPeerTaskFraming`,
  `TestLinkAgentsNeedTheScope`, `TestFederationPeerTaskEndToEnd`.
- federation.R32: A's peer task. `delegate(to)` whose `to` resolves to a
  session of another machine (federation.R26) is a forward of kind delegate
  whose digest is that machine's id, `to` as written, brief and title. A
  repeat finds its forward before `to` resolves, offline too: by the
  caller's key among its delegate forwards (the forward's machine id
  recomputes the digest; another delegate under the key is `conflict`), or
  keyless the newest identical forward to an active pairing that is
  sending or unknown, or committed within 10 minutes. Its answer settles an
  unknown forward first (federation.R13) and never sends it again. A new
  request, with nothing sent, needs the caller on the roster (B names it),
  this machine outside quarantine, the pairing active with `view`, and that
  machine reachable and outside quarantine (else `unavailable`, nothing
  kept). Then the forward commits and is sent once (8 s). A receipt commits
  it with its reference (federation.R15); a 4xx answer is B's refusal,
  final ("Machine b refused the task: ..."); anything else is unknown: "The
  task may have reached machine b. Call delegate again with the same
  arguments.", under the outcome bound of federation.R14. A settled refusal
  says "was not committed on machine b". `contextId` and
  `referenceTaskIds` with such a `to` are `invalid_argument`, on a new
  request and on a repeat that found its forward alike. An executor option
  (speed included) is refused before anything exists, as for a local peer
  (peer.R1). A name that a new pairing took inherits nothing: a keyed
  repeat is the old machine's request, a keyless one is new work.
  `delegate(contextId)` of a context another machine runs is
  `invalid_argument`: "delegate does not continue it. While its task runs, use send with its
  task id; after that, delegate new work with machine." Tests: `TestFederationPeerTaskLostReply`,
  `TestFederationPeerTaskOfflineAndRename`,
  `TestFederationPeerControls`, `TestFederationPeerTaskEndToEnd`.
- federation.R33: The task on both machines. B's peer rules decide
  (peer.R3-R9): delivery, receipts and turn ends of B's session, its
  `report` and `decline`. Their notices to the link reach A through the link
  stream (federation.R17, R18): A's reference and reports apply by version
  and the delegating session gets the local notice naming the machine; a
  report B takes while A is stopped waits in the stream and is imported
  once. `send`, `cancel` and `accept` on the reference are
  federation.R20's fenced controls, applied on B by peer.R8: a steer goes
  into the turn B's session runs now, from the link as A's session (a peer
  message of remote party `h@a`; its state changes ride the stream and A
  keeps them unapplied, as it has no copy), else a new attempt; a followUp is a new attempt;
  `interrupt` and `reject` are B's `invalid_argument`; a cancel asks B's
  session, whose decline confirms it. `task` and `tasks` work as they do there
  (federation.R15, R21). `respond` on a remote request stays C3's "Answer it on
  machine b." Calls: `delegate` 1, the report pushed, `accept`
  1. Tests: `TestFederationPeerTaskEndToEnd`, `TestFederationPeerControls`,
  `TestLinkPeerTaskFraming`.

## Code map

- `internal/service/remotetasks.go`: A's peer task (`delegatePeerRemote`,
  `peerForward`, `peerAnswer`) and B's route (`linkPeerDelegate`);
  `internal/service/tasks.go` and `peer.go` call them.
- `internal/task/peer.go` keeps the delegating session on the context,
  `notices.go` frames from it, `steer.go` steers from the link;
  `internal/task/forwards.go` (`KeyedForward`, `RemoteContext`); the
  tables are in `internal/task/baseline.go`.
- `internal/federation/wire.go`: `Delegate` with `to`, `from`,
  `fromName`.
