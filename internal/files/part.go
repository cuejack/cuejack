package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Part files (docs/modules/federation-files.md): the bytes of a file that
// another Mac sends this one, by chunks, before the request that names it
// (a push) or before the import of the page that names it (a pull). A part
// is part/<peer>-<sha256>-<size>, the size as its sender gave it; its length
// is how much arrived, so a transfer cut anywhere resumes from there. A part is never imported: only a part
// whose length is the file's size and whose bytes hash to its name becomes
// the object, by a rename under the budget's lock.

// Chunk is the most bytes one push or pull carries.
const Chunk = 512 << 10

// PartAge is how long a part that no chunk extended stays: a transfer
// that stopped for longer starts again from nothing.
const PartAge = 24 * time.Hour

// ErrPartBad refuses a part whose complete bytes do not hash to its name:
// the part is removed, and its sender starts again.
var ErrPartBad = errors.New("the file's bytes do not match its SHA-256. Its part was removed")

// Received is how much of a file this Mac holds: Offset bytes of its
// part, or all of it (Complete).
type Received struct {
	Offset   int64
	Complete bool
}

func partName(peer, sha string, size int64) string { return fmt.Sprintf("%s-%s-%d", peer, sha, size) }

func (s *Store) partPath(peer, sha string, size int64) string {
	return s.dir("part", partName(peer, sha, size))
}

func validPeer(peer string) bool {
	if peer == "" || len(peer) > 64 {
		return false
	}
	for _, r := range peer {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// ErrSizeDiffers: the bytes this Mac holds or received under a hash are
// not the size given for it. Nothing of the file is accepted.
var ErrSizeDiffers = errors.New("the file's bytes are not the size given for it")

// Held is the one check that this Mac holds a file of size bytes under
// sha: its object is there, hashes to its name and its length is size.
// False, nil when there is no object or an agent changed it (the same bytes
// coming again replace it); ErrSizeDiffers when its length is another.
func (s *Store) Held(sha string, size int64) (bool, error) {
	if !validSHA(sha) {
		return false, fmt.Errorf("files: invalid object %q", sha)
	}
	_, n, err := s.read(sha, 0, 0)
	switch {
	case errors.Is(err, ErrNoObject), errors.Is(err, ErrChanged):
		return false, nil
	case err != nil:
		return false, err
	case n != size:
		return false, ErrSizeDiffers
	}
	return true, nil
}

// Have says how much of a file of size bytes from peer this Mac holds:
// all of it when its object is here and of that size (Held), else its
// part's length (0 for none). An object or part of another length is
// ErrSizeDiffers: nothing of it counts.
func (s *Store) Have(peer, sha string, size int64) (Received, error) {
	r, _, err := s.have(peer, sha, size)
	return r, err
}

// have is Have, and whether a part is there (an empty one too).
func (s *Store) have(peer, sha string, size int64) (_ Received, part bool, _ error) {
	if !validPeer(peer) || !validSHA(sha) {
		return Received{}, false, fmt.Errorf("files: invalid part %q %q", peer, sha)
	}
	switch ok, err := s.Held(sha, size); {
	case err != nil:
		return Received{}, false, err
	case ok:
		return Received{Complete: true}, false, nil
	}
	info, err := os.Stat(s.partPath(peer, sha, size))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Received{}, false, nil
	case err != nil:
		return Received{}, false, err
	case info.Size() > size:
		return Received{}, true, ErrSizeDiffers
	}
	return Received{Offset: info.Size()}, true, nil
}

// Append adds data at offset to the part of a file of size from peer,
// admitted under the Mac's budget (Admit) and synced before it returns. It
// appends only at the part's current length: another offset writes
// nothing and returns that length. The chunk that completes the part
// verifies its hash and, under the same lock, renames it as the object
// (one inode, no new bytes) and syncs both folders; bytes that do not
// match remove the part (ErrPartBad). An object already here answers
// complete and writes nothing when it is of size (Held), else
// ErrSizeDiffers.
func (s *Store) Append(ctx context.Context, peer, sha string, size, offset int64, data []byte) (Received, error) {
	switch {
	case !validPeer(peer) || !validSHA(sha):
		return Received{}, fmt.Errorf("files: invalid part %q %q", peer, sha)
	case size < 0 || size > MaxFileBytes:
		return Received{}, ErrTooLarge
	case len(data) > Chunk || offset < 0 || offset > size-int64(len(data)):
		return Received{}, fmt.Errorf("files: a chunk of %d bytes at %d does not fit a file of %d bytes", len(data), offset, size)
	}
	var out Received
	err := Admit(ctx, s.state, s.quota, int64(len(data)), func() error {
		var err error
		out, err = s.append(ctx, peer, sha, size, offset, data)
		return err
	})
	return out, err
}

// append is Append's write, under the budget's lock. Any part already of
// the file's size, an empty one too (a finalize stopped before its
// rename, which may have left it read-only), is verified and promoted,
// never opened for writing; a part longer than the file cannot be its
// bytes and starts again.
func (s *Store) append(ctx context.Context, peer, sha string, size, offset int64, data []byte) (Received, error) {
	path := s.partPath(peer, sha, size)
	r, part, err := s.have(peer, sha, size)
	switch {
	case errors.Is(err, ErrSizeDiffers) && part:
		if err := os.Remove(path); err != nil {
			return Received{}, err
		}
		return Received{}, syncDir(s.dir("part"))
	case err != nil:
		return Received{}, err
	case r.Complete:
		return r, nil
	case part && r.Offset == size:
		return s.promote(ctx, path, sha, size)
	case r.Offset != offset:
		return r, nil
	}
	have := r.Offset
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return Received{}, err
	}
	defer f.Close()
	if !part {
		// A new part's name is durable before a chunk in it counts.
		if err := syncDir(s.dir("part")); err != nil {
			return Received{}, err
		}
	}
	if _, err := f.WriteAt(data, have); err != nil {
		return Received{}, err
	}
	if err := f.Sync(); err != nil {
		return Received{}, err
	}
	have += int64(len(data))
	if have < size {
		return Received{Offset: have}, nil
	}
	return s.promote(ctx, path, sha, size)
}

// promote makes a part of the file's size its object: it verifies the
// hash (bytes that do not match remove the part, ErrPartBad), makes it
// read-only, publishes it, which links the names that content has here to
// it, and syncs both folders. Each step is safe again
// after a stop before the next. The object counts only as Held says.
func (s *Store) promote(ctx context.Context, path, sha string, size int64) (Received, error) {
	if _, _, err := readStored(path, sha, MaxFileBytes, 0, 0); errors.Is(err, ErrChanged) {
		os.Remove(path)
		syncDir(s.dir("part"))
		return Received{}, ErrPartBad
	} else if err != nil {
		return Received{}, err
	}
	for _, step := range []func() error{
		func() error { return os.Chmod(path, 0o400) },
		func() error { return s.publish(ctx, sha, func() error { return os.Rename(path, s.ObjectPath(sha)) }) },
		func() error { return syncDir(s.dir("part")) },
	} {
		if err := step(); err != nil {
			return Received{}, err
		}
	}
	switch ok, err := s.Held(sha, size); {
	case err != nil:
		return Received{}, err
	case !ok:
		return Received{}, ErrNoObject
	}
	return Received{Complete: true}, nil
}

// ReadAt reads at most Chunk bytes of an object from offset, once the whole
// object was checked in the same read: ErrChanged when an agent changed it,
// ErrNoObject when it is not here. The caller holds it.
func (s *Store) ReadAt(sha string, offset int64) ([]byte, error) {
	if offset < 0 {
		return nil, ErrNoObject
	}
	b, _, err := s.read(sha, offset, Chunk)
	return b, err
}

// removeOldParts removes the parts that no chunk extended for PartAge.
func (s *Store) removeOldParts() {
	parts, err := os.ReadDir(s.dir("part"))
	if err != nil {
		return
	}
	removed := false
	for _, e := range parts {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > PartAge {
			if os.Remove(s.dir("part", e.Name())) == nil {
				removed = true
			}
		}
	}
	if removed {
		syncDir(s.dir("part"))
	}
}

// TrimParts makes room for a new part of peer, of the file sha of size bytes (none
// with ""): it removes peer's oldest other parts until all are at most count, and
// limit bytes when each is whole. So no later chunk passes the bound.
func (s *Store) TrimParts(ctx context.Context, peer, sha string, size int64, count int, limit int64) error {
	if !validPeer(peer) {
		return fmt.Errorf("files: invalid part of %q", peer)
	}
	return WithLock(ctx, s.state, func() error {
		all, err := os.ReadDir(s.dir("part"))
		if err != nil {
			return err
		}
		var parts []fs.FileInfo
		keep, total := partName(peer, sha, size), size
		if sha != "" {
			count--
		}
		for _, e := range all {
			info, err := e.Info()
			if err == nil && strings.HasPrefix(e.Name(), peer+"-") && e.Name() != keep {
				parts, total = append(parts, info), total+declared(e.Name())
			}
		}
		slices.SortFunc(parts, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
		removed := false
		for i, p := range parts {
			if total <= limit && len(parts)-i <= count {
				break
			}
			if err := os.Remove(s.dir("part", p.Name())); err != nil {
				return err
			}
			total, removed = total-declared(p.Name()), true
		}
		if removed {
			return syncDir(s.dir("part"))
		}
		return nil
	})
}

// declared is the size that a part's name has.
func declared(name string) int64 {
	n, err := strconv.ParseInt(name[strings.LastIndexByte(name, '-')+1:], 10, 64)
	if err != nil {
		return MaxFileBytes
	}
	return n
}
