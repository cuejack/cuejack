package files

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Local is a file a caller-side reader read for a request: its name (the
// path's last element) and its bytes.
type Local struct {
	Name string
	Data []byte
}

// ErrRead is the error of every refused read: the caller-side reader
// refuses before anything is sent.
var ErrRead = errors.New("invalid_argument")

// ReadLocal reads the files of a request as the caller's process, with the
// OS account's rights: the caller-side
// reader (the MCP relay, the executor bridge, the CLI) runs it, never the
// daemon or a host (I10). It checks the caps before it reads more than one
// file's bound: 1 to MaxFiles absolute paths of regular files of at most
// MaxFileBytes each and MaxMessageBytes together. An error says "Nothing
// was sent."
func ReadLocal(paths []string) ([]Local, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > MaxFiles {
		return nil, readErr("give at most %d files, not %d", MaxFiles, len(paths))
	}
	out := make([]Local, 0, len(paths))
	var total int64
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, readErr("file %q is not an absolute path", p)
		}
		name := filepath.Base(p)
		if err := CheckName(name); err != nil {
			return nil, readErr("file %q: %v", p, err)
		}
		// Opened without blocking: a FIFO with no writer or a device must
		// not hold the caller before the type check below refuses it.
		f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, readErr("cannot read file %q: %v", p, unwrapPath(err))
		}
		data, err := readOne(f, p)
		f.Close()
		if err != nil {
			return nil, err
		}
		if total += int64(len(data)); total > MaxMessageBytes {
			return nil, readErr("the files are over %d MiB together", MaxMessageBytes>>20)
		}
		out = append(out, Local{Name: name, Data: data})
	}
	return out, nil
}

func readOne(f *os.File, p string) ([]byte, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, readErr("cannot read file %q: %v", p, unwrapPath(err))
	}
	if !st.Mode().IsRegular() {
		return nil, readErr("file %q is not a regular file", p)
	}
	if st.Size() > MaxFileBytes {
		return nil, readErr("file %q is over %d MiB", p, MaxFileBytes>>20)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, readErr("cannot read file %q: %v", p, unwrapPath(err))
	}
	if len(data) > MaxFileBytes {
		return nil, readErr("file %q is over %d MiB", p, MaxFileBytes>>20)
	}
	return data, nil
}

func readErr(format string, args ...any) error {
	return fmt.Errorf("%w: "+format+". Nothing was sent.", append([]any{ErrRead}, args...)...)
}

func unwrapPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
