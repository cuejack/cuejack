package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// realisticProviders is a list as an owner with both harnesses set up
// sees it: the plugins' seed catalogs, usage, a limit, five profiles and
// two paired machines.
func realisticProviders() service.ProviderList {
	pct := 42
	provider := func(name string, seed harness.Catalog) service.ProviderView {
		modes := seed.Modes
		var models []service.ModelView
		for _, m := range seed.Models {
			models = append(models, service.ModelView{CatalogModel: m})
		}
		return service.ProviderView{Name: name, Configured: true, Available: true,
			Owner:       service.OwnerLimits{Source: service.SourceOwner},
			DefaultMode: &service.ModeView{Mode: modes[0].ID, Source: "Cuejack default"},
			Adapter: service.AdapterCatalog{Source: service.SourceSeed, AdapterVersion: seed.Adapter, HarnessVersion: seed.Harness,
				DefaultModel: seed.DefaultModel, Models: models, Modes: modes},
			Steer: "supported",
			Usage: &service.ProviderUsage{Window: "weekly", UsedPercent: &pct, ResetsAt: "2026-10-20T00:00:00Z", ObservedAt: "2026-10-15T09:00:00Z", Age: "5m"},
			Speed: service.SpeedView{Tiers: []string{"normal", "fast"}, Default: "normal", Source: "Cuejack default"}}
	}
	list := service.ProviderList{
		Providers: []service.ProviderView{provider("claude", claude.Seed()), provider("codex", codex.Seed())},
		Machines:  []service.MachineReach{{Name: "mbp", Reachable: true}, {Name: "studio", Reachable: false}},
	}
	list.Providers[1].Limits = []service.LimitView{{Provider: "codex", Kind: "rate", Scope: "account", State: "active", SeenAt: "2026-10-15T08:00:00Z", Source: "harness"}}
	for _, p := range []struct{ name, provider, purpose, model, effort, mode string }{
		{"claude-impl", "claude", "Implement on a branch", "opus", "medium", "acceptEdits"},
		{"claude-review", "claude", "Review a branch, no edits", "opus", "high", "plan"},
		{"codex-review", "codex", "Review a branch with Codex", "gpt-6.1-sol", "high", "read-only"},
		{"codex-impl", "codex", "Implement with Codex", "gpt-6.1-sol", "medium", "agent-full-access"},
		{"fake", "", "Synthetic worker", "", "", ""},
	} {
		v := service.Profile{Name: p.name, Purpose: p.purpose, Provider: p.provider, Permissions: "relay", Enabled: true, Available: true,
			Prefill: map[string]string{}, Steer: "supported", Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)}
		for k, x := range map[string]string{"model": p.model, "effort": p.effort, "mode": p.mode} {
			if x != "" {
				v.Prefill[k] = x
			}
		}
		if p.name == "claude-impl" {
			v.Without = []string{"advisor"}
		}
		if p.mode != "" {
			v.ResolvedMode = &service.ModeView{Mode: p.mode, Source: "profile", HighPermission: p.mode == "agent-full-access"}
		}
		list.Profiles = append(list.Profiles, v)
	}
	return list
}

func TestProvidersCompactByDefault(t *testing.T) {
	t.Parallel()
	list := agentList(realisticProviders())
	full, _ := json.Marshal(list)
	compact, _ := json.Marshal(compactProviders(list))
	t.Logf("providers: full %d bytes, compact %d bytes", len(full), len(compact))
	if len(compact) > 2000 || len(compact)*3 > len(full) {
		t.Fatalf("compact providers take %d bytes of %d", len(compact), len(full))
	}
	for _, gone := range []string{`"adapter"`, `"models"`, `"efforts"`, `"capabilities"`, `"configured"`} {
		if strings.Contains(string(compact), gone) {
			t.Fatalf("compact providers carry %s: %s", gone, compact)
		}
	}
	v := compactProviders(list)
	if p := v.Providers[1]; p.Name != "codex" || !p.Available || p.DefaultMode == nil || p.Speed != "normal" || p.Steer != "supported" || p.Usage == nil || len(p.Limits) != 1 {
		t.Fatalf("provider line = %+v", p)
	}
	if p := v.Profiles[3]; p.Name != "codex-impl" || p.Provider != "codex" || p.Purpose == "" || p.Model != "gpt-6.1-sol" || p.Effort != "medium" ||
		p.Speed != "normal" || p.Mode != "agent-full-access" || !p.HighPermission || !p.Available {
		t.Fatalf("profile line = %+v", p)
	}
	if p := v.Profiles[4]; p.Speed != "" || p.Mode != "" {
		t.Fatalf("generic profile line = %+v", p)
	}
	if len(v.Machines) != 2 || v.Next != providersNext {
		t.Fatalf("machines and next = %+v", v)
	}
	// A profile the owner turned off is not available, and says so.
	list.Profiles[0].Enabled = false
	if p := compactProviders(list).Profiles[0]; p.Available || p.Unavailable == "" {
		t.Fatalf("turned off profile = %+v", p)
	}
	// provider: its full entry and its profiles, as the full list has them.
	d, err := providerDetail(list, "codex")
	if err != nil || len(d.Providers) != 1 || len(d.Providers[0].Adapter.Models) == 0 || len(d.Profiles) != 2 || len(d.Machines) != 2 {
		t.Fatalf("detail = %+v, %v", d, err)
	}
	// The full entry names what a profile turns off; the compact line leaves
	// it out.
	if d, err := providerDetail(list, "claude"); err != nil || !slices.Equal(d.Profiles[0].Without, []string{"advisor"}) || strings.Contains(string(compact), `"without"`) {
		t.Fatalf("claude detail = %+v, %v", d.Profiles, err)
	}
}

// The compact list keeps the owner's nonempty limits and marks a default mode
// they refuse, so an agent can choose a value delegate accepts from it alone:
// owner modes [plan] with the seed's default bypassPermissions.
func TestCompactProvidersKeepTheOwnerLimits(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	cfg := host.Config{Providers: map[string]host.Provider{"claude": {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh",
		Modes: []string{"plan"}, Models: []string{"sonnet"}, Efforts: []string{"low"}}},
		Seeds: map[string]harness.Catalog{"claude": claude.Seed()}}
	serveDaemon(t, dir, local.Options{Config: cfg, Harnesses: plugins})
	p := originatorPeer(t, dir, Explicit("me"))
	c := ok(t, use(t, p, "providers", nil, nil))["providers"].([]any)[0].(map[string]any)
	allowed, _ := c["allowed"].(map[string]any)
	mode, _ := c["defaultMode"].(map[string]any)
	if c["name"] != "claude" || c["available"] != true || allowed == nil || allowed["modes"].([]any)[0] != "plan" ||
		allowed["models"].([]any)[0] != "sonnet" || allowed["efforts"].([]any)[0] != "low" ||
		mode["mode"] != "bypassPermissions" || !strings.Contains(mode["error"].(string), "allowed.modes") {
		t.Fatalf("claude = %v", c)
	}
	if r := use(t, p, "delegate", map[string]any{"provider": "claude", "cwd": repo(t), "brief": "b", "worktree": false}, nil); !r.IsError {
		t.Fatalf("delegate with the refused default = %s", r.Text)
	}
	ok(t, use(t, p, "delegate", map[string]any{"provider": "claude", "mode": "plan", "model": "sonnet", "effort": "low",
		"cwd": repo(t), "brief": "b", "worktree": false}, nil))
	// Without owner limits a provider line has no allowed and its default
	// mode no error.
	if x := ok(t, use(t, p, "providers", nil, nil))["providers"].([]any)[1].(map[string]any); x["allowed"] != nil || x["defaultMode"] != nil && x["defaultMode"].(map[string]any)["error"] != nil {
		t.Fatalf("codex = %v", x)
	}
}

func TestCompactProvidersWithOwnerLimitsStayShort(t *testing.T) {
	t.Parallel()
	list := agentList(realisticProviders())
	list.Providers[0].Owner.Models, list.Providers[0].Owner.Efforts, list.Providers[0].Owner.Modes = []string{"opus", "sonnet"}, []string{"medium", "high"}, []string{"plan", "acceptEdits"}
	list.Providers[1].Owner.Modes = []string{"read-only", "workspace-write"}
	full, _ := json.Marshal(list)
	compact, _ := json.Marshal(compactProviders(list))
	t.Logf("providers with owner limits: full %d bytes, compact %d bytes", len(full), len(compact))
	if len(compact) > 2000 || len(compact)*3 > len(full) {
		t.Fatalf("compact providers take %d bytes of %d", len(compact), len(full))
	}
	if v := compactProviders(list); v.Providers[0].DefaultMode.Error == "" || v.Providers[1].DefaultMode.Error != "" || list.Providers[0].DefaultMode.Error != "" {
		t.Fatalf("default modes = %+v %+v", v.Providers[0].DefaultMode, v.Providers[1].DefaultMode)
	}
}

// catalog50 is a recorded catalog of 50 model ids, the 1st in effect.
func catalog50() *service.AdapterCatalog {
	c := &service.AdapterCatalog{Source: service.SourceSession, ProbedAt: "2026-11-14T10:00:00.000000000Z", Note: service.SessionCatalogNote,
		DefaultModel: "model-00", DefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "accept-edits"}, {ID: "auto"}, {ID: "plan"}}}
	for j := range 50 {
		m := harness.CatalogModel{ID: fmt.Sprintf("model-%02d", j)}
		if j == 0 {
			m.Efforts = []string{"low", "medium", "high"}
		}
		c.Models = append(c.Models, service.ModelView{CatalogModel: m})
	}
	return c
}

// A generic profile's offered values are fitted to the compact result's
// budget. The whole catalog is read with provider set to the profile's
// name.
func TestCompactProvidersOfferedOfAGenericProfile(t *testing.T) {
	t.Parallel()
	list := agentList(realisticProviders())
	generic := slices.IndexFunc(list.Profiles, func(p service.Profile) bool { return p.Provider == "" })
	if generic < 0 {
		t.Fatal("no generic profile")
	}
	if v := compactProviders(list); v.Profiles[generic].Offered != nil || v.OfferedNote != "" {
		t.Fatalf("offered before any session = %+v", v.Profiles[generic].Offered)
	}
	list.Profiles[generic].Catalog = catalog50()
	v := compactProviders(list)
	content, _ := json.Marshal(v)
	wire, _ := json.Marshal(structured(v).wire())
	t.Logf("five profiles, a 50-model catalog: content %d bytes, wire %d bytes", len(content), len(wire))
	if len(content) > 2000 {
		t.Fatalf("compact providers take %d bytes, over mcp.R42's 2,000", len(content))
	}
	o := v.Profiles[generic].Offered
	if o == nil || o.Model != "model-00" || o.Mode != "default" || strings.Join(o.Efforts, ",") != "low,medium,high" ||
		o.ModelCount != 50 || len(o.Models) >= 50 || o.At == "" || v.OfferedNote == "" || v.OfferedLeftOut != 0 {
		t.Fatalf("offered = %+v, note %q, left out %d", o, v.OfferedNote, v.OfferedLeftOut)
	}
	// A list that fits whole has no count.
	small := agentList(realisticProviders())
	small.Profiles[generic].Catalog = &service.AdapterCatalog{Source: service.SourceSession, ProbedAt: "2026-11-14T10:00:00.000000000Z",
		DefaultModel: "m-b", Models: []service.ModelView{{CatalogModel: harness.CatalogModel{ID: "m-a"}}, {CatalogModel: harness.CatalogModel{ID: "m-b", Efforts: []string{"low", "high"}}}}, Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}}}
	if o := compactProviders(small).Profiles[generic].Offered; o == nil || strings.Join(o.Models, ",") != "m-a,m-b" || o.ModelCount != 0 ||
		strings.Join(o.Modes, ",") != "default,plan" || o.ModeCount != 0 || strings.Join(o.Efforts, ",") != "low,high" {
		t.Fatalf("whole offered = %+v", o)
	}
	// The detail of the profile has its whole catalog.
	d, err := providerDetail(list, list.Profiles[generic].Name)
	if err != nil || len(d.Providers) != 0 || len(d.Profiles) != 1 || d.Profiles[0].Catalog == nil || len(d.Profiles[0].Catalog.Models) != 50 {
		t.Fatalf("detail = %+v, %v", d, err)
	}

	// 20 generic profiles of 50 models each.
	many := service.ProviderList{}
	for i := range 20 {
		many.Profiles = append(many.Profiles, service.Profile{Name: fmt.Sprintf("generic-%02d", i), Purpose: "Synthetic generic agent",
			Available: true, Enabled: true, Steer: "unsupported", Catalog: catalog50()})
	}
	with := compactProviders(many)
	withContent, _ := json.Marshal(with)
	withWire, _ := json.Marshal(structured(with).wire())
	for i := range many.Profiles {
		many.Profiles[i].Catalog = nil
	}
	without := compactProviders(many)
	baseContent, _ := json.Marshal(without)
	baseWire, _ := json.Marshal(structured(without).wire())
	t.Logf("20 x 50: content %d (without offered %d), wire %d (without %d); left out %d", len(withContent), len(baseContent), len(withWire), len(baseWire), with.OfferedLeftOut)
	if len(withContent)-len(baseContent) > offeredBudget {
		t.Fatalf("offered adds %d bytes, over its budget of %d", len(withContent)-len(baseContent), offeredBudget)
	}
	kept := 0
	for _, p := range with.Profiles {
		if p.Offered != nil {
			kept++
		}
	}
	// The first profile keeps its smallest form at least; the others are
	// counted, never dropped without a word.
	if kept == 0 || with.Profiles[0].Offered == nil || with.OfferedLeftOut == 0 || kept+with.OfferedLeftOut != 20 || with.OfferedNote == "" {
		t.Fatalf("kept %d, left out %d, note %q", kept, with.OfferedLeftOut, with.OfferedNote)
	}
}
