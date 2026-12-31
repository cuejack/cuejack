package mcp

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

// ClientNote is the one line every printed client configuration carries.
func ClientNote(plugins *harness.Registry) string {
	names, titles := integration.Named(plugins)
	return "These clients get no push. A result waits in Cuejack until the agent looks: tell it to wait with notices. After its turn has ended, write to it. " + titles + " get push through cuejack integrate " + strings.Join(names, "|") + "."
}

// ClientConfig is a ready-to-paste configuration of the join mode server
// (`cuejack mcp --originator`) for one stdio MCP client.
type ClientConfig struct {
	Client string `json:"client"` // the --client name
	Name   string `json:"name"`   // what the owner sees
	Where  string `json:"where"`  // the file it goes in
	Text   string `json:"text"`   // the configuration itself
}

// ClientConfigs is the configuration for each known client, in display
// order. command is the absolute cuejack binary; stateDir is empty for the
// default state directory, which the configuration then leaves out. A plugin
// whose harness adds a server with its own command gives that command.
func ClientConfigs(plugins *harness.Registry, command, stateDir string) []ClientConfig {
	var args []string
	if stateDir != "" {
		args = append(args, "--state-dir", stateDir)
	}
	args = append(args, "mcp", "--originator")
	typed := stdioServer{Type: "stdio", Command: command, Args: args}
	plain := stdioServer{Command: command, Args: args}
	out := []ClientConfig{
		{"claude-code", "Claude Code", "the project's .mcp.json; for every project, give the inner cuejack object to claude mcp add-json --scope user cuejack", clientJSON("mcpServers", typed)},
		{"cursor", "Cursor", "~/.cursor/mcp.json, or the project's .cursor/mcp.json", clientJSON("mcpServers", typed)},
		{"vscode", "VS Code", "the user mcp.json (MCP: Open User Configuration), or the workspace's .vscode/mcp.json", clientJSON("servers", typed)},
		{"windsurf", "Windsurf", "the file that its \"Open MCP config file\" command opens", clientJSON("mcpServers", plain)},
		{"generic", "Other", "the client's MCP configuration; most stdio clients read this mcpServers form", clientJSON("mcpServers", plain)},
	}
	for _, p := range plugins.Plugins() {
		if a, ok := p.(harness.MCPAdder); ok {
			name, text := a.MCPAdd(command, args)
			out = slices.Insert(out, len(out)-1, ClientConfig{p.Name(), name, "a terminal and run it", text})
		}
	}
	return out
}

// ClientNames are the --client names ClientConfigs knows.
func ClientNames(plugins *harness.Registry) []string {
	var names []string
	for _, c := range ClientConfigs(plugins, "", "") {
		names = append(names, c.Client)
	}
	return names
}

// stdioServer is one server entry; the field order is the printed order.
type stdioServer struct {
	Type    string   `json:"type,omitempty"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func clientJSON(key string, server stdioServer) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]map[string]stdioServer{key: {"cuejack": server}}); err != nil {
		panic(err) // strings and string slices always encode
	}
	return strings.TrimSuffix(b.String(), "\n")
}
