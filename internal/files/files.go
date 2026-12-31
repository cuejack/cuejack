// Package files keeps the bytes of the files that agents attach to
// Cuejack messages (docs/modules/files.md): a private content-addressed
// folder of immutable objects, and one read-only path per content and name
// that every recipient shares. The ledger (internal/task, table file_uses)
// records who was granted a file and until when; this package never decides
// that, it only keeps, checks and removes bytes. It never opens a path an
// agent gives: its inputs are readers, Cuejack's own spool files and object
// names.
package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// The caps the owner set for files (docs/modules/files.md).
const (
	MaxFiles        = 8
	MaxFileBytes    = 8 << 20
	MaxMessageBytes = 16 << 20
	// MaxImageBytes bounds an image given natively to a model; a larger
	// one goes by path only.
	MaxImageBytes = 3 << 20
	// MaxImagesBytes bounds the raw bytes of the native images of one
	// prompt.
	MaxImagesBytes = 8 << 20
	MaxNameBytes   = 128
	Quota          = 1 << 30
	// SpoolBytes bounds one host session's spool.
	SpoolBytes = 64 << 20
)

// Dir is the folder under the state directory.
const Dir = "files"

// ErrQuota refuses a write over the Mac's quota.
var ErrQuota = errors.New("Cuejack holds 1 GiB of files on this computer, its limit. Nothing was sent. Try again after older files go")

// ErrUsage refuses a write when the folder's usage cannot be measured:
// the quota cannot be confirmed.
var ErrUsage = errors.New("Cuejack cannot measure its files folder now. Nothing was sent. Try again later")

// ErrTooLarge refuses a file over MaxFileBytes.
var ErrTooLarge = fmt.Errorf("a file is over %d MiB, the limit. Nothing was sent", MaxFileBytes>>20)

// ErrNoObject is a file this Mac does not hold.
var ErrNoObject = errors.New("the file is not on this computer")

// ErrChanged is a stored file whose bytes are no longer those Cuejack
// stored: an agent changed them.
var ErrChanged = errors.New("the file was changed after Cuejack stored it")

// ErrNoLinks refuses files where the state folder's filesystem has no hard
// links: a file's paths are links of its one object.
var ErrNoLinks = errors.New("Cuejack's state folder is on a filesystem without hard links, so it cannot keep files. Nothing was sent")

// Object names stored bytes by their SHA-256.
type Object struct {
	SHA256 string
	Size   int64
	// Media is the type sniffed from the bytes, without parameters.
	Media string
	// Path is the read-only file, under the name it was stored with, that
	// its recipients share: durable, and kept while the object is held or
	// the ledger names it.
	Path string
}

// Store is one Mac's files folder.
type Store struct {
	root, state string
	quota       int64
	// mu guards holds, epoch and doomed only: no I/O runs under it.
	mu sync.Mutex
	// holds count the in-memory holds per object: an upload not yet
	// committed, an import running. Collect removes nothing held.
	holds map[string]int
	// doomed are the keys Collect is removing now: a hold of one waits
	// until they are gone.
	doomed map[string]bool
	// epoch moves at every release, so a Collect that read the ledger
	// before a commit and runs after its release reads again.
	epoch uint64
	// naming is held by the one relink that changes a folder of in/.
	naming chan struct{}
	// faults are the faults logged since the last repair began, before those
	// that the repair replaces while it runs (fault).
	faults, before map[string]bool
	log            func(format string, args ...any)
	// early are the lines from before SetLog: Open's.
	early []string
}

// CheckFolders refuses a link in the place of a folder of the store: it would
// take the repair and the cleanup of Open out of the store.
func CheckFolders(state string) error {
	for _, d := range []string{"objects", "in", "tmp", "part"} {
		if err := RealFolder(filepath.Join(state, Dir, d)); err != nil {
			return err
		}
	}
	return nil
}

// Open makes <state>/files and its folders (0700) and finishes what a
// stopped daemon left, before anything can be stored: it removes the
// temporaries, which no write owns now, and repairs the names (repair). It
// fails only for what stops the store as a whole: a leftover or a name that
// cannot be handled is logged, and tried again later.
func Open(state string) (*Store, error) {
	s := &Store{root: filepath.Join(state, Dir), state: state, quota: Quota, holds: map[string]int{}, doomed: map[string]bool{},
		naming: make(chan struct{}, 1), faults: map[string]bool{}}
	if err := CheckFolders(state); err != nil {
		return nil, err
	}
	for _, d := range []string{s.root, s.dir("objects"), s.dir("in"), s.dir("tmp"), s.dir("part")} {
		if err := mkdirSynced(d); err != nil {
			return nil, err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return nil, err
		}
	}
	tmp, err := os.ReadDir(s.dir("tmp"))
	if err != nil {
		return nil, err
	}
	for _, e := range tmp {
		if err := removeAll(s.dir("tmp", e.Name())); err != nil {
			s.fault("removal", s.dir("tmp", e.Name()), err)
		}
	}
	return s, s.repair()
}

// RealFolder refuses a path that is there and is no folder itself, a link to
// one too.
func RealFolder(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s must be a real folder, not a link or a file. Move it away, then start Cuejack again", path)
	}
	return err
}

// SetLog sends the folder's log lines to log, Open's first.
func (s *Store) SetLog(log func(format string, args ...any)) {
	s.log = log
	for _, line := range s.early {
		log("%s", line)
	}
	s.early = nil
}

// earlyLines bounds the lines kept until SetLog.
const earlyLines = 20

// Logf writes one line to the log.
func (s *Store) Logf(format string, args ...any) {
	if s.log != nil {
		s.log(format, args...)
	} else if len(s.early) < earlyLines {
		s.early = append(s.early, fmt.Sprintf(format, args...))
	}
}

// SetQuota replaces the quota (tests).
func (s *Store) SetQuota(n int64) { s.quota = n }

func (s *Store) dir(parts ...string) string {
	return filepath.Join(append([]string{s.root}, parts...)...)
}

// Root is the files folder.
func (s *Store) Root() string { return s.root }

// ObjectPath is where an object's bytes are.
func (s *Store) ObjectPath(sha string) string { return s.dir("objects", sha) }

// SharedPath is the read-only path every recipient of an object under name
// gets.
func (s *Store) SharedPath(sha, name string) string { return s.dir("in", sha, name) }

// Hold keeps keys from Collect until its Release.
type Hold struct {
	s    *Store
	keys []string
	once sync.Once
}

// Release ends the hold. It is safe to call more than once and on nil.
func (h *Hold) Release() {
	if h == nil || h.s == nil {
		return
	}
	h.once.Do(func() {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		for _, k := range h.keys {
			if h.s.holds[k]--; h.s.holds[k] <= 0 {
				delete(h.s.holds, k)
			}
		}
		h.s.epoch++
	})
}

// holdPoll is how often a hold of a key Collect is removing looks again.
const holdPoll = 2 * time.Millisecond

// Hold holds objects by sha, waiting while Collect removes one of them
// (until ctx ends, LockWait without a deadline, else ErrBusy).
func (s *Store) Hold(ctx context.Context, shas ...string) (*Hold, error) {
	ctx, cancel := bounded(ctx)
	defer cancel()
	for {
		s.mu.Lock()
		busy := false
		for _, k := range shas {
			busy = busy || s.doomed[k]
		}
		if !busy {
			for _, k := range shas {
				s.holds[k]++
			}
			s.mu.Unlock()
			return &Hold{s: s, keys: shas}, nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ErrBusy
		case <-time.After(holdPoll):
		}
	}
}

// bounded is ctx, ending after LockWait when it has no deadline.
func bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, LockWait)
}

// Ingest stores at most MaxFileBytes from r under name and holds the object.
// The bytes are read and hashed first: an object that is here whole takes
// no room. A new one, or one an agent changed, is admitted under the Mac's
// budget (Admit), written to tmp/, synced and renamed as objects/<sha>.
// Then share makes its path. Object and path are durable before Ingest
// returns, so before a use names them (I1).
func (s *Store) Ingest(ctx context.Context, name string, r io.Reader) (Object, *Hold, error) {
	if err := CheckName(name); err != nil {
		return Object{}, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxFileBytes+1))
	if err != nil {
		return Object{}, nil, err
	}
	if len(data) > MaxFileBytes {
		return Object{}, nil, ErrTooLarge
	}
	sum := sha256.Sum256(data)
	o := object(hex.EncodeToString(sum[:]), data)
	hold, err := s.Hold(ctx, o.SHA256)
	if err != nil {
		return Object{}, nil, err
	}
	whole, err := s.whole(o.SHA256)
	if err == nil && !whole {
		err = Admit(ctx, s.state, s.quota, o.Size, func() error { return s.writeObject(ctx, o.SHA256, data) })
	}
	if err == nil {
		o.Path, err = s.share(ctx, o.SHA256, name)
	}
	if err != nil {
		hold.Release()
		return Object{}, nil, err
	}
	return o, hold, nil
}

// writeObject writes data as objects/<sha>: tmp/, synced, published.
func (s *Store) writeObject(ctx context.Context, sha string, data []byte) error {
	f, err := os.CreateTemp(s.dir("tmp"), "up-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o400)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return s.publish(ctx, sha, func() error { return os.Rename(tmp, s.ObjectPath(sha)) })
}

// headBytes is how much of a file Sniff looks at.
const headBytes = 512

func object(sha string, data []byte) Object {
	return Object{SHA256: sha, Size: int64(len(data)), Media: Sniff(data[:min(len(data), headBytes)])}
}

// Take gives the object sha of size bytes, here already, a path under name:
// what a request or a notice of another Mac names. The caller holds it.
// ErrNoObject when it is not here whole; ErrSizeDiffers when it is of
// another size.
func (s *Store) Take(ctx context.Context, sha string, size int64, name string) (Object, error) {
	if err := CheckName(name); err != nil {
		return Object{}, err
	}
	head, n, err := s.read(sha, 0, headBytes)
	switch {
	case errors.Is(err, ErrChanged):
		return Object{}, ErrNoObject
	case err != nil:
		return Object{}, err
	case n != size:
		return Object{}, ErrSizeDiffers
	}
	path, err := s.share(ctx, sha, name)
	return Object{SHA256: sha, Size: n, Media: Sniff(head), Path: path}, err
}

// read reads at most keep bytes of an object from offset, and its size, once
// the whole object hashed to its name (readStored). ErrNoObject when it is
// not here, ErrChanged when an agent changed it.
func (s *Store) read(sha string, offset, keep int64) ([]byte, int64, error) {
	if !validSHA(sha) {
		return nil, 0, ErrNoObject
	}
	b, n, err := readStored(s.ObjectPath(sha), sha, MaxFileBytes, offset, keep)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrNoObject
	}
	return b, n, err
}

// openStored opens a stored name for reading: never through a link, never
// waiting, and only a regular file, by the open descriptor. Recipients can
// put anything in a name's place, so whatever else is there is ErrChanged.
func openStored(path string) (*os.File, error) {
	const flags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, 0)
	if errors.Is(err, fs.ErrPermission) {
		// An agent took the read right away.
		if info, serr := os.Lstat(path); serr == nil && info.Mode().IsRegular() && os.Chmod(path, 0o400) == nil {
			f, err = os.OpenFile(path, flags, 0)
		}
	}
	if err != nil {
		if info, serr := os.Lstat(path); serr == nil && !info.Mode().IsRegular() {
			return nil, ErrChanged
		}
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = ErrChanged
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// readStored streams a stored file of at most limit bytes through its hash
// and returns at most keep bytes of it from offset, and its size: bytes of
// the very read that was checked. ErrChanged when it does not hash to sha,
// or is no regular file.
func readStored(path, sha string, limit, offset, keep int64) ([]byte, int64, error) {
	f, err := openStored(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	h := sha256.New()
	w := &window{from: offset, keep: keep, b: make([]byte, 0, max(min(info.Size()-offset, keep), 0))}
	n, err := io.Copy(io.MultiWriter(h, w), io.LimitReader(f, limit+1))
	if err != nil {
		return nil, 0, err
	}
	if n > limit || hex.EncodeToString(h.Sum(nil)) != sha {
		return nil, 0, ErrChanged
	}
	return w.b, n, nil
}

// window keeps at most keep of the bytes written to it, from an offset.
type window struct {
	at, from, keep int64
	b              []byte
}

func (w *window) Write(p []byte) (int, error) {
	lo := min(max(w.from-w.at, 0), int64(len(p)))
	hi := min(lo+w.keep-int64(len(w.b)), int64(len(p)))
	w.b = append(w.b, p[lo:hi]...)
	w.at += int64(len(p))
	return len(p), nil
}

// Head reads the first n bytes of a stored file, unchecked: for its shape only.
func Head(path string, n int) ([]byte, error) {
	f, err := openStored(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(n)))
}

// ReadWhole reads a stored file of at most limit bytes whose bytes hash to
// sha; ErrChanged for any other.
func ReadWhole(path, sha string, limit int64) ([]byte, error) {
	b, _, err := readStored(path, sha, limit, 0, limit)
	return b, err
}

// whole reports whether an object is here with the bytes it is named for.
// A failed read is an error, never an absence.
func (s *Store) whole(sha string) (bool, error) {
	_, _, err := s.read(sha, 0, 0)
	if errors.Is(err, ErrNoObject) || errors.Is(err, ErrChanged) {
		return false, nil
	}
	return err == nil, err
}

// Lost reports that a use's path does not have the file's bytes now. What
// the path has is one fact, read first: a file that is changed or absent is
// lost unless the repair, the other fact, succeeded: a shared path is linked
// again to its whole object. A path that could not be read at first says
// nothing about the bytes: not lost, and the error.
func (s *Store) Lost(ctx context.Context, sha, name, path string) (bool, error) {
	_, _, err := readStored(path, sha, MaxFileBytes, 0, 0)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, ErrChanged) && !errors.Is(err, fs.ErrNotExist) {
		s.fault("read", path, fmt.Errorf("it cannot be read now, so nothing is known of its bytes: %w", err))
		return false, err
	}
	if path != s.SharedPath(sha, name) {
		return true, nil // an older build's own copy
	}
	if err := s.repairName(ctx, sha, name); err != nil {
		s.fault("name", path, err)
		return true, nil
	}
	return false, nil
}

// repairName links a shared name to its object again; an error says that it
// is not linked, whatever the cause.
func (s *Store) repairName(ctx context.Context, sha, name string) error {
	hold, err := s.Hold(ctx, sha)
	if err != nil {
		return err
	}
	defer hold.Release()
	if _, _, err := s.read(sha, 0, 0); err != nil {
		return err
	}
	_, err = s.share(ctx, sha, name)
	return err
}

// fault logs a fault of one path (what: its read, or its name) that the last
// sweep did not see: such a fault is that path's alone, and the work goes on.
func (s *Store) fault(what, path string, err error) {
	key := what + " " + path
	s.mu.Lock()
	first := !s.faults[key] && !s.before[key]
	s.faults[key] = true
	s.mu.Unlock()
	if first {
		s.Logf("files: %s of %s: %v", what, path, err)
	}
}

// lockNames takes the turn at the folders of in/ until ctx ends (LockWait
// without a deadline), else ErrBusy.
func (s *Store) lockNames(ctx context.Context) (unlock func(), _ error) {
	ctx, cancel := bounded(ctx)
	defer cancel()
	select {
	case s.naming <- struct{}{}:
		return func() { <-s.naming }, nil
	case <-ctx.Done():
		return nil, ErrBusy
	}
}

// publish makes new bytes the object sha (put, one rename over what an
// agent changed) and links the names it has to them. A stop between the two
// is finished by repair.
func (s *Store) publish(ctx context.Context, sha string, put func() error) error {
	unlock, err := s.lockNames(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := put(); err != nil {
		return err
	}
	if err := syncDir(s.dir("objects")); err != nil {
		return err
	}
	return s.relink(sha)
}

// share gives an object its read-only path in/<sha>/<name> and returns it:
// a hard link in a 0500 folder, so a name takes no room and an ordinary edit
// fails. The objects folder, the path's folder and in/ are synced on every
// call: a visible name is no proof that it is durable. The caller holds the
// object.
func (s *Store) share(ctx context.Context, sha, name string) (string, error) {
	unlock, err := s.lockNames(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	path := s.SharedPath(sha, name)
	if err := os.Chmod(s.ObjectPath(sha), 0o400); err != nil {
		return "", err
	}
	if err := syncDir(s.dir("objects")); err != nil {
		return "", err
	}
	if err := s.relink(sha, name); err != nil {
		return "", err
	}
	return path, errors.Join(syncDir(filepath.Dir(path)), syncDir(s.dir("in")))
}

// relink is the one writer of a folder of in/: it links the names given,
// and every name there that is not the object's inode (the object was
// replaced, or an agent replaced the name), to the object, and leaves the
// folder closed (0500). So each path opened from then on gives the
// object's bytes. A stop between leaves an open folder or a name of the old
// inode, which the next relink of it finishes. A fault in one name is that
// name's: it is logged and the others go on, and only a name asked for makes
// an error. The caller holds naming.
func (s *Store) relink(sha string, names ...string) error {
	obj, dir := s.ObjectPath(sha), s.dir("in", sha)
	want, err := os.Lstat(obj)
	if err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if len(names) == 0 {
			return nil // no name yet
		}
		if err = os.Mkdir(dir, 0o700); err == nil {
			info, err = os.Lstat(dir)
		}
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("files: %s is no folder", dir)
	}
	if info.Mode().Perm()&0o500 != 0o500 { // an agent took the read right away
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	stale := map[string]bool{}
	for _, n := range names {
		stale[n] = true
	}
	for _, e := range entries {
		stale[e.Name()] = true
	}
	for n := range stale {
		if have, err := os.Lstat(filepath.Join(dir, n)); err == nil && os.SameFile(want, have) {
			delete(stale, n)
		}
	}
	if len(stale) > 0 {
		if err = os.Chmod(dir, 0o700); err != nil {
			return err
		}
		for n := range stale {
			path := filepath.Join(dir, n)
			switch perr := s.placeName(obj, path); {
			case perr == nil:
			case slices.Contains(names, n):
				err = errors.Join(err, perr)
			default:
				s.fault("name", path, perr)
			}
		}
		err = errors.Join(err, syncDir(dir), syncDir(s.dir("in")))
	} else if info.Mode().Perm() == 0o500 {
		return nil
	}
	return errors.Join(err, os.Chmod(dir, 0o500))
}

// relinkHook, set only by tests, runs while a relink has a folder open,
// before each name it links.
// An error is that name's.
var relinkHook func(name string) error

func (s *Store) placeName(obj, path string) error {
	if relinkHook != nil {
		if err := relinkHook(filepath.Base(path)); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		if err := removeAll(path); err != nil { // a link cannot replace it
			return err
		}
	}
	return s.place(obj, path)
}

// repair finishes each relink that stopped halfway, by inode identity, for
// every content that has names. A fault of one content is logged and the
// others go on; the next sweep tries again. An object that is not here is
// left to Collect. The faults it sees replace the ones known before. The caller holds naming, or nothing else runs yet.
func (s *Store) repair() error {
	entries, err := os.ReadDir(s.dir("in"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.before, s.faults = s.faults, map[string]bool{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.before = nil
		s.mu.Unlock()
	}()
	for _, e := range entries {
		if !validSHA(e.Name()) {
			continue // an older build's copy
		}
		dir := s.dir("in", e.Name())
		if err := s.relink(e.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.fault("folder", dir, err)
		}
	}
	return nil
}

// place makes dst a hard link of src in one step, replacing what is there.
// Its temporary has src's inode, so its age says nothing: only Open removes
// one that was left.
func (s *Store) place(src, dst string) error {
	id, err := NewUseID()
	if err != nil {
		return err
	}
	tmp := s.dir("tmp", "ln-"+id)
	if err := hardLink(src, tmp); err != nil {
		return err
	}
	defer os.Remove(tmp) // a rename onto the same file leaves it
	return os.Rename(tmp, dst)
}

// link is os.Link; tests replace it to fail.
var link = os.Link

// FailLinksForTest makes every link fail with err, so a test of another
// package can see a state folder without hard links; restore undoes it.
// Tests only.
func FailLinksForTest(err error) (restore func()) {
	link = func(src, dst string) error { return &os.LinkError{Op: "link", Old: src, New: dst, Err: err} }
	return func() { link = os.Link }
}

// hardLink links dst to src. Only the link call's own answer that there are
// no hard links between the two is ErrNoLinks (EPERM is Linux's for a
// filesystem without them); any other failure is that error.
func hardLink(src, dst string) error {
	err := link(src, dst)
	for _, no := range []error{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EXDEV, syscall.EPERM} {
		if errors.Is(err, no) {
			return ErrNoLinks
		}
	}
	return err
}

// Collect removes every object, with its paths, that is neither live nor
// held. read reads the ledger: the names of the folders of in/ and of the
// objects it keeps. Collect reads again when a hold was released meanwhile,
// since its commit may be after the read. The store's lock is held only to
// choose what goes (marking it doomed, so a new hold of it waits); the
// removals and syncs run without it. Then it finishes the relinks that
// stopped (repair). It returns the count removed.
func (s *Store) Collect(read func() (map[string]bool, error)) (int, error) {
	for try := 0; try < 8; try++ {
		s.mu.Lock()
		at := s.epoch
		s.mu.Unlock()
		stored := map[string]bool{}
		for _, d := range []string{"in", "objects"} {
			entries, err := os.ReadDir(s.dir(d))
			if err != nil {
				return 0, err
			}
			for _, e := range entries {
				stored[e.Name()] = true
			}
		}
		live, err := read()
		if err != nil {
			return 0, err
		}
		s.mu.Lock()
		if s.epoch != at {
			s.mu.Unlock()
			continue
		}
		var gone []string
		for k := range stored {
			if !live[k] && s.holds[k] == 0 {
				gone = append(gone, k)
				s.doomed[k] = true
			}
		}
		s.mu.Unlock()
		n, err := s.remove(gone)
		select {
		case s.naming <- struct{}{}:
			err = errors.Join(err, s.repair())
			<-s.naming
		default: // a relink runs now: the next Collect looks
		}
		s.mu.Lock()
		for _, k := range gone {
			delete(s.doomed, k)
		}
		s.mu.Unlock()
		return n, err
	}
	return 0, nil
}

// remove deletes the doomed objects and their paths, and
// old parts (PartAge), then syncs the folders.
func (s *Store) remove(gone []string) (n int, _ error) {
	var errs []error
	for _, k := range gone {
		err := removeAll(s.dir("in", k))
		if err == nil {
			err = os.Remove(s.ObjectPath(k))
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		n++
	}
	s.removeOldParts()
	if n > 0 {
		errs = append(errs, syncDir(s.dir("in")), syncDir(s.dir("objects")))
	}
	return n, errors.Join(errs...)
}

// removeAll removes a folder and what an agent put there: each folder in it
// is made writable first.
func removeAll(path string) error {
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() && err == nil {
			os.Chmod(p, 0o700)
		}
		return nil // RemoveAll says what stays
	})
	return os.RemoveAll(path)
}

// Usage is what the Mac's budget holds now (Admit's measure).
func (s *Store) Usage() (int64, error) { return measure(context.Background(), s.state) }

// Sniff gives the media type of a file's first bytes, without parameters.
func Sniff(head []byte) string {
	t := http.DetectContentType(head)
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return t
}

// NativeImage reports whether a media type is one an ACP image block
// carries.
func NativeImage(media string) bool {
	switch media {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// CheckName refuses a file name that is not one plain path element of at
// most MaxNameBytes of UTF-8 without control characters.
func CheckName(name string) error {
	switch {
	case name == "" || name == "." || name == "..":
		return errors.New("a file name is empty")
	case len(name) > MaxNameBytes:
		return fmt.Errorf("a file name is over %d bytes", MaxNameBytes)
	case !utf8.ValidString(name):
		return errors.New("a file name is not valid UTF-8")
	case strings.ContainsAny(name, "/\\"):
		return errors.New("a file name has a slash")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("a file name has a control character")
		}
	}
	return nil
}

// NewUseID makes a use id.
func NewUseID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "fu_" + hex.EncodeToString(b[:]), nil
}

func validSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil && strings.ToLower(sha) == sha
}

// ValidSHA reports whether sha is a lower-case hex SHA-256.
func ValidSHA(sha string) bool { return validSHA(sha) }

// mkdirSynced makes dir and its missing parents (0700) and syncs the parent
// of each, the parent of dir too: a file synced in dir is then reachable
// after a power loss. An error says the path may not be durable.
func mkdirSynced(dir string) error {
	made := []string{dir}
	for d := filepath.Dir(dir); d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		made = append(made, d)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for i := len(made) - 1; i >= 0; i-- {
		if err := syncDir(filepath.Dir(made[i])); err != nil {
			return err
		}
	}
	return nil
}

// syncDir syncs a folder; tests replace it to fail.
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// SyncDir syncs a folder.
func SyncDir(dir string) error { return syncDir(dir) }
