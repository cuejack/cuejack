package worktree

import "syscall"

// cloneCommand is the command that clones a path into the directory dir: cp
// -c clones each file with clonefile(2). cp copies bytes where clonefile
// fails, so it runs only when the path and dir have one st_dev on APFS, and
// -x keeps it off other volumes inside the path. These are preconditions,
// not proof (an APFS volume group shares one st_dev; the main checkout can
// change while cp runs). why says why not.
func cloneCommand(path, dir string) (args []string, why string) {
	if why := sameVolume(path, dir); why != "" {
		return nil, why
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return nil, err.Error()
	}
	name := make([]byte, 0, len(fs.Fstypename))
	for _, c := range fs.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	if string(name) != "apfs" {
		return nil, "the volume is not APFS"
	}
	return []string{"/bin/cp", "-c", "-p", "-R", "-P", "-x"}, ""
}
