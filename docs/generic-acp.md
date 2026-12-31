# Host any ACP agent

Cuejack can host an agent that speaks the Agent Client Protocol (ACP)
over stdio, with no harness plugin. The agent must support `session/load`
(Cuejack recovers a session with it, and refuses an agent without it) and
the MCP servers that ACP gives to a session, through which it reports.
This page goes from zero to a delegated task. Its example is the
Antigravity CLI, `agy`. That one also has a plugin, provider
`antigravity`, which you would use in practice.

## 1. Write the profile

A generic profile is a profile without `provider`. It needs a name, a
purpose and the adapter command. The command starts the agent's ACP
server on stdio. Its first word is an absolute path (or `~/`, `./`); a
bare name is not looked up on PATH.

```sh
cuejack profile create agy --purpose "Antigravity CLI" \
  --adapter /opt/homebrew/bin/agy --adapter acp \
  --auto-allow mcp_cuejack_executor_task_done \
  --auto-allow mcp_cuejack_executor_send \
  --auto-allow mcp_cuejack_executor_task \
  --auto-allow mcp_cuejack_executor_ask
```

Fields of a generic profile:

| Field | Flag | What it does |
|---|---|---|
| `name`, `purpose` | NAME, `--purpose` | Required. Agents see both in `providers`. |
| `adapter.command`, `adapter.env` | `--adapter` (one argument per flag), `--env NAME=VALUE` | The ACP server and its environment. Credentials that another harness's plugin declares are not passed to it. |
| `model`, `effort`, `mode` | `--model`, `--effort`, `--mode` | Optional. Set at session start from the agent's own config options (`model`, `thought_level`, `mode`). Without them the agent's defaults apply. |
| `autoAllow` | `--auto-allow NAME` | Tool names that the session allows without asking (section 2). |
| `keepSession` | `--keep-session[=false]` | Keep or delete the agent's session when its context closes. |
| `permissions` | hand edit | `relay` (default) sends other permission requests to the originator; `reject` refuses them. |

`path`, `config` and `speed` need a provider: a generic profile has none.

A generic profile's adapter does not inherit a credential variable that a
plugin declares, such as `GEMINI_API_KEY` (the Antigravity plugin's,
antigravity.R5). agy's own sign-in is in the macOS keychain and needs no
variable. A generic profile whose agent needs such a key sets it in its
adapter env, which the adapter gets. An edit replaces the adapter as a
whole, so give the profile's adapter command again, every argument as it
is now (`cuejack profile list --json` shows it), with the env; `--env` alone
is refused. For a profile that runs `agy acp
--dangerously-skip-permissions`:

```sh
cuejack profile edit agy --adapter /opt/homebrew/bin/agy --adapter acp \
  --adapter --dangerously-skip-permissions --env GEMINI_API_KEY=...
```

## 2. Allow the bridge tools

An executor reports through the executor bridge, an MCP server named
`cuejack_executor` with the tools `task_done`, `send`, `task` and `ask`.
Many agents ask for permission before each MCP call, in every mode. Then
each `task_done` waits for an approval. `autoAllow` stops that:

- Each entry is one exact tool name, as the adapter sends it in the
  permission request (`toolCall.name`). The spelling is the agent's own:
  Antigravity sends `mcp_cuejack_executor_task_done`, Claude Code sends
  `mcp__cuejack_executor__task_done`. To find the spelling, delegate one
  task without `autoAllow`: `cuejack approval list --json` shows the
  approval of its `task_done` call with `toolCall.name`.
- There is no pattern: `*` is refused. A name never allows another tool,
  and the title of a request (model text) is never matched.
- Antigravity (agy 1.5.12) asks for each bridge call in every mode,
  `auto` too (seen 2026-11-19). `agy acp --dangerously-skip-permissions`
  auto-approves all tool permission requests (agy's help). Without it, an allowed request is kept in the
  approval list as answered by policy.
- A known flaw: an allowed
  request still raises an approval notice that is withdrawn a few
  milliseconds later. On another Mac's originator (a delegation over a
  link) it can arrive as a stale approval beside the result; answering it
  finds the approval already decided. It is harmless.
- `profile edit NAME --auto-allow ...` replaces the list; `--unset
  autoAllow` removes it. `profile list` and `providers` show it.

## 3. Check and delegate

```sh
cuejack profile list             # agy generic ... available
cuejack task delegate --profile agy --originator me --cwd "$PWD" \
  --brief "Edit note.txt, then report."
```

An agent delegates with `delegate` and `profile: "agy"`. After the first
session, `providers` shows under the profile `offered`: the model and
mode in effect, the efforts of that model, and as many model and mode
ids as fit, with the full counts when a list is cut and the time they
were read. `providers` with `provider: "agy"` gives the whole list. They
come from that session; no session starts to read them. They can be
old: the next session of the profile reads them again. A value that the
agent does not offer now fails before the turn, and the error lists the
valid values.

## 4. What works without a plugin

| Capability | How |
|---|---|
| Turns, follow-ups in the same context, `task_done` reports | ACP prompts and the bridge |
| Approvals | ACP `session/request_permission`, relayed or answered by `autoAllow` |
| Questions and secret fields | ACP elicitation forms (`format: password` is secret) |
| Model, effort, mode settings | ACP config options, checked at session start |
| Cancel, idle (a turn that ends without a report) | ACP cancel and turn end |
| Load after an adapter restart | ACP `session/load`, which the agent must have |
| Close | ACP `session/close` |
| Message into a running turn | The `_session/steering` extension, when the agent has it; else the message is queued, and dropped with a `dropped` notice when the turn ends with `task_done` |
| Delete the session at close | ACP `session/delete`, when the agent has it; else the session stays on disk and its record says "kept" |

Token usage is recorded but not counted. ACP's `usage` in a prompt result
is unstable, and its schema does not say whether the counts are the
turn's or the session's so far (harness.R64). Counting a session total at
each turn would count tokens again. So each turn that sends a `usage` is
shown as "reported, scope not known" (`scope_unknown` in a usage read):
the read says how many such turns there are, and its sums are marked
partial. In usage views these sessions are in the "Generic ACP agents"
group. A harness plugin that knows its agent's scope can count them.

## 5. What does not work without a plugin

| Missing | Why | Effect |
|---|---|---|
| Token counts | ACP does not state the scope of its `usage` | Turns show "reported, scope not known"; no tokens are summed |
| Usage windows and limits | ACP has no standard for them | `providers` shows no usage or limits for the agent |
| Error streams (limit and failure texts as typed errors) | Each agent words them differently | A failed turn shows the agent's error as given |
| Session sizes for `session purge` | Each agent stores sessions differently | Purge shows them as not found |
| Background wakes, executor sleep | No ACP frame announces a self-started cycle | Sleep is refused |
| High-permission marks, a Cuejack default mode | Only a plugin knows which modes skip approvals | No mode is marked; without `mode` the agent's default applies |
| Bridge tool names in transcripts | The spelling is the agent's | Bridge calls show as ordinary tool calls |

## 6. When to write a harness plugin

Write a small plugin in `internal/harness/<name>` when a missing row of
section 5 costs real attention: for example usage windows to show, a limit text that should become a typed limit, session files
that should be sized or deleted, or modes that skip approvals and must be
marked. A plugin can also install and configure the agent (layer 1).
Without such a need, the generic profile is the whole integration.
