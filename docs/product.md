# Product scope

## Purpose

Make it reliable to delegate a task to an agent and retrieve its result, without
requiring every participant to use the same harness, UI, or device.

Target use cases across the roadmap:

- A coding agent delegates implementation or review to another coding agent.
- A desktop MCP client delegates work to a locally installed agent.
- A remote MCP client delegates work to a registered device.
- A persistent bot delegates work and retrieves the result later.

Specific desktop and bot products require compatibility verification. Supporting
MCP tool calls does not imply that a client can receive unsolicited results or
be awakened by the server.

## Core principles

The owner, 2026-11-01. Every feature, design and review is judged by these three.

1. **General, reliable delegation.** Cuejack is a general and reliable
   delegation capability. Its features do not overfit one specialized way of
   working. Each person can still make Cuejack fit their own use: per-person
   or per-project choices live in settings, profiles and project files, not
   in core behavior built for one workflow.
2. **Less human attention.** Delegation must take less of a person's
   attention, not more. A person sees what needs them or what they can use,
   and can look up the rest when they want it.
3. **Agent ergonomics.** Using Cuejack must be easy for agents and take little
   of their attention: few concepts and choices per call, structure instead
   of judgment where a fact can decide, and no interruptions an agent does not
   need.

A good decision raises three experiences together, without breaking what
works (the owner, 2026-11-09):

- **UX**: the people who use Cuejack.
- **DX**: the developers who build Cuejack.
- **AX**: the agents that build Cuejack, and the agents that use what it
  gives them (tool descriptions, MCP servers, the CLI, notices and digests).

When one would pay for another, look for a shape that does not.

## Product boundaries

- Phase 1 provides local orchestration through a local stdio MCP entry (the
  primary agent surface) and the CLI. Phase 2 added remote MCP (loopback, and
  an opt-in public route through the relay ingress with OAuth consent) and
  optional remote connectivity (federation, the relay); an A2A wire endpoint
  is not implemented.
- Remote connectivity is optional; local execution must survive its interruption.
- Preserve native harness interaction rather than requiring a replacement chat UI
  or terminal multiplexer with mandatory prefix bindings.
- Keep normal native launch/resume/continue commands as the primary interaction.
  A Cuejack attach command is optional, not the required entry point.
- Integrating a harness as an originator (`cuejack integrate`) never makes its
  sessions executors: executor sessions are started by Cuejack from owner profiles.
- The macOS menu bar, part of `cuejack`, controls the same daemon settings as the CLI.
- Reliable task state and result retrieval are the core; remote control from a phone builds on them.
- Do not promise universal semantic integration merely because a program runs in a PTY.

## Participants

An **initiator** submits work through the service. It need not be launched or
managed by Cuejack. An **executor** performs an attempt and supplies observations
and results. Initial executors are local coding agents; future executors may be
remote services or bots.

A session can outlive many tasks. A persistent bot may handle several conversations
at once, so session or process idleness is not a universal task-completion signal.

## Phase 1 acceptance scope

Both Codex and Claude Code must provide a native local loop: delegation, explicit
report and correlated idle notification, approval review/human escalation, and
restart recovery while preserving native terminal interaction. Each works as
originator and as executor.
Public remote MCP is the opt-in
route through the relay ingress (remote.md, remote-oauth.md). Remote control is the RC API
(docs/modules/rc.md) for a phone app, directly or through the relay.

## Open product questions

None at present. A message to a busy agent is steered into its running turn by
default, else queued durably until the turn ends; what an executor sends to its
originator is queued, except a question (`followUp`, `interrupt` and
`reject` are explicit modes; decision 2026-10-08). Acceptance is an
explicit operation (`accept`) on the result, separate from receipt (`ack`) and
outside the A2A task state.
