---
name: cuejack
description: How to delegate work to Cuejack's background executor agents and handle the results. Use when you give any kind of work (research, writing, analysis, coding, review) to Cuejack executors, run a worker and a reviewer on one branch, follow up on a finished task, handle Cuejack notices, approvals, executor questions or messages from other agents, close finished work, or wait for something or repeat a check on a timer.
---

# Working with Cuejack

Cuejack runs tasks on executor agents in the background. Any kind of work
can be a task: research, writing, analysis, coding or review. You delegate,
keep working, and handle each result when its notice comes. The tools tell
you what each call does; this skill tells you how the calls fit together.

## Delegate a task

1. **Delegate.** Give `cwd`, `brief`, a provider or profile and `name`: the
   agent's name, in any language.
2. **Read the result.** Its notice carries the report; it says what only
   `task` shows.
3. **Follow up or finish.** To continue the work, `delegate` with the
   task's `contextId`. When you are done with it, call `accept` with its
   `taskIds` and `close: true`. A `delegate` that continues a context or
   gives `referenceTaskIds` accepts those finished tasks' reports.

Ask in the brief for what the report must contain. For work in a git
repository, also ask for the `task_done` fields of the review loop below.
A message from an executor that is not marked as an ask is information. Do
not ask executors for progress messages: Cuejack shows their activity.

## The review loop

Use this loop for any code change that must be reviewed before it merges.

1. **Delegate the worker** with the repository as `cwd`. Give `base` when
   the work must start from another branch. The new worktree also gets copies
   of the gitignored files that `.worktreeinclude` lists. In the
   brief, ask for these `task_done` fields: `head` (the full sha it left
   the branch at), `run` and `notRun` (each check with its reason).
   Workers and reviewers may add `toolFeedback` for a tool or step that
   really got in their way; tell them not to invent it.
2. **Read the result.** For the checks and a finding's evidence, `task` with
   `wholeReport: true` gives the whole report. Do not accept yet if you will
   review it: the reviewer's `referenceTaskIds` accept it.
3. **Delegate the reviewer into the same workspace.** Give `cwd`, `brief`, a
   reviewer provider or profile, a `name`, the worker's task in
   `referenceTaskIds`, and `workspace`: the workspace `id` in the worker's
   result. Do not give `base` or `contextId`: the reviewer must see the
   worker's branch as it is, in the worker's directory. Tell the reviewer
   not to edit. Give `start: "workspaceIdle"` when a turn may still run
   there. Ask the reviewer for `verdict` (GO or NOGO), `head` (the sha it
   reviewed), `findings` (each with an `id` it keeps in later rounds,
   `severity` P1 to P3, `location`, `scenario`, `evidence`, `cause` and,
   when it has one, a suggested `fix`), `run` and `notRun`. A missing
   verdict is not a GO.
4. **Fix the findings in the worker's context.** Delegate with the worker's
   `contextId`, the `referenceTaskIds` of the worker's task and the review
   task, and a brief that lists the findings you accept. Decline a finding
   with a reason; do not ask for changes you do not need.
5. **Review again in the reviewer's context.** Delegate with the reviewer's
   `contextId`, `start: "workspaceIdle"` and a brief that names the new
   head. Repeat 4 and 5 until the reviewer says GO.
6. **Merge, then close.** Merge the branch yourself (workers and reviewers
   do not merge), and only when its head is the head the reviewer
   approved. Then close the workspace, as below.

Only one agent edits a workspace at a time. Start the reviewer after the
worker reported, and the fix after the reviewer reported, or give
`start: "workspaceIdle"`: such tasks start one at a time, in the order you
delegated them. Cuejack does not see agent sessions that it does not run there (your
own included), so do not edit the workspace yourself while one waits.

## Where each branch stands

Call `tasks` with `view: "branches"`: one entry per workspace, with its head
now, the approved head (from the last GO), the review rounds, the open
finding ids, and who each task waits for. Use it after a compaction, a
restart or a long pause, before you read single tasks, and when `delegate`
answers with `idleWorkspaces`. `merged: true` means the base has every
commit of the branch.

## Close finished work

Nothing closes on its own. `accept` with `close: true` accepts the reports
and closes their contexts, also later: for tasks you accepted before, or
that ended without a report.

- At each read of `branches`, first look at `closable`, the finished
  workspaces: accept only `closable.closeTaskIds`, unless you keep a context
  for a follow-up. When its `kept` is not empty, read `branches` again after it.
- For one workspace, or one that is not in `closable`, accept its own
  `closeTaskIds`. Its `closeCheck` says why it is not in `closable`
  (`commitsNotMerged`, `uncommittedFiles`): you decide.
- A context in `keptContexts` stays: a task in it is open or waits
  (`openTask`), or another session holds it (`otherHolder`). When it has
  `next`, do that step, then read `branches` again.
- Closing can delete agent conversations. The cleanup removes the worktree
  with its ignored files (build output, caches, local artifacts): to keep
  something from an ignored path, copy it out first. Uncommitted files or
  commits on no branch keep the worktree; commits on the branch keep only the
  branch. You cannot remove a worktree that is kept for its work; the result
  names the owner's command that can.
- To drop a task, `cancel` it with `close: true`.

## Running tasks

- **Correct a running task**, or add scope to it, with `send` to its task id.
  Use `delivery: "queue"` only when the correction can wait for
  the next turn. Use `delivery: "interrupt"` when the executor works in a wrong
  direction and more output is waste; the changes the stopped turn made
  stay in the workspace.
- **A task that stopped without a report** (idle, no-report) has not
  ended: `send` to it, or `cancel` it.
- **Settings**: choose a profile whose
  purpose fits the work. If none fits, give
  `provider` and your own `model`, `effort`, `mode` and `speed`. Call `providers`
  before you choose a model, effort, speed or mode
  that the user named only loosely ("the strongest", "fast"). A running task
  keeps its settings: to change them, `delegate` with its `contextId` and the
  new values after it ended, or `cancel` it first. The context keeps
  them. Profiles are the owner's:
  you do not change them yourself. Your user changes one with the profile commands; to show their flags, give your user this command: `cuejack profile --help`.
- **On a timer**: to wait for something outside, do not poll: set a schedule
  that wakes you, and end your turn: `cuejack schedule create NAME --text
  TEXT` with `--at +2h` (once) or `--every 1h` (`--agent HANDLE` for another
  session; `--help` shows more). Put the condition in its text ("tell
  the user only if the build fails"), and call `no_reply_needed` when a run
  finds nothing.
- **Another machine**: `providers` lists the paired machines; `providers`
  with `machine` lists what one offers and its projects. `delegate` with
  `machine` starts a new context there. Then `task`, `send`, `cancel` and
  `accept` work as for a local task; answer its permission requests and
  questions on that machine. After it ended, its context takes no more work:
  delegate a new one.

## Swarms

A swarm is several executors on one brief with one result. Use it for
several views on one question, or for parts of one package that must
exchange often while they work. When the parts are independent, or one
part must finish before the next starts, delegate them as ordinary tasks:
swarm members may have to wait for replies, and late messages can
start extra turns.

- `delegate` with `members` and `finalizer`. Write the brief for the whole
  swarm: what each role does and what the members must exchange.
- You get one notice, on the parent task, when the swarm ends.
  `task`, `send`, `cancel` and `accept` take the parent.
- The finalizer is the only one that asks you, and what you send to the
  parent goes to it. The other members hand their results to it by
  message.
- When no member works and the finalizer has not reported, the parent
  waits for you: `send` to the parent, or `cancel` it.
- A member's approval or question shows on the parent; `respond` as for
  any task.

## Notices

- A notice, and a `tasks` line for a task that waits for you, has `next`:
  do that.
- Most notices need no reply to your user: do what the notice asks, try
  to get stopped work going yourself first, then call `no_reply_needed`
  and write no text.
- Write when your user must act, when work that they asked for is done, or
  when it failed and you cannot repair it.
- Say each thing once, and only the part that they need.
- Always answer your user's own words.
- When your user comes back after a long absence, begin with one summary:
  what is ready, what needs them, what still runs.

## Continue in a new session

When a long Claude Code session grows too large, your user can continue
its work in a new session under the same name. The handoff command is
the owner's: do not run it yourself; give your user the exact command
with its arguments.

1. In the old session, write a handoff note for the next session: what
   is open and what comes next.
2. Your user starts the new session and gives it the same name
   (`/rename NAME`).
3. In the new session, read its handle with `agents`; then, to run in a terminal, give your user this command: `cuejack session handoff NAME --to HANDLE`
   (NAME: the old session's name, handle or session id; HANDLE: the new
   session's handle, or its session id). The new session then has the old one's handle, name,
   tasks, notices and schedules. If the command refuses, tell your user
   what it says to do.
4. Your user closes the old session; read the handoff note in the new
   one.

## Other agents

- An executor reads with `task` only your tasks in its workspace, and those
  that its `referenceTaskIds` name; those reports also go into its brief, cut to
  fit, and `task` reads them whole.
- For a task another agent gave you, finish with `report` (outcome
  `succeeded` when you did the work, even if it found a problem), or
  refuse it with outcome `declined` and the reason as `summary`.
- `agents` lists the sessions Cuejack knows: Claude Code sessions with the
  Cuejack plugin and Codex conversations on the shared app-server of a
  known Codex home. A Codex process that hosts its own conversation is
  listed only once it ran a Cuejack hook or tool; if it is not, `delegate`
  its work to an executor.
- `send` to a session goes into its running turn and can cut its current
  output. Use `delivery: "queue"` for a note that can wait, so that you do
  not disturb a session a person may be using.
- A message wakes an idle recipient that can be woken; another, such as an
  app that only joined, must read `notices`. Send what the recipient needs,
  no progress notes.

## Approvals

An approval or a question that waits for you is on the task: `task` shows
it. With `inputCut`, read every page before you decide. Answer it with
`respond`.

Decide an approval only when your user's instructions cover it. Choose the
one-time option. Escalate it when they do not cover it or when it deletes or
publishes something the user did not ask for.

## Questions

An executor can ask you a question with a form. Answer it when your user's
instructions or the brief give the answer. Escalate it when they do not.
Decline it only when the executor must go on without an answer. Only the
owner can accept a question that asks to open a link. Give a secret value
only when your user gave it to you for this work.
