# Federation: delegate, settle and references

## Purpose

Requests across machines:
an agent on machine A
delegates a new context to a paired machine B. A commits a forward before
it sends anything; B commits the task and its receipt together; a request
without a definite answer settles by its original key and is never sent
again; A keeps a reference to each task B committed and reads it live
when B answers. Part of the federation module; identity, pairing and
admission are in federation.md, notices and reports in federation-notices.md,
controls and owner views in federation-controls.md.

## Rules

- federation.R11: B's link handle. Every task a paired machine delegates
  has the originator `link:<grant id>`. It is no roster entry: no call
  binds as it, `send` and `delegate(to)` cannot name it, and `agents`
  does not list it. Its tasks belong to its grant (`grantOf`), so no
  local caller or other grant can claim them. While B is in quarantine
  (federation.R4) no turn of a link task starts. Tests:
  `TestReceiptsAndSettle`.
- federation.R12: B's routes, behind admission (federation.R7):
  `GET providers` answers B's providers as B's agents see them and the
  grant's project roots. `POST delegate` takes a new context (profile or
  provider with options, cwd, brief, title, name, worktree, base) keyed
  by the forward id. One receipt gate judges every keyed request (here,
  R19, R23, R28) before anything of the request or of B now, and again
  in the effect's transaction, so of two requests under one key that
  arrive together one commits and the other conflicts: first the history
  epoch (another is `conflict`, quarantine `unavailable`), then the key's
  receipt: a committed one of the same wire digest and epoch answers as
  the original, whatever changed since; a settled key, another digest (a
  control's fence is in it) or epoch is `conflict`; no local repeat (an
  equal delegation or message) answers. Else the cwd must be absolute
  and, symlinks resolved, in a granted root (403 `permission_denied`);
  the task runs in the resolved directory. The receipt (grant, key,
  digest, task, epoch) commits with the effect. Its answer carries the
  task's ids, version, detail and a note (cut to 256 bytes) naming an
  effect not done (a worktree not created yet, or closed before it was).
  `GET tasks?ids=` (1 to 100 task ids) answers the link's tasks among
  them; any other id is missing. With `head=true` each task's workspace
  carries its head now (mcp.R44); a peer that does not know it answers
  without. Answers are bounded: a detail (tasks, receipts) is cut to fit
  512 KiB in steps (message bodies to 4 KiB, activity lines to 256 bytes,
  bodies to 256 bytes), else replaced by its snapshot (federation.R17)
  with the item of a retention cut when the task has one (service.R81);
  `cut: true` marks either; the whole text stays on B. A receipt carries
  one task and no request payload; a tasks answer adds tasks while their
  details stay within 640 KiB after the first and names the rest
  `later`. Every task has a version that only grows with any change of
  it, its attempts or results. Tests:
  `TestFederationAnswersStayBounded`, `TestReceiptsAndSettle`,
  `TestFederationGrantedRoots`,
  `TestFederationLargeTaskKeepsTheStreamMoving`,
  `TestFederationReceiptKeyDigest`, `TestReceiptRepeatInTransaction`,
  `TestBoundedTaskAnswerKeepsTheRetentionCut`,
  `TestFederationBoundedDelegatePartialEffects`, `TestLinkRequestGate`,
  `TestReceiptOfAnotherEpoch`, `TestTaskViewSaysASizeCut`.
- federation.R107: B's delegate route builds no local delegate answer
  (limit warning, workspace display fields, branch read, other
  occupants): its effect returns only the task id, and the receipt
  (federation.R12) is the answer, read after the commit. A local
  delegate's answer is unchanged (task.R225). Tests:
  `TestLinkDelegateBuildsNoLocalAnswer`.
- federation.R13: Settle. `POST requests/{key}/settle` is one
  transaction on B: the key's receipt if there is one; else, under B's
  current epoch, a refusal receipt, which the original then fails on when
  it arrives late. Another epoch is `conflict` and quarantine
  `unavailable`: nothing is written, so a missing receipt of another
  history never reads as refused. A settles each unknown forward by its
  original key and epoch: once in the background after each start, and
  when its caller repeats it (a send's or message's by its drain,
  federation.R53); never while A is in quarantine, B
  unreachable, in quarantine or of another epoch. Tests:
  `TestFederationSettleRace`, `TestFederationSettleRaceInLedger`,
  `TestFederationLostReplyAndRestart`,
  `TestFederationPeerTaskLostReply`, `TestFederationSendEpochChange`,
  `TestFederationSendLostReply`, `TestReceiptsAndSettle`,
  `TestSettleAcrossPairingEndKeepsTheEnd`.
- federation.R14: `delegate(machine)` on A, from a new context only
  (`to`, `contextId`, `referenceTaskIds`, `workspace` and `start` are
  `invalid_argument`). The machine is an active pairing by name. A
  repeat finds its forward first, offline too: by key (another request
  under it, which includes the machine id, is `conflict`), or keyless the newest identical forward that is sending or unknown, at any
  age, or committed within 10 minutes; a refused one is not found, so
  the repeat is new work. A new request reads B's health (adopting a
  changed epoch) and `providers`, and refuses locally, sending nothing:
  a machine unreachable or in quarantine, a profile or provider B cannot
  run, a cwd outside the granted roots (compared as text: advice, B
  decides). Then A commits the forward (`sending`, under the accepted
  epoch; never in A's quarantine) and sends it once, within 8 s. A
  receipt commits it with its reference; a 4xx is `refused` with B's
  reason only when its body is one whole refusal document (federation.R113:
  one reader); else `unknown`: "The request may have reached machine b. ...
  call delegate again with the same arguments." An unknown forward keeps
  as its reason the typed diagnosis (federation.R61), never the error's
  text: a 5xx carries B's message. The outcome is written under its own 5 s
  bound that neither the call's deadline nor its caller's cancellation ends,
  so a send that ran out of time is `unknown`, never left `sending`. Every
  answer for a committed forward (first, settled, repeated) carries
  federation.R12's note as B's receipt gave it, kept with the forward (a
  forward a notice committed derives it from the task's workspace). A start
  makes every `sending` forward `unknown` before it serves calls. A machine
  that refuses A's key marks the pairing `revoked`. Tests:
  `TestFederationLostReplyAndRestart`, `TestFederationKeylessRepeat`,
  `TestForwardsAndReferences`,
  `TestFederationSendOutcomeSurvivesDeadlineAndCancel`,
  `TestFederationSettledPartialEffectNote`,
  `TestFederationBoundedDelegatePartialEffects`,
  `TestFederationRestartLogKeepsNoBody`,
  `TestUnknownForwardReasonKeepsNoPeerText`,
  `TestFederationOtherVersionWriteIsUnknown`,
  `TestLateReceiptAfterPairingEndRecordsUnknown`, `TestMachineArguments`,
  `TestSettleAcrossPairingEndKeepsTheEnd`.
- federation.R15: References. A's `remote_tasks` and `remote_contexts`
  are keyed by B's machine id with B's task or context id, under the
  forward's epoch. `task` with a task id that is no local task of the
  caller reads the caller's reference: live from B when its pairing is
  active and B answers (`reachable: true`), applied by version (the same
  or a newer one replaces the detail; an older one changes nothing), else
  the stored detail with `reachable: false`. Every applied read also
  keeps the reports it carries per attempt (federation.R18). The
  transaction that applies
  a read, or commits a receipt, checks again that the pairing is active,
  with that machine id, and that the answer's epoch is the reference's
  and the one A accepts now: a late answer after a history change or a
  removal applies nothing, and the read returns the frozen reference. Both carry `machine`,
  `confirmedAt` and `version`. A reference of another epoch than B's is
  frozen: never read from B again. A removed pairing's references stay
  readable; a new pairing under the same name inherits nothing. An id
  that two machines' references share is `invalid_argument` naming them.
  `task` with `waitSeconds` on a remote task reads it again every 2 s
  until its version moves. Tests: `TestFederationOfflineAndReplacement`,
  `TestFederationLateReadFrozen`, `TestCommitForwardRechecksPairing`,
  `TestForwardsAndReferences`, `TestMachineArguments`,
  `TestFederationPeerTaskOfflineAndRename`.
- federation.R16: `providers(machine)` answers that machine's list with
  `machine` and its granted `projects`; `providers()` adds `machines`, the
  active pairings with whether each answered a health read within 2 s.
  `delegate` and `providers` take `machine`, no other tool. Tests:
  `TestFederationGrantedRoots`, `TestFederationOfflineAndReplacement`,
  `TestMachineArguments`.

## Code map

- `internal/task/receipts.go`: B's link handle, receipts and settle.
- `internal/task/forwards.go`: A's forwards, references and epoch
  adoption.
- `internal/service/outcomes.go`: `forwardOutcome`, the one answer of a
  forward for every call kind (federation.R48).
- `internal/service/receipts.go`: B's routes.
- `internal/service/forwards.go`: `delegate(machine)`, the preflight,
  settle, remote reads and `providers(machine)`.
- `internal/local/federation.go` (federation.md) routes them;
  `internal/mcp/originator.go` (mcp-originator.md) adds the arguments.
