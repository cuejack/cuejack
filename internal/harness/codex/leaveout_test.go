package codex

import (
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// codexPath is the config path Codex's `-c` parser gives an override
// (utils/cli/src/config_override.rs: the key is the text before the first
// '='; config/src/overrides.rs: the path is that key split at every '.').
func codexPath(flag string) (path []string, value string) {
	key, value, _ := strings.Cut(flag, "=")
	return strings.Split(key, "."), value
}

// pluginConfigMembers are PluginConfig's members at reference commit
// 61635845 (config/src/types.rs), each `#[serde(default)]`: a table that
// sets only `enabled` deserializes for any id. core-plugins/src/loader.rs
// load_plugin returns a plugin whose `enabled` is false before it looks
// for its installation, so an id Codex does not have gives no error.
var pluginConfigMembers = []string{"enabled", "remote_plugin_id", "release_id", "auto_provision", "mcp_servers"}

func TestCodexPluginFlagAddressesTheID(t *testing.T) {
	fl := leaveOutFlags(harness.LeaveOut{Plugins: []string{"gmail@openai-curated", "absent@nowhere"}})
	want := [][]string{{"plugins", "absent@nowhere", "enabled"}, {"plugins", "gmail@openai-curated", "enabled"}}
	if len(fl) != 4 || fl[0] != "-c" || fl[2] != "-c" {
		t.Fatalf("flags %q", fl)
	}
	for i, w := range want {
		path, value := codexPath(fl[2*i+1])
		if !slices.Equal(path, w) || value != "false" || !slices.Contains(pluginConfigMembers, path[2]) {
			t.Fatalf("flag %q: path %q value %q, want %q = false", fl[2*i+1], path, value, w)
		}
	}
	l := harness.Launch{Profile: "p", Path: "/bin/codex", Config: map[string]any{"model": "x"}, LeaveOut: harness.LeaveOut{Plugins: []string{"gmail@openai-curated"}}}
	script, err := wrapper(l, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `'-c' 'model="x"' '-c' 'plugins.gmail@openai-curated.enabled=false' "$@"`) {
		t.Fatalf("wrapper %s", script)
	}
}

func TestCodexResolveLeaveOut(t *testing.T) {
	l := harness.Launch{Config: map[string]any{"mcp_servers": map[string]any{"playwright": map[string]any{"command": "z"}}},
		LeaveOut: harness.LeaveOut{MCPServers: []string{"ghost", "playwright", "dotted.name"}, Plugins: []string{"gmail@openai-curated", "my.plugin@market", "a=b@m", "_default"}}}
	got := Plugin{}.ResolveLeaveOut(l)
	if len(got.Applied.MCPServers) != 0 || !slices.Equal(got.Applied.Plugins, []string{"gmail@openai-curated"}) {
		t.Fatalf("applied %+v", got.Applied)
	}
	want := []harness.NotApplied{
		{Kind: harness.EntryMCPServer, Name: "dotted.name", Reason: harness.CannotLeaveOut},
		{Kind: harness.EntryMCPServer, Name: "ghost", Reason: harness.CannotLeaveOut},
		{Kind: harness.EntryMCPServer, Name: "playwright", Reason: harness.CannotLeaveOut},
		{Kind: harness.EntryPlugin, Name: "_default", Reason: harness.NotAddressable},
		{Kind: harness.EntryPlugin, Name: "a=b@m", Reason: harness.NotAddressable},
		{Kind: harness.EntryPlugin, Name: "my.plugin@market", Reason: harness.NotAddressable},
	}
	if !slices.Equal(got.NotApplied, want) {
		t.Fatalf("not applied %+v", got.NotApplied)
	}
	script, err := wrapper(harness.Launch{Profile: "p", Path: "/bin/codex", LeaveOut: got.Applied}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(script), "mcp_servers.ghost") || strings.Contains(string(script), "mcp_servers.playwright") {
		t.Fatalf("wrapper names a server: %s", script)
	}
}

func TestCodexCheckLeaveOut(t *testing.T) {
	if err := (Plugin{}).CheckLeaveOut(harness.LeaveOut{Plugins: []string{"my.plugin@market"}, MCPServers: []string{"a.b", "ghost"}}); err != nil {
		t.Fatal(err)
	}
	if (Plugin{}).CheckLeaveOut(harness.LeaveOut{MCPServers: []string{harness.BridgeServer}}) == nil {
		t.Fatal("the bridge passed")
	}
	var _ harness.LeavesOut = Plugin{}
}
