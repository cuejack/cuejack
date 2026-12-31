# Contributing

Thank you for your interest. Cuejack is built with coding agents, and it is
small on purpose. That decides how contributions work here.

## Issues are open

A clear issue is the best help. For a fault, please give:

- what you did, what you expected and what happened;
- `cuejack --version`, and the lines of `cuejack service status`;
- your system, and the versions of Claude Code or Codex.

Read the text before you post it, and remove names, paths and private text.
For an idea, describe the problem that you have, not only the solution. Report
security faults in private: [SECURITY.md](SECURITY.md).

## Pull requests are closed by default

Please open an issue before you write code. A pull request without an agreed
issue is closed, also when it is good. This is not a judgment of your work.
Each change needs a review, tests and years of care after it, so we cannot take
every change.

If we agree in the issue that a pull request helps, it is opened. Then:

- We may change your code before it goes in, so that it fits the rest.
- This repository is an export of a private one, with one commit for each
  release. Your change goes into the private one first, with your name as
  co-author, and comes out with the next release. We then close the pull
  request with a link to that release.
- You may use an agent to write it. You must have read it, and you must be able
  to explain each line.
- There is no agreement to sign. Section 5 of the [Apache-2.0](LICENSE) license
  applies: what you contribute is under the same license.

You are free to fork Cuejack and change it for yourself.

## Build and test

You need Go 1.27 or later and Python 3.9 or later. `make check` also needs
Claude Code 2.1.294 or later. It tests the plugin without a session, a sign-in
or a model.

```sh
make build        # bin/cuejack
make check        # format, vet, docs, build, plugin tests
make test         # the Go tests
make smoke        # the real program against a synthetic agent
make relay-test   # the relay, needs npm and Node.js 22.12, 24 or 26
```

Tests use temporary folders and synthetic agents. They must never use a real
harness session, your credentials or `~/.cuejack`.
[AGENTS.md](AGENTS.md) has the rules for the code; they hold for people too.
