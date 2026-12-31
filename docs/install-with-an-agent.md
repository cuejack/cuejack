# Install Cuejack for your user

This page is for a coding agent whose user asked it to install Cuejack. Follow
it from the top. Cuejack lets the user's agents give tasks to each other.

## 1. Check the computer

These commands change nothing. Run them first, so that you ask your user only once.

| Need | Check |
|---|---|
| macOS 14 or later on Apple silicon, or Linux with systemd | `sw_vers -productVersion; sysctl -n hw.optional.arm64` (must print 1); on Linux `systemctl --user show-environment >/dev/null` must end with exit code 0 |
| Node.js 22.12 or later, with npm | `node --version; npm --version` |
| One of Claude Code 2.1.327 or later, the Codex CLI, the Antigravity CLI | `claude --version; codex --version; agy --version` (one that is absent is no problem) |
| Homebrew, on macOS | `brew --version` |

## 2. Tell your user, and wait for the answers

Say this in your own words, then ask:

- An executor is an agent that Cuejack starts for a task. By default **it does not ask
  before it edits files or runs commands**. So use it only in repositories that you trust.
- The stricter mode still edits files in the project. Claude Code then asks before other
  actions, as its own settings say. Codex also runs commands in the project, and asks before it
  writes outside it or uses the network. The session that delegated can answer such a request
  in the user's place, or choose another mode for a task.
- In every mode, a repository's own script `.cuejack/worktree-setup` runs in each new worktree.
- The setup adds a plugin or an MCP entry to each of Claude Code, Codex and Antigravity
  CLI that is installed, and starts a background service for this user. The first setup also
  lets Cuejack's own tools run without asking in the user's sessions, unless a rule of the user
  says otherwise.
- The setup tells Codex to keep known keys of other agents, such as `ANTHROPIC_API_KEY`, from the
  shell commands of new Codex sessions. A setting of the user can win over this. A removal does
  not undo it.
- If the user has a Cuejack app in ChatGPT, the setup can turn it off in this Codex, because it can
  lead to another computer. A choice that the user made for the app stays. A removal does not turn
  it on again.
- Once a day the service reads a public price list of models.
- With the setup your user also agrees to Cuejack's hooks in Codex: the setup asks Codex to record
  that trust. It does not change the trust in other hooks.
- It is a beta: a new version does not support older ones.
- What is missing or too old on this computer, and how you would install it: in the way in
  which it is installed now, such as nvm or Homebrew. Other projects can depend on the old
  Node.js, and agents that npm installed there must be installed again.

Ask: **Shall I install it, with what is missing? And which mode: the default, or stricter?**
On a no, stop.

The service finds Node.js as a new terminal does. So the new version must be the one that a
new terminal uses. With nvm: `nvm install 22`, then `nvm alias default 22`.

Programs that npm installed globally, such as Codex, stay with the old Node.js. Install again
only the agents that were there, such as `npm install -g @openai/codex`. Then repeat the checks of section 1 in a
new terminal: each agent that was there must still be there.

## 3. Install

First install what is missing, as your user agreed. Then, on macOS:

```sh
brew install --cask cuejack/tap/cuejack
```

On Linux with Homebrew:

```sh
brew install cuejack/tap/cuejack
```

On Linux without Homebrew, you do not need to install it. From the top entry of
[the releases](https://github.com/cuejack/cuejack/releases), also when it is a pre-release, download
`cuejack-VERSION-linux-amd64.tar.gz` (`arm64` when `uname -m` says `aarch64`) and
`SHA256SUMS` into one folder. There:

```sh
sha256sum -c --ignore-missing SHA256SUMS      # must say OK for your archive
tar -xzf cuejack-VERSION-linux-amd64.tar.gz
mkdir -p ~/.local/bin && install -m 755 cuejack-VERSION-linux-amd64/cuejack ~/.local/bin/cuejack
```

`~/.local/bin` must be on the `PATH` of a new terminal: `command -v cuejack` there shows it.

Do not use `sudo` for Cuejack. If a command wants a password, give the command to your user.

## 4. Set up

```sh
cuejack setup
```

It asks nothing. It downloads the adapters that Claude Code and Codex need, about 95 MB on
the disk. Most runs take less than a minute; the download ends by itself after 15 minutes at the
latest. If your tool allows less time, run
it in the background and read its output.

It worked when the exit code is 0 and the last line begins with `setup is complete`. **Keep
the lines above it:** they name what your user must still do, such as a sign-in. An agent
that is not signed in does not stop the setup.

When it fails, the last line says why and what to do. Do that and run it again: a repeat
checks and repairs. If it fails twice for the same reason, stop, and show your user the
last lines.

If your user chose the stricter mode, set it now. Leave out the agents that are not
installed. No executor runs before a session delegates a task.

```sh
cuejack admin settings --default-mode claude=acceptEdits \
  --default-mode codex=workspace-write --default-mode antigravity=accept-edits
```

## 5. Check

```sh
cuejack service status      # has the line "daemon: running"
cuejack provider list       # has "provider claude: available", or codex, or antigravity
```

The list needs such a line for each agent that is installed, not for the others. If one is
missing, run `cuejack setup` once more and read its lines about that agent. `not found` means that
a new terminal does not find it: install it again there, then run the setup.

## 6. What only your user can do

Never ask for a password or a key. Give your user this list, without the points that do
not apply:

1. Sign in to each agent that the setup named, with the command that it printed. On a
   server without a browser: `codex login --device-auth`, or `claude auth login`. Then do what
   else the setup named, such as running it again after the sign-in. Pass on its warnings too.
2. On macOS, run `open -a Cuejack`. In its Settings, under **Agents**, they can allow Full Disk
   Access, Screen & System Audio Recording and Accessibility. macOS gives these to Cuejack, and
   so to every agent that Cuejack runs; Cuejack itself does not need them. Full Disk Access
   includes mail and messages. All are optional. Notifications have their own page in Settings.
3. On a server, if `loginctl show-user $USER -p Linger` says `no`: `loginctl enable-linger` keeps the service and its agents after a logout.
4. Open a **new** session in a git repository that they trust. This one, and others that are open now, may
   not have Cuejack's tools.
5. Only if the setup printed "Cuejack could not record Codex's trust in its hooks": give your user the
   reason, and that Codex may ask at its next start; then they review the hooks there and allow Cuejack's. Else say
   that the setup recorded the user's trust in Cuejack's hooks, and in no other, in Codex.
6. Say in the new session: `Use Cuejack: let Codex review my last commit.` Without
   Codex: `Use Cuejack: let another agent review my last commit.`

You are done when your user has this list. Do not delegate a first task yourself.

To remove Cuejack, run `cuejack setup --remove`, then delete the command.
What stays, and how to build it from source, is in
[install, update and remove](https://github.com/cuejack/cuejack/blob/main/docs/install.md).
