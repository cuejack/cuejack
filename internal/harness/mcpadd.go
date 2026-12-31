package harness

// An MCPAdder plugin's harness has a command that adds a stdio MCP server to
// its own configuration, for a user who connects a session without a Cuejack
// integration.
type MCPAdder interface {
	Plugin
	// MCPAdd is the client's name for the owner and the line, for a POSIX
	// shell, that adds the server cuejack, which runs command with args.
	MCPAdd(command string, args []string) (name, line string)
}
