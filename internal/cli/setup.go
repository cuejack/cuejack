package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/procrun"
	"github.com/cuejack/cuejack/internal/service"
)

// setupOptions is the composition root's part of the owner's setup read
// (setup.md): the daemon's build and how it runs, the integration reads of
// `integrate status`, and on macOS the folder check's file system.
func (e *env) setupOptions(binary string, underService bool, environment string) service.SetupOptions {
	o := service.SetupOptions{Version: e.version, Binary: binary, UnderService: underService, Environment: environment,
		Integrations: e.setupProbes(), SaysSignedOut: func(ctx context.Context, p host.Profile) bool { return p.SaysSignedOut(ctx, e.plugins) },
		Adapters: func(ctx context.Context) adapters.Status {
			st, err := readAdapterStatus(ctx, e.plugins)
			if err != nil {
				st.Error, st.Line = err.Error(), "the adapter set cannot be read: "+err.Error()
			}
			return st
		}}
	if m, err := e.manager(); err == nil {
		o.ServiceName = m.Kind()
	}
	if runtime.GOOS == "darwin" {
		o.Folders, o.Grants = permissions.Disk{}, readGrants
		o.Home, _ = os.UserHomeDir()
	}
	return o
}

// readGrants reads the grants in a child of the daemon (`cuejack __grants`),
// which macOS judges as it judges the daemon's agents: a new process has no
// old answer, and the daemon loads no AppKit. Tests replace it.
var readGrants = func(ctx context.Context, ask string) map[string]bool {
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, self, "__grants", ask)
	cmd.Stdout = &out
	got := map[string]bool{}
	if procrun.RunGroup(ctx, cmd) != nil || json.Unmarshal(out.Bytes(), &got) != nil {
		return nil
	}
	return got
}

// setupProbes read each harness integration as `integrate status` does,
// in the daemon's environment.
func (e *env) setupProbes() []service.SetupProbe {
	var out []service.SetupProbe
	for _, it := range integration.All(e.plugins) {
		out = append(out, service.SetupProbe{Harness: it.Name(), Name: it.Integration().Title, Uses: it.SetupUses,
			Read: func(ctx context.Context) service.SetupIntegration {
				return it.SetupRead(ctx, e.integrationEnv(it.Name(), nil))
			}})
	}
	return out
}
