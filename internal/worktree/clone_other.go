//go:build !darwin && !linux

package worktree

// cloneCommand: this system has no clone.
func cloneCommand(path, dir string) (args []string, why string) {
	return nil, "this system cannot clone"
}
