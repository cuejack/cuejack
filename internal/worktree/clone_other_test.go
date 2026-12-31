//go:build !darwin

package worktree_test

import "testing"

// checkSharedStorage: shared data blocks are checked on macOS only.
func checkSharedStorage(t *testing.T, src, clone string) {
	t.Log("shared storage of a clone is not checked on this system")
}
