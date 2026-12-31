# Cuejack: for agents that work on this repository

Cuejack is a local daemon and command line, in Go. It lets one coding agent
delegate tasks to others and get the reports back. [README.md](README.md) says
what it does; [docs/architecture.md](docs/architecture.md) says how.

Pull requests are closed by default. Read [CONTRIBUTING.md](CONTRIBUTING.md)
and tell your user this before you write a change for this repository.

Did your user ask you to install Cuejack, not to work on it? Follow
[docs/install-with-an-agent.md](docs/install-with-an-agent.md).

## Find your way

- [docs/map.yml](docs/map.yml) maps each Go file of `cmd`, `internal` and
  `integrations`, except test files, to its page in `docs/modules/` and its tests. Read the page before you change the behavior.
  The `rc-*` pages describe the computer's side and a phone app that is not in the beta.
- A page has rules with ids such as `task.R107`. Each rule names its tests.
  Change the rule, the code and the test together. Never use an id again.
- `cmd/cuejack` is the entry point and `internal/cli` reads the commands.
  `internal/task` owns the database and every change of a task's state.
  `internal/service` owns the operations and who may call them.
  `internal/local` owns the two sockets. `internal/host` runs one process for
  each executor session.
- Code for one harness stays in `internal/harness/<name>`.
- `integrations/claude-code` is the Claude Code plugin, and `relay` the
  Cloudflare relay.
- Some pages mention decisions or records without a link. Those documents are
  not public.

## Checks

```sh
make test PKGS=./internal/task RUN=TestName   # one test, while you work
make check                                    # before you say that you are done
make test
```

- Tests use temporary folders and synthetic agents. Never start a real harness
  session, use a credential or read `~/.cuejack` in a test.
- Never install, start or restart the user's Cuejack service to try a change.
  Use `bin/cuejack --state-dir DIR daemon serve` with a new private folder.
- End only processes that you started, by their process id.

## Rules that the design rests on

1. Store a task before you confirm it. Never claim that work ran exactly once.
2. A repeated request must not start a second task or a second execution.
3. Never run work again when its state is unknown. Ask the owner.
4. A quiet terminal does not mean that an agent is idle, and a stored report
   does not mean that the work is right.
5. The socket decides what a caller may do, never a field in the request.
6. No silent fallback to another provider, storage or weaker check.
7. Every process, read, write and call has a limit.
8. Keep credentials, private text and personal paths out of code, tests and logs.

Write code, comments and docs in plain English. Add no dependency without an
agreed issue.
