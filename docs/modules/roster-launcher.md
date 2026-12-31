# Agent roster: launcher

## Purpose

Say where an attached session was started ("in Paseo", "in tmux"), so the
owner can find it. Part of the roster module; its purpose, other rules and
code map are in roster.md.

## Rules

- roster.R19: A Claude Code session's launcher is read at each waiter
  registration (`POST /v1/waiters`, claude.R13): the first known app in the
  parent chain of the process at the other end of the agent socket
  connection (local.R37), which is Claude Code itself. One bounded `ps -A -o
  pid=,ppid=,comm=` (2 s, 8 MiB) in the registration request gives the
  table; under heavy load it can be unknown. The walk stops at pid 1, a pid
  not in the table, a loop or 64 hops. Known apps, by the outermost `.app`
  bundle of the command or the command's name: Paseo (`Paseo.app`, `Paseo
  Daemon`, `Paseo Supervisor`), Terminal, iTerm2, Ghostty, WezTerm, Warp, VS
  Code, Cursor, cmux, kitty, Alacritty, GNOME Terminal, Konsole, tmux (a
  detached tmux server is the shell's parent, so it wins over its client's
  terminal) and ssh (`sshd`, `sshd-session`). A failed or cut read, no peer
  pid or no known app is unknown (`""`), never a guess. The caller holds the
  connection open during the read, so its pid is not reused. Each
  registration replaces the stored launcher (the column `agents.launcher`,
  at most 32 bytes), an unknown one too; other registrations (a Codex
  thread's first call, enumeration) leave it. Codex threads have none: on
  the shared app-server their MCP server is a child of the app-server, not
  of the TUI. The owner's views carry it as `launcher` (`agent show`, `agent
  list` JSON, the status snapshot, status.R13, the menu bar, menubar.R21);
  agent-socket views and agents' tool text do not. Tests:
  `TestLauncherFromTheParentChain`, `TestLauncherIsTheNearestKnownApp`,
  `TestUnknownLauncher`, `TestParseKeepsNamesWithSpaces`,
  `TestFailedReadIsUnknown`, `TestLauncherRecordedAtRegistration`.

## Code map

`internal/launcher/launcher.go` reads the table and walks it;
`internal/service/launcher.go` asks it for the registering process;
`internal/task/agents.go` stores it; `internal/local/peer.go` gives the
peer pid.
