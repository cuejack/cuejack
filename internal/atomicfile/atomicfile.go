// Package atomicfile replaces a file so that a reader sees the old content
// or the new, never part of one, and a crash after Write returns keeps the
// new content.
package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrNotDurable is the error of a write whose replacement is committed
// (path holds the new content) but whose directory sync failed, so a crash
// may still bring the old content back. A caller that
// reports whether it wrote says it wrote.
var ErrNotDurable = errors.New("the new file is in place, but it may not survive a crash")

// openDir and syncDirFile open and sync the directory; tests replace them.
var (
	openDir     = os.Open
	syncDirFile = (*os.File).Sync
)

// Write replaces path with data and gives it mode: a temporary file in
// path's directory, synced, renamed over path, then the directory synced.
// The directory must exist. On an error before the rename path is
// unchanged; after it, the error is ErrNotDurable. The temporary file is
// gone either way.
func Write(path string, data []byte, mode fs.FileMode) error {
	return WriteChecked(path, data, mode, nil)
}

// WriteChecked is Write that calls check, when not nil, after the
// temporary file is synced and just before the rename; an error from
// check leaves path unchanged and is returned.
func WriteChecked(path string, data []byte, mode fs.FileMode, check func() error) error {
	dir := filepath.Dir(path)
	// Open the directory first: once the rename commits, only its sync
	// can fail.
	d, err := openDir(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && check != nil {
		err = check()
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	if err := syncDirFile(d); err != nil {
		return fmt.Errorf("%w: syncing %s: %w", ErrNotDurable, dir, err)
	}
	return nil
}

// SyncDir syncs a directory, so a rename, link or new name in it is
// durable.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
