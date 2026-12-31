# Codex plugin: the doorbell

## Purpose

How the payload-free doorbell wakes an idle Codex thread that Cuejack
cannot push into, and how its queued wake is withdrawn after a handoff.
Part of the codex module; its purpose, other rules and code map are in
codex.md. The hooks that hand the content are in codex-hooks.md.

## Rules

- codex.R24: The doorbell (`Ring`, harness.Ringer). The dispatcher calls it
  only while notices are pending and delivery is allowed, with the `Open` or
  `Ready` error and the newest pending notice (originator.R16). It rings
  only in the codex.R8 cases (no control socket, or a shared app-server that
  has not loaded the thread), never for a thread on the shared app-server,
  which keeps the `turn/start` push. It uses the control socket when a
  shared app-server runs, else Cuejack's private app-server of the
  thread's CODEX_HOME (codex.R58), so its sqlite home is the one that
  home's `config.toml` names. Both use `experimentalApi` at `initialize`.
  Owned stdio transport cancellation and cleanup, including a blocked stdin
  write, follow
  codex.R58; the shared control socket is unchanged.
  The rules:
  - **At most one outstanding.** Ring adds a doorbell (the fixed text
    `Doorbell`, a `cjbell_` client id) only after `thread/queue/list` on the
    same connection shows none: an item with the fixed text, and a `cjbell_`
    client id where the listing gives one, is a doorbell. A list that fails,
    is not a list, is over 5 pages or has an entry Cuejack cannot read (each
    needs a non-empty submission id, an input list of typed items, a string
    client id when present) means no add now; the next pass tries again. No
    add or delete without a full list.
  - **One queue call per thread at a time.** Ring and the withdrawal of one
    thread pass a one-slot gate. A caller whose time ends before it gets the
    gate returns at once, before any connection, add, delete or mark.
  - **Once per new notice.** In memory, per thread, Ring keeps the newest
    notice a doorbell was sent for (also when the add's outcome is unknown)
    or a queued doorbell covers, and rings again only for a newer one, so a
    missing or untrusted hook, or a doorbell turn that hands nothing, makes
    no loop of empty turns. After a daemon restart one more doorbell can go
    out for the same notices. A refused add (a codex.R1 rejection, no
    app-server, no binary) is tried again on a later pass; any other outcome
    counts as sent, and a later list shows it.
  - **Withdrawal after a handoff.** After a hook hands a digest, the plugin,
    once and in the background (harness.R15; the hook does not wait), makes
    one `thread/queue/list` and one `thread/queue/delete` per item with the
    fixed text and a `cjbell_` client id, never an owner's item. Nothing is
    retried. It then forgets the notices those doorbells were for, so
    pending ones can ring again. So a notice that arrives while a turn runs
    costs no empty turn: the Stop hook hands it and the doorbell queued
    meanwhile is deleted.
  - **Known residual.** Codex has no conditional delete. Cuejack deletes
    only on the same connection, right after a list that shows the item
    unchanged (the fixed text and a `cjbell_` client id), and deletes
    nothing else. An owner's edit of Cuejack's doorbell in the desktop queue
    view inside that window is lost.
  - **A race costs one empty turn.** The doorbell holds no notice
    (codex.R22), so a late, repeated or unneeded one (a failed list or
    delete, a doorbell turn that starts before the delete) costs a turn with
    nothing to do, never a repeated result.
  Tests: `TestDoorbellOncePerNewNotice`,
  `TestDoorbellNeedsTheQueueList`,
  `TestDoorbellConsumedBeforeTheAddAnswer`,
  `TestDoorbellUnknownAndRefusedAdds`,
  `TestDoorbellThroughThePrivateAppServer`, `TestOtherCausesNeverRing`,
  `TestStdioTimeoutEndsOnlyItsOwnChild`,
  `TestReviewerAppDiscoveryWriteDeadline`,
  `TestStdioPrivateServerOutlivesSuccessfulCallContext`,
  `TestDispatcherRingsOnlyOutsideTheSharedServer`,
  `TestWithdrawDeletesOnlyOurDoorbell`,
  `TestFailedWithdrawIsNotRetried`,
  `TestHookAnswerDoesNotWaitForTheWithdrawal`,
  `TestQueueGateHonorsTheDeadline`,
  `TestUnreadableQueueEntriesFailTheList`, `TestWithdrawalsCoalesce`,
  `TestServiceAcceptanceWithdrawsDoorbell`.
- codex.R25: Cuejack keeps no turn state for the doorbell. Codex's queue
  starts a queued turn only when the thread is idle (`start_turn_if_idle` in
  each hosting process), so a doorbell queued while a turn runs waits for
  that turn's end, and Codex decides when it runs. Hook calls only record
  that a hook ran (`hookAt`, codex.R23); they never gate a ring. So a turn
  that ends without a hook (a crash, an error) leaves nothing that blocks a
  later wake. A doorbell queued during a busy turn whose Stop hook hands the
  notices is withdrawn; if it starts first, it costs one empty turn
  (codex.R24). After an interrupted turn (for example Esc on an approval
  dialog) Codex starts no queued input and runs no Stop hook, so a held
  notice waits for the next prompt (the UserPromptSubmit hook hands it) or
  the `notices` tool. Evidence: Codex's `codex-rs/ext/queue/src/service.rs` (the idle watcher and
  `on_thread_idle` skip `Interrupted`); the second real B7 run. Tests:
  `TestDoorbellConsumedBeforeTheAddAnswer`, `TestDispatcherRingsOnlyOutsideTheSharedServer`.
- codex.R47: After a notices read that returned notices (task.R234),
  explicit notice ack or local result acceptance, the
  service runs the common settled-notice withdrawal path. Single and batch
  accepts, repeated accepts and completed reports consumed by delegation
  (executor or peer, continued or referenced) use it. It withdraws only
  when `NewestUnsent` finds nothing left. Cleanup uses the existing bounded
  asynchronous, coalesced path (codex.R24, harness.R15); it changes no
  acceptance outcome. Remote acceptance
  keeps its existing semantics: acceptance on the worker machine does not
  ack an imported notice on the caller's machine; explicit ack does.
  A notice arriving after the settled check survives: withdrawal forgets
  the bell's notice sequence, so the next dispatcher pass can ring again.
  Tests: `TestAckWithNothingLeftWithdrawsTheWake`,
  `TestAcceptanceWithdrawsSettledWake`, `TestAcceptanceKeepsPendingWake`,
  `TestPeerFollowUpWithdrawsSettledWake`,
  `TestServiceAcceptanceWithdrawsDoorbell`,
  `TestNoticeBeforeTheWithdrawalRingsAgain`, `TestFederationOrchestratorCalls`.
- codex.R63: Doorbell discovery uses the newest queue notice, beyond the
  bounded digest page. Actual readiness, receipt and queue fences stay
  unchanged. Test: `TestNotificationNewestBeyondPage`.

## Code map

- `internal/harness/codex/doorbell.go`: the doorbell, its queue list and
  per-notice record, the stdio app-server client.
- The service's withdrawals are `withdraw` and `withdrawIfSettled`
  (`internal/service/hooks.go`); notice ack and local report acceptance call
  the second, also reports consumed by delegation.
