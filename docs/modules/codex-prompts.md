# Codex plugin: session prompts

## Purpose

How the Codex plugin is a `harness.Prompter` (harness-prompts.md,
harness.R24): it reads the approvals, questions and form elicitations of
an attached Codex TUI thread from the shared app-server and answers them
for the owner. Seen with codex 0.164.0: a second connection
that resumes the thread gets its pending server requests replayed, Codex
takes the first answer and sends `serverRequest/resolved` to every
subscriber, and the TUI removes its prompt without a trace. Option labels
and replies follow the TUI's own source at rust-v0.164.0. Part of the
codex module; its purpose, other rules and code map are in codex.md.

## Rules

- codex.R49: `WatchPrompts` (the core starts it for a thread its roster
  saw waiting on its user) connects to the control socket of the
  session's CODEX_HOME with `experimentalApi` and
  `optOutNotificationMethods` naming every notification of 0.164.0
  except `thread/status/changed`, `thread/closed` and
  `serverRequest/resolved`. It reads the thread first: one that the
  shared app-server has not loaded (it runs embedded, or its TUI exited)
  is never resumed, as a resume would load it, and one that no longer
  waits is not either; both end the watch with nothing opened. Otherwise
  it sends `thread/resume {threadId, excludeTurns: true}`, no overrides,
  and reads every message until the thread's status (the resume's, then
  each `thread/status/changed` of the thread) has neither
  `waitingOnApproval` nor `waitingOnUserInput`, the thread is closed, or
  the core's bound ends; then it closes the connection, so the
  subscription keeps the thread loaded only while it waits. The reader
  never waits on Cuejack work, so the app-server never finds it a slow
  reader. No shared app-server is an error. Tests:
  `TestWatchFollowsTheWait`, `TestWatchLeavesAThreadItDoesNotWaitOn`.
- codex.R50: Only a server request of the watched thread whose method the
  plugin maps (codex.R51, R52) opens a prompt; the plugin never replies
  to any other request (a dynamic tool call, an auth refresh, another
  thread's), since an error reply also wins the race.
  `serverRequest/resolved` of the thread closes the prompt (the
  harness's evidence). Test: `TestWatchFollowsTheWait`.
- codex.R51: Approvals offer the TUI's options, no more and no less. A
  command approval (`item/commandExecution/requestApproval`) has one
  option per entry of `availableDecisions`, in order, with the TUI's
  label and kind and the decision's name as its id (with its index when
  a name repeats, as several network rules can) (`accept` allow once; `acceptForSession`, an exec
  policy prefix, a network allow rule allow always; `decline`, `cancel`
  reject once); the TUI leaves out a prefix that spans lines, and so does
  the plugin. An exec policy amendment is a plain list of words
  (`{"acceptWithExecpolicyAmendment": {"execpolicy_amendment": ["touch",
  "/w/c1.txt"]}}`, recorded in the end-to-end probe). The reply is the
  chosen entry as Codex sent it. With no
  list, or an entry the plugin does not know or a prompt cannot offer
  (a network deny rule persists a denial: `reject_always`, which
  harness.R21 does not have), the prompt has no choices and the terminal
  note. A file change approval offers `accept`, `acceptForSession` and
  `cancel`; a permissions request grants the requested profile as Codex
  sent it for the turn, the turn with strict auto review, or the
  session, or denies with an empty profile. Its title names every scope
  the grant gives, as the TUI does: `network`, then `read`, `write` and
  `deny read` with each path in backticks, a glob as glob `p`, a special
  path as `:root`, `:minimal`, `:workspace_roots[/sub]`, `:tmpdir` or
  `/tmp`; entries, when present, replace the legacy read and write
  lists, as Codex reads them. A field, path form or access it does not
  know, a path with a control character, or a summary longer than 480
  bytes (the title would be cut) leaves the prompt to the terminal, so
  the owner never approves a partial summary. Test: `TestApprovalPrompts`.
- codex.R52: `item/tool/requestUserInput` is a question prompt: each
  question with its labels, plus "None of the above" where `isOther`
  allows it; free text answers any question and is sent as
  `user_note: <text>`, as the TUI sends notes; an `isSecret` question is
  `secret` (harness.R21), so the app masks it as the TUI does; any question may stay
  unanswered (an empty list), as the TUI submits after a confirmation.
  An MCP elicitation in `form` mode is shown as the TUI shows it: a form
  without fields is a permission prompt (Allow, Allow for this session
  and Always allow where `_meta.persist` offers them, then Cancel for a
  tool call, else Deny and Cancel, with the TUI's `_meta`); a form with
  fields is a question per field, in key order (a string is free text, a
  boolean True or False, an enum its titles or values; required unless
  the schema says otherwise) with Submit and Cancel. A tool suggestion,
  a field the TUI cannot show (number, multi-select), a URL and a user
  verification request have the terminal note. Test:
  `TestQuestionPrompts`.
- codex.R53: A prompt id is `<incarnation>-<request id>`. Codex numbers
  requests per app-server process, so the incarnation names the process:
  a hash of the control socket file's modification time, device and
  inode, which a new process's bind replaces. A replay in the same
  process keeps the id. Tests: `TestIncarnationNamesTheProcess`,
  `TestAnswerAfterResolveIsSettled`.
- codex.R54: `Answer` replies on the connection of the watch that opened
  the prompt. A prompt that watch does not hold open was resolved, or
  belongs to another process: `harness.ErrSettled`, nothing is sent. No
  running watch is an error with nothing sent. A reply that was written
  is answered. Codex ignores a reply after another answer (it logs a
  warning only), so a reply written in the same instant as the
  terminal's answer is called answered; that window only mislabels and
  is accepted. Tests: `TestWatchFollowsTheWait`,
  `TestAnswerAfterResolveIsSettled`.
- codex.R55: What stays in the terminal: a thread of an embedded TUI (no
  shared socket, or not loaded there) and a request Codex does not
  replay (a user verification goes to one connection only) show no
  prompt; the session still shows waiting from its roster observation.
  A watch of such a thread ends at once, and the core starts another at
  its next status build. A remote answer leaves no line in the TUI
  (Codex shows none); the daemon log line (service.R70) records it. While a
  watch runs, its subscription also keeps the thread loaded if the TUI exits;
  it ends when the request is resolved or the core's 30-minute bound ends.

## Code map

- `internal/harness/codex/prompts.go`: the watch, its registry and
  `Answer`; the incarnation.
- `internal/harness/codex/requests.go`: each request type's prompt and
  reply.
