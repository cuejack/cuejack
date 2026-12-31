package claude

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.UsageReporter = Plugin{}

// The token usage a joined Claude Code session reports through the Mod. The Mod forwards one item per observation:
//
//	{"event": "turn.complete", "turnId", "agentId"?, "at",
//	 "usage": {input_tokens, output_tokens, cache_read_input_tokens,
//	           cache_creation_input_tokens, model},
//	 "models"?: [{model, the four counts}], "partial"?: "nested_calls",
//	 "capture"?: "checked"}
//	{"event": "session.compact", "id", "agentId"?, "at",
//	 "usage": {the four counts, no model}}
//
// The meanings are Claude Code's (its Mod API, ModelUsage and TurnUsage):
// input_tokens is the uncached input, so it is the neutral input as it is; the
// cache counts are reads and writes; output holds thinking, with no count of
// its own, so reasoning is not given. A turn's counts are its requests' sum and
// its model only the last request's. `models` is the Mod's per-model sums of
// the turn's turn.step results; `partial` says that a step used a nested call.
const reportProjectionID = "claude-mod.1"

// captureChecked is the item's "capture" from a Mod that checked a turn's sums
// before it sent them.
const captureChecked = "checked"

// Events the Mod forwards (the item's "event").
const (
	eventTurn    = "turn.complete"
	eventCompact = "session.compact"
)

var countNames = [4]string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"}

// maxModels bounds the per-model sums of a turn the Mod forwards.
const maxModels = 4

// maxJSCount is the largest count this projection reads: every count went
// through a JavaScript number (the engine's, then the Mod's), which holds
// integers exactly up to 2^53 - 1. A larger one may have been rounded
// before the Mod saw it, so it is unreadable, not int64's bound.
const maxJSCount = 1<<53 - 1

func (Plugin) ReportProjection() harness.UsageProjection {
	p := harness.UsageProjection{ID: reportProjectionID}
	for _, path := range []string{"event", "turnId", "agentId", "id", "at", "partial", "capture", "usage.model", "models.*.model"} {
		p.Paths = append(p.Paths, harness.UsagePath{Path: path, Type: harness.SlotString})
	}
	for _, c := range countNames {
		p.Paths = append(p.Paths, harness.UsagePath{Path: "usage." + c, Type: harness.SlotNumber})
		p.Paths = append(p.Paths, harness.UsagePath{Path: "models.*." + c, Type: harness.SlotNumber})
	}
	return p
}

// Why a row of each use can have no model.
const (
	whyTurnModel = "Claude Code gives a turn's counts as the sum of its requests and names only the last request's model. " +
		"A turn has its models only when the Mod saw the turn start and every request give a result, in order."
	whyCompactionModel = "Claude Code does not name the model of a compaction."
)

// ReportDeclares: four kinds; a row with a model holds that model's requests
// only; no item holds the session title and the prompt suggestions after a turn
// (side calls) or the nested calls inside a request; items are observations of
// the Mod (a compaction's key is the load's, so two loads count one compaction
// twice); why a row can have no model, by use.
func (Plugin) ReportDeclares() harness.UsageDeclaration {
	return harness.UsageDeclaration{Projection: reportProjectionID, Kinds: []string{"input", "output", "cache_read", "cache_write"},
		PerModel: true, NotCounted: []string{harness.NotCountedSideCalls, harness.NotCountedNestedCalls}, AsObserved: true,
		ModelUnknown: map[string]string{harness.UseTurn: whyTurnModel, harness.UseSubagent: whyTurnModel, harness.UseCompaction: whyCompactionModel}}
}

// DecodeUsageReport reads one forwarded item. Its identity: a turn's turnId
// with its agentId (a subagent's turns have their own), a compaction's id that
// the Mod made. Without one the item is not stored.
func (Plugin) DecodeUsageReport(env harness.ReportEnvelope, kept []harness.UsageValue) (harness.UsageItem, bool) {
	text, numbers := map[string]string{}, map[string]*json.Number{}
	type split struct {
		model  string
		counts map[string]*json.Number
	}
	byIndex := map[int]*split{}
	for _, v := range kept {
		if len(v.At) == 1 { // a value of models[i]
			s := byIndex[v.At[0]]
			if s == nil {
				s = &split{counts: map[string]*json.Number{}}
				byIndex[v.At[0]] = s
			}
			switch {
			case v.String != nil:
				s.model = *v.String
			case v.Number != nil:
				s.counts[v.Path] = v.Number
			}
			continue
		}
		switch {
		case v.String != nil:
			text[v.Path] = *v.String
		case v.Number != nil:
			numbers[v.Path] = v.Number
		}
	}
	item := harness.UsageItem{Agent: text["agentId"]}
	use := harness.UseTurn
	switch text["event"] {
	case eventTurn:
		if text["turnId"] == "" {
			return harness.UsageItem{}, false
		}
		item.Turn = text["turnId"]
		item.Key = "t:" + item.Turn
		if item.Agent != "" {
			item.Key += "@" + item.Agent
			use = harness.UseSubagent
		}
	case eventCompact:
		if text["id"] == "" {
			return harness.UsageItem{}, false
		}
		item.Key, use = "c:"+text["id"], harness.UseCompaction
	default:
		return harness.UsageItem{}, false
	}
	if env.Projection != reportProjectionID {
		item.Usage.Reason = harness.ReasonUnknownProjection
		return item, true
	}
	if at, err := time.Parse(time.RFC3339Nano, text["at"]); err == nil {
		item.At = at.UTC()
	}
	whole := harness.ModelUsage{Use: use, ModelFrom: harness.ModelFromUnknown, Reasoning: harness.TokenCount{State: harness.TokensNotGiven}}
	for i, c := range kindsOf(&whole) {
		*c = readCount(numbers["usage."+countNames[i]])
	}
	rows, source := []harness.ModelUsage{whole}, harness.SourceUsage
	if use != harness.UseCompaction && len(byIndex) > 0 {
		var splits []split
		for _, i := range slices.Sorted(func(yield func(int) bool) {
			for i := range byIndex {
				if !yield(i) {
					return
				}
			}
		}) {
			splits = append(splits, *byIndex[i])
		}
		models := make([]harness.ModelUsage, 0, len(splits))
		for _, s := range splits {
			m := harness.ModelUsage{Model: s.model, ModelFrom: harness.ModelFromAdapter, Use: use, Reasoning: harness.TokenCount{State: harness.TokensNotGiven}}
			for i, c := range kindsOf(&m) {
				*c = readCount(s.counts["models.*."+countNames[i]])
			}
			models = append(models, m)
		}
		// Sums that differ from the turn's counts replace them only from a
		// Mod that checked every step; an older Mod's sums have no such
		// check (one response noted twice counts twice), so for its items
		// they only split counts they equal.
		equal, ok := stepSums(whole, models, text["usage.model"])
		switch {
		case ok && equal:
			rows = models
		case ok && text["capture"] == captureChecked:
			rows, source = models, harness.SourceModelUsage
		}
	}
	u := harness.TurnUsage{Decoder: reportProjectionID, Source: source, Models: rows}
	if use != harness.UseCompaction && text["partial"] == harness.PartialNestedCalls {
		u.Partial = harness.PartialNestedCalls
	}
	for _, m := range rows {
		for _, k := range m.Kinds() {
			// Claude Code reads a count the response left out as 0.
			if k.State == harness.TokensReported && k.Value == 0 {
				u.Caveat = harness.CaveatZeroOrMissing
			}
		}
	}
	item.Usage = u
	return item, true
}

func kindsOf(m *harness.ModelUsage) [4]*harness.TokenCount {
	return [4]*harness.TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite}
}

// readCount reads one count: a whole number from 0 to maxJSCount, else
// unreadable (missing, negative, a fraction, too large).
func readCount(n *json.Number) harness.TokenCount {
	if n == nil {
		return harness.TokenCount{State: harness.TokensUnreadable}
	}
	v, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil || v < 0 || v > maxJSCount {
		return harness.TokenCount{State: harness.TokensUnreadable}
	}
	return harness.TokenCount{State: harness.TokensReported, Value: v}
}

// stepSums reads the Mod's per-model sums of a turn's steps. ok: they are
// usable rows, 1 to maxModels with distinct, bounded model names, one of them
// the turn's last model, every count reported, and for each kind a sum that
// does not pass int64. equal: for each kind the sum is the turn's reported
// count.
func stepSums(whole harness.ModelUsage, models []harness.ModelUsage, last string) (equal, ok bool) {
	if len(models) == 0 || len(models) > maxModels {
		return false, false
	}
	seen := map[string]bool{}
	for _, m := range models {
		if m.Model == "" || len(m.Model) > harness.MaxUsageString || seen[m.Model] {
			return false, false
		}
		seen[m.Model] = true
	}
	if !seen[last] {
		return false, false
	}
	equal = true
	w := kindsOf(&whole)
	for i := range w {
		var sum int64
		for _, m := range models {
			c := kindsOf(&m)[i]
			var added bool
			if c.State != harness.TokensReported {
				return false, false
			}
			if sum, added = addCount(sum, c.Value); !added {
				return false, false
			}
		}
		equal = equal && w[i].State == harness.TokensReported && sum == w[i].Value
	}
	return equal, true
}

// addCount adds two counts of 0 or more; ok is false when the sum would
// pass int64.
func addCount(a, b int64) (int64, bool) {
	if b > 0 && a > (1<<63-1)-b {
		return 0, false
	}
	return a + b, true
}
