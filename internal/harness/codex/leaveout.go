package codex

import (
	"fmt"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// The owner's leave-out list in a hosted Codex session
// (docs/modules/codex-leave-out.md). codex-acp takes no per-session options in
// `_meta` and reads Codex's config once per adapter; one adapter serves one
// session. So the list goes in the CODEX_PATH wrapper as more `-c` flags.
//
// Codex's `-c` parser (github.com/openai/codex, codex-rs/utils/cli/src/config_override.rs
// and codex-rs/config/src/overrides.rs) splits the left side at the first '=' and the
// path at every '.', with no quoting: a name holding '.' or '=' cannot be
// addressed.
//
// MCP servers are never left out: `mcp_servers.NAME.enabled=false` makes
// the server's table when no config layer defines the server, and a
// server table without a transport fails the whole start
// (config/src/mcp_types.rs, "invalid transport"). Whether a layer defines
// it is known only to the Codex process, which reads its config after
// Cuejack wrote the wrapper; an earlier read by Cuejack cannot be bound to
// that start. The owner turns such a server off in the
// Codex config.
//
// Plugins are left out: `plugins.ID.enabled=false` is inert for an id
// Codex does not have. Every PluginConfig member is optional
// (config/src/types.rs), and core-plugins/src/loader.rs load_plugin
// returns a plugin with `enabled` false before it looks for its
// installation, so no "not installed" error comes of it.

// CheckLeaveOut refuses only the executor bridge's server. Every other name is
// kept: each adapter start decides per entry.
func (Plugin) CheckLeaveOut(l harness.LeaveOut) error {
	if slices.Contains(l.MCPServers, harness.BridgeServer) {
		return fmt.Errorf("MCP server %s is the executor bridge; a hosted session needs it", harness.BridgeServer)
	}
	return nil
}

// ResolveLeaveOut applies a plugin when its id is a single path segment and not
// the plugins' `_default` member; it applies no MCP server. It reads nothing.
func (Plugin) ResolveLeaveOut(l harness.Launch) harness.LeftOut {
	var out harness.LeftOut
	for _, s := range l.LeaveOut.Sorted().MCPServers {
		out.NotApplied = append(out.NotApplied, harness.NotApplied{Kind: harness.EntryMCPServer, Name: s, Reason: harness.CannotLeaveOut})
	}
	for _, p := range l.LeaveOut.Sorted().Plugins {
		if !segment(p) || p == "_default" {
			out.NotApplied = append(out.NotApplied, harness.NotApplied{Kind: harness.EntryPlugin, Name: p, Reason: harness.NotAddressable})
			continue
		}
		out.Applied.Plugins = append(out.Applied.Plugins, p)
	}
	return out
}

// segment reports whether name is one path segment of Codex's `-c`
// parser: no '.', no '=', and nothing the wrapper or the value parser
// would read otherwise.
func segment(name string) bool {
	return name != "" && !strings.ContainsAny(name, ".=\"'\\ \t\n")
}

// leaveOutFlags are the wrapper's `-c` flags for the applied plugins: each path
// is plain segments, as Codex's parser reads it.
func leaveOutFlags(l harness.LeaveOut) []string {
	var out []string
	for _, p := range l.Sorted().Plugins {
		out = append(out, "-c", "plugins."+p+".enabled=false")
	}
	return out
}
