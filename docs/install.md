# Install, update and remove

The [README](../README.md) has the short way. This page has the rest. Are you an agent that
installs Cuejack for its user? Follow [this page](install-with-an-agent.md).

## Install

On a Mac with Apple silicon and macOS 14 or later, download `Cuejack.app` from
[the releases](https://github.com/cuejack/cuejack/releases) and move it to
Applications. For the command `cuejack` on this page, write
`/Applications/Cuejack.app/Contents/MacOS/cuejack`. Homebrew installs both. On
Linux you get the command, without the app.

```sh
brew install --cask cuejack/tap/cuejack   # macOS
brew install cuejack/tap/cuejack          # Linux
```

From source, with git, make and Go 1.27 or later, you get the command without
the app. `~/.local/bin` must be on your `PATH`; Ubuntu adds it in the next
login after the folder exists:

```sh
git clone https://github.com/cuejack/cuejack.git && cd cuejack && make build
mkdir -p ~/.local/bin && install -m 755 bin/cuejack ~/.local/bin/cuejack
```

To update, run `git pull && make build` and the `install` line again. Linux
refuses a plain `cp` over a program that runs.

`go install` is not offered, and the versions are not Go module versions. Cuejack is not on npm:
a package of that name there is not ours.

A version is the date of its release: 26.1227.2-beta is the second release of
27 December 2026. It promises nothing about what changed; the first line of the
[release notes](../CHANGELOG.md) says what you must do after the update.

## The first start

**Set up this Mac** connects the agents that it found, downloads the adapters that they need,
which can take some minutes, and starts a background service. If a step fails, its row says why.

**Allow all** asks macOS for what is missing: notifications from Cuejack, and Full Disk Access,
Screen & System Audio Recording and Accessibility for all agents that it runs on this Mac.
**Continue without** skips what is still open; what is on stays on. System Settings changes it.

Setting Cuejack up is also your consent to Cuejack's hooks in Codex, which bring the reports into
your session. The setup asks Codex to record that trust in `~/.codex/config.toml`, and does not change
the trust in other hooks. `/hooks` in Codex shows them, and there you can turn
them off. If the setup could not record the trust, it says why, and Codex may ask at its next start.

## What agents may do without asking

**Executors**, the agents that Cuejack starts for a task, run by default in the mode of their
harness that skips permission requests: `bypassPermissions` for Claude Code, `agent-full-access`
for Codex, `skip-permissions` for Antigravity. They can do what you can. A repository's own
script `.cuejack/worktree-setup` also runs, in each new worktree and in every mode.

With a stricter default mode, a request goes to the session that delegated, which answers it or
passes it to you:

```sh
cuejack admin settings --default-mode claude=acceptEdits \
  --default-mode codex=workspace-write --default-mode antigravity=accept-edits
```

A delegation can still ask for another mode, unless you list the modes that you allow
([profiles and limits](modules/host-profiles.md)).

**Your own sessions** can delegate without asking you: at the first install, setup allows
Cuejack's own tools in Claude Code, Codex and Antigravity CLI. To take that back, run
`cuejack integrate claude --no-preapprove`, and the same with `codex` and `antigravity`. A new
setup keeps it so; whether you are asked is then up to the rules of each one.

## On Linux, or in the terminal

Linux needs systemd. It is tested on one arm64 Ubuntu 24.04 machine.

`cuejack setup` does what **Set up this Mac** does in the app. At the end it must say
`setup is complete`; the lines above that name what is left for you.
`cuejack task list --all` shows the work, and `cuejack task show TASK` one task, by its id
from that list.

On a Linux server, three things differ:

- The service and the running executors end when you log out for the last time.
  `loginctl enable-linger` keeps them, and starts the service with the computer.
- Sign in without a browser there: `codex login --device-auth` gives a code, and
  `claude auth login` an address to open on another computer.
- Codex's sandbox, which the mode `workspace-write` uses, can fail on Ubuntu
  24.04 with `bwrap: loopback: Failed RTM_NEWADDR: Operation not permitted`.
  [Codex's page on it](https://developers.openai.com/codex/concepts/sandboxing)
  says what to install. The default mode does not need it.

## Update

After an upgrade there is nothing to do, unless the release notes begin with
something else: Cuejack changes to the new version by itself, and running
executors go on. It first tries the new version on a copy of your data. If that
fails, the earlier one goes on, and `cuejack service status` and the menu bar
say so.

## Remove

First let your executors finish: they go on, and write, without the service. Then:

- From Homebrew: run `brew uninstall cuejack`. After about 2 minutes the service takes out
  the plugins, the menu bar job and itself. It must run until then. `~/.cuejack/daemon.log`
  names what it could not remove.
- Otherwise, or when the service does not run: run `cuejack setup --remove` first, then
  delete the app or the command. Is the app gone already? Install it again for this.

Your data stays: tasks and worktrees in `~/.cuejack`, the adapters in
`~/.local/share/cuejack`. `cuejack setup --remove` names folders with files or commits that can
be nowhere else; look before you delete. On macOS, `brew uninstall --zap cuejack` moves both
folders to the Trash. Do not add `--force` when the app is gone already: then nothing
waits for the service to end. The service sees the uninstall of the app only in Homebrew's
default folders, and that of the formula when its last version is gone.
[Some settings and sessions](privacy.md) can stay in the harnesses.
