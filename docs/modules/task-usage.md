# Task usage

## Purpose

The ledger's record of the tokens executor turns spent, the declarations stored
with usage rows and the read of both sources. Part of `internal/task`. Rows are
increments of one turn and are never
rewritten. No cost, no total and no machine is stored.

## Rules

- task.R171: The tables of turn usage: `usage_turns` and `usage_tokens`.
  - Every imported turn end has one `usage_turns` row, key
    `(session_id, seq)` (the journal sequence): host turn, attempt (may
    be NULL), end time, the executor's repository root at the import,
    provider, account, adapter name and version, projection id, decoder
    id, `state`, `reason`, source, partial, caveat.
  - `state`: `reported` (numbers follow), `absent` (the answer held no
    usage), `unreadable` (values were kept, no decoder read a usable record;
    `reason` says why, harness.R49),
    `cut` (the host's bound), `not_captured` (the host kept none: an older
    host or a provider without a projection). Only `reported` has
    `usage_tokens` rows, key `(session_id, seq, model, use)`: the
    model with `model_from`, the `use`, and per kind a nullable number
    and a state (harness.R49). A CHECK holds that a kind has a number
    only when its state is `reported`.
  - `model_from` is `adapter`, `turn_end` or `unknown`; the model is
    empty exactly when it is `unknown` (a CHECK).
  - The admission rule of a token row is checked in the one operation
    that writes it, by `harness.TurnUsage.Check`, the validation the
    import's decoder uses: tokens with a model, a use or both, a use only
    from the vocabulary of `internal/harness`. A record that fails it
    stores no token row; its turn is `unreadable` with the reason, and
    the import goes on. The column has no list of names, so a later
    source's use needs no ledger step. Every row of this slice has the
    use `turn`.
  - The rows are written in the import's transaction, before the record's
    attempt is looked up for its state effects. The attempt is the one
    this session ran as that host turn; when the ledger holds none (a
    restored ledger), the row stays with a NULL attempt. The lookup names
    the session, so an attempt of another session is never taken. Any
    other lookup error aborts the import, cursor included.
  - A replayed page is refused by the cursor fence; a second write of the
    same key changes nothing. A recovered turn has no turn end and no row.
  - The rows hold ids without references, so they outlive their session
    and attempt.
  Measured in a test ledger: about 424 bytes a turn with one model row,
  tables and indexes (`TestUsageRowBytes` logs it).
  Tests: `TestUsageImportOnce`, `TestUnknownTurns`,
  `TestUsageAfterRestore`, `TestUsageRowNeedsModelOrUse`,
  `TestUsageRowBytes`, `TestUsageUnnamedModelImports`.
- task.R173: `ReadUsage` selects the records of a usage read (usage.R8)
  in one read-only transaction and hands them to the caller one at a
  time, each with its token rows. A selection has a half-open range of end
  times, a holder (only the turns whose attempt's task that originator
  holds now, `COALESCE(route, originator)`) and a task; with either, a
  turn without an attempt is out. Turns with a row are selected in the
  requested range. `CapturedSince` is the record of task.R177. Test:
  `TestUsageReadSelection`.
- task.R174: A prompted turn that ended without a turn end has no row
  (task.R171); the read gives it as `recovered`: an attempt with a session
  and a host turn, in phase `ended`, `cancelled`, `interrupted`,
  `uncertain` or `resolved`, that no `usage_turns` row names, timed by its
  end (else its start), in the range and at or after `CapturedSince`,
  also when the ledger holds no usage row at all. It has the task's
  context's provider and its executor's repository; no model. A running
  turn is not one (task.R259). Test: `TestRecoveredTurnsAreRead`.
- task.R259: The same snapshot counts the turns of the selection's scope
  that a session runs now (`Running`, by the context's provider): an
  attempt with a session in phase `pending`, `running` or `cancelling`.
  Such a turn has no row until its turn end is imported and is not
  recovered, and a report can come before its turn ends, so a read at the
  report would else leave it out silently (a Codex task continued by a
  message). A `draining` attempt is not one: the import that wrote its row
  made it draining; it waits only for stop evidence. Only a read whose range
  is open at its end or ends after the read's `AsOf` counts them: one time,
  taken before the snapshot began (the store's read takes it itself; a task
  snapshot's read, `TaskReader.ReadUsage`, refuses a selection without it),
  never a clock read after the fold. Tests: `TestEveryTurnOfATaskCounts`,
  `TestRunningTurnsEndAtTheTurnEnd`, `TestRunningTurnsAsOf`.
- task.R175: The same snapshot counts the committed delegations to paired
  machines (`forwards` of kind `delegate`, state `committed`) that the
  holder made in the range, every originator's without a holder, none for
  a task's read; also by the machine that took them and the history of
  it (the forward's machine id and history epoch), each with the newest
  creation time that the other machine gave a task of them (the
  reference's detail `createdAt`) and the number without one, for the
  read across machines (usage.R27, service.R171).
  Test: `TestUsageReadCountsRemoteDelegations`.
- task.R176: A selection with a task and a holder applies both: the
  task's turns while that originator holds it, checked in the read's own
  snapshot. Tests: `TestUsageReadTaskAndHolder`,
  `TestTaskUsageUnderItsHolder`.
- task.R177: `usage_capture` has one row (a CHECK): `since`, when usage
  capture is known to be on for this ledger (TimeLayout, from SQLite's clock
  in milliseconds). A new ledger gets its creation time. Tests:
  `TestNewLedgerStartsAtTheBaseline`, `TestSchemaConstraints`,
  `TestRecoveredFromTheCaptureStart`.

- task.R191: `usage_declarations` has the stored declarations (one row per
  distinct stored declaration: three JSON arrays of sorted names,
  `not_counted`, `includes`, `model_unknown`, and `as_observed`; unique as a
  whole); `usage_turns` and `usage_items` have a nullable `declaration`
  reference to it. Two indexes serve the read's range (task.R193):
  `usage_items_at` on an item's time (`COALESCE(observed_at,
  received_at)`) and the partial index `attempts_usage_recovered` on
  `COALESCE(ended_at, created_at)` of the attempts that are prompted and
  ended (the predicates of task.R174's query). A row from before the
  declarations has NULL and reads "not recorded". Tests:
  `TestUsageRowsWithoutADeclaration`, `TestSchemaConstraints`.
- task.R192: A turn row and a reported item name the declaration in effect
  when the ledger recorded them (`harness.DeclaredUsage`, harness.R57), in
  the transaction that writes the row. Equal declarations are one stored
  row; a changed one makes a new row for the later records only, and no
  stored row or reference is ever rewritten. A missing declaration, or a
  form that is not valid, stores the record with no reference: usage is
  never refused for it. A repeat keeps its first reference. Tests:
  `TestUsageDeclarationStored`, `TestTurnUsageReachesTheTaskView`.
- task.R193: `ReadUsage` gives both sources as `UsageRecord`, in one
  snapshot (with `UsageSelection.Wider`, the records of that wider
  range, while the remote count stays of the selection's; usage.R38): the turn rows, the recovered turns, then, without a holder
  and a task, the reported items of the range in the order of their
  times, through `usage_items_at`. An item's time is its observation, else
  its receipt; its session, harness and repository are its series'. A
  recorded item reads `reported`; `unreadable`, `unattributed` and
  `refused` keep their names. Each record has the id of its stored
  declaration (0: none), and the read returns the stored declarations by
  id. Each bound of the range is a direct comparison on the indexed time,
  added only when it is set (`usageRange`), for turns, recovered turns and
  items: a range seeks both of its bounds and does not visit later rows
  (an optional form such as `(?='' OR t<?)` hides the bound from the
  planner). The recovered turns seek their time in
  `attempts_usage_recovered`; without a task or a holder the attempts lead
  the join (a fixed order), with one the task leads. Tests:
  `TestUsageReadBothSources`, `TestUsageRangeSeeksBothBounds`.
- task.R194: With the items, the read returns what the ledger knows of
  them as a source: the first recorded observation of any series, the sum
  of `cut` and of `unkeyed` with the number of series that have one, the
  number of series with the loss state and the first time one was set,
  the time of the loss with no series, and the refused spool entries by
  reason and plugin (task.R184). None is scoped to the range (task.R182, R183).
  Test: `TestUsageItemsSource`.
- task.R205: With `UsageSelection.Delegation` (not with a holder or a
  task) `ReadUsage` also reads the delegated work, in the same read
  transaction (usage.R49): the creation time of the ledger's first task
  (`TasksSince`, "" with none), then each task created in the record
  range (`Wider` when set) with its creation time, profile, whether its
  context is of kind `peer`, its state, its current attempt's result
  outcome ("" without one). Approvals and questions are not read: the
  owner mark was deleted with the count that used it (2026-11-15,
  usage.R71). The index `approvals_task` stays: the ledger's other reads
  of a task's approvals (its owner waits, task.R148) can seek it. Test:
  `TestDelegationRead`.
- task.R206: In the same transaction, each hosted attempt (one with an
  executor session) whose time meets the hours' range (both bounds
  required, else `ErrInvalid`): created before its end and ended at or
  after its start, or with no end; with its creation time, its end (""
  without one), its phase and its executor session. An attempt
  delivered to a connected session has no executor session and is not
  read (amended 2026-11-14). The service decides
  which times are trusted and joins each session's times (usage.R50).
  Tests: `TestDelegationRead`, `TestDelegationReadPlans`,
  `TestDelegationConnectedSessionHasNoHours`.
- task.R207: Three indexes serve the delegated work's reads: `tasks_created`
  on `tasks(created_at, id, context_id, profile, state, current_attempt)`,
  which holds every column of the tasks' read (state and current_attempt
  follow `brief` in the row, and a long brief is in overflow pages that a
  read of a later column loads: 2,000 tasks with briefs of 8 KB took 12.8
  ms without the columns, 3.5 ms with them); `approvals_task` on
  `approvals(task_id)` (questions use `questions_task`); `attempts_span`
  on `attempts(COALESCE(ended_at, '9999'), created_at, ended_at, phase,
  session_id) WHERE session_id IS NOT NULL`, so the hosted attempts of a
  recent range are a seek that reads no attempt row (an attempt's text
  comes before these columns). Without them the plans scan the tasks and
  the attempts and scan the approvals once for each task. Test:
  `TestDelegationReadPlans`.

## Code map

`internal/task/usage.go`: `recordUsage` (called by `apply` in
`sessions.go` for a turn end) and the reads (`AttemptUsage`, the task
snapshot's `AttemptUsage`). `usage_reads.go`:
`ReadUsage`, `usageItemRows`, `usageItemsRead` (task.R173-R177, R193-R194).
`usage_declared.go`: `declarationID` and
`usageDeclarations` (task.R191-R192). `usage_delegation.go`: the
delegated work's reads (task.R205-R207).
