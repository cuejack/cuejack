package host

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/owntest"
)

// ownPlugins are Claude, Codex and the synthetic own-adapter plugin.
var ownPlugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{})

func TestOwnAdapterCommandFollowsTheLaunch(t *testing.T) {
	plugins := ownPlugins
	dir := t.TempDir()
	path := filepath.Join(dir, "profiles.json")
	load := func(body string) (Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(plugins, path)
	}
	cfg, err := load(`{"providers":{"ownstub":{"path":"/bin/sh","adapter":{"env":{"OWN_A":"1"}}}},
"profiles":[{"name":"low","purpose":"x","provider":"ownstub","mode":"plan"},
{"name":"high","purpose":"x","provider":"ownstub","adapter":{"env":{"OWN_B":"2"}}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = map[string]harness.Catalog{owntest.Name: owntest.Plugin{}.Seed()}
	low, _ := cfg.Profile("low")
	if !slices.Equal(low.Adapter.Command, []string{"/bin/sh", "acp"}) || low.Adapter.Env["OWN_A"] != "1" {
		t.Fatalf("low = %+v", low.Adapter)
	}
	high, _ := cfg.Profile("high")
	if high.Adapter.Env["OWN_B"] != "2" || high.Adapter.Env["OWN_A"] != "" {
		t.Fatalf("a profile's own env = %+v", high.Adapter)
	}
	snap, err := cfg.Resolve(plugins, "high", "", Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Mode != owntest.LaunchMode || snap.ModeSource != ModeFromCuejack || !snap.HighPermission(snap.Mode) ||
		!slices.Equal(snap.Adapter.Command, []string{"/bin/sh", "acp", owntest.Flag}) || snap.launch(plugins).Mode != owntest.LaunchMode {
		t.Fatalf("Cuejack default = %+v", snap)
	}
	snap, err = cfg.Resolve(plugins, "high", "", Options{Mode: "plan"}, nil)
	if err != nil || !slices.Equal(snap.Adapter.Command, []string{"/bin/sh", "acp"}) || snap.launch(plugins).Mode != "" {
		t.Fatalf("a lower mode = %+v %v", snap.Adapter, err)
	}
	if snap, err = cfg.Resolve(plugins, "", owntest.Name, Options{}, nil); err != nil || !slices.Equal(snap.Adapter.Command, []string{"/bin/sh", "acp", owntest.Flag}) {
		t.Fatalf("the provider = %+v %v", snap.Adapter, err)
	}
	for name, body := range map[string]string{
		"an entry's command":  `{"providers":{"ownstub":{"path":"/bin/sh","adapter":{"command":["/bin/sh"]}}}}`,
		"a profile's command": `{"profiles":[{"name":"p","purpose":"x","provider":"ownstub","path":"/bin/sh","adapter":{"command":["/bin/sh"]}}]}`,
	} {
		if _, err := load(body); err == nil || !strings.Contains(err.Error(), "is its own adapter") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := load(`{"profiles":[{"name":"p","purpose":"x","provider":"ownstub"}]}`); err == nil || !strings.Contains(err.Error(), "set path") {
		t.Fatalf("no path: %v", err)
	}
	cfg, err = load(`{"profiles":[{"name":"a","purpose":"x","provider":"ownstub","path":"/bin/sh","mode":"plan"},
{"name":"b","purpose":"x","provider":"ownstub","path":"/bin/sh"}]}`)
	if err != nil || cfg.Underived[owntest.Name] != "" || !cfg.Providers[owntest.Name].Derived {
		t.Fatalf("derived = %+v %v", cfg, err)
	}
	if p, ok := cfg.ProviderProfile(plugins, owntest.Name); !ok || !slices.Equal(p.Adapter.Command, []string{"/bin/sh", "acp"}) {
		t.Fatalf("derived profile = %+v", p.Adapter)
	}
}

// modeOption is a mode config option with value in effect.
func modeOption(value string) []acp.ConfigOption {
	raw, _ := json.Marshal(value)
	return []acp.ConfigOption{{ID: "mode", Category: "mode", Type: "select", CurrentValue: raw,
		Options: json.RawMessage(`[{"value":"default","name":"Default"},{"value":"plan","name":"Plan"}]`)}}
}

// modeAdapter answers each set_config_option with the mode set in effect,
// recording the values set, over a pipe client.
func modeAdapter(t *testing.T) (*acp.Client, *atomic.Value) {
	t.Helper()
	r, w := io.Pipe()
	reqr, reqw := io.Pipe()
	t.Cleanup(func() { r.Close(); reqr.Close() })
	var set atomic.Value
	go func() {
		dec := json.NewDecoder(reqr)
		for {
			var req struct {
				ID     json.RawMessage            `json:"id"`
				Params acp.SetConfigOptionRequest `json:"params"`
			}
			if dec.Decode(&req) != nil {
				return
			}
			set.Store(req.Params.Value)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": modeOption(req.Params.Value)}})
		}
	}()
	return acp.NewClient(r, reqw, nil), &set
}

func TestLaunchModeIsTheACPModeUnderneath(t *testing.T) {
	plugins := ownPlugins
	lm := launchModeOf(plugins, owntest.Name, owntest.LaunchMode)
	if lm != (launchMode{mode: owntest.LaunchMode, acp: owntest.ACPMode}) || launchModeOf(plugins, owntest.Name, "plan") != (launchMode{}) || launchModeOf(plugins, "claude", owntest.LaunchMode) != (launchMode{}) {
		t.Fatalf("launch mode = %+v", lm)
	}
	target := map[string]string{"mode": owntest.LaunchMode}
	ctx := context.Background()
	// In effect already: nothing is set.
	in, _, required, _, err := setSettings(ctx, nil, "s", modeOption("default"), nil,
		settingsCall{set: target, required: target, ceiling: []string{owntest.LaunchMode}, launch: lm})
	if err != nil || in["mode"] != owntest.LaunchMode || required["mode"] != owntest.LaunchMode {
		t.Fatalf("in effect = %v required %v: %v", in, required, err)
	}
	// Another ACP mode in effect: the ACP mode underneath is set.
	c, set := modeAdapter(t)
	in, _, _, _, err = setSettings(ctx, c, "s", modeOption("plan"), nil, settingsCall{set: target, required: target, launch: lm})
	if err != nil || in["mode"] != owntest.LaunchMode || set.Load() != owntest.ACPMode {
		t.Fatalf("from plan = %v, set %v: %v", in, set.Load(), err)
	}
	// The ceiling names the modes Cuejack shows.
	if _, _, _, _, err = setSettings(ctx, nil, "s", modeOption("default"), nil,
		settingsCall{set: target, required: target, ceiling: []string{"default"}, launch: lm}); err == nil || !strings.Contains(err.Error(), "outside the modes") {
		t.Fatalf("ceiling: %v", err)
	}
	if _, _, _, _, err = setSettings(ctx, nil, "s", modeOption("default"), nil, settingsCall{set: target, required: target}); err == nil {
		t.Fatal("the launch mode was set without its launch")
	}
	for _, c := range []struct {
		from, to string
		refused  bool
	}{
		{owntest.LaunchMode, "plan", true}, {"plan", owntest.LaunchMode, true}, {"default", owntest.LaunchMode, true},
		{owntest.LaunchMode, owntest.LaunchMode, false}, {"plan", "default", false}, {owntest.LaunchMode, "", false},
	} {
		err := LaunchModeChange(plugins, owntest.Name, c.from, c.to)
		if (err != nil) != c.refused || (err != nil && !strings.Contains(err.Error(), "Start a new context to change into or out of "+owntest.LaunchMode)) {
			t.Fatalf("%s to %s: %v", c.from, c.to, err)
		}
	}
}
