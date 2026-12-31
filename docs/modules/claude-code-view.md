# Claude Code plugin: the view

## Purpose

Show the owner, inside the Claude Code session they orchestrate from, what
the tasks that session delegated are doing (decision "The TUI is dropped":
provider integration first). The Mod draws a band above the prompt and the
`/cuejack-ui` pane, on the terminal, the desktop app, VS Code and mobile.
It reads the agent socket as the session's originator, `claude:<session
id>`, so it sees only this session's tasks; executors of other sessions
stay invisible. Part of the Claude plugin; its purpose, other rules and
code map are in claude-code.md.

## Rules

- claude.R19: The band (`AbovePrompt`, all four surfaces) reads `GET
  /v1/tasks?asking=true&originator=` (its open tasks, with those signed whose
  request waits, service.R16; one page) and draws nothing without an open
  task, during a survey, or in an executor session (claude.R2). An agent is a
  context; its most urgent open task supplies its card, word and time: who
  waits for the owner first, then who waits for anyone else, working, queued,
  ended, the newest first in each. A task's card is that of the open request
  the list shows it by (`request`, service.R232), whatever the task's state,
  else its state's (`cardOf`, `stateCard` in `view.js`), with the faces and
  words of the notice rows (claude.R123, R124). Gold and `needs you` are only
  the list's `wait` `owner`, in a read that answered; any other request is
  `info` and counts as waiting, also one that is known only from the task's
  state or from a signed task's place on the list. So a request that outlives
  its task waits and is not to sign. The band is one row: the card mark, then
  for at most three agents a card one row high, the name, `Approval`, `queued`
  or another word where the card alone does not say it, the title where 14
  cells are free, and the age; `+N` for the rest; at the right the pile of
  ended tasks, quiet: `N to sign`. While one needs the owner, and the band may
  take two rows, its card stands on both, with its name, that request's word,
  the title where 4 cells are free, the age and `[ Open ]` above the others. A
  name is the executor's nickname with `@<machine>`; without one a swarm's
  finalizer, a peer's handle, or the profile or harness. An age counts from
  the request's own time (none when nobody knows it), else the report or the
  end, else the creation, to one time that band and pane share (`now` of the
  view's state, moved only forward in a session, by each read of the list and of
  the transcript), so both say the same age. Under 75 columns the word Cuejack, `to sign` and the
  button go; a name that finds no room is counted in `+N`. A press on a name
  opens the pane with that agent selected, elsewhere as it was. After a failed
  list read (the first already) the last rows stay without gold, numbers or
  ages, and the band says `not read`; a list that goes on past its page, or
  whose other machines' lines are cut (`remoteMore`), counts `N+`. The mark
  is the card mark, a white card with a `brand` star and on light
  a `border` edge, with the gold badge while a card is gold; it does not say
  whether a task works: an Image (a shipped PNG, two columns by one row) on a
  terminal that paints pictures, else `✱` in `brand`; the same drawing as an
  Svg on the desktop app, VS Code and mobile. `theme` `light` or `light-*` is light;
  dark, unknown or unreadable is dark; a change redraws. Plugin tests "band",
  "band and pane say one age…", "a read whose time comes late…",
  "card marks", "pictures" and "every state has its card…"; Go test
  `TestMarksHaveABrandStar`.
- claude.R20: The pane (`/cuejack-ui`; the skill keeps the name `cuejack`) is
  sized to its `bodyColumns` and `scroll.bodyRows`, never the terminal's. An
  unplaced pane (`isPlaced` false) reports the engine's reason; else the
  command only suggests widening a narrow window. The header has the hand of
  the agents in play (a pane under 24 rows: the card mark), their counts (`1
  needs you · 1 waiting · 3 working · 1 queued`, from the last left out where
  they find no room) and the pile to sign. Below, the agents in play, then the
  ended ones under `To sign N`: a row has the card's mark, the name, the
  title, the word where the mark alone does not say it, and the age. One
  budget (`placeOf`) shares the rows that the selected task leaves: each list
  shows a part from the place the owner paged to, brought back into range when
  the list or the room changes, and the selected agent (and its selected task)
  always, in the list's order. Agents who do not need the owner give way
  first, then the ended ones (at most four; in a pane under 24 rows one, and
  the selected), then the owner's; two rows of a list stay. A list that leaves
  some out has a row `▸ N more` of its own, N the rows after the part that are
  not drawn, so paging reaches every one. An agent with more than one open
  task lists them below its row when selected, newest first, at most six (two
  in a low pane). Selecting an agent selects its most urgent task; a selected
  task that goes away or is signed is replaced only by its context's most
  urgent open task, else the selection is empty. Another agent's transcript
  and controls load only when the owner selects it; poll results keep the
  selected agent and task and the paged part. The transcript comes from `GET
  /v1/watch?task=&detail=full` only while the pane is open, one read at a
  time: the first a snapshot, later ones waiting at most 5 s from the cursor,
  at most 100 lines each (service.R21). A read whose task, pane or session
  changed meanwhile is dropped and the next one starts from a snapshot, so a
  new selection shows within 5 s. Errors back off as the notice poll does
  (claude.R4). A failed read keeps the task's transcript, draws its error
  after it (`Cannot read activity: …`, in place of "Waiting for activity…"
  when there is none) and retries from a snapshot; the next page that applies
  removes the error. The error belongs to its task's feed, so it never shows
  for another selection. An entry of kind `activity_deleted`, the item of a
  retention cut (service.R81), is folded as the feed's other entries and drawn
  whole, not cut at the pane's width. The view keeps 300 items per task and
  4000 characters per text and strips control characters from executor output.
  The selected task has its card, name, word, age, model and effort, and its
  title; then its open request as a block (R21); then, ended, its report: the
  summary, at most four findings, the gravest first, then the counts of
  findings, commits, run time, `signed`, age, head, profile and workspace (the
  workspace only when it differs from the title). A report without findings
  says nothing of them: the read cannot tell none from not said. The
  transcript of an ended task is behind `Open activity`; any other task's
  follows, with an input that messages it (`POST /v1/tasks/{id}/message`)
  while it is submitted, working or input-required; mobile has none. The pane
  signs nothing: that is the orchestrator's work. A pane under 24 rows leaves
  out blank rows, profile and workspace, and the title above a request. What
  does not fit makes the tree taller, and the engine scrolls it. A press acts
  on the task it was drawn for, with the state it names. A failed list read:
  `The last read failed.`, as in R19; before the first read the pane says
  `Reading the tasks…`. Plugin tests "pane": snapshot and cursor deltas,
  sub-rows and selection, paging on all four surfaces, "one budget places…",
  "of thirty gold agents…", "a press names…", "a request outlives its task…",
  removal and signing of a selected task, rapid selections and a closed pane,
  failed watch reads (with and without a transcript), a read that fails after
  another task was selected, a report with its findings, and "nothing is
  taller than the pane…".
- claude.R21: The pane answers no request (the owner, 2026-12-22): it has no
  Allow, Reject, answer or decline, no form and no command to copy. The owner
  acts in the menu bar or on the phone, the orchestrator with its tools. The
  selected task's open request, the one the list shows it by, is a block: its
  kind, whom it waits for (`needs you`, `waits for the orchestrator`, `waits
  for an answer` when that is not known) and since when; then what it asks,
  whole: an approval's title and detail (host.R39, `GET
  /v1/approvals/{id}?originator=`), a question's message, link and fields (one
  alone only with its choices; `GET /v1/questions/{id}`); where the owner can
  act when it waits for the owner (`placeToAct`): `Open it in the Cuejack menu
  bar, or run cuejack approval list.` (`question list` for a question, `task
  list` for uncertain work); and `+N more requests`. The
  request is read, at most 2 s, before the list that names it is shown, in one
  state write, and the newer read wins (`heed`): an escalated one waits for
  the owner, a decided or ended one is `settled` and waits for nobody: a task
  whose only request it was does not count as waiting, and an ended one is
  there for its report alone, signed not at all. An answer about another id,
  and a failed read, say so in place of the text; the list's facts stay.
  Another machine's request is not read here: the block names the machine
  before the place. What nobody could read is not known, never nothing: `What
  it asks is not known.`, or on a working task `Whether it asks for something
  is not known.` Plugin tests "a request is shown whole…", "the newer read of
  a request wins…", "who a task waits for, when nobody could read it…", "the
  owner is sent to a place that can act…", "a signed task whose link is
  settled meanwhile…", "what a request asks is whole…".
- claude.R22: The view reads again at once when the notice poll returns a
  notice, after a Cuejack tool call, after a press, and when a transcript
  read carries a status change; else every 20 s. A task of this session that
  reaches completed, input-required or failed is toasted once with its
  name, word (`done` for the common good end) and title;
  the first read of a session (also after `/clear`) toasts nothing. The view
  serves one session at a time: an epoch moves at `session.end` (`/clear`)
  and, once, when anything first sees a new session id. Every request
  start, state write, note, toast and error report first reads the session
  id (so it sees an id change), then checks the identity (session id and
  epoch) synchronously, in the same continuation as the effect
  (`identityGate`), and is dropped on a mismatch; a drawing that fails the
  check draws empty. A request already started at a session end is not
  recalled; its result is dropped by the next effect's check, and a state
  write that a session end overtook is undone by emptying the view. Rows
  carry the session they were read for; a drawing shows only its own
  session's rows and checks its identity again before it returns its tree.
  The ended session's tasks are never read again. After three failed reads
  the pane says the daemon is unreachable. Plugin tests "a task that
  completes is toasted once", "a task-list read delayed across /clear…",
  "rapid selections and a closed pane…", "a seventh task is reachable…", and
  the "session boundaries" tests (a drawing of each
  component, a providers read, a list read across an id change, a failed
  read and a held post across /clear, and "a session end
  between the check and the effect").
- claude.R23: Only small tiles (a card's cells) may have a background
  colour, never a row, a band or a panel (a transparent terminal shows
  through). Claude Code 2.1.296 paints none
  either: a docked pane has no frame or fill, an inline one a round
  border (dim unless focused). A focused Button is drawn inverted by the
  engine; the tree cannot change that. The state the view draws from is
  declared in the plugin's state contract (`types/index.d.ts`), which
  `make check` validates with `claude plugin validate`.

## Code map

- `integrations/claude-code/plugin/hooks/register.js`: the view's state
  (`$.state`), its two read loops and its render and command hooks; `$`
  stays in this file (the engine follows `$` only within one file).
- `integrations/claude-code/plugin/hooks/view.js`: its pure parts (rows,
  models, ranking, toasts, the transcript fold, approvals, questions, the
  identity gate).
- `integrations/claude-code/plugin/hooks/draw.jsx`: the trees, from a
  surface's element table and handlers.
- `integrations/claude-code/shared/`: the card modules of both plugins
  (claude.R124).
- `integrations/claude-code/plugin/hooks/marks.js` and `assets/mark*.png`:
  the card marks.
- `integrations/claude-code/plugin/types/index.d.ts`: the state contract.
- `integrations/claude-code/plugin/tests/view.test.ts`: plugin tests.
