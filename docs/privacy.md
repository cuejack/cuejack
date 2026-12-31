# Privacy

Cuejack runs on your computer and has no telemetry: it sends no usage data and
no crash reports to its author. If you use the public relay, its operator, who
is the author, can see your network address and a fixed number for the computer
or table that you connect to: [relay.md](relay.md) says what else.

The harnesses (Claude Code, Codex, Antigravity) and their adapters are programs
of other makers. They read their own files and connect to their own vendors,
with or without Cuejack.

A difference between this page and the program is a fault. Please report it.

## Your sessions

**Cuejack reads parts of your sessions to show them and to report on them, also
when you do not open them:** what you typed, results of tools, the answer, and
what a permission request asks. This is true for each session that Cuejack is
connected to, not only for work that you delegate. The text goes to the daemon
on your computer. For Claude Code, the database keeps the latest part of it. When
you open a conversation, Cuejack reads more of it, with the images on your disk
that it names.

Others can get these parts from the daemon: your other agents when they ask
about a session (what an agent reads goes to its vendor), the apps that you
approve with "Open to agents", and the computers and devices that you paired and
allowed to view this one.

## Credentials

| Credential | Why and when | Where it goes |
|---|---|---|
| Codex: `auth.json` in each Codex folder that Cuejack knows, normally `~/.codex` | To show how much of your limit is used. Read when no shared Codex server runs: about once a minute while the menu bar runs, and when you ask for usage, again after 30 seconds at the earliest | The access token and account id go to `chatgpt.com` only. Cuejack never stores, logs or changes them |
| The sign-ins of Claude Code and Antigravity: not read | Claude Code itself reports its limits. For Antigravity, Cuejack starts `agy`, which uses its own sign-in | |
| Antigravity: the token of an open `agy` window, in its file under `~/.gemini/antigravity-cli/daemon` | To read the state of your sessions and to give them messages. Read each time | To that window on your computer only. Cuejack never stores or logs it |
| The variables of your login shell, which can hold keys | The daemon and its programs must see what your terminal sees. Read when the app looks for your agents at its first start, by the setup, by Connect and Update in Settings › Agents, by `cuejack adapter upgrade` and at each start of the service | Into memory, and to the executors and the setup script of a repository. An executor does not get another harness's known credential variables, unless you put them in its profile |
| What a connected agent gives to be told of news: an address and a secret to sign with | "Open to agents" and other remote grants | Kept in the database |
| An Apple push key, if you import one | For a phone app, which is not in this beta | Kept in `~/.cuejack`. Apple gets a token that it signed, never the key |

Cuejack makes its own keys, tokens and pairing codes. It keeps them in
`~/.cuejack`, for your user only. A pairing code is a key: it also names your
computer and the project folders that you shared. Give it only to the computer
that you want to pair.

## Files that Cuejack changes

The setup, in the app or with `cuejack setup`, writes these. Connect and Update in
Settings › Agents and `cuejack integrate` write only those of one agent:

- in Claude Code: two plugins and a link to the Cuejack skill;
- in Codex: a marked block in `config.toml`, and outside it a setting that
  keeps other harnesses' credentials out of Codex's shell commands. Your own
  `[shell_environment_policy]` can prevent it: `cuejack integrate status` says so.
  Codex itself adds there, at Cuejack's request, that you trust Cuejack's hooks, and no other.
  These entries stay after a removal and allow nothing by themselves: each is the hash of one hook of Cuejack.
  `integrate codex` can also turn off a Cuejack app of ChatGPT that would do
  the same work twice. The first version of the file is kept as
  `config.toml.cuejack-backup`;
- in Antigravity CLI: one plugin, which `agy` itself installs in
  `~/.gemini/config/plugins/cuejack`;
- the skill in `~/.agents/skills/cuejack`, and a service of your user.

After an upgrade, the service itself updates what is installed. It replaces the
whole plugin folder: edits that you made there are lost. A skill that you changed
and adapters that you rolled back stay.

`--remove` takes out the plugins, the block and the skill. The settings outside
the block and the backup stay. After `brew uninstall cuejack`, a service that
runs does the same by itself and then removes itself.

When an executor's work is closed, Cuejack tries to delete its session from the
harness, unless you or the delegation keep it. A session that is kept, or that
could not be deleted, stays in the harness's own folders, also after you remove
Cuejack. `cuejack task show TASK` says so. Cuejack never deletes sessions that
you started.

## Files of your projects

Cuejack runs `git` where you delegate and makes worktrees in
`~/.cuejack/worktrees`. Two files of a repository matter:

- `.worktreeinclude` names ignored files to copy into each new worktree. These
  can be secrets such as `.env`.
- `.cuejack/worktree-setup` is a script that runs in each new worktree.

Files that agents attach to messages are copied into `~/.cuejack`.

## What Cuejack keeps, and how long

Cuejack's own records are in `~/.cuejack`, for your user only. They are not
encrypted: use the encryption of your disk.

| What | How long |
|---|---|
| Tasks, briefs, reports, messages, settings, token counts | Until you delete the folder, or `brew uninstall --zap` moves it to the Trash |
| Steps of executors | About 7 days after the work closed, sooner above 100 MB; change it with `cuejack admin settings --activity-retention-days DAYS` |
| Attached files | Until the work that uses them is closed; those of a message between agents or of a paired computer's report, about 7 days after they came; those of your message, about 7 days after the session got it. A file that is used twice stays until the last use ends. When Cuejack cannot know whether a file arrived, that use ends after 7 days, also in open work |
| Messages of a table | Until the table ends for you: you leave, it closes, or its host is away for 30 days |
| Logs, and Cuejack's records of executor sessions that could not be deleted | A log above its limit is cut or replaced when its program starts again; the records stay |

The adapters are in `~/.local/share/cuejack`.

## Where Cuejack connects

Each of these sees your network address.

| Where | When | What it gets |
|---|---|---|
| `models.dev` | By itself: at the first start, then once a day, sooner for a new model | A request for a public price list, with the name Cuejack |
| `chatgpt.com` | By itself, if Codex has a ChatGPT sign-in | The token and account id, see above |
| `registry.npmjs.org`, or the registry in your npm settings | The setup and Connect in Settings, when an agent needs the adapters; `cuejack adapter upgrade`; by itself after an upgrade of Cuejack that needs newer ones | npm's requests for the adapters |
| A relay, normally `relay.cuejack.dev`, or the one in a code you got | When you make or use a pairing code, use a table or look at an invitation, turn on "Open to agents", or check a relay. After you end a pairing, the connection stays until the other computer has called and was refused, and about 10 minutes more | See [relay.md](relay.md), also for how long |
| Your paired computers, also at the direct addresses that they give | While they are paired | Tasks, reports, sessions, usage, shared settings, and this computer's direct addresses if you set any |
| Web addresses that an agent names | With "Open to agents" or another remote grant. A page that describes the agent is read before you approve it. News goes to an address that the agent chose, which can be on another host | A signed message, which can hold the text of a report |
| Apple's push servers | Only after you import a push key | The notification, with the names of your computer and agent |

To stop the price list: `cuejack admin settings --price-refresh false`, then
`cuejack service restart`. If your shell sets a proxy, most of these
connections use it. Cuejack opens no port to your network: its optional ports
listen only on your own computer.
