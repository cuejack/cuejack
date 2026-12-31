package claude

import "github.com/cuejack/cuejack/internal/harness"

var _ harness.UsageProjector = Plugin{}

// usageShapes are where claude-agent-acp's prompt result holds its token usage:
// observed in the live probe of 0.105.0, with the adapter's source for
// what the probe did not reach. A change of the adapter's fields adds a shape
// with a new ID; an entry is never edited once hosts journaled under it.
//
//   - `_meta.quota.model_usage` lists each model's increment of the turn. It
//     holds the subagent calls that ended before the result and side calls
//     (a title), so its sum can pass `usage`: the two are never added.
//     `cachedInputTokens` is cache reads. `reasoningOutputTokens` is 0
//     always, so reasoning is not given.
//   - `usage` is the main agent loop only, without a model. Every probed
//     turn with `usage` had rows too; the source has one cancel path that
//     sends `usage` alone (dist/v1/acp-agent.js, settleCancelledTurn), read
//     under the model of the envelope.
//   - Source only: the first result after a load or resume has main-loop
//     rows; a counter the adapter did not get is sent as 0.
//   - In no prompt result: a follow-up turn the harness starts by itself,
//     and a subagent call that ends after the result.
var usageShapes = harness.UsageShapes{{
	ID:       "claude-agent-acp.1",
	Adapters: []string{"@agentclientprotocol/claude-agent-acp"},
	Model:    "_meta.quota.model_usage.*.model",
	Rows: harness.UsageKinds{
		Input:      "_meta.quota.model_usage.*.token_count.inputTokens",
		Output:     "_meta.quota.model_usage.*.token_count.outputTokens",
		CacheRead:  "_meta.quota.model_usage.*.token_count.cachedInputTokens",
		CacheWrite: "_meta.quota.model_usage.*.token_count.cachedWriteTokens",
	},
	Flat: harness.UsageKinds{
		Input:      "usage.inputTokens",
		Output:     "usage.outputTokens",
		CacheRead:  "usage.cachedReadTokens",
		CacheWrite: "usage.cachedWriteTokens",
	},
	Includes:          []string{harness.IncludesSubagents, harness.IncludesSideCalls},
	NotCounted:        []string{harness.NotCountedAfterTurn},
	FlatPartial:       harness.PartialSubagents,
	AfterStartPartial: harness.PartialSubagents,
	ZeroMayBeMissing:  true,
}}

func (Plugin) UsageProjection() harness.UsageProjection { return usageShapes.Projection() }

func (Plugin) UsageReports() harness.UsageDeclaration { return usageShapes.Declaration() }

func (Plugin) DecodeTurnUsage(env harness.TurnEnvelope, kept []harness.UsageValue) harness.TurnUsage {
	return usageShapes.Decode(env, kept)
}
