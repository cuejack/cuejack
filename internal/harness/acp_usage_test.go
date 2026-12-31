package harness_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
)

func TestTurnUsageReaderChoice(t *testing.T) {
	r, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	if r.TurnUsageReader("") != harness.StandardUsage || r.TurnUsageReader("no-such-plugin") != harness.StandardUsage {
		t.Fatal("a session without a projector does not get the standard reader")
	}
	for _, name := range []string{"claude", "codex"} {
		p, ok := r.UsageProjector(name)
		if !ok || r.TurnUsageReader(name) != harness.TurnUsageReader(p) {
			t.Fatalf("%s: the plugin's projector does not win", name)
		}
		if p.UsageProjection().ID == harness.StandardUsageID {
			t.Fatalf("%s uses the standard projection id", name)
		}
	}
	if err := harness.StandardUsage.UsageProjection().Validate(); err != nil {
		t.Fatal(err)
	}
	if err := usagetest.Declared(harness.StandardUsage.UsageReports()); err != nil {
		t.Fatal(err)
	}
}

func TestStandardUsage(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "acp-usage", "normal.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := harness.StandardUsage
	env := harness.TurnEnvelope{Adapter: "any-adapter", Projection: harness.StandardUsageID, Model: "turn-model"}
	for name, c := range map[string]struct {
		result string
		env    harness.TurnEnvelope
		reason string
	}{
		"recorded":           {string(b), env, harness.ReasonScopeUnknown},
		"a session total":    {`{"stopReason":"end_turn","usage":{"inputTokens":200,"outputTokens":20,"totalTokens":220}}`, env, harness.ReasonScopeUnknown},
		"zeros":              {`{"stopReason":"end_turn","usage":{"inputTokens":0,"outputTokens":0,"totalTokens":0}}`, env, harness.ReasonScopeUnknown},
		"no count":           {`{"stopReason":"end_turn","usage":{"inputTokens":"many"}}`, env, harness.ReasonNoNumber},
		"another projection": {string(b), harness.TurnEnvelope{Projection: "claude-agent-acp.1"}, harness.ReasonUnknownProjection},
	} {
		t.Run(name, func(t *testing.T) {
			kept, _, cut := r.UsageProjection().Keep(json.RawMessage(c.result), 64)
			if cut {
				t.Fatal("cut")
			}
			u := r.DecodeTurnUsage(c.env, kept)
			if u.Check() != c.reason || len(u.Models) != 0 {
				t.Fatalf("usage = %+v, want reason %s and no rows", u, c.reason)
			}
		})
	}
	if d := r.UsageReports(); len(d.Kinds) != 0 || d.PerModel || d.Fallback || len(d.NotCounted) != 0 || d.Projection != harness.StandardUsageID {
		t.Fatalf("declaration = %+v", d)
	}
}
