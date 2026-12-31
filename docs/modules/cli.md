# CLI

## Purpose

Give humans and scripts noun-verb commands over the service operations, plus the
daemon, host and MCP entrypoints. Agents use the originator MCP server
(`cuejack mcp`, see the mcp module); the CLI calls the same operations through
the typed agent- or owner-socket client.

`cuejack help` lists every noun and verb (cli.R3).

Rules for `task delegate`, its options, key and printed workspace (R25,
R29, R35, R37, R49, R50, R130) are in cli-delegate.md.

## Rules

Rules for watch output (R28, R32, R40, R41) are in cli-watch.md.
Rules for `mcp` and `integrate` (R24, R27, R30) are in cli-integrate.md;
rules for `service` and `profile check` (R38, R39) are in cli-setup.md.

- cli.R3: Unknown commands, unexpected positional arguments and missing required
  flags fail before contacting the daemon. Help and version work without one; a
  noun without a verb prints that noun's commands and fails, except a noun
  that is itself the command (`status`, status.R1). A command that
  takes one id (`task show|watch|cancel|accept`, `session close|watch`,
  `approval show`, `agent show|forget`) also takes it as its one argument, before or
  after the flags; the argument and the id flag together fail. `help` lists
  every registered noun with every verb (a verbless noun on its noun's line). Tests:
  `TestHelpAndInvalidArguments`, `TestHelpListsEveryCommand`.
- cli.R33: `version` (or `--version`, `-v`) prints the version `make build` stamps
  (`-X main.version=$(scripts/version.sh)`, testenv.R77). A build without
  the stamp prints `dev+<12-hex revision>[-dirty]` from the VCS settings Go
  records, or `dev` without them. Test: `TestBuildVersion`.
- cli.R17: Each command picks its socket by role. `admin` commands use the owner
  socket. Commands that take a role act as the owner (the human at the
  terminal) unless `--originator ID` is given, which uses the agent socket
  for that originator: `task list|show|cancel|accept|watch`, `session
  adjust|close|watch`, `approval list|show|decide` and `agent list|show`
  (service.R8). `--owner` is still accepted and changes nothing;
  `schedule` has its own default (cli.R144). `task
  delegate|message` and `inbox list|ack` need `--originator`; `inbox
  digest` uses the owner socket.
  `provider list` and `daemon status` use the agent socket. Daemon errors print as
  `cuejack: CODE: MESSAGE` with a nonzero exit. Tests: `TestNounVerbCommands`,
  `TestHelpAndInvalidArguments`.
- cli.R63: `task accept TASK --close` accepts the report and closes the
  task's context if no task in it is open, through the MCP accept's call
  (`AcceptTasks`, service.R40, `POST /v1/tasks/accept`): also for a task
  accepted before, and for one that ended without a report (its line
  keeps the conflict; the context still closes). It prints the task's
  line, then each context: closed as `session close` prints it, with the
  workspace and the `harness session` outcome (cli-session-cleanup.md),
  "stays open: open tasks …", or its error. When the task has an error
  (a running task without a report, one that ended without a report, an
  unknown id) and no context closed (it stays open for a sibling task, or
  its close failed), it prints those lines and fails with the task's
  error. Without `--close` it only accepts. The help of `--close` says
  that the cleanup removes a worktree no open context uses with its
  ignored files. Tests: `TestNounVerbCommands`,
  `TestAcceptCloseHelpNamesTheCleanup`.
- cli.R19: `admin resolve` requires `--task`, `--generation` and `--reason` (the
  evidence); it stops nothing itself. `--confirm-stopped` adds the owner's
  assertion that the work stopped, which the host accepts only for processes it
  could not observe. `approval decide` takes exactly one of `--option` or
  `--escalate`. Test: `TestHelpAndInvalidArguments`.
- cli.R31: `admin release-digest` requires `--digest` (an id from
  `integrate status`) and `--reason`, the owner's confirmation that the
  session never received it (service.R24). Tests: `TestHelpAndInvalidArguments`,
  `TestNounVerbCommands`.
- cli.R36: `inbox list`
  shows a message notice as its sender and first line, and a `dropped` one as
  its `detail`; `--json` has the full
  text of a message, and of a `dropped` one the `detail` alone. Tests: `TestHelpAndInvalidArguments`, `TestNounVerbCommands`,
  `TestInboxNamesTheReplyRoute`.
- cli.R133: `inbox digest DIGEST` (owner socket only, no `--originator`)
  reads one digest by the id that ends its pushed text (service.R215):
  `--json` gives the typed view, the text form a line per notice with its
  evidence. Reading changes nothing. A missing id, a second id,
  `--originator` and `--owner` are refused before any socket call. Tests:
  `TestInboxDigestArguments`, `TestNounVerbCommands`.
- cli.R134: `session view [--session ID]...` (owner socket only, no
  `--originator`) reads the session view (service.R218): each `--session`
  is a harness session id; none lists every session with something to
  show. `--json` gives the typed view, the text form a line per session
  (id, harness, handle, state, open tasks, notices, the newest notice,
  the binding in the JSON's words: `bound`, `retired, role served by ID
  (HANDLE, NAME)` with the session that serves the role now (`servedBy`,
  the end of a chain of continuations: in A → B → C both A and B name C)
  and the role's handle and name, the name only when there is one, or
  `-`; the immediate successor is only in the JSON), `unknown` for an id the ledger
  does not know. Reading changes nothing. A positional argument and
  `--originator` are refused before any socket call. Tests:
  `TestInboxDigestArguments`, `TestNounVerbCommands`,
  `TestSessionViewTextNamesTheSuccessor`.
- cli.R136: `session handoff FROM --to TO [--key KEY]` (owner socket
  only, no `--originator`) continues session FROM (handle, name or
  session id) in TO (handle or session id) (service.R226) and prints
  which session now serves which handle and name, with the key. Without
  `--key` it makes a new key; a retry with the printed key returns the
  recorded answer. A missing FROM or TO and `--originator` are refused
  before any socket call (the skill's wording: mcp.R50). Tests:
  `TestInboxDigestArguments`, `TestNounVerbCommands`.
- cli.R21: Output is human-readable text by default and the service's JSON views
  with `--json`. `--state-dir` precedes the command; the default state is
  `~/.cuejack`. Tests: `TestNounVerbCommands`; validation: `scripts/smoke.py`
  (`--json` throughout).
- cli.R22: Flags have one meaning each: `--originator` (whose tasks), `--owner`
  (owner socket, the default), `--task`, `--context`, `--notice`, `--approval` (ids),
  `--reason` (an explanation for the record), `--waiting` (the input-required
  reason filter), `--profile` (a profile name), `--provider` (a provider name). There is no `--id` and no flat
  command. Commands live in one file per noun and register themselves, so a
  feature adds its command in its own file. Test: `TestHelpAndInvalidArguments`.
- cli.R23: `inbox list` reads the pending notices without acknowledging them;
  `--wait` (at most 1m) waits for the first. `inbox ack --notice ID` (repeatable)
  acknowledges. `admin settings` shows the settings. With a change, it patches
  the revision it just read, so a concurrent change conflicts instead of being
  overwritten. The changes are `--nested-delegation true|false`,
  `--enable`/`--disable PROFILE`, `--enable-push`/`--disable-push PLUGIN`
  and `--default-mode PROVIDER=MODE` (`PROVIDER=` returns to the Cuejack
  default; discovery.R7), each repeatable; it shows each provider's default
  mode with its source and mark. Tests: `TestNounVerbCommands`,
  `TestHelpAndInvalidArguments`.
- cli.R26: `task list` shows open tasks unless `--all`; `task list` and
  `approval list` print one page and a `more: --cursor C` line when another
  follows, and take `--cursor`. An approval's row shows its detail
  (host.R39), else its title. A canceled task shows its cancel basis
  (`canceled (closed without stop evidence)`), and a report that came after
  it ended reads second, as `late report: <outcome>: …` (`task show`: a
  `late report` row first), never as the task's outcome (peer.R6). Tests:
  `TestNounVerbCommands`, `TestCanceledTaskWithLateReport`,
  `TestApprovalListShowsDetail`.

- cli.R34: `agent list` and `agent show --agent HANDLE|NAME` take `--scope repository|machine` and `--cwd`
  (default: the current directory) for the repository, which `agent list`
  prints first as `repository`; `agent list --gone`
  includes agents that ended (roster.R7–R9). Tests: `TestNounVerbCommands`,
  `TestHelpAndInvalidArguments`.
- cli.R42: `task show` and `agent show` print a no-report task's
  `reasonDetail` and one plain line for its activity after idle: "N activity
  lines arrived after the turn ended, the latest at T" (service.R30). Test:
  `TestIdleDetailAndActivityAfterIdle`.

- cli.R43: `question list|show|answer` take the agent or owner socket like
  `approval`. `show` prints the message, link or form field by field with
  what each accepts, as terminal-safe text. `answer` takes `--content JSON`
  or `--field NAME=VALUE` (repeatable), typed by the form (numbers,
  booleans, comma-separated lists); `--field NAME=-` reads the value from
  one line of stdin, so a secret stays out of argv; `--decline`,
  `--escalate`; a URL question's accept has none. Tests: `TestFormContent`,
  `TestFormNumbersAreExact`.

- cli.R44: `workspace create NAME` (agent with `--originator`, else the
  owner; `--cwd`, default the current directory, `--branch`, `--base`,
  `--no-worktree`, `--key`), `workspace list` (`--all`), `workspace show
  REF` and `workspace close REF` (the owner's `--force`) call
  service.R38, R39 and print the
  workspace: display name with its name, kind, state, path, branch,
  detail, users, and the creator for the owner. Test:
  `TestNounVerbCommands`.

- cli.R135: `workspace list` (owner) prints, after the workspaces, each
  untracked entry (service.R222) on one line of facts: path (quoted with
  its bytes when one safe line would change it), kind, size (`>=` and
  why when a lower bound), change time, then `git worktree of REPO`,
  branch or detached, locked, `merged into BASE` and `clean` as yes, no
  or `unknown (why)`; `not a git worktree` only when every listing was
  read whole, else `git worktree: unknown (why)`; an unreadable entry
  says `unreadable:`. It prints no command. A cut read prints `untracked:
  the read is incomplete: WHY`, also with no entry. `--json` has
  `untracked` and `untrackedCut`. Test: `TestWorkspaceListShowsUntracked`.

- cli.R45: `menubar` admits one process per state directory before AppKit.
  launchd uses --wait-for-instance for explicit installation handoffs; a
  successful bundled install commits its handoff outcome before exiting its
  caller so launchd
  takes over. A no-op reinstall in the current launchd instance keeps it running;
  replacing its own job requires the CLI. Ordinary duplicates exit successfully
  without a GUI. Test: `TestMenuBarInstallHandoffMatchesActualJob`.
  `menubar` runs the native owner interface on macOS and fails
  clearly on Linux. Launching the bundled binary without CLI arguments
  enters menubar; explicit CLI commands retain their behavior. Bundled
  `service install` installs both launchd jobs; status includes the menu
  bar job; uninstall removes it. Unbundled installs remain daemon-only and
  print the bundle upgrade command. Menu bar service controls reuse the
  same command preflight and manager path after showing the action.

- cli.R46: `agent forget HANDLE|NAME --reason TEXT` (or `--agent`) uses only
  the owner socket and rejects `--originator`. A handle resolves anywhere;
  `--scope repository|machine` and `--cwd` (current directory by default)
  resolve a unique name, including gone entries for retries. It records the
  owner's reason (roster.R17), prints the handle as `gone`, and supports
  `--json`; `agent show` shows the most recent forget reason and time. Empty,
  blank, oversized or NUL reasons fail before contacting the daemon.
  Tests: `TestNounVerbCommands`, `TestHelpAndInvalidArguments`.
- cli.R85: A refused command whose service error carries a next call
  (mcp.R92) ends its error with `Next:` and the command that does it,
  with this invocation's routing: its `--state-dir` (resolved) when one
  was given, and its `--originator`; the action carries neither:
  `task delegate --context ... --ref ... --brief TEXT` (or `--profile
  PROFILE` without a context), `task message`, `task show`, `agent list
  --scope machine`. A call without a command gets no line; the error's
  words say it. The test runs the printed command. Tests:
  `TestNextCommand`, `TestNounVerbCommands`.
- cli.R129: `task show` says when the answer was cut for size
  (`cut: true`, a paired machine's bounded answer, federation.R12): a
  row `cut` with "This view is not complete: the task's machine cut
  text to fit its answer. The whole text is on that machine." A view
  without lines is then not read as a task without activity. Test:
  `TestTaskViewSaysASizeCut`.

## Code map

- `cmd/cuejack/main.go`: process signals and exit status.
- `internal/cli/cli.go`: dispatch, the command registry, help, shared flags, socket choice and output.
- `internal/cli/integrate.go`: the `integrate` commands; each harness's part comes from its plugin (harness-integration.md).
- `internal/cli/tasks.go`: `task` and `inbox` commands; request key minting.
- `internal/cli/approvals.go`: `approval` commands.
- `internal/cli/questions.go`: `question` commands.
- `internal/cli/sessions.go`: `profile` and `session` commands.
- `internal/cli/workspaces.go`: `workspace` commands.
- `internal/cli/admin.go`: `admin` and `daemon` commands.
- `internal/cli/host.go`: `__host` and `mcp` entrypoints.
- `internal/cli/agents.go`: `agent` commands (mapped to the roster module).
- `internal/cli/watch.go`: `task watch` and `session watch`, the watch loop and its plain-text printer.
- `internal/cli/transcript.go`: the `--full` renderer: entries, safe text, wrapping, styling.
- `internal/cli/term.go`: terminal detection and width.
