package testenv

import "syscall"

// RefusedSocket leaves a socket file at path that refuses every call: bound,
// it never listened. A listener that closed still takes calls while a child
// that a parallel test forked holds a copy of it, until the child's exec.
func RefusedSocket(path string) error {
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	return syscall.Bind(fd, &syscall.SockaddrUnix{Name: path})
}
