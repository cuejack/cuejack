// Package claudecode holds Cuejack's plugins for Claude Code. Claude Code runs
// their Mods (plugin/hooks/register.js, notices/hooks/register.js); Go only
// embeds the files so that
// `cuejack integrate claude` can install them (docs/modules/claude-code.md).
package claudecode

import "embed"

// Files are the two plugins' files, under plugin/ (the Mod) and notices/
// (its companion that draws the digest rows), and the card modules both draw
// with, under shared/, which the installer writes into the hooks/ of each:
// Claude Code loads each plugin from its own folder and follows no link out
// of it. They hold every directory but tests/, so
// each module a Mod module imports ships (a list of names left out
// notices.jsx). The installed copy replaces each hooks/config.js with a
// generated one (the agent socket) and adds .mcp.json (the MCP server) to
// the Mod, without a
// plugin skill. integrate links the shared skill at personal scope.
//
//go:embed plugin/.claude-plugin plugin/hooks plugin/assets plugin/types shared notices/.claude-plugin notices/hooks notices/types
var Files embed.FS
