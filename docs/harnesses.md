# What works with which harness

A harness is the program that runs an agent, such as Claude Code.
"Confirmed" means that a dated run with the real harness showed it. "Built"
means that only tests with synthetic agents cover it.
[docs/capabilities.md](capabilities.md) has every capability.

| Your session, which delegates | Delegate | The report starts a turn when the session is idle |
|---|---|---|
| Claude Code, terminal | confirmed | confirmed |
| Codex, terminal | confirmed | confirmed |
| Codex, desktop app | confirmed | built |
| Claude Code, desktop app | built | built |
| Antigravity CLI, terminal | confirmed | confirmed |
| ChatGPT, through [Open to agents](relay.md) | confirmed | built; a message woke its always-on agent (a "dot") |
| Any other agent that uses MCP | confirmed with Antigravity CLI, without its plugin | no |

An Antigravity session is in the lists with its state, and other agents can write to it. You write, stop and approve in its terminal only. While it waits for
your approval, the lists say that it is working.

An agent without an integration can do the whole job, if it runs local MCP servers and may use
Cuejack's tools: delegate, write to a running task, read the report and accept it.
Antigravity CLI and Claude Code without their plugins did. Settings › Agents in the app, or
`cuejack integrate mcp --print`, gives the text to add to it. It does not get:

- a turn when the report comes. The report waits until the agent looks: tell it
  to wait for the report, or write to it after its turn has ended;
- a message in the middle of its turn, or a stop from Cuejack;
- its conversation, its current step and its limits in the app.

| Executor | Does a task and reports | Message into a running turn | Permission requests |
|---|---|---|---|
| Claude Code | confirmed | confirmed | confirmed |
| Codex | confirmed | confirmed | built |
| Antigravity CLI | confirmed | no: it waits for the next turn | confirmed |
| [Any ACP agent](generic-acp.md) | in part: some hand setup | built | built |
