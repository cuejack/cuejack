package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/owntest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

func TestSetupWritesAnOwnAdapterEntry(t *testing.T) {
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{Version: harness.Anchor{Command: "cuejack-no-such-own-cli"}})
	if err != nil {
		t.Fatal(err)
	}

	found, _ := findCLIs(context.Background(), plugins, adapters.Build(), nil)
	i := slices.IndexFunc(found, func(c adapters.CLI) bool { return c.Provider == owntest.Name })
	if i < 0 || !found[i].Own || found[i].Command != "cuejack-no-such-own-cli" || found[i].Binary != "" {
		t.Fatalf("found = %+v", found)
	}

	path := filepath.Join(t.TempDir(), "profiles.json")
	store := adapters.Store{Dir: t.TempDir()}
	clis := []adapters.CLI{{Provider: owntest.Name, Command: owntest.Name, Binary: "/bin/sh", Own: true}}
	var out bytes.Buffer
	if added, err := writeProviders(plugins, &out, path, store, adapters.Build(), clis); err != nil || !slices.Equal(added, []string{owntest.Name}) ||
		!strings.Contains(out.String(), owntest.Name+": added (adapter its own, path /bin/sh)") {
		t.Fatalf("%v %v %s", added, err, out.String())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Providers map[string]map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(b, &file); err != nil || len(file.Providers[owntest.Name]) != 1 || file.Providers[owntest.Name]["path"] != "/bin/sh" {
		t.Fatalf("entry = %s %v", b, err)
	}
	out.Reset()
	if added, err := writeProviders(plugins, &out, path, store, adapters.Build(), clis); err != nil || len(added) != 0 || !strings.Contains(out.String(), owntest.Name+": current") {
		t.Fatalf("repeat: %v %v %s", added, err, out.String())
	}
	cfg, err := host.LoadConfig(plugins, path)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := cfg.ProviderProfile(plugins, owntest.Name); !ok || !slices.Equal(p.Adapter.Command, []string{"/bin/sh", owntest.AdapterArg}) {
		t.Fatalf("provider profile = %+v", p.Adapter)
	}
	body := `{"providers":{"ownstub":{"path":"/bin/sh"}},"profiles":[{"name":"p","purpose":"x","provider":"ownstub","adapter":{"env":{"A":"1"}}}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if outside, err := outsideAdapters(plugins, path, store); err != nil || len(outside) != 0 {
		t.Fatalf("outside = %+v %v", outside, err)
	}
}

func TestEnvOnlyAdapterThroughTheDaemon(t *testing.T) {
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, owntest.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "cj-own-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	path := filepath.Join(dir, "profiles.json")
	// Neither binary is executable, so nothing starts them.
	body := `{"providers": {"ownstub": {"path": "/nonexistent/own"}, "claude": {"path": "/nonexistent/claude", "adapter": {"command": ["/nonexistent/claude-agent-acp"]}}}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runCommand(ctx, plugins, []string{"--state-dir", dir, "daemon", "serve"}, io.Discard, io.Discard, "test-version")
	}()
	t.Cleanup(func() { cancel(); <-done })
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if h, err := c.Health(ctx); err == nil && h["profilesDigest"] != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon did not start")
		}
	}
	envOf := func(profile, provider string) map[string]string {
		t.Helper()
		cfg, err := host.LoadConfig(plugins, path)
		if err != nil {
			t.Fatal(err)
		}
		if provider != "" {
			return cfg.Providers[provider].Adapter.Env
		}
		p, _ := cfg.Profile(profile)
		return p.Adapter.Env
	}
	if out, _, err := run(dir, "profile", "create", "own", "--purpose", "x", "--provider", owntest.Name, "--env", "OWN_A=1"); err != nil || !strings.Contains(out, "profile own created") {
		t.Fatalf("create: %v\n%s", err, out)
	}
	if e := envOf("own", ""); e["OWN_A"] != "1" {
		t.Fatalf("created env = %v", e)
	}
	if out, _, err := run(dir, "profile", "edit", "own", "--env", "OWN_B=2"); err != nil || !strings.Contains(out, "profile own changed") {
		t.Fatalf("edit keeping the provider: %v\n%s", err, out)
	}
	if e := envOf("own", ""); e["OWN_B"] != "2" || e["OWN_A"] != "" {
		t.Fatalf("edited env = %v", e)
	}
	if out, _, err := run(dir, "provider", "set", owntest.Name, "--env", "OWN_C=3"); err != nil || !strings.Contains(out, "written") {
		t.Fatalf("provider set: %v\n%s", err, out)
	}
	if e := envOf("", owntest.Name); e["OWN_C"] != "3" {
		t.Fatalf("provider env = %v", e)
	}
	before, _ := os.ReadFile(path)
	for name, args := range map[string][]string{
		"another provider's profile":    {"profile", "create", "c", "--purpose", "x", "--provider", "claude", "--env", "A=1"},
		"a generic profile":             {"profile", "create", "g", "--purpose", "x", "--env", "A=1"},
		"an edit into another provider": {"profile", "edit", "own", "--provider", "claude", "--env", "A=1"},
		"another provider's entry":      {"provider", "set", "claude", "--env", "A=1"},
	} {
		if _, _, err := run(dir, args...); err == nil || !strings.Contains(err.Error(), "needs an adapter command") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("a refused write changed the file:\n%s", after)
	}
}
