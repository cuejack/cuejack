package antigravity

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/procrun"
)

// stubPlugins is an agy that installs a plugin folder as the real one does: a
// copy under the home's config/plugins.
func stubPlugins(t *testing.T) (log string) {
	return stubAgyFull(t, "echo 1.6.4", "exit 0", `[ "$1" = --gemini_dir ] || { echo "the owner's own home"; exit 9; }
home="$2"; shift 2
case "$1 $2" in
"plugin install") mkdir -p "$home/config/plugins"; rm -rf "$home/config/plugins/cuejack"; cp -R "$3" "$home/config/plugins/cuejack";;
"plugin uninstall") rm -rf "$home/config/plugins/$3";;
"plugin enable") rm -f "$home/config/config.json";;
*) exit 8;; esac`)
}

func integrate(t *testing.T, state string, setup *integration.Setup, args ...string) (string, error) {
	t.Helper()
	fs := flag.NewFlagSet("integrate", flag.ContinueOnError)
	run := Plugin{}.Install(fs, setup)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	env := integration.Env{StateDir: state, Stdout: &out, Stderr: io.Discard, RunGroup: procrun.RunGroup,
		Print: func(_ any, human func(io.Writer)) error { human(&out); return nil }}
	err := run(context.Background(), env)
	return out.String(), err
}

func TestIntegrateAntigravity(t *testing.T) {
	log, home := stubPlugins(t), t.TempDir()
	dir := pluginDir(home)
	base := []string{"--gemini-dir", home, "--command", "/opt/it's/cuejack"}
	do := func(want string, more ...string) {
		t.Helper()
		if out, err := integrate(t, "/state", nil, append(slices.Clone(base), more...)...); err != nil || !strings.Contains(out, want) {
			t.Fatalf("%v: %v\n%s\nwant %q", more, err, out, want)
		}
	}
	state := func() installed {
		t.Helper()
		in, err := inspect(spec{command: "/opt/it's/cuejack", stateDir: "/state", home: home})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	do("install the Cuejack plugin", "--dry-run")
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || state().State != "absent" {
		t.Fatal("a dry run wrote")
	}
	do("pre-approval: on")
	if s := state(); s.State != "current" || !s.Preapproved {
		t.Fatalf("installed %+v", s)
	}
	runs := strings.Count(readFile(t, log), "\n")
	do("already has the current")
	if n := strings.Count(readFile(t, log), "\n"); n != runs {
		t.Error("a current plugin was installed again")
	}
	// An update keeps the owner's choice of pre-approval.
	do("pre-approval: off", "--no-preapprove")
	if err := os.WriteFile(filepath.Join(dir, "skills", "cuejack", "SKILL.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := state(); s.State != "outdated" || s.Preapproved {
		t.Fatalf("%+v", s)
	}
	do("pre-approval: off")
	if s := state(); s.State != "current" || s.Preapproved {
		t.Fatalf("%+v", s)
	}
	// Turned off in agy: a setup leaves it, the command turns it on.
	if err := os.WriteFile(filepath.Join(home, "config", "config.json"), []byte(`{"plugins":{"cuejack":{"enabled":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	setup := &integration.Setup{}
	if _, err := integrate(t, "/state", setup, base...); err != nil || len(setup.Left) != 1 || state().State != "disabled" {
		t.Fatalf("setup: %v, %v, %s", err, setup.Left, state().State)
	}
	do("installed the Cuejack plugin")
	if s := state(); s.State != "current" {
		t.Fatalf("%+v", s)
	}
	if _, err := integrate(t, "/other", nil, append(slices.Clone(base), "--remove")...); err == nil || state().State != "current" {
		t.Errorf("another state directory's plugin was removed: %v", err)
	}
	do("removed the Cuejack plugin", "--remove")
	do("nothing to remove", "--remove")
	// A plugin of this name that Cuejack did not write stays.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, more := range [][]string{nil, {"--remove"}} {
		if _, err := integrate(t, "/state", nil, append(slices.Clone(base), more...)...); err == nil || state().State != "foreign" {
			t.Errorf("%v on a foreign plugin: %v", more, err)
		}
	}
}

// The folder holds the consent hook only with pre-approval on, for agy's MCP
// tool alone, and its commands survive a shell.
func TestPluginFolder(t *testing.T) {
	s := spec{command: "/opt/it's/cuejack", stateDir: "/s t", home: "/g", preapprove: true}
	line := `'/opt/it'\\''s/cuejack' '--state-dir' '/s t' '__turn-hook' '--client' 'antigravity'`
	on, off := s.files(), spec{command: s.command, stateDir: s.stateDir, home: s.home}.files()
	if h := string(on["hooks.json"]); strings.Count(h, line) != 2 || !strings.Contains(h, `"matcher": "call_mcp_tool"`) || !strings.Contains(h, `"PreInvocation"`) {
		t.Errorf("hooks\n%s", h)
	}
	if h := string(off["hooks.json"]); strings.Contains(h, "PreToolUse") || strings.Count(h, line) != 1 {
		t.Errorf("hooks without pre-approval\n%s", h)
	}
	if m := string(on["mcp_config.json"]); !strings.Contains(m, `"--gemini-dir",`) || !strings.Contains(m, `"command": "/opt/it's/cuejack"`) {
		t.Errorf("server\n%s", m)
	}
	if toolServer != "cuejack_cuejack" || harness.TurnHookCommand != "__turn-hook" {
		t.Error("the names agy and the plugin share changed")
	}
}

// A new build brings the installed folder to its own files and starts no agy; it
// leaves every other folder.
func TestRefreshAntigravityFiles(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	stubAgyFull(t, "exit 7", "exit 7", "exit 7")
	home := filepath.Join(user, ".gemini")
	refresh := func(state, want string) {
		t.Helper()
		if got, err := (Plugin{}).RefreshFiles(integration.Env{StateDir: state}); err != nil || got != want {
			t.Fatalf("%q, %v, want %q", got, err, want)
		}
	}
	refresh("/state", "absent")
	self, err := integration.Self()
	if err != nil {
		t.Fatal(err)
	}
	s := spec{command: self, stateDir: "/state", home: home}
	for name, text := range s.files() {
		p := filepath.Join(pluginDir(home), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, text, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	refresh("/state", "current")
	text := filepath.Join(pluginDir(home), "skills", "cuejack", "SKILL.md")
	if err := os.WriteFile(text, []byte("older"), 0o644); err != nil {
		t.Fatal(err)
	}
	refresh("/other", "absent")
	refresh("/state", "updated")
	refresh("/state", "current")
	if in, err := inspect(s); err != nil || in.Preapproved {
		t.Errorf("the choice of pre-approval changed: %+v, %v", in, err)
	}
}

// Only Cuejack's own entry is pre-approval. An empty list and another's entry
// stay, at an upgrade and at an install; hooks that cannot be read change nothing.
func TestOnlyOurEntryIsConsent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubPlugins(t)
	home, _ := defaultHome()
	self, err := integration.Self()
	if err != nil {
		t.Fatal(err)
	}
	s := spec{home: home, stateDir: "/state", command: self}
	hooks := filepath.Join(pluginDir(home), "hooks.json")
	const other = `{"matcher": "call_mcp_tool", "hooks": [{"command": "/bin/ask"}]}`
	ours := s
	ours.preapprove = true
	for list, on := range map[string]bool{"[]": false, "null": false, "[" + other + "]": false, "both": true} {
		for name, data := range ours.files() {
			path := filepath.Join(pluginDir(home), name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if name == "hooks.json" {
				if list == "both" {
					data = bytes.Replace(data, []byte(`"PreToolUse": [`), []byte(`"PreToolUse": [`+other+","), 1)
				} else {
					data = []byte(`{"cuejack":{"PreToolUse":` + list + `}}`)
				}
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		check := func(when string) {
			t.Helper()
			in, err := inspect(s)
			got := readFile(t, hooks)
			if err != nil || in.State != "current" || in.Preapproved != on || strings.Contains(got, "/bin/ask") != (list != "[]" && list != "null") || strings.Count(got, `"matcher"`) != strings.Count(list, "matcher")+2*strings.Count(list, "both") {
				t.Errorf("%s after %s: %+v, %v\n%s", list, when, in, err, got)
			}
		}
		if got, err := (Plugin{}).RefreshFiles(integration.Env{StateDir: "/state"}); err != nil || got != "updated" {
			t.Fatalf("%s: %q, %v", list, got, err)
		}
		check("a refresh")
	}
	if err := os.WriteFile(hooks, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Plugin{}).RefreshFiles(integration.Env{StateDir: "/state"}); err == nil || readFile(t, hooks) != "{" {
		t.Errorf("unreadable hooks were replaced: %v", err)
	}
}

func TestInstallTellsAFailedAgy(t *testing.T) {
	stubAgyFull(t, "echo 1.6.4", "exit 0", "echo broken manifest; exit 1")
	home := t.TempDir()
	if _, err := integrate(t, "/state", nil, "--gemini-dir", home, "--command", "/c"); err == nil || !strings.Contains(err.Error(), "broken manifest") {
		t.Errorf("a failed install: %v", err)
	}
	stubAgyFull(t, "echo 1.6.4", "exit 0", "exit 0")
	if _, err := integrate(t, "/state", nil, "--gemini-dir", home, "--command", "/c"); err == nil {
		t.Error("an install that wrote nothing passed")
	}
}
