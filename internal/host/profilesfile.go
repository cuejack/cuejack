package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
)

// ErrProfilesChanged refuses a write when the profiles file changed after
// it was read: the newer file stays.
var ErrProfilesChanged = errors.New("the profiles file changed while it was edited; it stays as it is. Run the command again")

// ProfilesDigest names a profiles file's content: "none" when the file is
// absent. The daemon reports the digest of the file it loaded.
func ProfilesDigest(b []byte, exists bool) string {
	if !exists {
		return "none"
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])[:16]
}

// ReadProfilesDigest is the digest of the file at path now.
func ReadProfilesDigest(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ProfilesDigest(nil, false), nil
	}
	if err != nil {
		return "", err
	}
	return ProfilesDigest(b, true), nil
}

// UpdateProfiles is the one revision-checked write of a profiles file. It
// holds the lock file beside it (path + ".lock") for the whole
// read-modify-write, so writers that use it run one at a time. It reads the
// file (nil when absent) and calls edit; a nil result writes nothing. The
// result must load (ParseConfig). It is written with the old mode (0600 when
// new) through atomicfile.WriteChecked: just before the rename the file is
// read again, and when it is not the bytes edit saw (an edit by hand, or a
// writer that does not take the lock), it returns ErrProfilesChanged and the
// newer file stays. It reports whether it wrote: with
// atomicfile.ErrNotDurable it wrote, and returns the error too.
func UpdateProfiles(plugins *harness.Registry, path string, edit func(old []byte) ([]byte, error)) (bool, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}
	old, exists, err := readMaybe(path)
	if err != nil {
		return false, err
	}
	mode := fs.FileMode(0o600)
	if exists {
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	}
	next, err := edit(old)
	if err != nil || next == nil {
		return false, err
	}
	if _, err := ParseConfig(plugins, next, path); err != nil {
		return false, fmt.Errorf("the edited profiles do not load, so %s stays as it is: %w", path, err)
	}
	unchanged := func() error {
		now, still, err := readMaybe(path)
		if err != nil {
			return err
		}
		if still != exists || !bytes.Equal(now, old) {
			return fmt.Errorf("%s: %w", path, ErrProfilesChanged)
		}
		return nil
	}
	if err := writeChecked(path, next, mode, unchanged); err != nil {
		// A committed replacement is a write, also when it may not be durable
		// yet.
		return errors.Is(err, atomicfile.ErrNotDurable), err
	}
	return true, nil
}

// writeChecked is atomicfile.WriteChecked; tests replace it.
var writeChecked = atomicfile.WriteChecked

func readMaybe(path string) ([]byte, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// ProfilesFile is the daemon's profiles file and the configuration it loaded
// from it last. Config reads the file and its digest each time it is called
// (the file is a few KB) and loads it again when the digest differs from the
// one loaded. A file that does not load leaves the configuration loaded last
// in place, and Err says why until the file loads again; the same broken
// bytes are not parsed twice. A missing file is an empty configuration only
// when the file is optional (the default <state>/profiles.json), as at the
// daemon's start.
type ProfilesFile struct {
	path     string
	optional bool
	plugins  *harness.Registry
	log      io.Writer

	mu     sync.Mutex
	cfg    Config
	err    error
	failed string // the digest of the bytes err is about
}

// OpenProfiles loads the profiles file at path for these plugins; its error is the daemon's start failure. log, when set, hears
// each later load and failure.
func OpenProfiles(plugins *harness.Registry, path string, optional bool, log io.Writer) (*ProfilesFile, error) {
	f := &ProfilesFile{path: path, optional: optional, plugins: plugins, log: log}
	if err := f.load(); err != nil {
		return nil, err
	}
	return f, nil
}

// StaticProfiles is a ProfilesFile that never reads a file: tests and a
// daemon given its configuration in memory. Writes to it fail.
func StaticProfiles(cfg Config) *ProfilesFile {
	return &ProfilesFile{cfg: cfg}
}

// Path is the file's path; empty for StaticProfiles.
func (f *ProfilesFile) Path() string { return f.path }

// Config is the configuration in effect, loaded again first when the file
// changed.
func (f *ProfilesFile) Config() Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh()
	return f.cfg
}

// Err says why the file as it is now does not load (the configuration in
// effect is the one loaded last), or nil.
func (f *ProfilesFile) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh()
	return f.err
}

// Update writes the file through UpdateProfiles and loads what it wrote
// before it returns, so the next Config is the new one.
func (f *ProfilesFile) Update(edit func(old []byte) ([]byte, error)) (bool, error) {
	if f.path == "" {
		return false, errors.New("the daemon was given no profiles file, so it cannot change profiles")
	}
	wrote, err := UpdateProfiles(f.plugins, f.path, edit)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh()
	return wrote, err
}

// refresh loads the file again when its digest changed. The caller holds
// mu.
func (f *ProfilesFile) refresh() {
	if f.path == "" {
		return
	}
	before := f.cfg.Digest
	if err := f.load(); err != nil {
		if f.err == nil || f.err.Error() != err.Error() {
			// Stage and class only: the detail can hold the file's text; Err
			// keeps it for the caller.
			f.logf("profiles: the file does not load (%s); the daemon keeps the profiles it loaded last (%s)\n", redact.Cause(err), f.cfg.Digest)
		}
		f.err = err
		return
	}
	f.err, f.failed = nil, ""
	if f.cfg.Digest != before {
		f.logf("profiles: loaded %s again (%s)\n", f.path, f.cfg.Digest)
	}
}

// load reads the file and loads it when its digest is new, replacing the
// configuration only when it loads. The caller holds mu, or owns f.
func (f *ProfilesFile) load() error {
	b, err := os.ReadFile(f.path)
	exists := err == nil
	switch {
	case errors.Is(err, fs.ErrNotExist) && f.optional:
	case err != nil:
		return err
	}
	digest := ProfilesDigest(b, exists)
	switch {
	case digest == f.cfg.Digest:
		return nil
	case digest == f.failed:
		return f.err
	}
	cfg := ProfilesConfig(f.plugins, nil)
	if exists {
		if cfg, err = ParseConfig(f.plugins, b, f.path); err != nil {
			f.failed = digest
			return err
		}
	}
	cfg.Digest, cfg.Seeds = digest, f.plugins.Seeds()
	f.cfg = cfg
	return nil
}

func (f *ProfilesFile) logf(format string, args ...any) {
	if f.log != nil {
		fmt.Fprintf(f.log, format, args...)
	}
}
