package supervisor

import "syscall"

// dup2 uses dup3: linux/arm64 has no dup2 system call.
func dup2(from, to int) error { return syscall.Dup3(from, to, 0) }
