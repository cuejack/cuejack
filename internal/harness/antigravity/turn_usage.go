package antigravity

import "github.com/cuejack/cuejack/internal/harness"

var _ harness.UsageProjector = Plugin{}

// AdapterName is agy's name in its ACP initialize answer.
const AdapterName = "Antigravity ACP Server"

// usageShapes are where agy's prompt result holds its token usage, as recorded
// with agy 1.5.12. A change of agy's
// fields adds a shape with a new ID; an entry is never edited once hosts
// journaled under it.
//
//   - `usage` is per turn, summed over the turn's model calls of the main
//     loop. It names no model: the turn's model is the session's, from the
//     turn's end.
//   - `inputTokens` is without the cache read, for Gemini and Claude
//     models;
//     `thoughtTokens` is part of `outputTokens` for Gemini. For Claude
//     models it is unverified: it was 0 at `medium` and no thought came.
//   - `cachedWriteTokens` is 0 on every turn, also where a Claude turn read
//     a cache that it wrote: agy counts written tokens as input. 0 is a
//     number, and the write premium is not counted.
//   - A subagent runs in its own conversation; its tokens are most likely
//     not in the parent's turn. Work after the turn has no prompt result.
var usageShapes = harness.UsageShapes{{
	ID:       "antigravity-usage.1",
	Adapters: []string{AdapterName},
	Flat: harness.UsageKinds{
		Input:      "usage.inputTokens",
		Output:     "usage.outputTokens",
		CacheRead:  "usage.cachedReadTokens",
		CacheWrite: "usage.cachedWriteTokens",
		Reasoning:  "usage.thoughtTokens",
	},
	NotCounted: []string{harness.NotCountedChildThreads, harness.NotCountedAfterTurn, harness.NotCountedCacheWritePremium},
}}

func (Plugin) UsageProjection() harness.UsageProjection { return usageShapes.Projection() }

func (Plugin) UsageReports() harness.UsageDeclaration { return usageShapes.Declaration() }

func (Plugin) DecodeTurnUsage(env harness.TurnEnvelope, kept []harness.UsageValue) harness.TurnUsage {
	return usageShapes.Decode(env, kept)
}
