package worktree_test

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// checkSharedStorage fails unless clone shares src's data blocks on the
// device, as a clone does, while an ordinary copy of src does not (the
// negative control). F_LOG2PHYS_EXT gives a file offset's place on the
// device.
func checkSharedStorage(t *testing.T, src, clone string) {
	t.Helper()
	control := filepath.Join(t.TempDir(), "copy")
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(control)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	at := deviceOffset(t, src)
	if got := deviceOffset(t, clone); got != at {
		t.Errorf("the clone's data is at %d on the device, the source's at %d: not a clone", got, at)
	}
	if got := deviceOffset(t, control); got == at {
		t.Errorf("an ordinary copy's data is at the source's place %d: the check proves nothing", got)
	}
}

// deviceOffset is where the first byte of path is on its device.
func deviceOffset(t *testing.T, path string) int64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// struct log2phys, packed to 4 bytes: l2p_flags (uint32),
	// l2p_contigbytes (in: bytes asked), l2p_devoffset (in: file offset;
	// out: device offset).
	var l2p [20]byte
	binary.NativeEndian.PutUint64(l2p[4:], 1)
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_LOG2PHYS_EXT, uintptr(unsafe.Pointer(&l2p[0]))); e != 0 {
		t.Fatalf("F_LOG2PHYS_EXT %s: %v", path, e)
	}
	return int64(binary.NativeEndian.Uint64(l2p[12:]))
}
