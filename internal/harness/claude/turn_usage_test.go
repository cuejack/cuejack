package claude

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
)

func TestUsageDeclaration(t *testing.T) {
	want := harness.UsageDeclaration{Adapters: []string{"@agentclientprotocol/claude-agent-acp"}, Projection: "claude-agent-acp.1",
		Kinds: []string{"input", "output", "cache_read", "cache_write"}, PerModel: true, Fallback: true,
		Includes:   []string{harness.IncludesSubagents, harness.IncludesSideCalls},
		NotCounted: []string{harness.NotCountedAfterTurn}}
	if got := (Plugin{}).UsageReports(); !reflect.DeepEqual(got, want) {
		t.Fatalf("declaration = %+v", got)
	}
}

func decodeFixture(t *testing.T, name string, env harness.TurnEnvelope) harness.TurnUsage {
	t.Helper()
	d := Plugin{}.UsageReports()
	env.Adapter, env.Projection = d.Adapters[0], d.Projection
	return Plugin{}.DecodeTurnUsage(env, usagetest.Keep(t, Plugin{}, filepath.Join("testdata", "usage"), name))
}

func TestFallbackModel(t *testing.T) {
	u := decodeFixture(t, usagetest.Fallback, harness.TurnEnvelope{Model: "opus"})
	if u.Source != harness.SourceUsage || u.Partial != harness.PartialSubagents || len(u.Models) != 1 {
		t.Fatalf("usage = %+v", u)
	}
	if m := u.Models[0]; m.Model != "opus" || m.ModelFrom != harness.ModelFromTurnEnd || m.Input.Value != 2 || m.CacheRead.Value != 11384 || m.Reasoning.State != harness.TokensNotGiven {
		t.Fatalf("row = %+v", m)
	}
	if m := decodeFixture(t, usagetest.Fallback, harness.TurnEnvelope{}).Models[0]; m.Model != "" || m.ModelFrom != harness.ModelFromUnknown || m.Use != harness.UseTurn {
		t.Fatalf("row without a model = %+v", m)
	}
}

func TestPartialAfterStart(t *testing.T) {
	for start, partial := range map[string]string{"": "", harness.AfterLoad: harness.PartialSubagents, harness.AfterResume: harness.PartialSubagents} {
		u := decodeFixture(t, usagetest.Normal, harness.TurnEnvelope{AfterStart: start})
		if u.Source != harness.SourceModelUsage || u.Partial != partial || u.Caveat != "" {
			t.Fatalf("after %q: %+v", start, u)
		}
	}
	d := Plugin{}.UsageReports()
	kept := usagetest.Keep(t, Plugin{}, filepath.Join("testdata", "usage"), usagetest.Normal)
	zero := json.Number("0")
	for i := range kept {
		if kept[i].Number != nil && len(kept[i].At) == 1 { // a count of the model row
			kept[i].Number = &zero
			break
		}
	}
	if u := (Plugin{}).DecodeTurnUsage(harness.TurnEnvelope{Adapter: d.Adapters[0], Projection: d.Projection}, kept); !u.Usable() || u.Caveat != harness.CaveatZeroOrMissing {
		t.Fatalf("a count of 0: %+v", u)
	}
}
