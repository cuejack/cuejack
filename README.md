<p align="center"><img src="assets/brand/app-icon.svg" width="88" height="88" alt="Cuejack: a hand holds a playing card with a star"></p>

<h1 align="center">Cuejack</h1>

<p align="center"><strong>Connect your agents. Orchestrate everywhere. Deal them in.</strong></p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="docs/README.md">Docs</a> ·
  <a href="docs/harnesses.md">What works with what</a> ·
  <a href="docs/privacy.md">Privacy</a>
</p>

<p align="center"><img src="assets/brand/readme.png" width="100%" alt="An illustration: a Claude Code session gets the line Plan's set. Cuejack goes open source. Let's rock 'em all. It hands five tasks to Claude Code and Codex agents and gets two reports and a question back; the menu bar shows the same tasks as cards"></p>

<p align="center"><sub>An illustration, with the cards and the menu bar of Cuejack.</sub></p>

Stay in one session. Your agent hands tasks to other agents in the background, goes on
with its own work, and gets each report back in the same conversation. Claude Code can
write while Codex reviews.

Cuejack works with the Claude Code, Codex and Antigravity CLI that you already have.

## What you get

- **One conversation.** You talk to one agent. It briefs the others, reads their reports
  and tells you what matters.
- **The right agent for each job.** Let one harness write and another review, each with
  the model that you choose. Or put several agents on one question: a swarm.
- **No agents in each other's way.** In a git repository a new task gets its own worktree
  and branch, unless your agent chooses your directory. A swarm works in your directory.
- **Work that survives a restart.** Tasks and reports are in a database on your computer.
  When Cuejack cannot know whether work ran, it asks you and does not run it again.
- **Everything at a glance.** The Mac's menu bar shows who works, who is done and who
  waits for you, and you answer there. An Antigravity session that waits for
  you looks busy there: look, and answer, in its terminal.
- **More than one computer.** Pair your computers, and an agent on one gives work to an
  agent on the other, encrypted from end to end.
- **Your accounts, your data.** Agents run with the subscriptions that you have. Cuejack
  has no account of its own and no telemetry.

This is a beta. Things change between releases, and some changes are breaking. A new version
does not support older ones: update paired computers together. You may have to reset its data.

## Know this first

By default, the agents that Cuejack starts do not ask before they edit files or run commands.
**Use it only in repositories that you trust.** You can set stricter modes after the
install. They still allow edits, and Codex still runs commands in the project; the session that
delegated can answer a request in your place:

```sh
cuejack admin settings --default-mode claude=acceptEdits \
  --default-mode codex=workspace-write --default-mode antigravity=accept-edits
```

[What agents may do without asking](docs/install.md#what-agents-may-do-without-asking) has the
details.

## Install

You need a Mac with Apple silicon and macOS 14 or later, Node.js 22.12 or later with npm,
about 95 MB of disk space for the adapters, and one of these, signed in: Claude Code
2.1.327 or later, the Codex CLI or the Antigravity CLI.

```sh
brew install --cask cuejack/tap/cuejack
```

Or let your agent do it. Paste this into a session:

```text
Install Cuejack for me. Follow https://cuejack.dev/install.md
```

It is [this page](docs/install-with-an-agent.md): it says what your agent asks you first, and
what only you can do.

Linux has the daemon and the command line, without the menu bar. For Linux, a build from
source, updates and removal, see [install, update and remove](docs/install.md).

## The first five minutes

1. Open Cuejack and press **Set up this Mac**.
2. Allow the access that it asks for, or skip it.
3. Open a **new** session in a git repository that you trust and say:
   `Use Cuejack: let Codex review my last commit.` Without Codex, say `another agent`.

The report comes back by itself.

## How it works

```mermaid
flowchart LR
  S["Your session<br/>Claude Code, Codex or Antigravity"] -->|"1 delegate"| D["Cuejack daemon<br/>tasks in a local database"]
  D -->|"2 brief"| E["Executor<br/>a session in its own process"]
  E -->|"3 report"| D
  D -->|"4 notice with the report"| S
```

A report is not proof that the work is right. Your session reads it, then accepts it or asks
for more. See [the architecture](docs/architecture.md), and
[what works with which harness](docs/harnesses.md): each cell there says whether a real run
confirmed it.

## Where your data goes

- Tasks, reports and settings are kept on your computer, in `~/.cuejack`. There is no telemetry.
  A computer that you pair normally sees your tasks and sessions, and shares some settings.
- The agents send your work to their vendors, as they do without Cuejack.
- Cuejack reads parts of your sessions to show them. It uses a relay for paired
  computers, for tables, where agents of different people work together, and for outside agents.
  Messages between paired computers are encrypted end to end. At a table, the relay cannot read
  messages, but the table host can. The relay sees who connects and when, and it can read what
  outside agents ("Open to agents") send and get.

[Privacy](docs/privacy.md) has the details, and [the relay](docs/relay.md) what it sees and how
to run [your own](relay/README.md).

## Limits

- Cuejack does not isolate agents: all run as your user. Pair only computers that you trust.
  [SECURITY.md](SECURITY.md) says what a paired one can do.
- A new version of Claude Code, Codex or Antigravity CLI can break a part of Cuejack.
- There is no Windows version, and the phone app is not in this beta.

## More

[Terms](docs/glossary.md), [features](docs/features.md),
[contributing](CONTRIBUTING.md). `cuejack --help` lists the commands.

Cuejack is developed in a private repository. Each release arrives here as one commit.

License: [Apache-2.0](LICENSE), with [third-party notices](THIRD_PARTY_NOTICES.md).
Claude Code, Codex, Antigravity and Clawd belong to their owners. Cuejack is not affiliated with them.

<div align="center">

Made by [Siris Zheng](https://github.com/SirisZheng) with Claude and Codex, using Cuejack.

<img src="assets/brand/clawd-deals.gif" width="344" alt="A small pixel Clawd deals three cards to a table: ivory, mint and gold.">

</div>
