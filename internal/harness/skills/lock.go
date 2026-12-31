package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// A stable lock in the parent serializes use-record edits across processes.
// Never unlink the lock: an installer may already have its inode open.
func Lock(dir string, create bool) (func(), error) {
	parent := filepath.Dir(dir)
	if create {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(parent)
	if os.IsNotExist(err) && !create {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(".cuejack-skill-install.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("skill installer lock is not a regular file")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another Cuejack install uses %s; retry: %w", parent, err)
	}
	return func() { f.Close() }, nil
}
