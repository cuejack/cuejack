package permissions

import (
	"fmt"
	"syscall"
)

// mntLocal is MNT_LOCAL from <sys/mount.h>: the file system is local.
const mntLocal = 0x1000

// IsNetwork reports whether the volume at root is not a local file
// system. Statfs reads the mount, not the folder.
func (Disk) IsNetwork(root string) (bool, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(root, &st); err != nil {
		return false, fmt.Errorf("statfs %s: %w", root, err)
	}
	return st.Flags&mntLocal == 0, nil
}
