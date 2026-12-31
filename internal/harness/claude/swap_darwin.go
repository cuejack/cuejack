package claude

import "golang.org/x/sys/unix"

// swap makes two directories change places in one step.
func swap(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }
