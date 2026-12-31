# Security

## Report a fault

Report it in private: on the
[Security page](https://github.com/cuejack/cuejack/security) of the
repository, select **Report a vulnerability**. Do not open a public issue for it.

Say which version you use (`cuejack --version`), what an attacker needs, what
they get, and how to repeat it. Remove your own tokens and private text.

There is no promised time for an answer and no bounty. Only the latest beta gets fixes.

## What Cuejack protects, and what it does not

**Programs that run as your user are trusted.** The daemon listens on two local
sockets that only your user can open: one for agents and one for you, the
owner. The agent socket refuses the owner's operations. But an agent that runs
as your user can also open the owner's socket. The two are a real boundary only
if you run the agent in a sandbox that allows `~/.cuejack/agent/` and not the
rest of `~/.cuejack`.

**Executors run with your rights**, by default in a mode that skips permission
requests. The README says how to change it. When Cuejack makes a worktree, it
also runs the repository's script `.cuejack/worktree-setup`, if there is one, in
every mode. Delegate only in repositories that you trust.

**The relay is not trusted** for paired computers, devices and tables. It must
not be able to read or change their content. It can see who connects, when and
how much, and it can stop traffic. For "Open to agents" its operator is
trusted, and an approval is wide: see [docs/relay.md](docs/relay.md). At a
table, the computer of its host can read what the players send each other.

**A paired computer is trusted with a lot. Pair only computers that you trust.**

- Every pairing shares your settings both ways: a change on one computer changes
  the other. These include the default permission mode of executors and the
  address of the relay.
- If you accept an invitation, the other computer can always see your tasks and
  sessions. It can also send messages and tasks to your open sessions, and these
  can act on them. If you invite, you give the same, unless you use `--no-view`,
  which needs at least one `--project`.
- The folders that you name with `--project` limit only where it can start new
  executors. Without a folder it can start none, but the points above stay.
- It names the direct addresses at which your computer looks for it. So it can make
  your computer open a connection to an address of its choice. That connection
  carries no credential, and nobody else can answer as the paired computer.

## Examples

Please report:

- a way for another user of the computer, or for the network, to reach the
  daemon;
- a relay that can read or change the content of an encrypted connection;
- a device, computer or agent that can act without a grant, beyond it, or after
  you revoked it;
- a credential in a log, a report or an error message.

These are known limits: a program of the same user can use Cuejack, an executor
can do what its harness's mode allows, and a relay can see times and sizes.
For a fault in Claude Code, Codex or an adapter, report to its maintainers.
