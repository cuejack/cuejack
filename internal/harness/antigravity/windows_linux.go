package antigravity

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// processFiles reads the open files of the processes from /proc.
func processFiles(ctx context.Context, pids []int) (map[int]openFiles, error) {
	files := map[int]openFiles{}
	for _, pid := range pids {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		var f openFiles
		f.cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
		fds, err := os.ReadDir(filepath.Join(dir, "fd"))
		if os.IsNotExist(err) {
			continue // the process ended meanwhile
		}
		if err != nil {
			return nil, err
		}
		for _, fd := range fds {
			if p, err := os.Readlink(filepath.Join(dir, "fd", fd.Name())); err == nil {
				f.paths = append(f.paths, p)
			}
		}
		files[pid] = f
	}
	return files, ctx.Err()
}

// lockFree reports that no process holds the lock file, by the kernel's list of
// locks: "1: FLOCK ADVISORY WRITE <pid> <major>:<minor>:<inode> 0 EOF".
func lockFree(path string) bool {
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	locks, err := os.ReadFile("/proc/locks")
	return ok && err == nil && !strings.Contains(string(locks), fmt.Sprintf(":%d ", sys.Ino))
}
