package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/owntest"
	"github.com/cuejack/cuejack/internal/host"
)

// With the synthetic own-adapter plugin.
func TestOwnAdapterProviderThroughTheService(t *testing.T) {
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{})
	if err != nil {
		t.Fatal(err)
	}

	svc, _ := open(t)
	svc.plugins = plugins
	prof, err := host.Profile{Name: "own", Purpose: "x", Provider: owntest.Name, Path: "/bin/sh",
		Adapter: host.AdapterCommand{Env: map[string]string{"OWN_SECRET": "synthetic-value"}}}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{owntest.Name: {Path: "/bin/sh"}},
		Seeds: map[string]harness.Catalog{owntest.Name: owntest.Plugin{}.Seed()}, Profiles: []host.Profile{prof}})
	ctx := context.Background()
	list, err := svc.Providers(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Providers, func(p ProviderView) bool { return p.Name == owntest.Name })
	if i < 0 {
		t.Fatalf("providers = %+v", list.Providers)
	}
	v := list.Providers[i]
	if v.Adapter.Source != SourceSeed || v.Adapter.Refreshing || v.DefaultMode == nil ||
		*v.DefaultMode != (ModeView{Mode: owntest.LaunchMode, Source: host.ModeFromCuejack, HighPermission: true}) {
		t.Fatalf("provider = %+v %+v", v.Adapter, v.DefaultMode)
	}
	if m := v.Adapter.Modes[len(v.Adapter.Modes)-1]; m.ID != owntest.LaunchMode || !m.HighPermission || m.ACPMode != owntest.ACPMode {
		t.Fatalf("launch mode = %+v", m)
	}
	a := list.Profiles[0].Adapter
	if a == nil || !slices.Equal(a.Command, []string{"/bin/sh", owntest.AdapterArg, owntest.Flag}) || !slices.Equal(a.Env, []string{"OWN_SECRET"}) {
		t.Fatalf("profile adapter = %+v", a)
	}
	if b, _ := json.Marshal(list.Profiles); strings.Contains(string(b), "synthetic-value") {
		t.Fatalf("an env value is listed: %s", b)
	}

	delegate := func(mode string) Task {
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: owntest.Name, Mode: mode, Brief: "b " + mode, Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	adjust := func(tk Task, mode string) error {
		_, err := svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: "me", Mode: mode})
		return err
	}
	high := delegate("")
	if high.Options.Context.Resolved["mode"] != owntest.LaunchMode || !high.HighPermission {
		t.Fatalf("default = %+v", high.Options)
	}
	refused := "mode " + owntest.LaunchMode + " is set when the adapter starts. Start a new context to change into or out of " + owntest.LaunchMode + "."
	if err := adjust(high, "plan"); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), refused) {
		t.Fatalf("out of the launch mode: %v", err)
	}
	if err := adjust(high, owntest.LaunchMode); err != nil {
		t.Fatalf("the launch mode again: %v", err)
	}
	low := delegate("plan")
	if err := adjust(low, owntest.LaunchMode); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), refused) {
		t.Fatalf("into the launch mode: %v", err)
	}
	if err := adjust(low, "default"); err != nil {
		t.Fatalf("between lower modes: %v", err)
	}
}
