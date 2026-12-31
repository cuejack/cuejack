# MCP: the usage tool

## Purpose

The originator tool `usage`: an orchestrator reads the tokens its tasks
used on this machine (usage-reads.md). Part of the MCP module (mcp.md).
Executors have no usage read.

## Rules

- mcp.R95: `usage` takes `since` (an RFC 3339 time or a duration back such
  as `7d`; default: every recorded turn) and `by` (mcp.R99) and
  returns `Service.Usage` for the caller (usage.R8) as it is: the
  scope is the tasks the caller's originator holds now on this machine,
  so it holds no item that a session reported (usage.R20). An invalid
  value is `invalid_argument`. The result
  carries the answer twice (structured content and its JSON text,
  mcp.R9); its groups are cut until the completed result that the
  call's connection sends is at most 256 KiB (usage.R10). The answer path
  finishes a tool's result with one function per era (`Call.Complete`:
  the bare result in the legacy era; in the modern era, stdio and remote
  HTTP alike, with `resultType` and the server's info), and the tool
  measures through the same function, so the two cannot drift. It is
  encoded with `json.Marshal`, as the remote endpoint does; the stdio
  peer's encoder escapes less, so it sends no more.
  Tests: `TestUsageTool`, `TestUsageResultFitsTheWire`,
  `TestUsageResultFitsEachEra`, `TestUsageResultFitsTheRemoteEndpoint`.
- mcp.R99: The tool's text names task tokens and reference USD on this machine,
  unknown nulls and the `unknownRecords`, `partialRecords`, `notCounted`
  and `amount` evidence to read when `partial` is true. `by` is `day`, `repository`,
  `harness`, `model`, `use`, `task` or `session`: "Also 50 groups:
  newest days (local zone), else largest." (days are the daemon's
  local days, mcp.R102) The tool list stays in its byte budget
  (mcp.R5). The text and the schema
  name no harness and are the same for every one. Test: `TestUsageTool`.
- mcp.R100: The bound of mcp.R95 holds with every member of the answer at
  its largest (the stored declarations' names, the loss evidence, sums
  with every count). Only groups are cut, and `groupsCut` says what
  stayed (usage.R24): the newest days, else the largest groups.
  Test: `TestUsageResultFitsWithEveryMember`.

- mcp.R101: The tool is this machine's read (service.R166): it never
  sends `machines`, takes no `machine`, its `by` has no `machine` (both `invalid_argument`), its
  text says "on this machine", and a call asks no paired machine.
  Tests: `TestUsageTool`, `TestFederationUsageBoundedWait`.
- mcp.R102: Without a price opt-in the answer has no member that v0.1.0-rc1-2816 does not know,
  so an originator MCP process of that build that stays up over a daemon
  update reads all of it. One member came later: `zone` with `by: day`
  (usage.R35; the tool sends none, so days are the daemon's local days),
  which that build's decoder passes over. Tests:
  `TestAgentUsageKeepsItsShape`, `TestUsageTool`.

- mcp.R105: The new usage tool asks for prices, with the same name, argument
  schema and holder scope. Its text names reference USD and amount evidence.
  Old running MCP callers still request and receive token shape only.
  Tests: `TestUsageTool`, `TestUsagePriceDatedFold`.
- mcp.R106: Amounts, machine price metadata and lacking partial marks are part
  of the completed encoder's measurement, including both structured content
  and escaped JSON text in both eras and the remote endpoint. Fixed fields
  that do not fit produce an error result. Tests: `TestUsageResultFitsEachEra`,
  `TestUsageResultFitsTheRemoteEndpoint`, `TestUsageResultFitsWithEveryMember`.

## Code map

`internal/mcp/originator.go` (the tool, `usageResult` and the `fitted`
step of `op`), `server.go` (`Call.Complete`, `callTool`), `modern.go`
(`Server.modern`), `service.go` (`Service.Usage`,
`agentService.Usage`); `internal/local/calls.go` (`Client.Usage`) serves
the stdio server.
