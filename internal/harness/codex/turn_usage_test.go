package codex

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
)

func TestUsageDeclaration(t *testing.T) {
	want := harness.UsageDeclaration{Adapters: []string{"@agentclientprotocol/codex-acp"}, Projection: "codex-acp.1",
		Kinds: []string{"input", "output", "cache_read", "cache_write", "reasoning"}, PerModel: true,
		NotCounted: []string{harness.NotCountedChildThreads}}
	if got := (Plugin{}).UsageReports(); !reflect.DeepEqual(got, want) {
		t.Fatalf("declaration = %+v", got)
	}
}

// Codex's `usage` is JSON null when it reported none (an early cancel).
func TestUsageNullKeepsNothing(t *testing.T) {
	dir, d := filepath.Join("testdata", "usage"), Plugin{}.UsageReports()
	env := harness.TurnEnvelope{Adapter: d.Adapters[0], Projection: d.Projection, Model: "gpt-6-luna", AfterStart: harness.AfterLoad}
	if kept := usagetest.Keep(t, Plugin{}, dir, usagetest.NoUsage); len(kept) != 0 || (Plugin{}).DecodeTurnUsage(env, kept).Usable() {
		t.Fatalf("usage null: kept %v", kept)
	}
	u := (Plugin{}).DecodeTurnUsage(env, usagetest.Keep(t, Plugin{}, dir, usagetest.Normal))
	if !u.Usable() || u.Caveat != "" || u.Partial != "" || u.Models[0].CacheWrite != usagetest.Reported(0) {
		t.Fatalf("normal after a load: %+v", u)
	}
}
