# Harness plugins: conversation change hints

## Purpose

Wake an open conversation when its harness reports a change, without
putting harness events, content or turn-state policy in the core. Part of
the harness module (harness.md); conversations are harness.R10
(harness-conversation.md).

## Rules

- harness.R32: `ConversationChanges` is optional on a conversation plugin.
  `WatchConversation` registers synchronously before the first `After`
  read and gives a one-slot hint channel and a stop function. Hints
  received during a read remain pending; bursts coalesce. The channel
  never closes. Stop removes the subscription and ends any connection it
  owns. Subscriptions exist only for open live reads. Each open reader has
  its own channel, so one phone cannot consume another's hint.
  `ReportConversation` receives a driver report only after the service
  stored it under its waiter or registration fence. The plugin translates
  its own report and notifications into hints; identical heartbeat reports
  and reports of another session do not wake it. `ConversationSignals`
  holds only open readers and their plugin-defined report revisions.
  A hint says only "may have changed": the core reads `After` again for
  content and trusted state. It never infers idle from a hint or silence.
  Missing hints, unavailable watches and plugins without the capability
  keep the page's repair interval. Tests:
  `TestConversationSignalsCoalesceAndRelease`,
  `TestConversationSignalDuringRead`,
  `TestConversationTurnStartWakesIdleReaders`,
  `TestConversationSignalsStayQuietAndStop`,
  `TestConversationLostSignalRepairsByTimer`.

## Code map

- `internal/harness/conversation_changes.go`: capability and open-reader signals.
- `internal/service/conversation_sources.go`: subscription and wake (service.R90).
- `internal/harness/{codex,claude}/conversation_changes.go`: plugin signals
  (codex.R61, claude.R45).
