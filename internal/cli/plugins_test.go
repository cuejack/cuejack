package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/testenv"
)

// testenv and smoke clear the variables each hosted plugin sets for its
// adapter and point each harness's home at a temporary one; their lists are
// literal (testenv cannot import the plugins), so this keeps them in step.
func TestTestEnvCoversHostedPlugins(t *testing.T) {
	t.Parallel()
	smoke, err := os.ReadFile(filepath.Join("..", "..", "scripts", "smoke.py"))
	if err != nil {
		t.Fatal(err)
	}
	var launch []string
	homes := map[string]string{}
	for _, name := range harnesses.HostedNames() {
		h, _ := harnesses.Hosted(name)
		launch = append(launch, h.LaunchEnvNames()...)
		for _, kv := range h.HomeEnv("/home") {
			k, v, _ := strings.Cut(kv, "=")
			homes[k] = strings.TrimPrefix(v, "/home/")
		}
	}
	for _, name := range harnesses.Names() {
		p, _ := harnesses.Get(name)
		if e, ok := p.(harness.SessionEnv); ok {
			launch = append(launch, e.SessionEnv())
		}
	}
	slices.Sort(launch)
	inherited := slices.Sorted(slices.Values(testenv.Inherited))
	if !slices.Equal(launch, inherited) {
		t.Errorf("testenv.Inherited = %v, plugins set %v", inherited, launch)
	}
	if len(homes) != len(testenv.HomeDirs) {
		t.Errorf("testenv.HomeDirs = %v, plugins %v", testenv.HomeDirs, homes)
	}
	for k, dir := range homes {
		if testenv.HomeDirs[k] != dir {
			t.Errorf("testenv.HomeDirs[%s] = %q, plugin %q", k, testenv.HomeDirs[k], dir)
		}
		if !strings.Contains(string(smoke), k+"=str(home / '"+dir+"')") {
			t.Errorf("smoke.py does not set %s", k)
		}
	}
	for _, name := range launch {
		if !strings.Contains(string(smoke), "'"+name+"'") {
			t.Errorf("smoke.py does not clear %s", name)
		}
	}
}

// Every process that a plugin starts itself, reached as the CLI and the
// daemon reach it, gets the credentials of its own harness and of no other.
// The stubs record names only.
func TestPluginProcessesLoseForeignCredentials(t *testing.T) {
	declared := harnesses.ForeignCredentials("") // every plugin's
	for _, name := range declared {
		t.Setenv(name, "synthetic")
	}
	bin, home := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	for _, c := range []struct {
		name, plugin, command string
		start                 func(p harness.Plugin)
	}{
		{"codex private app-server", codex.Name, "codex", func(p harness.Plugin) {
			address, _ := json.Marshal(codex.Address{CodexHome: home})
			_, _ = p.(harness.Conversation).Tail(t.Context(), harness.Target{Originator: codex.Name + ":t", Native: "t", Address: address}, harness.ConversationQuery{Limit: 1})
		}},
		{"codex integration", codex.Name, "codex", func(harness.Plugin) {
			_, _, _ = run(t.TempDir(), "integrate", "codex", "--dry-run", "--codex-home", home)
		}},
		{"claude integration", claude.Name, "claude", func(harness.Plugin) {
			_, _, _ = run(t.TempDir(), "integrate", "claude", "--dry-run")
		}},
		{"agy usage read", antigravity.Name, antigravity.Command, func(p harness.Plugin) {
			agy := p.(antigravity.Plugin)
			agy.VersionBound = time.Minute // a loaded machine starts the stub late
			_, _ = agy.ReadUsage(t.Context(), "")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			record := filepath.Join(t.TempDir(), "names")
			stub := "#!/bin/sh\nenv | sed 's/=.*//' >> '" + record + "'\nexit 1\n"
			if err := os.WriteFile(filepath.Join(bin, c.command), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(harnesses.Plugins(), func(p harness.Plugin) bool { return p.Name() == c.plugin })
			p := harnesses.Plugins()[i]
			c.start(p)
			b, err := os.ReadFile(record)
			if err != nil {
				t.Fatalf("no process started: %v", err)
			}
			var got []string
			for _, name := range strings.Fields(string(b)) {
				if slices.Contains(declared, name) {
					got = append(got, name)
				}
			}
			slices.Sort(got)
			got = slices.Compact(got)
			if want := slices.Sorted(slices.Values(p.(harness.Credentialed).CredentialEnv())); !slices.Equal(got, want) {
				t.Fatalf("credentials = %v, want %v", got, want)
			}
		})
	}
}
