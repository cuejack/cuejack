# Host: approvals

## Purpose

How the host holds an adapter's permission requests open, answers them,
and what each held request shows. Part of the Host module; its purpose,
other rules and code map are in host.md.

## Rules

- host.R8: Each `session/request_permission` is journaled verbatim and held
  open. It is answered only by a link decision, a cancel (`cancelled`) or
  profile policy, always after the decision is durable. Policy is reject,
  or `autoAllow`: allow once when the request's own tool name
  (`toolCall.name`, sent by the Claude adapter) is listed. Titles are
  display text, possibly model-written, and are never matched. `hello`
  lists pending approvals as bounded metadata only (id, turn, tool name,
  kind, one-line summary and detail, body size; at most 1000);
  `_cuejack/approval/get` returns one whole, with its params while
  pending. Params over 1 MiB are journaled as their size only and refused
  by policy, never shown in part. Approvals survive daemon-link
  disconnects. One still pending when its adapter or host dies is `lost`,
  never approved. A repeated identical decision returns the original.
  Tests: `TestApprovalHeldAcrossLinkDisconnect`, `TestCancelWithPendingApproval`,
  `TestCrashAtEachJournalStep`, `TestPromptReportAndIdle`, `TestForgedTitleIsNotAutoAllowed`,
  `TestApprovalCarriesOperation`, `TestOversizedPermissionRequestIsRefused`,
  `TestHelloStaysBoundedWithManyPendingApprovals`.
- host.R94: Removed before merge (2026-11-19): a request record carried the host's answer at once.
- host.R39: A held request's tool call carries `detail`, what
  the call will do, a line for each field, from the request's own tool call the same way for
  every adapter: its `rawInput` as the activity shows tool input (a
  string as is, an object as sorted `key: value`), else its `locations`
  paths, at most 160 bytes in all. Each field is made one line by itself
  (white space folded, control and format characters gone), so no value
  looks like another field. A place with one line shows the breaks as ` · `
  (`delivery.DetailLine`). Titles can be generic
  (codex-acp sends "Run command" with the command in `rawInput`). It is
  journaled with the request, so `hello` (`detail`), the ledger's tool
  call and every approval read and list carry it; an oversized request
  has none. It is display text and never matched. `RequestInput` is
  the same text whole, for a reader that shows the request whole
  (mcp.R103). A tool call's title (often the whole command) is kept to
  300 bytes; a cut title ends in "…", so the menu bar, the phone and a
  task read never show a cut command as the whole one (the detail ends
  in "…" too). Tests: `TestApprovalDetail`,
  `TestHomeApprovalRowHasOneLine`, `TestStatusApprovalKeepsTheDetailsLines`,
  `TestApprovalCarriesOperation`,
  `TestOversizedPermissionRequestIsRefused`,
  `TestApprovalTitleCutIsMarked`,
  `TestApprovalAndQueuedMessageAcrossTurns`,
  `TestApprovalEntryCarriesTheDetail`, `TestApprovalListShowsDetail`,
  `TestWebApprovalNeedShowsDetail`.

## Code map

- `internal/host/host.go`: approvals, their policy and `hello`.
- `internal/host/state.go`: the request records.
