package codex

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.Hosted = Plugin{}
var _ harness.Binding = Plugin{}
var _ harness.Namer = Plugin{}

// The hosted Codex needs its binary, keeps the bridge's server name, the
// service tier (the session's speed) and the variables it sets for itself, keeps the owner's features (an executor is a
// full Codex session), attaches the bridge through its wrapper and writes a
// discovery config without sign-in or remote features.
func TestHostedCodex(t *testing.T) {
	p := Plugin{}
	for name, c := range map[string]struct {
		l   harness.Launch
		env map[string]string
	}{
		"no path":  {harness.Launch{}, nil},
		"path env": {harness.Launch{Path: "/bin/codex"}, map[string]string{"CODEX_PATH": "/x"}},
		"reserved": {harness.Launch{Path: "/bin/codex", Config: map[string]any{"mcp_servers": map[string]any{harness.BridgeServer: map[string]any{}}}}, nil},
		"null":     {harness.Launch{Path: "/bin/codex", Config: map[string]any{"x": nil}}, nil},
		"tier":     {harness.Launch{Path: "/bin/codex", Config: map[string]any{"service_tier": "fast"}}, nil}, // the speed
	} {
		if _, err := p.Check(c.l, c.env); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	l, err := p.Check(harness.Launch{Profile: "dev", Path: "/bin/codex"}, nil)
	if err != nil || l.Config != nil {
		t.Fatalf("checked = %+v, %v", l, err)
	}
	if p.BridgeInSession() || p.BridgeTools(harness.BridgeServer, []string{"task_done"}) != nil {
		t.Fatal("Codex takes the bridge in session/new")
	}
	if sp := p.Speed(); sp == nil || sp.ConfigID != "fast-mode" || sp.Values[harness.SpeedNormal] != "off" || sp.Values[harness.SpeedFast] != "fast" {
		t.Fatalf("speed = %+v", sp)
	}
	root := t.TempDir()
	be := &harness.BridgeEnv{Bridge: harness.Bridge{Command: "/c"}, Socket: "/s", Incarnation: "inc"}
	env, err := p.LaunchEnv(root, l, be)
	if err != nil || len(env) != 3 || !strings.HasPrefix(env[0], "CODEX_PATH="+root) ||
		env[1] != harness.EnvHostSocket+"=/s" || env[2] != harness.EnvIncarnation+"=inc" {
		t.Fatalf("env = %v, %v", env, err)
	}
	if !slices.Equal(p.LaunchEnvNames(), []string{"CODEX_PATH"}) || !slices.Equal(p.OwnerEnvPrefixes(), []string{"CODEX_", "OPENAI_"}) {
		t.Fatal("names")
	}
	home := t.TempDir()
	if got := p.HomeEnv(home); !slices.Equal(got, []string{"CODEX_HOME=" + home + "/.codex"}) {
		t.Fatalf("home env = %v", got)
	}
	if err := os.MkdirAll(home+"/.codex", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := p.PrepareDiscovery(home); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(home + "/.codex/config.toml"); err != nil || !strings.Contains(string(b), "requires_openai_auth = false") ||
		!strings.Contains(string(b), "[features]\nplugins = false\nremote_plugin = false\napps = false\n") {
		t.Fatalf("discovery config = %s, %v", b, err)
	}
}

// A profile can still turn the remote features off on purpose: its explicit
// values pass through Check and into the wrapper unchanged.
func TestHostedCodexFeaturesOffByProfile(t *testing.T) {
	off := map[string]any{"plugins": false, "remote_plugin": false, "apps": false}
	l, err := Plugin{}.Check(harness.Launch{Profile: "review", Path: "/bin/codex", Config: map[string]any{"features": off}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f, _ := l.Config["features"].(map[string]any); len(f) != 3 || f["plugins"] != false || f["remote_plugin"] != false || f["apps"] != false {
		t.Fatalf("checked features = %v", l.Config["features"])
	}
	_, script, err := WrapperPath(t.TempDir(), l, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(script), "'", ""); !strings.Contains(got, `/bin/codex -c features.apps=false -c features.plugins=false -c features.remote_plugin=false "$@"`) {
		t.Fatalf("wrapper = %s", got)
	}
}

// The binder takes --codex-home, else $CODEX_HOME, and refuses a home that
// is not a clean absolute path.
func TestBindingHome(t *testing.T) {
	getenv := func(string) string { return "/env/home" }
	b, err := Plugin{}.Binder(harness.BindOptions{Getenv: getenv})
	if err != nil || b.(*Binder).Home != "/env/home" || b.(*Binder).Probe == nil {
		t.Fatalf("binder = %+v, %v", b, err)
	}
	if b, err = (Plugin{}).Binder(harness.BindOptions{Home: "/flag", Getenv: getenv}); err != nil || b.(*Binder).Home != "/flag" {
		t.Fatalf("flag binder = %+v, %v", b, err)
	}
	if _, err := (Plugin{}).Binder(harness.BindOptions{Home: "rel"}); err == nil {
		t.Fatal("a relative home was accepted")
	}
	if b, err = (Plugin{}).Binder(harness.BindOptions{}); err != nil || b.(*Binder).Home != "" || b.(*Binder).Probe != nil {
		t.Fatalf("no home = %+v, %v", b, err)
	}
}
