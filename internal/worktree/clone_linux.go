package worktree

import "syscall"

// cloneCommand is the command that clones a path into the directory dir: cp
// --reflink=always fails where it cannot clone, never copies. It runs only
// when the path and dir are on one btrfs or XFS volume, the file systems
// that can clone. why says why not.
func cloneCommand(path, dir string) (args []string, why string) {
	if why := sameVolume(path, dir); why != "" {
		return nil, why
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return nil, err.Error()
	}
	switch fs.Type {
	case 0x9123683e, 0x58465342: // btrfs, XFS
	default:
		return nil, "the file system cannot clone"
	}
	return []string{"cp", "--reflink=always", "-R", "-P", "--preserve=mode,timestamps", "--one-file-system"}, ""
}
