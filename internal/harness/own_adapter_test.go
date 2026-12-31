package harness_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/owntest"
)

// seeded is the synthetic own-adapter plugin with another seed.
type seeded struct {
	owntest.Plugin
	seed harness.Catalog
}

func (s seeded) Seed() harness.Catalog { return s.seed }

func TestLaunchModesAreDeclared(t *testing.T) {
	good := owntest.Plugin{}.Seed()
	if acp, ok := good.LaunchMode(owntest.LaunchMode); !ok || acp != owntest.ACPMode {
		t.Fatalf("launch mode = %q %v", acp, ok)
	}
	if _, ok := good.LaunchMode("plan"); ok {
		t.Fatal("plan is no launch mode")
	}
	if _, err := harness.NewRegistry(owntest.Plugin{}); err != nil {
		t.Fatal(err)
	}
	for name, modes := range map[string][]harness.Choice{
		"itself":         {{ID: "x", ACPMode: "x"}},
		"a launch mode":  {{ID: "x", ACPMode: "y"}, {ID: "y", ACPMode: "default"}},
		"limitedDefault": {{ID: "default"}, {ID: "limited", ACPMode: "default"}},
	} {
		seed := harness.Catalog{Modes: modes, LimitedDefaultMode: "limited"}
		if _, err := harness.NewRegistry(seeded{seed: seed}); err == nil || !strings.Contains(err.Error(), "launch mode") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	read := harness.Catalog{Modes: []harness.Choice{{ID: "default", Description: "from the adapter"}, {ID: "plan"}}}
	got := read.WithLaunchModes(good)
	var ids []string
	for _, m := range got.Modes {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"default", "plan", owntest.LaunchMode}) || got.Modes[0].Description != "from the adapter" || len(read.Modes) != 2 {
		t.Fatalf("with launch modes = %+v (read %+v)", got.Modes, read.Modes)
	}
	if again := got.WithLaunchModes(good); len(again.Modes) != 3 {
		t.Fatalf("added twice: %+v", again.Modes)
	}
}

func TestOwnAdapterNamesItsVersionCommand(t *testing.T) {
	_, err := harness.NewRegistry(owntest.Plugin{Version: harness.Anchor{CheckedWith: "1.0.0"}})
	if err == nil || !strings.Contains(err.Error(), "version command") {
		t.Fatalf("no command: %v", err)
	}
}
