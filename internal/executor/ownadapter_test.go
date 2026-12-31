package executor_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/owntest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The fake ACP agent is the provider's own binary: a synthetic adapter, not
// acceptance against a real harness.
func TestOwnAdapterProviderEndToEnd(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	prof, err := host.Profile{Name: "own", Purpose: "own adapter", Provider: owntest.Name, Path: e.bin,
		Adapter: host.AdapterCommand{Env: map[string]string{roleEnv: "agent", "FAKE_ACP_STATE": e.agent}}}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	cfg := host.ProfilesConfig(plugins, []host.Profile{prof})
	cfg.Seeds = map[string]harness.Catalog{owntest.Name: owntest.Plugin{}.Seed()}
	e.config, e.prof = &cfg, prof
	e.daemon()
	catalog := func() service.AdapterCatalog {
		t.Helper()
		list, err := e.svc.Providers(e.ctx, service.Agent)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(list.Providers, func(p service.ProviderView) bool { return p.Name == owntest.Name })
		if i < 0 || !list.Providers[i].Available {
			t.Fatalf("providers = %+v", list.Providers)
		}
		return list.Providers[i].Adapter
	}
	if c := catalog(); c.Source != service.SourceSeed || c.Refreshing {
		t.Fatalf("before any session: %+v", c)
	}
	argv := func() []string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(e.agent, "argv.log"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}

	high := e.delegate("fake:report", func(r *service.DelegateRequest) { r.Profile = "own" })
	d := e.wait(high, "completed", state(task.Completed))
	if d.Options.Context.Effective["mode"] != owntest.LaunchMode || !d.HighPermission {
		t.Fatalf("launch mode = %+v high %v", d.Options.Context, d.HighPermission)
	}
	if a := argv(); a[len(a)-1] != owntest.AdapterArg+" "+owntest.Flag {
		t.Fatalf("argv = %q", a)
	}
	c := catalog()
	var modes []string
	for _, m := range c.Modes {
		modes = append(modes, m.ID)
		if m.HighPermission != (m.ID == owntest.LaunchMode) {
			t.Fatalf("marks = %+v", c.Modes)
		}
	}
	if c.Source != service.SourceSession || c.ProbedAt == "" || c.Note != service.ProviderSessionNote ||
		!slices.Contains(modes, "plan") || modes[len(modes)-1] != owntest.LaunchMode {
		t.Fatalf("after a session: %+v", c)
	}
	// Without discovery the whole catalog is the session's; no model is
	// added with a source of its own.
	if len(c.Models) == 0 || slices.ContainsFunc(c.Models, func(m service.ModelView) bool { return m.Source != "" || m.OfferedAt != "" }) {
		t.Fatalf("models after a session: %+v", c.Models)
	}

	low := e.delegate("fake:report", func(r *service.DelegateRequest) { r.Profile, r.Mode = "own", "plan" })
	d = e.wait(low, "completed", state(task.Completed))
	if d.Options.Context.Effective["mode"] != "plan" || d.HighPermission {
		t.Fatalf("lower mode = %+v high %v", d.Options.Context, d.HighPermission)
	}
	if a := argv(); a[len(a)-1] != owntest.AdapterArg {
		t.Fatalf("argv = %q", a)
	}
}
