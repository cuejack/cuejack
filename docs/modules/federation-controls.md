# Federation: controls and the owner's view

## Purpose

Controls across machines: the
delegating machine (A) messages, cancels and accepts the
tasks another machine (B) runs for its originators, as keyed, fenced
forwards; `tasks` lists them; A's owner status shows each paired
machine. Part of the federation module; identity and admission are in
federation.md, delegate, settle and references in
federation-requests.md, notices and reports in federation-notices.md.

## Rules

- federation.R19: B's control route, behind admission (federation.R7).
  `POST control` takes a message (text, `whenBusy`: the ledger's mode, which the service maps from `delivery`, mcp.R121), a
  cancel (reason) or an accept of one of the link's tasks, with `close`
  for the last two, the forward id as its key, and the attempt (`""`
  before the first) and generation it expects. The receipt gate of
  federation.R12 judges it first, before any local
  repeat of a message, and again first in the effect's transaction: a
  committed receipt of the same request returns the task as it is now,
  whatever it did since, and applies nothing again. Then the task must
  still be at that attempt and generation, else `conflict` "The task moved
  on." and nothing changes; then the effect and its receipt commit
  together. `close` closes the task's context in that transaction only
  when the task is its context's last and no task in it is open
  (`openTask`); a context that gained a task closes nothing. A message
  follows B's queue rules (task.R30). A cancel receipt means requested, not
  stopped (task.R36). The answer is the receipt (federation.R12) with, for
  a message, the message as B reads it now without its text and every
  field cut to 256 bytes, and for a cancel or an accept whether the
  context is closed now. A settle of the key answers the same, so a
  message of the largest valid text commits and its receipt decodes, first
  and settled. Tests: `TestLinkControlFence`, `TestLinkControlReceipts`,
  `TestLinkControlReceiptInTransaction`, `TestLinkControlCloseLast`,
  `TestLinkRequestGate`, `TestFederationAnswersStayBounded`,
  `TestFederationLargeMessageReceipt`, `TestFederationDelayedControls`,
  `TestFederationControlRepeatsAndSettle`.
- federation.R20: A's controls. `send`, `cancel` and `accept` with a
  task id that is no local task and names one of the caller's references
  (an id two machines share is `invalid_argument`) are forwards
  (federation.R14) of kind message, cancel or accept that name the task.
  A repeat finds its forward first, offline too: by the message's key,
  or without one the newest identical forward that is queued,
  sending or unknown, or committed within 10 minutes; an unknown one
  settles by its key (federation.R13; a message's by its drain,
  federation.R53) and is never sent again. The forward's digest is
  the machine, kind, task and payload, not the fence, so a repeat after
  the reference moved still finds it. A new control needs the pairing
  active, the reference of the epoch A accepts and B has now (else
  `conflict` "Task X is of an earlier history of machine b", nothing
  sent), A and B outside quarantine, and B reachable (else `unavailable`,
  nothing sent); a message but an interrupt is held instead
  (federation.R52: committed `queued` with its request, whatever B's
  state). A commits the forward under the reference's epoch (checked
  again in that transaction), then sends it once, fenced by the
  reference's attempt and generation: what A last confirmed when it
  goes. A receipt
  commits the forward with the task applied by version and what the
  receipt answered besides (the message without its text, `closed`),
  which a repeat returns; a 4xx answer is B's refusal ("Machine b refused
  the request: The task moved on. Read the task with task, then decide
  again."); anything else leaves it unknown ("The request may have
  reached machine b ..."; a message answers state `sending`,
  federation.R52), under the outcome bound of federation.R14.
  `cancel` answers the reference as task, `accept` an acceptance with
  `machine`, and with `close` each says whether B closed the context.
  `respond` on a permission request or question of a referenced task
  (named by the reference or an imported notice) is `permission_denied`
  "Answer it on machine b."; its notice digest and task line say
  so. Partition gate: with the link cut only these and remote reads
  fail or stay unknown; local work on either machine never waits on the
  link. Tests: `TestFederationControlRepeatsAndSettle`,
  `TestFederationPartitionGate`, `TestFederationOrchestratorCalls`,
  `TestFederationEpochRevisionResync`,
  `TestLateReceiptAfterPairingEndRecordsUnknown`.
- federation.R21: `tasks` lists, on its first page and after the local
  tasks, the caller's references (at most 100, newest first) as their
  last confirmed detail shows them, with `machine`; open unless `all`
  (not ended, a report not accepted, or a request waiting), filtered by
  `state` and `reason`. `assigned` and later pages list none. For a
  remote task, delegate, task and accept (with close) are the three
  calls of a local one. Tests: `TestFederationOrchestratorCalls`.
- federation.R22: The owner's view. B's `GET status` (`since`, `wait` 0
  to 30 s) works in quarantine, needs the grant's `view` scope (else
  `permission_denied`) and answers B's owner status (status.R6) without
  paired devices, usage or B's own `machines`, with its runtime id and
  the revision of that snapshot, which `since` and `wait` compare too: a
  view never carries another, so machines paired both ways neither nest
  nor wake each other while idle. It is at most 768 KiB as EncodeJSON
  writes it, the encoder of every status reader (service.R159; else
  `unavailable`). On A one worker per active pairing (it ends with the
  pairing) reads B's health and, with `view`, B's status: at once after a
  start, a failure (a gap) or a new runtime id, else waiting up to 20 s
  for a revision other than the last (federation.R25 judges a view's age
  by it). No deltas: each answer replaces the view whole. Without `view`
  it reads health every 10 s. Failures back off from 250 ms to 8 s, at
  most 2 s in the first 30 s of a gap, and a host away is read again
  every 1 s (federation.R42, R43). The
  pairing is checked again before an answer applies, and an answer of an
  earlier worker of the pairing changes nothing. A's owner status adds
  `machines` (name, machine id, pairing id, runtime id, `reachable`, `reconnecting`
  with `retryMillis`, B's `revision`, `observedAt`, `updatedSecondsAgo`,
  `unreachableSince`, the last error and, with `view`, B's status);
  `cuejack status` shows one line each ("updated N s ago"). A's revision
  follows a machine's runtime id, revision and reachability, never its
  age or backoff; the long poll wakes on them. Views live in memory and
  change no task fact, ack or acceptance. Agents never read `machines`
  (status is owner only); `providers()` keeps its names and reachability
  (federation.R16).
  Tests: `TestFederationMachinesView`, `TestViewWorkerBackoff`,
  `TestMachineFullView` (the real worker and client decoder, with
  virtual timers), `TestLinkViewNeedsTheScope`,
  `TestFederationReciprocalViewsStayQuiet`, `TestMachineViews`,
  `TestFederationEpochRevisionResync`.
- federation.R35: The owner document (owner-sync.md) rides the same
  link; every active pairing syncs it, with no scope of its own. Health
  answers, outside quarantine, the owner document revision. `GET owner` (owner.R5) needs only admission and is refused
  in quarantine. Each R22 worker, after its health read and before its
  status wait, pulls and merges the owner document (owner.R3), also
  without `view`; a refusal that a retry cannot change is shown, not
  retried as a gap; a failed call is a gap. Tests:
  `TestOwnerSyncAcrossMachines`, `TestLinkOwner`.

## Code map

- `internal/task/receipts.go`: the receipt check, fence and last-task
  close shared by the controls; `internal/task/lifecycle.go` (cancel,
  accept) and `internal/task/messages.go` (message) take them in their
  transactions; `internal/task/forwards.go`: control forwards and their
  answers, the caller's references for `tasks` and `respond`; the tables are
  in `internal/task/baseline.go`.
- `internal/service/owner.go`: the owner route and the workers' owner
  pull (federation.R35).
- `internal/service/receipts.go`: B's control route;
  `internal/service/controls.go`: A's controls and the `respond`
  refusal; `internal/service/views.go`: B's status route and A's view
  workers (`RunViews`).
- `internal/federation/wire.go`, `client.go`: the routes and wire types;
  `internal/local/federation.go` routes them, `internal/local/loops.go`
  runs the view workers; `internal/cli/status.go` shows `machines`.
