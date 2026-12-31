package host

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// The lock Launch hands its host is kept only as dir's own host.lock, is
// closed on exec from then on, so no adapter or other child of the host holds
// it after the host exits, and its variable is gone.
func TestInheritedLock(t *testing.T) {
	dir := t.TempDir()
	launcher, err := lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	// What the child gets: the launcher's descriptor, without close-on-exec.
	fd, err := syscall.Dup(int(launcher.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	launcher.Close()
	t.Setenv(envLockFD, strconv.Itoa(fd))
	f, err := inheritedLock(dir)
	if err != nil || f == nil {
		t.Fatalf("inheritedLock = %v %v", f, err)
	}
	if _, ok := os.LookupEnv(envLockFD); ok {
		t.Fatalf("%s is still set", envLockFD)
	}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Fatalf("inherited lock flags %#x %v: not closed on exec", flags, errno)
	}
	if running, err := Running(dir); err != nil || !running {
		t.Fatalf("Running with the inherited lock = %v %v", running, err)
	}
	f.Close()
	if running, err := Running(dir); err != nil || running {
		t.Fatalf("Running after the host closed its lock = %v %v", running, err)
	}

	// A descriptor of another file is refused, never taken as the lock.
	other, err := os.Create(filepath.Join(dir, "other"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	t.Setenv(envLockFD, strconv.Itoa(int(other.Fd())))
	if f, err := inheritedLock(dir); err == nil {
		f.Close()
		t.Fatal("a descriptor of another file was taken as the lock")
	}
	// Without the variable the host takes the lock itself.
	os.Unsetenv(envLockFD)
	if f, err := inheritedLock(dir); f != nil || err != nil {
		t.Fatalf("inheritedLock without a handed lock = %v %v", f, err)
	}
}
