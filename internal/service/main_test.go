package service

import (
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"

	"github.com/cuejack/cuejack/internal/testenv"
)

// plugins are the registry these tests pass.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{})

// newRegistry is a registry of the given plugins, with the Claude and Codex
// providers of the fixtures beside them unless ps has plugins of those names.
func newRegistry(ps ...harness.Plugin) (*harness.Registry, error) {
	for _, p := range []harness.Plugin{claude.Plugin{}, codex.Plugin{}} {
		if !slices.ContainsFunc(ps, func(q harness.Plugin) bool { return q.Name() == p.Name() }) {
			ps = append(ps, p)
		}
	}
	return harness.NewRegistry(ps...)
}

// hostedOnly is a plugin's hosted side alone.
type hostedOnly struct{ harness.Hosted }

// TestMain keeps these tests away from the owner's harnesses: temporary
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, and failing claude and codex stubs
// first on PATH.
func TestMain(m *testing.M) {
	testenv.Main(m)
}

// setProviders replaces the providers of svc's configuration.
func setProviders(svc *Service, providers map[string]host.Provider) {
	cfg := svc.cfg()
	cfg.Providers = providers
	svc.profiles = host.StaticProfiles(cfg)
}
