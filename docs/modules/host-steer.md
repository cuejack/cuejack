# Host: steer

## Purpose

How the host puts a message into a running turn, and how it records the
outcome when the adapter answers late or never. Part of the Host module;
its purpose, other rules and code map are in host.md.

## Rules

- host.R22: `_cuejack/steer` puts a message into a running turn through the
  ACP extension `_session/steering`, named by incarnation, task, attempt and
  message id, at most once per message id. It sends only while that
  attempt's turn is the last, running (no cancel), its prompt written and
  not yet answered, and the adapter advertises `_meta.steering.supported`.
  Before the prompt is written the call is `busy` and journals nothing;
  otherwise it journals `steer_result` `queued` with the reason and sends
  nothing. Else a durable `steer_intent` (never replayed) comes before the
  request, with `idleBehavior: promptRequired`. The request names only the
  session, so it stays open until the adapter answers or its connection
  ends. The call answers `pending` after `steerReceiptMillis` (default 20 s;
  only the receipt is bounded). While a steer is open no prompt is admitted
  (`busy`, journaling nothing; the driver asks again), so a late answer
  never finds a later attempt's turn. The answer is journaled when it comes:
  `injected` is `steered`; `promptRequired`, `failed` or an RPC error are
  `queued`; `startedNewTurn` is `new_turn` (the turn ended first and the
  adapter started a turn no prompt owns; its activity lands after the idle
  end). An adapter that ends with the request open, or an intent a restarted
  host finds without a result, makes it `unknown`. While the turn runs, its
  own cancel and watchdog apply. The overdue watch starts before the request
  is written, so it also covers a blocked write. After the turn ends, an
  open steer journals `steer_overdue` (waiting, with the deadline; a
  timeline line on the attempt); after `steerOverdueMillis` (default 2
  minutes) the host journals `steer_overdue` (stopping), stops its adapter
  (host.R13) and, once that adapter has exited, records the steer `unknown`
  with the reason and admits prompts again; the next turn starts a new
  adapter that loads the session. A repeat returns the recorded state.
  The adapter can end its turn after the check and before it reads the
  steer. Both adapters in the pinned set honor `idleBehavior` and return
  `promptRequired` then; older codex-acp versions can start a new turn.
  Tests:
  `TestSteerIntoRunningTurn`, `TestSteerWithoutSupport`,
  `TestSteerOutcomes`, `TestHeldSteerBlocksTheNextPrompt`,
  `TestHeldSteerUnknownWhenTheAdapterEnds`,
  `TestOverdueSteerStopsTheAdapter`, `TestOverdueSteerWhoseWriteBlocks`,
  `TestCrashAtEachJournalStep`.

## Code map

- `internal/host/turn.go`: one turn's send and wait: prompt write, answer, steer.
