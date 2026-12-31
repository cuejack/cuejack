package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/host"
)

func TestProfilesOutsideTheSet(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := adapters.Store{Dir: filepath.Join(home, "acp")}
	pkg := func(dir, name, version string) string {
		bin := filepath.Join(dir, "node_modules", ".bin")
		file := filepath.Join(dir, "node_modules", name, "dist", "index.js")
		for _, d := range []string{bin, filepath.Dir(file)} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(file, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "node_modules", name, "package.json"), []byte(`{"name":"`+name+`","version":"`+version+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(bin, filepath.Base(name))
		if err := os.Symlink(filepath.Join("..", name, "dist", "index.js"), link); err != nil {
			t.Fatal(err)
		}
		return link
	}
	pkg(filepath.Join(store.Dir, "set-a.1"), "@agentclientprotocol/claude-agent-acp", "0.101.0")
	if err := os.Symlink("set-a.1", filepath.Join(store.Dir, "current")); err != nil {
		t.Fatal(err)
	}
	legacy := pkg(store.Dir, "@agentclientprotocol/claude-agent-acp", "0.94.0") // the legacy install
	current := store.Command("claude-agent-acp")
	profiles := `"profiles": [
  {"name": "inside", "purpose": "p", "provider": "claude", "path": "/bin/claude", "adapter": {"command": ["~/acp/current/node_modules/.bin/claude-agent-acp"]}},
  {"name": "outside", "purpose": "p", "provider": "claude", "path": "/bin/claude", "model": "m", "adapter": {"command": ["~/acp/node_modules/.bin/claude-agent-acp"], "env": {"A": "1"}}},
  {"name": "missing", "purpose": "p", "provider": "claude", "path": "/bin/claude", "adapter": {"command": ["/nonexistent/claude-agent-acp"]}}`
	what := map[string]string{
		"outside": " (@agentclientprotocol/claude-agent-acp@0.94.0)",
		"missing": " (not found)",
	}
	commands := map[string]string{"outside": filepath.Join(home, "acp/node_modules/.bin/claude-agent-acp"), "missing": "/nonexistent/claude-agent-acp"}
	for name, c := range map[string]struct {
		providers string // the providers member, or "" for none
		drop      bool   // the fix drops the profile's adapter
		entry     string // the providers entry's own line, if any
	}{
		// The reviewer's case: no explicit entry fills a dropped adapter.
		"no entry":     {},
		"entry inside": {providers: `"providers": {"claude": {"adapter": {"command": ["` + current + `"]}, "path": "/bin/claude"}},`, drop: true},
		"entry outside": {providers: `"providers": {"claude": {"adapter": {"command": ["` + legacy + `"]}, "path": "/bin/claude"}},`,
			entry: "providers entry claude: adapter " + legacy + " (@agentclientprotocol/claude-agent-acp@0.94.0) is outside the current set. Set its adapter command to " + current + "."},
	} {
		body := "{" + c.providers + profiles
		if c.drop {
			body += `,
  {"name": "filled", "purpose": "p", "provider": "claude"}`
		}
		body += "]}"
		path := filepath.Join(t.TempDir(), "profiles.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := outsideAdapters(harnesses, path, store)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var lines, want []string
		for _, o := range out {
			lines = append(lines, o.Line())
		}
		if c.entry != "" {
			want = append(want, c.entry)
		}
		for _, p := range []string{"outside", "missing"} {
			fix := "Set profile " + p + "'s adapter command to " + current + "."
			if c.drop && p == "missing" { // outside has an adapter env to keep
				fix = "Remove `adapter` from profile " + p + "; providers.claude supplies the current set."
			}
			want = append(want, "profile "+p+": adapter "+commands[p]+what[p]+" is outside the current set. "+fix)
		}
		if strings.Join(lines, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: got\n%s\nwant\n%s", name, strings.Join(lines, "\n"), strings.Join(want, "\n"))
		}
		if b, _ := os.ReadFile(path); string(b) != body {
			t.Fatalf("%s: profiles.json changed", name)
		}
		// Following the advice loads, and the profiles run from the set
		// (their other keys kept).
		var file struct {
			Providers json.RawMessage  `json:"providers,omitempty"`
			Profiles  []map[string]any `json:"profiles"`
		}
		if err := json.Unmarshal([]byte(body), &file); err != nil {
			t.Fatal(err)
		}
		for _, p := range file.Profiles {
			if p["name"] != "outside" && p["name"] != "missing" {
				continue
			}
			if c.drop && p["name"] == "missing" {
				delete(p, "adapter")
			} else {
				p["adapter"].(map[string]any)["command"] = []any{current}
			}
		}
		if c.entry != "" { // the entry's own advice
			file.Providers = json.RawMessage(`{"claude": {"adapter": {"command": ["` + current + `"]}, "path": "/bin/claude"}}`)
		}
		fixed, _ := json.Marshal(file)
		cfg, err := host.ParseConfig(harnesses, fixed, path)
		if err != nil {
			t.Fatalf("%s: the advice does not load: %v", name, err)
		}
		for _, p := range cfg.Profiles {
			if !store.Locate(p.Adapter.Command[0]).Inside {
				t.Fatalf("%s: after the advice %s runs %s", name, p.Name, p.Adapter.Command[0])
			}
			if p.Name == "outside" && (p.Model != "m" || p.Adapter.Env["A"] != "1") {
				t.Fatalf("%s: the advice lost keys: %+v", name, p)
			}
		}
	}
	if out, err := outsideAdapters(harnesses, filepath.Join(t.TempDir(), "none.json"), store); err != nil || out != nil {
		t.Fatalf("no file: %v %v", out, err)
	}
}

// The progress says once that nothing new came, and what to do.
func TestInstallSaysNothingNewOnce(t *testing.T) {
	var out strings.Builder
	say := installLines(&out, adapters.Store{Dir: "/data/acp"}, adapters.Build())
	const s = time.Second
	say(0, 0, 0)
	out.Reset()
	say(5<<20, 100*s, 80*s)
	say(5<<20, 140*s, 120*s-time.Millisecond) // the ticks are not exact
	say(5<<20, 160*s, 140*s)
	say(6<<20, 180*s, 0)
	say(6<<20, 320*s, 140*s)
	want := `adapters: npm still runs, 1m40s; 5 MB are there
adapters: nothing new for 2 minutes. A slow network can do this. If it goes on, stop with Ctrl-C, check the network or HTTPS_PROXY, and run the command again.
adapters: npm still runs, 2m40s; 5 MB are there
adapters: npm still runs, 3m0s; 6 MB are there
adapters: npm still runs, 5m20s; 6 MB are there
`
	if out.String() != want {
		t.Errorf("progress:\n%s\nwant:\n%s", out.String(), want)
	}
}
