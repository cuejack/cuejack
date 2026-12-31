package antigravity

import "strings"

// MCPAdd is agy's own command; agy takes what follows -- as it is.
func (Plugin) MCPAdd(command string, args []string) (string, string) {
	line := Command + " mcp add cuejack --"
	for _, a := range append([]string{command}, args...) {
		if a == "" || strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:@%+=,") != "" {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		line += " " + a
	}
	return "Antigravity CLI", line
}
