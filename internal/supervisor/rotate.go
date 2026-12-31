package supervisor

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// LogLimit is the size above which a service log rotates.
const LogLimit = 10 << 20

// LogKeep is how many rotated logs are kept: daemon.log.1 to .3.
const LogKeep = 3

// RotateLog rotates the service log <state>/name (daemon.log, menubar.log)
// when this process's stdout is that file and it is larger than LogLimit:
// it shifts name.N to .N+1, drops the oldest, renames the log to name.1,
// and points stdout, and stderr when it wrote there too, at a new log.
// launchd and systemd open the log before the process starts and append
// to it, so only the process itself rotates it: a rename by another
// process would keep it writing into the renamed file. Before it renames
// anything it checks every entry with Lstat: the log must be a regular
// file this user owns that the descriptors write to, and each backup that
// exists a regular file; a symlink or another kind leaves every name
// alone (a *RotateError). The new log is created without following a
// link. It reports whether it rotated. Its errors never carry a path.
func RotateLog(stateDir, name string) (bool, error) {
	path := filepath.Join(stateDir, name)
	log, err := os.Stat(path)
	if err != nil || log.Size() <= LogLimit {
		return false, nil
	}
	entry, err := regular(path, "check log")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var fds []int // stdout and stderr where they write to this log
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		if st, err := f.Stat(); err == nil && os.SameFile(st, entry) {
			fds = append(fds, int(f.Fd()))
		}
	}
	if len(fds) == 0 || fds[0] != syscall.Stdout {
		return false, nil
	}
	if st, ok := entry.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return false, &RotateError{Op: "check log", Class: "owner"}
	}
	for n := 1; n <= LogKeep; n++ {
		if _, err := regular(fmt.Sprintf("%s.%d", path, n), "check backup"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	if err := os.Remove(fmt.Sprintf("%s.%d", path, LogKeep)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, rotateError("remove oldest", err)
	}
	for n := LogKeep - 1; n >= 1; n-- {
		if err := os.Rename(fmt.Sprintf("%s.%d", path, n), fmt.Sprintf("%s.%d", path, n+1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, rotateError("shift backup", err)
		}
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return false, rotateError("rename log", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return true, rotateError("create log", err)
	}
	defer f.Close()
	for _, fd := range fds {
		if err := dup2(int(f.Fd()), fd); err != nil {
			return true, rotateError("point descriptors", err)
		}
	}
	return true, nil
}

// regular checks with Lstat that the entry at path is a regular file
// and returns it: a missing entry is os.ErrNotExist (wrapped), a symlink
// or another kind a *RotateError of op.
func regular(path, op string) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, err
	case err != nil:
		return nil, rotateError(op, err)
	case fi.Mode()&os.ModeSymlink != 0:
		return nil, &RotateError{Op: op, Class: "symlink"}
	case !fi.Mode().IsRegular():
		return nil, &RotateError{Op: op, Class: "not regular"}
	}
	return fi, nil
}

// RotateError is a rotation that was refused or did not finish: the
// operation and a bounded class of the cause, never a path.
type RotateError struct{ Op, Class string }

func (e *RotateError) Error() string { return e.Op + ": " + e.Class }

// rotateError classes err for op.
func rotateError(op string, err error) *RotateError {
	class := "other"
	switch {
	case errors.Is(err, os.ErrPermission):
		class = "permission"
	case errors.Is(err, os.ErrExist):
		class = "exists"
	case errors.Is(err, os.ErrNotExist):
		class = "missing"
	case errors.Is(err, syscall.ENOTEMPTY):
		class = "not empty"
	case errors.Is(err, syscall.EISDIR):
		class = "directory"
	case errors.Is(err, syscall.ELOOP):
		class = "symlink"
	case errors.Is(err, syscall.ENOSPC):
		class = "no space"
	}
	return &RotateError{Op: op, Class: class}
}

// RotatingLog writes to W (the process's stderr) after RotateLog of
// <Dir>/Name, so a long-running process keeps its log bounded. A failed
// rotation writes one fixed line ("<Prefix>cannot rotate <Name>: <op>:
// <class>") once per failure state: again only when the failure changes
// or after a rotation check that did not fail. One goroutine writes.
type RotatingLog struct {
	Dir, Name, Prefix string
	W                 io.Writer
	failed            RotateError
}

func (r *RotatingLog) Write(p []byte) (int, error) {
	r.Check()
	return r.W.Write(p)
}

// Check rotates the log when it is due and writes a failure's line once.
func (r *RotatingLog) Check() {
	_, err := RotateLog(r.Dir, r.Name)
	var re *RotateError
	switch {
	case err == nil:
		r.failed = RotateError{}
	case errors.As(err, &re):
		if *re != r.failed {
			r.failed = *re
			fmt.Fprintf(r.W, "%scannot rotate %s: %s\n", r.Prefix, r.Name, re)
		}
	}
}
