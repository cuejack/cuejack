package claude

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestSessionMetaCarriesTheLeaveOut(t *testing.T) {
	var m struct {
		ClaudeCode map[string]json.RawMessage `json:"claudeCode"`
	}
	l := harness.Launch{LeaveOut: harness.LeaveOut{Plugins: []string{"discord@claude-plugins-official"}, MCPServers: []string{"playwright", "chrome-devtools"}}}
	if err := json.Unmarshal(Plugin{}.SessionMeta(l, nil), &m); err != nil {
		t.Fatal(err)
	}
	want := `{"askWhenAutoModeCannotCheck":false,"settings":{"deniedMcpServers":[{"serverName":"playwright"},{"serverName":"chrome-devtools"}],"enabledPlugins":{"discord@claude-plugins-official":false},"remoteControlAtStartup":false}}`
	if got := string(m.ClaudeCode["options"]); got != want || len(m.ClaudeCode) != 2 || m.ClaudeCode["emitRawSDKMessages"] == nil {
		t.Fatalf("claudeCode %s", Plugin{}.SessionMeta(l, nil))
	}
	var _ harness.LeavesOut = Plugin{}
}

func TestSessionMetaTurnsRemoteControlOff(t *testing.T) {
	be := &harness.BridgeEnv{Bridge: harness.Bridge{Command: "/x/cuejack"}}
	for _, c := range []struct {
		name string
		be   *harness.BridgeEnv
	}{{"no bridge", nil}, {"bridge", be}} {
		var m struct {
			ClaudeCode struct {
				Options map[string]json.RawMessage `json:"options"`
			} `json:"claudeCode"`
		}
		raw := Plugin{}.SessionMeta(harness.Launch{}, c.be)
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if got := string(m.ClaudeCode.Options["settings"]); got != `{"remoteControlAtStartup":false}` {
			t.Fatalf("%s: %s", c.name, raw)
		}
		if (m.ClaudeCode.Options["mcpServers"] != nil) != (c.be != nil) {
			t.Fatalf("%s: bridge %s", c.name, raw)
		}
	}
}

func TestClaudeCheckLeaveOut(t *testing.T) {
	if err := (Plugin{}).CheckLeaveOut(harness.LeaveOut{Plugins: []string{"discord@claude-plugins-official"}, MCPServers: []string{"not-installed"}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []harness.LeaveOut{{Plugins: []string{"discord"}}, {Plugins: []string{"a@b@c"}}, {MCPServers: []string{harness.BridgeServer}}} {
		if (Plugin{}).CheckLeaveOut(bad) == nil {
			t.Fatalf("%+v passed", bad)
		}
	}
}

func TestClaudeResolveAppliesAll(t *testing.T) {
	l := harness.LeaveOut{Plugins: []string{"b@m", "a@m"}, MCPServers: []string{"not-installed"}}
	got := Plugin{}.ResolveLeaveOut(harness.Launch{LeaveOut: l})
	if len(got.NotApplied) != 0 || strings.Join(got.Applied.Plugins, ",") != "a@m,b@m" || len(got.Applied.MCPServers) != 1 {
		t.Fatalf("%+v", got)
	}
}

// Every hosted session asks auto mode to refuse a call it cannot check,
// with or without a list or the bridge.
func TestSessionMetaRefusesUncheckedAutoModeCalls(t *testing.T) {
	be := &harness.BridgeEnv{Bridge: harness.Bridge{Command: "/x/cuejack"}}
	for _, c := range []struct {
		name string
		l    harness.Launch
		be   *harness.BridgeEnv
	}{{"plain", harness.Launch{}, nil}, {"bridge", harness.Launch{}, be}, {"leave-out", harness.Launch{LeaveOut: harness.LeaveOut{MCPServers: []string{"playwright"}}}, be}} {
		var m struct {
			ClaudeCode struct {
				Options map[string]json.RawMessage `json:"options"`
			} `json:"claudeCode"`
		}
		raw := Plugin{}.SessionMeta(c.l, c.be)
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if got := string(m.ClaudeCode.Options["askWhenAutoModeCannotCheck"]); got != "false" {
			t.Fatalf("%s: %s", c.name, raw)
		}
	}
}
