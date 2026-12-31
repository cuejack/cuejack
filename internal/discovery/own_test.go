package discovery

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/owntest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestNoDiscoveryNeverRuns(t *testing.T) {
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := host.Config{Providers: map[string]host.Provider{owntest.Name: {Path: "/bin/sh"}}}
	if p, ok := cfg.ProviderProfile(plugins, owntest.Name); !ok || p.Unavailable() != "" {
		t.Fatalf("the provider is not available: %+v", p)
	}
	ref := New(context.Background(), store, plugins, func() host.Config { return cfg }, nil)
	var calls atomic.Int32
	ref.discover = func(context.Context, host.Profile) (harness.Catalog, error) {
		calls.Add(1)
		return harness.Catalog{}, nil
	}
	ref.Start()
	if refreshing, stale := ref.Ensure(owntest.Name); refreshing || stale {
		t.Fatalf("refreshing %v stale %v", refreshing, stale)
	}
	ref.Wait()
	if calls.Load() != 0 {
		t.Fatalf("discovery ran %d times", calls.Load())
	}
}
