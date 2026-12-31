package codex

import "github.com/cuejack/cuejack/internal/harness"

var _ harness.UsageProjector = Plugin{}

// usageShapes are where codex-acp's prompt result holds its token usage,
// observed in the live probe of 2.6.0 with codex-cli 0.167.1. A change of the adapter's
// fields adds a shape with a new ID; an entry is never edited once hosts
// journaled under it.
//
//   - `_meta.quota.model_usage` has one row, for the turn's model, or none
//     when Codex reported no usage (`usage` and `token_count` are then JSON
//     null: an early cancel).
//   - `inputTokens` is without the cache counts (input + cached + output is
//     the total); `reasoningOutputTokens` is part of `outputTokens`.
//   - `usage` holds the same counts as the row, so no flat reading exists.
//   - The counts are the root thread's: a child thread's tokens reach no
//     frame.
var usageShapes = harness.UsageShapes{{
	ID:       "codex-acp.1",
	Adapters: []string{"@agentclientprotocol/codex-acp"},
	Model:    "_meta.quota.model_usage.*.model",
	Rows: harness.UsageKinds{
		Input:      "_meta.quota.model_usage.*.token_count.inputTokens",
		Output:     "_meta.quota.model_usage.*.token_count.outputTokens",
		CacheRead:  "_meta.quota.model_usage.*.token_count.cachedInputTokens",
		CacheWrite: "_meta.quota.model_usage.*.token_count.cacheWriteInputTokens",
		Reasoning:  "_meta.quota.model_usage.*.token_count.reasoningOutputTokens",
	},
	NotCounted: []string{harness.NotCountedChildThreads},
}}

func (Plugin) UsageProjection() harness.UsageProjection { return usageShapes.Projection() }

func (Plugin) UsageReports() harness.UsageDeclaration { return usageShapes.Declaration() }

func (Plugin) DecodeTurnUsage(env harness.TurnEnvelope, kept []harness.UsageValue) harness.TurnUsage {
	return usageShapes.Decode(env, kept)
}
