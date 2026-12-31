package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// bridgeOnly reports whether a session allows exactly the bridge's tools
// as agy names them: the plugin's BridgeTools, with no profile autoAllow.
func bridgeOnly(names []string) bool {
	want := antigravity.Plugin{}.BridgeTools(harness.BridgeServer, host.BridgeTools())
	return slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(want)))
}

func TestSwitchFromTheGenericProfile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-agy-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	path := filepath.Join(dir, "profiles.json")
	// The live bridge profile as on both Macs, and the entry setup writes.
	// The binary does not exist, so nothing starts it.
	body := `{"providers": {"antigravity": {"path": "/nonexistent/agy"}},
"profiles": [{"name": "agy", "purpose": "Antigravity CLI", "adapter": {"command": ["/nonexistent/agy", "acp", "--dangerously-skip-permissions"]},
 "mode": "auto", "model": "gemini-4-neon", "effort": "medium", "autoAllow": ["mcp_cuejack_executor_task_done"]},
 {"name": "antigravity", "purpose": "a generic profile named like the provider", "adapter": {"command": ["/nonexistent/other", "acp"]}}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	resolve := func(profile, provider string) (host.Profile, error) {
		t.Helper()
		cfg, err := host.LoadConfig(harnesses, path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Seeds = harnesses.Seeds()
		return cfg.Resolve(harnesses, profile, provider, host.Options{}, nil)
	}
	if p, err := resolve("agy", ""); err != nil || p.Provider != "" || p.Adapter.Command[0] != "/nonexistent/agy" || p.Mode != "auto" {
		t.Fatalf("--profile agy before the switch: %+v %v", p, err)
	}
	if p, err := resolve("antigravity", ""); err != nil || p.Provider != "" || p.Adapter.Command[0] != "/nonexistent/other" {
		t.Fatalf("--profile antigravity: %+v %v", p, err)
	}
	if p, err := resolve("", "antigravity"); err != nil || p.Provider != antigravity.Name || p.Mode != antigravity.LaunchMode || !bridgeOnly(p.AutoAllow) ||
		strings.Join(p.Adapter.Command, " ") != "/nonexistent/agy acp "+antigravity.SkipFlag {
		t.Fatalf("--provider antigravity: %+v %v", p, err)
	}
	if _, err := resolve("agy", "antigravity"); err == nil || !strings.Contains(err.Error(), "profile agy is for provider generic") {
		t.Fatalf("both named before the switch: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"--state-dir", dir, "daemon", "serve"}, io.Discard, io.Discard, "test-version")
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
	list, err := c.Providers(ctx, "")
	if err != nil || list.ProfilesError != "" {
		t.Fatalf("providers: %+v %v", list, err)
	}
	found := map[string]string{}
	for _, p := range list.Profiles {
		found[p.Name] = p.Provider
	}
	if pv, ok := found["agy"]; !ok || pv != "" {
		t.Fatalf("profiles = %+v", list.Profiles)
	}

	// The documented edit that gives the generic profile the key keeps its
	// adapter command and adds the env (an edit replaces the adapter as a whole,
	// so --env alone is refused); its adapter then gets that key and not an
	// inherited one.
	before, _ := os.ReadFile(path)
	if _, _, err := run(dir, "profile", "edit", "agy", "--env", "GEMINI_API_KEY=synthetic-explicit"); err == nil || !strings.Contains(err.Error(), "needs an adapter command") {
		t.Fatalf("--env alone: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("a refused edit changed the file:\n%s", after)
	}
	if out, _, err := run(dir, "profile", "edit", "agy", "--adapter", "/nonexistent/agy", "--adapter", "acp", "--adapter", "--dangerously-skip-permissions",
		"--env", "GEMINI_API_KEY=synthetic-explicit"); err != nil || !strings.Contains(out, "profile agy changed") {
		t.Fatalf("the documented key edit: %v\n%s", err, out)
	}
	keyed, err := resolve("agy", "")
	if err != nil || strings.Join(keyed.Adapter.Command, " ") != "/nonexistent/agy acp --dangerously-skip-permissions" || keyed.Mode != "auto" || len(keyed.AutoAllow) != 1 {
		t.Fatalf("after the key edit: %+v %v", keyed, err)
	}
	env, err := keyed.AdapterEnv(harnesses, t.TempDir(), []string{"PATH=/bin", "GEMINI_API_KEY=inherited"}, nil)
	if err != nil || !slices.Contains(env, "GEMINI_API_KEY=synthetic-explicit") || slices.Contains(env, "GEMINI_API_KEY=inherited") {
		t.Fatalf("adapter env after the key edit: %v %v", env, err)
	}

	before, _ = os.ReadFile(path)
	if _, _, err := run(dir, "profile", "edit", "agy", "--provider", "antigravity"); err == nil || !strings.Contains(err.Error(), "is its own adapter") {
		t.Fatalf("an edit that keeps the adapter command: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("a refused edit changed the file:\n%s", after)
	}
	if out, _, err := run(dir, "profile", "edit", "agy", "--provider", "antigravity", "--unset", "adapter", "--unset", "autoAllow", "--unset", "mode"); err != nil || !strings.Contains(out, "profile agy changed") {
		t.Fatalf("the switch: %v\n%s", err, out)
	}
	p, err := resolve("agy", "")
	if err != nil || p.Provider != antigravity.Name || p.Mode != antigravity.LaunchMode || p.ModeSource == host.ModeFromProfile || !bridgeOnly(p.AutoAllow) ||
		p.Model != "gemini-4-neon" || p.Effort != "medium" || strings.Join(p.Adapter.Command, " ") != "/nonexistent/agy acp "+antigravity.SkipFlag {
		t.Fatalf("--profile agy after the switch: %+v %v", p, err)
	}
	if p, err := resolve("agy", "antigravity"); err != nil || p.Provider != antigravity.Name {
		t.Fatalf("both named after the switch: %+v %v", p, err)
	}
}

func TestGenericProfileSetsTheKeyItNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	body := `{"profiles": [{"name": "agy", "purpose": "x", "adapter": {"command": ["/nonexistent/agy", "acp"]}},
 {"name": "keyed", "purpose": "x", "adapter": {"command": ["/nonexistent/agy", "acp"], "env": {"GEMINI_API_KEY": "from-the-profile"}}},
 {"name": "c", "purpose": "x", "provider": "claude", "path": "/bin/sh", "adapter": {"command": ["/nonexistent/claude-agent-acp"]}}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(harnesses, path)
	if err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/bin", "GEMINI_API_KEY=inherited", "GOOGLE_API_KEY=inherited"}
	for name, want := range map[string]string{"agy": "", "keyed": "from-the-profile", "c": ""} {
		p, _ := cfg.Profile(name)
		env, err := p.AdapterEnv(harnesses, t.TempDir(), base, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "GEMINI_API_KEY="); ok {
				if got != "" {
					t.Fatalf("%s: the key twice: %v", name, env)
				}
				got = v
			}
		}
		if got != want || !slices.Contains(env, "GOOGLE_API_KEY=inherited") {
			t.Errorf("%s: GEMINI_API_KEY %q, want %q; env %v", name, got, want, env)
		}
	}
}
