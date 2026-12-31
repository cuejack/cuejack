package claude

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestSessionMetaLoadsTheBridge(t *testing.T) {
	be := &harness.BridgeEnv{Bridge: harness.Bridge{Command: "/opt/cuejack", Args: []string{"mcp", "--executor"}, Env: map[string]string{"CUEJACK_STATE": "/s", harness.EnvIncarnation: "stale"}}, Socket: "/s/host.sock", Incarnation: "inc_1"}
	l := harness.Launch{LeaveOut: harness.LeaveOut{MCPServers: []string{"playwright"}}}
	var m struct {
		ClaudeCode struct {
			Options struct {
				Settings   json.RawMessage `json:"settings"`
				McpServers map[string]struct {
					Type       string            `json:"type"`
					Command    string            `json:"command"`
					Args       []string          `json:"args"`
					Env        map[string]string `json:"env"`
					AlwaysLoad *bool             `json:"alwaysLoad"`
				} `json:"mcpServers"`
			} `json:"options"`
		} `json:"claudeCode"`
	}
	if err := json.Unmarshal(Plugin{}.SessionMeta(l, be), &m); err != nil {
		t.Fatal(err)
	}
	o := m.ClaudeCode.Options
	s, ok := o.McpServers[harness.BridgeServer]
	if !ok || len(o.McpServers) != 1 || s.Type != "stdio" || s.Command != "/opt/cuejack" || strings.Join(s.Args, " ") != "mcp --executor" || s.AlwaysLoad == nil || !*s.AlwaysLoad {
		t.Fatalf("bridge %s", Plugin{}.SessionMeta(l, be))
	}
	if s.Env[harness.EnvHostSocket] != "/s/host.sock" || s.Env[harness.EnvIncarnation] != "inc_1" || s.Env["CUEJACK_STATE"] != "/s" || len(s.Env) != 3 {
		t.Fatalf("bridge env %v", s.Env)
	}
	if !strings.Contains(string(o.Settings), "playwright") {
		t.Fatalf("the leave-out list is gone: %s", Plugin{}.SessionMeta(l, be))
	}
	if (Plugin{}).BridgeInSession() {
		t.Fatal("the bridge also goes in session/new's mcpServers, which the adapter spreads over the option")
	}
}
