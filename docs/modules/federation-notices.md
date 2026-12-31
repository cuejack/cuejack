# Federation: notices and reports

## Purpose

Notices across machines: the machine
that runs the
work (B) numbers every notice of a link handle in one stream per grant
and history epoch; the delegating machine (A) pulls it, commits the next
contiguous notices with their references, reports and local notices in
one transaction, then acknowledges exactly that prefix. A local notice
goes to the forward's originator and reaches it through the normal
notice paths (push digests and `notices`). Part of the federation
module; identity and admission are in federation.md, delegate, settle
and references in federation-requests.md, controls and owner views of
another machine in federation-controls.md. Nothing is pruned.

## Rules

- federation.R17: B's stream. Every notice routed to a link handle gets,
  in the transaction that inserts it (no producer skips it), the next
  sequence of its grant under the ledger's history epoch. A
  local ack or supersede never removes a number. A state change of a link
  sender's message is such a notice too (kind state, federation.R30): it
  names the message, not a task, and carries no snapshot. `POST notices`
  (`after`, `waitSeconds` 0 to 30) answers the notices after `after` in
  order, at most 100 and 512 KiB after the first, which is always there,
  each with the request key (A's forward id) that created its task, every
  task they name once as a snapshot read after them, the acknowledged
  prefix and the last sequence. A snapshot holds only the task's identity,
  state, reason with the approval or question it waits on, generation,
  version, current attempt with its phase, that attempt's report and the optional latestPlan
  (at most 16 KiB encoded, service.R98), other text cut to
  256 bytes and the summary to 8 KiB, the report's lists and typed
  findings left out (`partial: true` when anything was cut); never the
  brief, messages, other attempts or activity, which A reads live with `task`. A
  notice's detail is at most 4 KiB. A result or update notice also carries
  the report of the attempt it names, cut the same way: an earlier
  attempt's late report is not the task's current one. Escaped at its
  worst (6 bytes a byte), one notice with its report and snapshot stays
  below 208 KiB and a page below 720 KiB, under the client's 1 MiB answer
  limit, so every page decodes and the stream always moves past a large
  task. It waits for the first notice, reading after commits, at
  most every 200 ms (task.R266), and
  ends with its request. `POST notices/ack` (`through`) records the prefix
  A committed: it never moves back, one past the last sequence is
  `invalid_argument`, and B acks those notices locally. Both are changes
  behind admission (federation.R7: epoch, quarantine) and check the epoch
  again in their transaction. A new epoch starts a new stream at 1; the old
  one is refused. A daemon stop closes at once a channel that sent no
  request yet (Shutdown alone would wait 5 s before it calls it idle) and
  ends a waiting pull; requests in flight keep the stop's grace. On a
  normal stop the daemon's context ends the federation room and its
  channels; when a server fails and the daemon stops with its context
  still live, the federation server's own stop closes the fresh channels. Owner `machine list --json` gives each grant's last sequence
  (`noticesExported`) and acknowledged prefix (`noticesAcked`) under the
  current epoch, 0 when left out; the text list does not show them.
  Tests: `TestLinkExports`, `TestNoticePageOfLargestItemsDecodes`,
  `TestFederationLargeTaskKeepsTheStreamMoving`,
  `TestFederationNoticeGapDuplicateCrash`,
  `TestFederationStopClosesFreshConnections`,
  `TestFederationServerStopClosesFreshConnectionsWithALiveContext`,
  `TestFederationOrchestratorCalls`, `TestFederationNoticeEndToEnd`,
  `TestLateAttemptNoticeKeepsItsReport`.
- federation.R18: A's import. One worker per active pairing (it ends with
  the pairing) reads B's health (adopting a new epoch), pulls from its
  cursor for that pairing and epoch, and calls `ImportNotices`: one
  transaction that checks first that A is outside quarantine and that the
  pairing is active, with B's machine id, under that epoch; then imports
  the notices that continue the cursor and moves it. Each notice is
  recorded unique per machine and notice id. Its task's reference is
  applied by version; a task without a reference creates it from the
  forward its key names when that forward of this pairing is sending or
  unknown under the epoch (the notice came before the reply: the forward
  commits). The snapshot's reports, and the report of the attempt a
  notice names, are kept per attempt in that transaction, before the
  cursor moves and the ack, never replaced by another attempt's or an
  older version. A local notice of the same kind goes to the forward's
  originator, with `machine` set; the digest says "task X on machine b",
  and for an uncertain one "only the owner of machine b can resolve it". A
  state change of a message applies to A's copy instead (federation.R30).
  Kept without a local notice: a notice that no forward of this pairing
  names, a reference of another pairing, a kind A does not deliver, and a
  notice about a reference of another history (frozen, never applied).
  Each import keeps a digest of the notice's lasting fields (sequence, id,
  kind, task, attempt, approval, question, detail, created time, forward
  key; not the snapshot). A notice at or below the cursor with the same
  digest is skipped; one that differs in any of them, or a notice id seen
  at another sequence, is an error and nothing of the page commits. A gap
  stops the cursor where it is. A acks the cursor when B's answer shows a
  smaller prefix; the first pull, and the first after a failure, waits for
  nothing, so a prefix committed before a stop or a lost ack is
  acknowledged at once. Failures, gaps included, back off from 250 ms to
  8 s (a host away: every 1 s, federation.R42) and pull again from the
  stored cursor. A new epoch never moves the
  old cursor. Owner `machine list --json` gives each pairing's cursor
  (`noticesImported`) under the accepted epoch and how many imports were
  kept (`noticesKept`), 0 when left out. Tests:
  `TestImportNotices`, `TestImportChangedDuplicateFields`,
  `TestImportRechecksPairingAndEpoch`,
  `TestLateAttemptNoticeKeepsItsReport`, `TestFederationNoticeEndToEnd`,
  `TestFederationNoticeBeforeDelegateReply`,
  `TestFederationNoticeGapDuplicateCrash`,
  `TestFederationUnknownNeedsBOwner`, `TestFederationEpochRevisionResync`,
  `TestRemoteEntryNamesTheMachine`.
- federation.R34: B exports an approval notice with its approval's
  summary (its tool call's detail, else its title; host.R39) as the
  notice's `detail`, read with the page; the tool call does not change,
  so a later page carries the same value. A shows it as the imported
  notice's `summary` (originator.R15) and its digest entry gives it
  before "answer it on machine B". No wire or ledger change: a notice
  from an older B has no detail and imports with no summary. Tests:
  `TestImportedApprovalSummary`, `TestFederationOrchestratorCalls`.

## Code map

- `internal/task/exports.go`: B's stream reads and acks;
  `internal/task/imports.go`: A's cursor and import transaction;
  the `link_export` trigger in `internal/task/baseline.go`;
  `internal/task/forwards.go` keeps
  reports per attempt with every applied read.
- `internal/service/exports.go`: B's `notices` and `notices/ack` routes;
  `internal/service/imports.go`: A's workers (`RunImports`).
- `internal/federation/wire.go`, `client.go`: the routes and wire types.
- `internal/local/federation.go` routes them and closes fresh
  connections at a stop; `internal/local/loops.go` runs the workers;
  `internal/delivery/digest.go` names the machine.
